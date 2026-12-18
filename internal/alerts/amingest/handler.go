package amingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/clusters"
)

// Handler serves the receiver routes only; there is no session, CSRF or UI
// behind it, just the token of the path's cluster:
//
//	POST /alertmanager/{cluster}/api/v2/alerts   models.PostableAlerts
//	POST /alertmanager/{cluster}/webhook         Alertmanager webhook_config body
//
// The routes have no base path: the listener is meant to be reached directly
// or through a path-preserving ingress.
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /alertmanager/{cluster}/api/v2/alerts", s.receive(parseV2))
	mux.HandleFunc("POST /alertmanager/{cluster}/webhook", s.receive(parseWebhook))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/alertmanager/") {
			w.Header().Set("Allow", http.MethodPost)
			writeErr(w, http.StatusMethodNotAllowed, "only POST is served here")
			return
		}
		writeErr(w, http.StatusNotFound, "not found")
	})
	return s.logRequests(s.recoverPanics(mux))
}

type errBodyJSON struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(errBodyJSON{Code: code, Message: msg})
}

func (s *Service) recoverPanics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				s.log.Error("amingest: panic in handler", "path", r.URL.Path, "panic", v)
				writeErr(w, http.StatusInternalServerError, "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (s *Service) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rw, r)
		s.log.Debug("amingest: http", "method", r.Method, "path", r.URL.Path, "status", rw.status, "dur", time.Since(start).Round(time.Microsecond))
	})
}

// validCluster reports whether id can name a cluster.
func validCluster(id string) bool {
	return id == clusters.DefaultID || clusters.ValidID(id) == nil
}

// bearer returns the token of the request: a bearer header, or the password
// of basic authentication (any user name).
func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if scheme, rest, ok := strings.Cut(h, " "); ok {
		rest = strings.TrimSpace(rest)
		switch {
		case strings.EqualFold(scheme, "Bearer"):
			return rest
		case strings.EqualFold(scheme, "Basic"):
			if _, pw, ok := r.BasicAuth(); ok {
				return pw
			}
		}
	}
	return ""
}

func (s *Service) receive(parse func([]byte) ([]raw, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cluster := r.PathValue("cluster")
		secret := bearer(r)
		var tok Token
		ok := false
		if validCluster(cluster) && secret != "" {
			tok, ok = s.authenticate(r.Context(), cluster, secret)
		}
		if !ok {
			w.Header().Set("WWW-Authenticate", `Bearer realm="k9w alerts"`)
			writeErr(w, http.StatusUnauthorized, "a valid ingest token for this cluster is required")
			return
		}
		if tok.Kind != KindIngest {
			writeErr(w, http.StatusForbidden, "this token cannot send alerts")
			return
		}
		if !s.Allow(tok.ID) {
			s.Count(cluster, ReasonRateLimited, 1, "rate limit: too many requests for one token")
			w.Header().Set("Retry-After", "1")
			writeErr(w, http.StatusTooManyRequests, "too many requests for this token")
			return
		}
		if r.ContentLength > MaxBodyBytes {
			s.Count(cluster, ReasonBodyTooBig, 1, "body larger than 1 MiB")
			writeErr(w, http.StatusRequestEntityTooLarge, "body larger than 1 MiB")
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBodyBytes))
		if err != nil {
			var mb *http.MaxBytesError
			if errors.As(err, &mb) {
				s.Count(cluster, ReasonBodyTooBig, 1, "body larger than 1 MiB")
				writeErr(w, http.StatusRequestEntityTooLarge, "body larger than 1 MiB")
				return
			}
			s.Count(cluster, ReasonBadJSON, 1, "cannot read the body")
			writeErr(w, http.StatusBadRequest, "cannot read the body")
			return
		}
		rs, err := parse(body)
		if err != nil {
			s.Count(cluster, ReasonBadJSON, 1, "cannot read the request: "+clipMsg(err.Error()))
			writeErr(w, http.StatusBadRequest, clipMsg(err.Error()))
			return
		}
		if len(rs) > MaxAlertsPerRequest {
			msg := fmt.Sprintf("%d alerts in one request, at most %d", len(rs), MaxAlertsPerRequest)
			s.Count(cluster, ReasonTooMany, len(rs), msg)
			writeErr(w, http.StatusBadRequest, msg)
			return
		}
		res := s.Ingest(cluster, rs)
		if d := dropped(res); d > 0 {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("%d of %d alerts were not accepted: %s", d, len(rs), clipMsg(strings.Join(res.Errors, "; "))))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
	}
}

func dropped(r Result) int {
	n := 0
	for _, v := range r.Dropped {
		n += v
	}
	return n
}

func clipMsg(s string) string { return clip(s, 400) }

// Serve runs the receiver on addr until ctx ends. The address may be busy while
// the previous generation of the server still holds it (a settings change
// starts the new one first), so binding is retried every half second.
func (s *Service) Serve(ctx context.Context, addr string) {
	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    16 << 10,
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ErrorLog:          slog.NewLogLogger(s.log.Handler(), slog.LevelWarn),
	}
	var ln net.Listener
	for tries := 0; ; tries++ {
		var err error
		if ln, err = net.Listen("tcp", addr); err == nil {
			break
		}
		if tries == 0 || tries%20 == 0 {
			s.log.Warn("alerts receiver: cannot listen yet, trying again", "addr", addr, "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
	s.mu.Lock()
	s.listen = ln.Addr().String()
	s.mu.Unlock()
	s.log.Info("alerts receiver listening", "addr", ln.Addr().String())
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-ctx.Done()
		sc, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sc)
	}()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		s.log.Error("alerts receiver stopped", "err", err)
	}
	<-done
}

// Port returns the port of an address like ":9094", 0 if it has none.
func Port(addr string) int {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(p)
	return n
}
