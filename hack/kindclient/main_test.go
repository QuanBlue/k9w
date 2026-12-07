package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"flag"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/pquerna/otp/totp"
)

func writeServerCertPEM(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	cert := srv.Certificate()
	p := filepath.Join(t.TempDir(), "ca.pem")
	b := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatalf("write ca pem: %v", err)
	}
	return p
}

func TestCookieShape(t *testing.T) {
	got := cookieShape(" __Host-k9w=secretval ; Path=/ ; Expires=Wed, 21 Oct 2026 07:28:00 GMT ; Max-Age=3600 ; HttpOnly ; Secure ; SameSite=Lax ")
	want := "__Host-k9w; Path=/; HttpOnly; Secure; SameSite=Lax"
	if got != want {
		t.Fatalf("cookieShape = %q, want %q", got, want)
	}
}

func TestRunEnrollTOTPAndCross(t *testing.T) {
	t.Setenv("K9W_E2E_PASSWORD", "pw123")
	const totpSecret = "JBSWY3DPEHPK3PXP"

	var crossCalled atomic.Bool
	crossSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		crossCalled.Store(true)
		if _, err := r.Cookie("app-k9w"); err != nil {
			http.Error(w, "missing cookie", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer crossSrv.Close()

	var deletePath string
	var gotCSRF string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch strings.TrimPrefix(r.URL.Path, "/k9w") {
		case "/api/auth/login":
			http.SetCookie(w, &http.Cookie{Name: "app-k9w", Value: "tok", Path: "/k9w", HttpOnly: true})
			_ = json.NewEncoder(w).Encode(map[string]string{"next": "enroll_totp"})
		case "/api/auth/totp/enroll":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["code"] == "" {
				_ = json.NewEncoder(w).Encode(map[string]string{"secret": totpSecret})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"recoveryCodes": []string{"r1", "r2"}})
		case "/api/me":
			bp := "/k9w"
			_ = json.NewEncoder(w).Encode(map[string]any{
				"username":  "alice",
				"groups":    []string{"devs"},
				"features":  map[string]bool{"ai": true},
				"csrfToken": "csrf-xyz",
				"basePath":  &bp,
			})
		case "/ws":
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer c.Close(websocket.StatusNormalClosure, "")
			_, _, err = c.Read(r.Context())
			if err != nil {
				return
			}
			// Send first batch with More=true (>5 pods to exercise sample cap + target matching)
			_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"id":"1","t":"rows","more":true,"rows":[{"ns":"default","name":"p1"},{"ns":"default","name":"p2"},{"ns":"kube-system","name":"coredns-1"},{"ns":"default","name":"p3"},{"ns":"default","name":"p4"},{"ns":"default","name":"p5"}]}`))
			// Send final batch with More=false
			_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"id":"1","t":"rows","more":false,"rows":[{"ns":"kube-system","name":"coredns-2"}]}`))
		default:
			if r.Method == http.MethodDelete && strings.HasPrefix(strings.TrimPrefix(r.URL.Path, "/k9w"), "/api/object/_/v1/pods/") {
				deletePath = strings.TrimPrefix(r.URL.Path, "/k9w")
				gotCSRF = r.Header.Get("X-CSRF-Token")
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": "FORBIDDEN"}})
				return
			}
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// Write a combined CA bundle trusting both srv and crossSrv.
	caFile := filepath.Join(t.TempDir(), "both.pem")
	var pemBuf bytes.Buffer
	_ = pem.Encode(&pemBuf, &pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	_ = pem.Encode(&pemBuf, &pem.Block{Type: "CERTIFICATE", Bytes: crossSrv.Certificate().Raw})
	if err := os.WriteFile(caFile, pemBuf.Bytes(), 0o600); err != nil {
		t.Fatalf("write ca: %v", err)
	}

	secretFile := filepath.Join(t.TempDir(), "totp.secret")
	sum := &summary{}
	err := run(srv.URL+"/k9w/", "", caFile, "alice", secretFile, "", crossSrv.URL, "kube-system", 10*time.Second, sum)
	if err != nil {
		t.Fatalf("run failed: %v (cookies=%v)", err, sum.Cookies)
	}
	if sum.Login != "enroll_totp" || !sum.Enrolled || sum.RecoveryCodes != 2 {
		t.Fatalf("unexpected enroll summary: %+v", sum)
	}
	if sum.Username != "alice" || len(sum.Groups) != 1 || sum.BasePath == nil || *sum.BasePath != "/k9w" {
		t.Fatalf("unexpected me summary: %+v", sum)
	}
	if sum.Pods != 7 || len(sum.PodSample) != 5 {
		t.Fatalf("unexpected pods summary: count=%d sample=%v", sum.Pods, sum.PodSample)
	}
	if sum.DeleteTarget != "kube-system/coredns-1" || sum.DeleteStatus != 403 || sum.DeleteCode != "FORBIDDEN" {
		t.Fatalf("unexpected delete summary: %+v", sum)
	}
	if deletePath != "/api/object/_/v1/pods/kube-system/coredns-1" || gotCSRF != "csrf-xyz" {
		t.Fatalf("unexpected delete request: path=%q csrf=%q", deletePath, gotCSRF)
	}
	if !crossCalled.Load() || sum.CrossStatus != 401 {
		t.Fatalf("unexpected cross result: called=%v status=%d", crossCalled.Load(), sum.CrossStatus)
	}
	saved, err := os.ReadFile(secretFile)
	if err != nil || string(saved) != totpSecret {
		t.Fatalf("saved secret = %q err=%v", string(saved), err)
	}
}

func TestRunTOTPLoginAndDoneAndErrors(t *testing.T) {
	t.Setenv("K9W_E2E_PASSWORD", "pw123")
	const totpSecret = "JBSWY3DPEHPK3PXP"

	origAfter := after
	origNow := now
	t.Cleanup(func() {
		after = origAfter
		now = origNow
	})
	after = func(time.Duration) <-chan time.Time {
		ch := make(chan time.Time, 1)
		ch <- time.Now()
		return ch
	}
	now = func() time.Time { return time.Unix(1700000000, 0) }

	t.Run("missing required args", func(t *testing.T) {
		if err := run("", "", "", "", "", "", "", "", time.Second, &summary{}); err == nil {
			t.Fatal("expected error for missing args")
		}
	})

	t.Run("bad url", func(t *testing.T) {
		if err := run("://bad", "", "", "alice", "", "", "", "", time.Second, &summary{}); err == nil {
			t.Fatal("expected url parse error")
		}
	})

	t.Run("ca file read error and invalid pem", func(t *testing.T) {
		if err := run("https://127.0.0.1:1", "", filepath.Join(t.TempDir(), "missing.pem"), "alice", "", "", "", "", time.Second, &summary{}); err == nil {
			t.Fatal("expected ca read error")
		}
		badPEM := filepath.Join(t.TempDir(), "bad.pem")
		_ = os.WriteFile(badPEM, []byte("not a cert"), 0o600)
		if err := run("https://127.0.0.1:1", "", badPEM, "alice", "", "", "", "", time.Second, &summary{}); err == nil {
			t.Fatal("expected invalid pem error")
		}
	})

	t.Run("totp login with 401 retry then 200 and no matching pod", func(t *testing.T) {
		var totpAttempts atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/auth/login":
				_ = json.NewEncoder(w).Encode(map[string]string{"next": "totp"})
			case "/api/auth/totp":
				if totpAttempts.Add(1) == 1 {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				w.WriteHeader(http.StatusOK)
			case "/api/me":
				_ = json.NewEncoder(w).Encode(map[string]any{"username": "bob", "csrfToken": "c"})
			case "/ws":
				c, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer c.Close(websocket.StatusNormalClosure, "")
				_, _, _ = c.Read(r.Context())
				_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"id":"1","t":"rows","more":false,"rows":[]}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()
		caFile := writeServerCertPEM(t, srv)
		secretFile := filepath.Join(t.TempDir(), "secret")
		_ = os.WriteFile(secretFile, []byte(totpSecret+"\n"), 0o600)

		sum := &summary{}
		if err := run(srv.URL, srv.Listener.Addr().String(), caFile, "bob", secretFile, "default", "", "kube-system", 5*time.Second, sum); err != nil {
			t.Fatalf("run failed: %v", err)
		}
		if sum.DeleteTarget != "kube-system/k9w-e2e-missing" {
			t.Fatalf("DeleteTarget = %q", sum.DeleteTarget)
		}
		if totpAttempts.Load() != 2 {
			t.Fatalf("totpAttempts = %d, want 2", totpAttempts.Load())
		}
	})

	t.Run("done next and ws error and cross error", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/auth/login":
				_ = json.NewEncoder(w).Encode(map[string]string{"next": "done"})
			case "/api/me":
				_ = json.NewEncoder(w).Encode(map[string]any{"username": "carol"})
			case "/ws":
				http.Error(w, "denied", http.StatusForbidden)
			default:
				w.WriteHeader(http.StatusOK)
			}
		}))
		defer srv.Close()
		caFile := writeServerCertPEM(t, srv)

		// Without crossURL -> returns websocket error
		sum := &summary{}
		err := run(srv.URL, "", caFile, "carol", "", "", "", "kube-system", 5*time.Second, sum)
		if err == nil || !strings.Contains(err.Error(), "websocket:") || !strings.Contains(sum.WSError, "HTTP 403") {
			t.Fatalf("expected websocket HTTP 403 error, got err=%v wsErr=%q", err, sum.WSError)
		}

		// With crossURL and no cookie -> returns cross error
		sum2 := &summary{}
		err = run(srv.URL, "", caFile, "carol", "", "", "https://other.example", "kube-system", 5*time.Second, sum2)
		if err == nil || !strings.Contains(err.Error(), "cross:") {
			t.Fatalf("expected cross error, got %v", err)
		}
	})

	t.Run("login, enroll, totp, me, delete error branches", func(t *testing.T) {
		cases := []struct {
			name       string
			handler    http.HandlerFunc
			secretFile string
			wantErr    string
		}{
			{
				name: "login failure",
				handler: func(w http.ResponseWriter, r *http.Request) {
					http.Error(w, "bad creds", http.StatusUnauthorized)
				},
				wantErr: "login:",
			},
			{
				name: "unexpected next",
				handler: func(w http.ResponseWriter, r *http.Request) {
					_ = json.NewEncoder(w).Encode(map[string]string{"next": "unknown"})
				},
				wantErr: "unexpected next",
			},
			{
				name: "enroll start failure",
				handler: func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/api/auth/login" {
						_ = json.NewEncoder(w).Encode(map[string]string{"next": "enroll_totp"})
						return
					}
					http.Error(w, "boom", http.StatusInternalServerError)
				},
				wantErr: "enroll start:",
			},
			{
				name: "enroll invalid secret",
				handler: func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/api/auth/login" {
						_ = json.NewEncoder(w).Encode(map[string]string{"next": "enroll_totp"})
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]string{"secret": "!!!invalid!!!"})
				},
				wantErr: "base32",
			},
			{
				name: "enroll confirm failure",
				handler: func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/api/auth/login" {
						_ = json.NewEncoder(w).Encode(map[string]string{"next": "enroll_totp"})
						return
					}
					var body map[string]string
					_ = json.NewDecoder(r.Body).Decode(&body)
					if body["code"] == "" {
						_ = json.NewEncoder(w).Encode(map[string]string{"secret": totpSecret})
						return
					}
					http.Error(w, "bad code", http.StatusBadRequest)
				},
				wantErr: "enroll confirm:",
			},
			{
				name: "enroll write secret failure",
				handler: func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/api/auth/login" {
						_ = json.NewEncoder(w).Encode(map[string]string{"next": "enroll_totp"})
						return
					}
					var body map[string]string
					_ = json.NewDecoder(r.Body).Decode(&body)
					if body["code"] == "" {
						_ = json.NewEncoder(w).Encode(map[string]string{"secret": totpSecret})
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"recoveryCodes": []string{"a"}})
				},
				secretFile: filepath.Join(t.TempDir(), "no-dir", "secret"),
				wantErr:    "no such file",
			},
			{
				name: "totp missing secret file",
				handler: func(w http.ResponseWriter, r *http.Request) {
					_ = json.NewEncoder(w).Encode(map[string]string{"next": "totp"})
				},
				secretFile: filepath.Join(t.TempDir(), "missing-secret"),
				wantErr:    "TOTP required but no secret",
			},
			{
				name: "totp answer error",
				handler: func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/api/auth/login" {
						_ = json.NewEncoder(w).Encode(map[string]string{"next": "totp"})
						return
					}
					w.WriteHeader(http.StatusInternalServerError)
				},
				secretFile: func() string {
					p := filepath.Join(t.TempDir(), "s")
					_ = os.WriteFile(p, []byte(totpSecret), 0o600)
					return p
				}(),
				wantErr: "totp: HTTP 500",
			},
			{
				name: "/api/me failure",
				handler: func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/api/auth/login" {
						_ = json.NewEncoder(w).Encode(map[string]string{"next": "done"})
						return
					}
					http.Error(w, "unauth", http.StatusUnauthorized)
				},
				wantErr: "/api/me:",
			},
			{
				name: "delete transport error",
				handler: func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
					case "/api/auth/login":
						_ = json.NewEncoder(w).Encode(map[string]string{"next": "done"})
					case "/api/me":
						_ = json.NewEncoder(w).Encode(map[string]any{"username": "u"})
					case "/ws":
						c, err := websocket.Accept(w, r, nil)
						if err != nil {
							return
						}
						defer c.Close(websocket.StatusNormalClosure, "")
						_, _, _ = c.Read(r.Context())
						_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"id":"1","t":"rows","more":false,"rows":[]}`))
					default:
						hj, ok := w.(http.Hijacker)
						if ok {
							conn, _, _ := hj.Hijack()
							if conn != nil {
								conn.Close()
							}
						}
					}
				},
				wantErr: "delete:",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				srv := httptest.NewTLSServer(tc.handler)
				defer srv.Close()
				caFile := writeServerCertPEM(t, srv)
				err := run(srv.URL, "", caFile, "u", tc.secretFile, "", "", "kube-system", 5*time.Second, &summary{})
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("got err=%v, want containing %q", err, tc.wantErr)
				}
			})
		}
	})
}

func TestClientUnitEdgeCases(t *testing.T) {
	origAfter := after
	origNow := now
	t.Cleanup(func() {
		after = origAfter
		now = origNow
	})
	now = func() time.Time { return time.Unix(1700000000, 0) }

	jar, _ := cookiejar.New(nil)
	badBaseClient := &client{
		base:   "://bad",
		origin: "https://example",
		hc:     &http.Client{Jar: jar},
		sum:    &summary{},
	}

	// request marshal error & bad URL error
	if _, err := badBaseClient.request(context.Background(), http.MethodPost, "/x", "", make(chan int)); err == nil {
		t.Fatal("expected marshal error")
	}
	if _, err := badBaseClient.request(context.Background(), http.MethodGet, "/x", "", nil); err == nil {
		t.Fatal("expected new request error")
	}
	if _, err := badBaseClient.post(context.Background(), "/x", "", make(chan int), nil, 200); err == nil {
		t.Fatal("expected post request error")
	}
	if err := badBaseClient.get(context.Background(), "/x", nil); err == nil {
		t.Fatal("expected get request error")
	}
	if _, _, err := badBaseClient.do(context.Background(), http.MethodDelete, "/x", "", make(chan int)); err == nil {
		t.Fatal("expected do request error")
	}
	if _, err := badBaseClient.cross(context.Background(), "https://other"); err == nil {
		t.Fatal("expected cross url parse error")
	}

	// answerTOTP edge cases
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/auth/totp":
			w.WriteHeader(http.StatusUnauthorized)
		case "/badjson":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("not-json"))
		case "/ws-err-frame":
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer c.Close(websocket.StatusNormalClosure, "")
			_, _, _ = c.Read(r.Context())
			_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"id":"1","t":"err","code":403,"message":"forbidden"}`))
		case "/ws-bad-json":
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer c.Close(websocket.StatusNormalClosure, "")
			_, _, _ = c.Read(r.Context())
			_ = c.Write(r.Context(), websocket.MessageText, []byte(`not-json`))
		case "/ws-eof":
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			_, _, _ = c.Read(r.Context())
			c.Close(websocket.StatusNormalClosure, "bye")
		}
	}))
	defer srv.Close()

	c := &client{
		base:   srv.URL,
		origin: srv.URL,
		hc:     srv.Client(),
		sum:    &summary{},
	}
	c.hc.Jar = jar

	// Invalid TOTP secret
	if err := c.answerTOTP(context.Background(), "!!!bad!!!"); err == nil {
		t.Fatal("expected invalid secret error")
	}
	// Context cancelled during TOTP wait
	ctxCancel, cancel := context.WithCancel(context.Background())
	after = func(time.Duration) <-chan time.Time {
		cancel()
		return make(chan time.Time)
	}
	if err := c.answerTOTP(ctxCancel, "JBSWY3DPEHPK3PXP"); err == nil {
		t.Fatal("expected ctx cancel error")
	}
	// Refused 3 times
	after = func(time.Duration) <-chan time.Time {
		ch := make(chan time.Time, 1)
		ch <- time.Now()
		return ch
	}
	if err := c.answerTOTP(context.Background(), "JBSWY3DPEHPK3PXP"); err == nil || !strings.Contains(err.Error(), "refused three times") {
		t.Fatalf("expected refused three times, got %v", err)
	}
	// TOTP post transport error (cancelled ctx before post)
	deadCtx, deadCancel := context.WithCancel(context.Background())
	deadCancel()
	if err := c.answerTOTP(deadCtx, "JBSWY3DPEHPK3PXP"); err == nil {
		t.Fatal("expected post transport error")
	}

	// post unmarshal error
	var out map[string]any
	if _, err := c.post(context.Background(), "/badjson", "", map[string]string{}, &out, 200); err == nil {
		t.Fatal("expected post unmarshal error")
	}
	// get transport error
	if err := c.get(deadCtx, "/badjson", &out); err == nil {
		t.Fatal("expected get transport error")
	}

	// listPods: dial error without resp (closed server)
	closedClient := &client{base: "https://127.0.0.1:1", origin: "https://127.0.0.1:1", hc: srv.Client(), sum: &summary{}}
	if _, err := closedClient.listPods(deadCtx, "", "kube-system"); err == nil {
		t.Fatal("expected dial error")
	}

	// listPods: err frame, bad json, eof
	wsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close(websocket.StatusNormalClosure, "")
		_, _, _ = c.Read(r.Context())
		switch r.Header.Get("X-Mode") {
		case "err":
			_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"id":"1","t":"err","code":403,"message":"no"}`))
		case "badjson":
			_ = c.Write(r.Context(), websocket.MessageText, []byte(`{bad`))
		case "eof":
			c.Close(websocket.StatusNormalClosure, "bye")
		}
	}))
	defer wsSrv.Close()

	// Use custom RoundTripper to inject X-Mode header for listPods tests.
	for _, mode := range []string{"err", "badjson", "eof"} {
		rt := &headerRT{base: wsSrv.Client().Transport, key: "X-Mode", val: mode}
		wc := &client{base: wsSrv.URL, origin: wsSrv.URL, hc: &http.Client{Transport: rt}, sum: &summary{}}
		if _, err := wc.listPods(context.Background(), "", "kube-system"); err == nil {
			t.Fatalf("mode %s: expected error", mode)
		}
	}

	// listPods: conn.Write error by cancelling context immediately after 101 upgrade.
	{
		ctxW, cancelW := context.WithCancel(context.Background())
		rt := &cancelAfterRT{base: wsSrv.Client().Transport, cancel: cancelW}
		wc := &client{base: wsSrv.URL, origin: wsSrv.URL, hc: &http.Client{Transport: rt}, sum: &summary{}}
		if _, err := wc.listPods(ctxW, "", "kube-system"); err == nil {
			t.Fatal("expected write error after post-upgrade cancel")
		}
	}

	// listPods: conn.Write error by cancelling context immediately after accept via hijack?
	// Easier: server upgrades and closes connection immediately before client writes, or ctx cancelled in RoundTripper?
	// Let's test conn.Write error using a cancelled context after Dial via a custom wrapper is tricky,
	// instead close immediately on server side and wait briefly? No, let's test cross invalid URL and Do error.
	// Seed a cookie in jar for c.base with a path prefix so u.JoinPath("api") has a leading slash.
	crossClient := &client{
		base:   srv.URL + "/k9w",
		origin: srv.URL,
		hc:     srv.Client(),
		sum:    &summary{},
	}
	crossClient.hc.Jar = jar
	u, _ := http.NewRequest(http.MethodGet, srv.URL+"/k9w/api/me", nil)
	jar.SetCookies(u.URL, []*http.Cookie{{Name: "app-k9w", Value: "v", Path: "/k9w"}})
	if _, err := crossClient.cross(context.Background(), "://bad"); err == nil {
		t.Fatal("expected cross bad URL error")
	}
	if _, err := crossClient.cross(deadCtx, srv.URL); err == nil {
		t.Fatal("expected cross Do error")
	}
	// Verify totp.GenerateCode helper works with our fixed time.
	if _, err := totp.GenerateCode("JBSWY3DPEHPK3PXP", now()); err != nil {
		t.Fatalf("totp: %v", err)
	}
}

type headerRT struct {
	base http.RoundTripper
	key  string
	val  string
}

func (h *headerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r2 := r.Clone(r.Context())
	r2.Header.Set(h.key, h.val)
	return h.base.RoundTrip(r2)
}

type cancelAfterRT struct {
	base   http.RoundTripper
	cancel context.CancelFunc
}

func (c *cancelAfterRT) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := c.base.RoundTrip(r)
	if err == nil {
		c.cancel()
	}
	return resp, err
}

func TestMainFunction(t *testing.T) {
	origArgs := os.Args
	origFlag := flag.CommandLine
	origExit := osExit
	origStdout := stdout
	t.Cleanup(func() {
		os.Args = origArgs
		flag.CommandLine = origFlag
		osExit = origExit
		stdout = origStdout
	})

	// Error path -> osExit(1)
	var exitCode int
	var buf bytes.Buffer
	osExit = func(code int) { exitCode = code }
	stdout = &buf
	flag.CommandLine = flag.NewFlagSet("kindclient", flag.ContinueOnError)
	os.Args = []string{"kindclient"}
	t.Setenv("K9W_E2E_PASSWORD", "")
	main()
	if exitCode != 1 || !strings.Contains(buf.String(), "need -url") {
		t.Fatalf("exitCode=%d out=%s", exitCode, buf.String())
	}

	// Success path -> no exit
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/auth/login":
			_ = json.NewEncoder(w).Encode(map[string]string{"next": "done"})
		case "/api/me":
			_ = json.NewEncoder(w).Encode(map[string]any{"username": "u"})
		case "/ws":
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer c.Close(websocket.StatusNormalClosure, "")
			_, _, _ = c.Read(r.Context())
			_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"id":"1","t":"rows","more":false,"rows":[]}`))
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()
	caFile := writeServerCertPEM(t, srv)

	exitCode = 0
	buf.Reset()
	flag.CommandLine = flag.NewFlagSet("kindclient", flag.ContinueOnError)
	os.Args = []string{"kindclient", "-url", srv.URL, "-ca", caFile, "-user", "u"}
	t.Setenv("K9W_E2E_PASSWORD", "pw")
	main()
	if exitCode != 0 || !strings.Contains(buf.String(), `"username": "u"`) {
		t.Fatalf("exitCode=%d out=%s", exitCode, buf.String())
	}
}
