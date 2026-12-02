// The reverse proxy of a forward: <base>/_pf/<token>/<path> goes to <path> of
// the pod port the token is bound to, and nowhere else. Bodies are streamed in
// both directions and never logged; neither is the token or the path.

package portforward

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Prefix starts the path of every forward, below the base path.
const Prefix = "/_pf/"

// slotWait is how long a request waits when its forward has MaxRequests in flight.
const slotWait = 10 * time.Second

// idleConnTimeout closes a connection to the pod that no request uses.
const idleConnTimeout = 30 * time.Second

const (
	goneText      = "This port forward does not exist or has ended. Start it again from k9w.\n"
	uncheckedText = "k9w cannot check right now that this port forward is still allowed. Try again.\n"
)

type requestKey struct{}

// proxied is what the rewrite and the response need to know of one request.
type proxied struct {
	prefix     string // <base>/_pf/<token>
	path, raw  string // the path asked of the pod, decoded and escaped
	navigation bool
	opaque     bool
	// detach keeps the end of the forward from cutting this request, so that it
	// can still be answered.
	detach func()
}

// build makes the transport and the proxy of f. The transport can only reach
// the pod port: it dials with f.dial whatever address it is asked for, and it
// uses no proxy and follows no redirect.
func (m *Manager) build(f *forward) {
	f.transport = &http.Transport{
		Proxy:       nil,
		DialContext: f.dial,
		// Bytes go through as the pod sends them.
		DisableCompression:     true,
		MaxConnsPerHost:        m.o.MaxConns,
		MaxIdleConnsPerHost:    m.o.MaxConns,
		IdleConnTimeout:        idleConnTimeout,
		ResponseHeaderTimeout:  2 * time.Minute,
		ExpectContinueTimeout:  time.Second,
		MaxResponseHeaderBytes: 64 << 10,
	}
	host := "localhost:" + strconv.Itoa(f.spec.Target.Port)
	f.proxy = &httputil.ReverseProxy{
		Transport: f.transport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			p := pr.In.Context().Value(requestKey{}).(*proxied)
			// A URL built from nothing: no host, user or opaque part of the
			// incoming request line survives.
			pr.Out.URL = &url.URL{Scheme: "http", Host: host, Path: p.path, RawPath: p.raw, RawQuery: pr.In.URL.RawQuery, ForceQuery: pr.In.URL.ForceQuery}
			pr.Out.Host = host
			pr.Out.Header = filter(pr.Out.Header, requestHeaders)
			pr.Out.Trailer = nil
			// Only WebSocket upgrades pass; any other is dropped with its headers.
			if !isWebSocket(pr.Out.Header) {
				pr.Out.Header.Del("Connection")
				pr.Out.Header.Del("Upgrade")
			}
		},
		ModifyResponse: func(res *http.Response) error {
			// A switch of protocols nobody asked for would hand the pod the
			// client's connection.
			if res.StatusCode == http.StatusSwitchingProtocols && !(isWebSocket(res.Request.Header) && isWebSocket(res.Header)) {
				return errors.New("unexpected protocol switch")
			}
			p := res.Request.Context().Value(requestKey{}).(*proxied)
			h := filter(res.Header, responseHeaders)
			if loc := h.Get("Location"); loc != "" {
				to, ok, foreign := relocate(loc, res.Request.URL, p.prefix, f.spec.Target.Port, f.spec.Aliases)
				switch {
				case foreign:
					// Not a redirect to another site from k9w's host: a page that
					// says where the application wanted to send the browser.
					page := interstitial(loc)
					res.Body.Close()
					res.Body = io.NopCloser(strings.NewReader(page))
					res.StatusCode, res.Status = http.StatusBadGateway, "502 Bad Gateway"
					res.ContentLength, res.TransferEncoding = int64(len(page)), nil
					h = http.Header{}
					h.Set("Content-Type", "text/html; charset=utf-8")
					h.Set("Content-Length", strconv.Itoa(len(page)))
				case ok:
					h.Set("Location", to)
				default:
					h.Del("Location")
				}
			}
			secure(h, p.navigation)
			if p.opaque {
				allowOpaque(h)
			}
			res.Header = h
			res.Trailer = nil
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) { m.fail(f, w, r, err) },
		// Its messages can quote what the pod sent.
		ErrorLog: log.New(io.Discard, "", 0),
	}
}

// interstitial is what a redirect of the pod's application to another host is
// answered with: k9w does not send the browser there by itself. The address is
// the application's text and is escaped; a person who trusts it can follow the
// link.
func interstitial(loc string) string {
	loc = clip(loc, 2048)
	link := ""
	if u, err := url.Parse(loc); err == nil && (u.Scheme == "http" || u.Scheme == "https" || u.Scheme == "") {
		link = `<p><a href="` + html.EscapeString(loc) + `" rel="noreferrer noopener">Continue to that address</a></p>`
	}
	return `<!doctype html><meta charset="utf-8"><title>Redirect not followed</title>` +
		`<h1>Redirect not followed</h1>` +
		`<p>The application behind this k9w port forward tried to send your browser to another site. ` +
		`k9w does not do that by itself. Only continue if you know and trust the address:</p>` +
		`<pre>` + html.EscapeString(loc) + `</pre>` + link + "\n"
}

// clip cuts s to n bytes, at a character boundary.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}

func isWebSocket(h http.Header) bool { return strings.EqualFold(h.Get("Upgrade"), "websocket") }

func (m *Manager) fail(f *forward, w http.ResponseWriter, r *http.Request, err error) {
	var ended *Ended
	if errors.As(err, &ended) {
		// This request learned of the end: it gets the answer, not a cut.
		if p, ok := r.Context().Value(requestKey{}).(*proxied); ok {
			p.detach()
		}
		m.end(f, ended.Reason)
	}
	if context.Cause(f.ctx) != nil {
		answer(w, http.StatusNotFound, goneText)
		return
	}
	// The text of err can hold bytes the pod sent: only its type is logged.
	m.o.Logger.Debug("port forward request failed", "id", f.id, "error", fmt.Sprintf("%T", err))
	answer(w, http.StatusBadGateway, fmt.Sprintf("No usable answer from port %d of the pod. Check that something listens there and speaks plain HTTP.\n", f.spec.Target.Port))
}

// answer writes a response of the proxy itself.
func answer(w http.ResponseWriter, status int, text string) {
	h := w.Header()
	if h.Get("Content-Security-Policy") != SandboxCSP {
		secure(h, true)
	}
	h.Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, text)
}

// ServeHTTP serves a request whose path starts with Prefix (the base path is
// already off). The token is the only credential: the sandboxed page cannot
// send k9w's cookie with its requests, and none is read here.
func (m *Manager) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	secure(w.Header(), navigation(r))
	rest, ok := strings.CutPrefix(r.URL.EscapedPath(), Prefix)
	if !ok {
		answer(w, http.StatusNotFound, goneText)
		return
	}
	token, rest, slash := strings.Cut(rest, "/")
	f, err := m.lookup(r.Context(), token)
	if err != nil {
		m.o.Logger.Warn("port forward check failed", "err", err)
		answer(w, http.StatusServiceUnavailable, uncheckedText)
		return
	}
	if f == nil {
		answer(w, http.StatusNotFound, goneText)
		return
	}
	if err := m.admit(r.Context(), f); err != nil {
		var ended *Ended
		if errors.As(err, &ended) {
			answer(w, http.StatusNotFound, goneText)
			return
		}
		m.o.Logger.Warn("port forward check failed", "id", f.id, "err", err)
		answer(w, http.StatusServiceUnavailable, uncheckedText)
		return
	}
	if r.Method == http.MethodConnect || r.Method == http.MethodTrace {
		answer(w, http.StatusMethodNotAllowed, "method not allowed\n")
		return
	}
	prefix := m.o.Base + Prefix + token
	if !slash {
		// Relative links of the page need the slash.
		to := prefix + "/"
		if r.URL.RawQuery != "" {
			to += "?" + r.URL.RawQuery
		}
		w.Header().Set("Location", to)
		w.WriteHeader(http.StatusPermanentRedirect)
		return
	}
	raw := "/" + rest
	path, err := url.PathUnescape(raw)
	if err != nil {
		answer(w, http.StatusBadRequest, "invalid path\n")
		return
	}
	f.touch()
	if preflight(w, r) {
		return
	}

	select {
	case f.slots <- struct{}{}:
	default:
		t := time.NewTimer(slotWait)
		defer t.Stop()
		select {
		case f.slots <- struct{}{}:
		case <-r.Context().Done():
			return
		case <-f.ctx.Done():
			answer(w, http.StatusNotFound, goneText)
			return
		case <-t.C:
			w.Header().Set("Retry-After", "5")
			answer(w, http.StatusServiceUnavailable, "Too many requests through this port forward at once.\n")
			return
		}
	}
	defer func() { <-f.slots }()

	rc := http.NewResponseController(w)
	// A download, an event stream or a WebSocket outlives the timeouts of the
	// server; the forward's own end cuts it.
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})

	p := &proxied{prefix: prefix, path: path, raw: raw, navigation: navigation(r), opaque: opaque(r)}
	ctx, cancel := context.WithCancel(context.WithValue(r.Context(), requestKey{}, p))
	defer cancel()
	rw := &responseWriter{ResponseWriter: w, header: http.Header{}}
	cut := make(chan struct{})
	stop := context.AfterFunc(f.ctx, func() {
		defer close(cut)
		cancel()
		// A client that does not read must not keep the request alive.
		now := time.Now()
		_ = rc.SetReadDeadline(now)
		_ = rc.SetWriteDeadline(now)
		rw.cut()
	})
	// The ResponseController must not be used after this function returns.
	p.detach = sync.OnceFunc(func() {
		if !stop() {
			<-cut
		}
	})
	defer p.detach()
	f.proxy.ServeHTTP(rw, r.WithContext(ctx))
}

// responseWriter keeps the headers of a proxied response apart until the final
// status, and drops interim (1xx) responses, which the reverse proxy would pass
// on without filtering them.
type responseWriter struct {
	http.ResponseWriter
	header http.Header
	wrote  bool

	mu     sync.Mutex
	conn   net.Conn // set once a WebSocket took the connection over
	closed bool
}

func (w *responseWriter) Header() http.Header { return w.header }

func (w *responseWriter) WriteHeader(code int) {
	if w.wrote || code >= 100 && code < 200 && code != http.StatusSwitchingProtocols {
		return
	}
	w.wrote = true
	dst := w.ResponseWriter.Header()
	for k, v := range w.header {
		dst[k] = v
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *responseWriter) Write(p []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	return w.ResponseWriter.Write(p)
}

// Unwrap lets http.ResponseController flush and set deadlines.
func (w *responseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Hijack is the WebSocket upgrade.
func (w *responseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, brw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err != nil {
		return nil, nil, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		_ = conn.Close()
	}
	w.conn = conn
	return conn, brw, nil
}

// cut closes a hijacked connection, now or as soon as there is one.
func (w *responseWriter) cut() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	if w.conn != nil {
		_ = w.conn.Close()
	}
}
