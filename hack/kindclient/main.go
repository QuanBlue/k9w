// Command kindclient drives a k9w install the way a browser does, for
// hack/kind-install-e2e.sh: log in over HTTPS, enroll or answer TOTP, read
// /api/me, list pods over the WebSocket and try a delete. It prints one JSON
// summary on stdout. The password comes from $K9W_E2E_PASSWORD.
package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/pquerna/otp/totp"
)

type summary struct {
	Login         string   `json:"login"`
	Enrolled      bool     `json:"enrolled"`
	RecoveryCodes int      `json:"recoveryCodes,omitempty"`
	Cookies       []string `json:"cookies"`
	Username      string   `json:"username"`
	Groups        []string `json:"groups"`
	BasePath      *string  `json:"basePath,omitempty"`
	Features      any      `json:"features"`
	Pods          int      `json:"pods"`
	PodSample     []string `json:"podSample"`
	WSError       string   `json:"wsError,omitempty"`
	DeleteTarget  string   `json:"deleteTarget,omitempty"`
	DeleteStatus  int      `json:"deleteStatus"`
	DeleteCode    string   `json:"deleteCode,omitempty"`
	CrossStatus   int      `json:"crossStatus,omitempty"`
	Error         string   `json:"error,omitempty"`
}

type client struct {
	base   string // external URL without a trailing slash
	origin string
	hc     *http.Client
	sum    *summary
}

var (
	now              = time.Now
	after            = time.After
	osExit           = os.Exit
	stdout io.Writer = os.Stdout
)

func main() {
	var (
		ext       = flag.String("url", "", "external URL of k9w")
		connect   = flag.String("connect", "", "host:port to dial instead of the URL host (the gateway)")
		caFile    = flag.String("ca", "", "CA certificate (PEM) for the gateway certificate")
		user      = flag.String("user", "", "username")
		secretIn  = flag.String("totp-secret-file", "", "TOTP secret file: read when it exists, written after enrollment")
		ns        = flag.String("ns", "", "namespace to list pods in (empty: all)")
		crossURL  = flag.String("cross-url", "", "another k9w instance: send this session's cookie there and record the status")
		deleteNS  = flag.String("delete-ns", "kube-system", "namespace of the pod to try to delete")
		timeoutFl = flag.Duration("timeout", 90*time.Second, "overall timeout")
	)
	flag.Parse()
	sum := &summary{}
	err := run(*ext, *connect, *caFile, *user, *secretIn, *ns, *crossURL, *deleteNS, *timeoutFl, sum)
	if err != nil {
		sum.Error = err.Error()
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(sum)
	if err != nil {
		osExit(1)
	}
}

func run(ext, connect, caFile, user, secretFile, ns, crossURL, deleteNS string, timeout time.Duration, sum *summary) error {
	password := os.Getenv("K9W_E2E_PASSWORD")
	if ext == "" || user == "" || password == "" {
		return errors.New("need -url, -user and $K9W_E2E_PASSWORD")
	}
	u, err := url.Parse(strings.TrimSuffix(ext, "/"))
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	tc := &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12}
	if caFile != "" {
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return err
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return errors.New("no certificate in -ca")
		}
		tc.RootCAs = pool
	}
	d := &net.Dialer{Timeout: 10 * time.Second}
	tr := &http.Transport{
		TLSClientConfig: tc,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if connect != "" {
				addr = connect
			}
			return d.DialContext(ctx, network, addr)
		},
	}
	jar, _ := cookiejar.New(nil)
	c := &client{
		base:   u.String(),
		origin: u.Scheme + "://" + u.Host,
		hc:     &http.Client{Transport: tr, Jar: jar, Timeout: 30 * time.Second},
		sum:    sum,
	}

	var next struct {
		Next string `json:"next"`
	}
	if _, err := c.post(ctx, "/api/auth/login", "", map[string]string{"username": user, "password": password}, &next, 200); err != nil {
		return fmt.Errorf("login: %w", err)
	}
	sum.Login = next.Next
	switch next.Next {
	case "enroll_totp":
		var start struct {
			Secret string `json:"secret"`
		}
		if _, err := c.post(ctx, "/api/auth/totp/enroll", "", map[string]string{}, &start, 200); err != nil {
			return fmt.Errorf("enroll start: %w", err)
		}
		code, err := totp.GenerateCode(start.Secret, now())
		if err != nil {
			return err
		}
		var done struct {
			RecoveryCodes []string `json:"recoveryCodes"`
		}
		if _, err := c.post(ctx, "/api/auth/totp/enroll", "", map[string]string{"code": code}, &done, 200); err != nil {
			return fmt.Errorf("enroll confirm: %w", err)
		}
		sum.Enrolled, sum.RecoveryCodes = true, len(done.RecoveryCodes)
		if secretFile != "" {
			if err := os.WriteFile(secretFile, []byte(start.Secret), 0o600); err != nil {
				return err
			}
		}
	case "totp":
		b, err := os.ReadFile(secretFile)
		if err != nil {
			return fmt.Errorf("TOTP required but no secret: %w", err)
		}
		if err := c.answerTOTP(ctx, strings.TrimSpace(string(b))); err != nil {
			return err
		}
	case "done":
	default:
		return fmt.Errorf("unexpected next %q", next.Next)
	}

	var me struct {
		Username  string   `json:"username"`
		Groups    []string `json:"groups"`
		Features  any      `json:"features"`
		CSRFToken string   `json:"csrfToken"`
		BasePath  *string  `json:"basePath"`
	}
	if err := c.get(ctx, "/api/me", &me); err != nil {
		return fmt.Errorf("/api/me: %w", err)
	}
	sum.Username, sum.Groups, sum.Features, sum.BasePath = me.Username, me.Groups, me.Features, me.BasePath

	target, err := c.listPods(ctx, ns, deleteNS)
	if err != nil {
		sum.WSError = err.Error()
	}
	if target == "" {
		target = "k9w-e2e-missing"
	}
	sum.DeleteTarget = deleteNS + "/" + target
	st, code, err := c.do(ctx, http.MethodDelete, "/api/object/_/v1/pods/"+deleteNS+"/"+target, me.CSRFToken, map[string]any{})
	if err != nil {
		return fmt.Errorf("delete: %w", err)
	}
	sum.DeleteStatus, sum.DeleteCode = st, code

	if crossURL != "" {
		sum.CrossStatus, err = c.cross(ctx, crossURL)
		if err != nil {
			return fmt.Errorf("cross: %w", err)
		}
	}
	if sum.WSError != "" {
		return errors.New("websocket: " + sum.WSError)
	}
	return nil
}

// answerTOTP sends the current code. The server refuses a code from a step
// that was already accepted (for example at enrollment), so on 401 it waits
// for the next step once.
func (c *client) answerTOTP(ctx context.Context, secret string) error {
	for attempt := 0; attempt < 3; attempt++ {
		code, err := totp.GenerateCode(secret, now())
		if err != nil {
			return err
		}
		st, err := c.post(ctx, "/api/auth/totp", "", map[string]string{"code": code}, nil, 0)
		if err != nil {
			return err
		}
		if st == 200 {
			return nil
		}
		if st != 401 {
			return fmt.Errorf("totp: HTTP %d", st)
		}
		wait := time.Duration(30-now().Unix()%30)*time.Second + time.Second
		select {
		case <-after(wait):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return errors.New("totp: refused three times")
}

func (c *client) request(ctx context.Context, method, path, csrf string, body any) (*http.Request, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Origin", c.origin)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	return req, nil
}

func (c *client) send(req *http.Request) (*http.Response, []byte, error) {
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	for _, sc := range resp.Header.Values("Set-Cookie") {
		c.sum.Cookies = append(c.sum.Cookies, cookieShape(sc))
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp, b, err
}

// cookieShape keeps the name and attributes of a Set-Cookie, not the value.
func cookieShape(sc string) string {
	parts := strings.Split(sc, ";")
	name, _, _ := strings.Cut(parts[0], "=")
	out := []string{strings.TrimSpace(name)}
	for _, p := range parts[1:] {
		p = strings.TrimSpace(p)
		if k, _, _ := strings.Cut(p, "="); strings.EqualFold(k, "Expires") || strings.EqualFold(k, "Max-Age") {
			continue
		}
		out = append(out, p)
	}
	return strings.Join(out, "; ")
}

// post sends JSON. want 0 accepts any status; otherwise another status is an error.
func (c *client) post(ctx context.Context, path, csrf string, body, out any, want int) (int, error) {
	req, err := c.request(ctx, http.MethodPost, path, csrf, body)
	if err != nil {
		return 0, err
	}
	resp, b, err := c.send(req)
	if err != nil {
		return 0, err
	}
	if want != 0 && resp.StatusCode != want {
		return resp.StatusCode, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	if out != nil && resp.StatusCode == 200 {
		if err := json.Unmarshal(b, out); err != nil {
			return resp.StatusCode, err
		}
	}
	return resp.StatusCode, nil
}

func (c *client) get(ctx context.Context, path string, out any) error {
	req, err := c.request(ctx, http.MethodGet, path, "", nil)
	if err != nil {
		return err
	}
	resp, b, err := c.send(req)
	if err != nil {
		return err
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return json.Unmarshal(b, out)
}

// do returns the status and the error code of the body, if any.
func (c *client) do(ctx context.Context, method, path, csrf string, body any) (int, string, error) {
	req, err := c.request(ctx, method, path, csrf, body)
	if err != nil {
		return 0, "", err
	}
	resp, b, err := c.send(req)
	if err != nil {
		return 0, "", err
	}
	var e struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(b, &e)
	return resp.StatusCode, e.Error.Code, nil
}

// wsDial is websocket.Dial; tests replace it.
var wsDial = websocket.Dial

// listPods subscribes to v1/pods and reads the initial list. It returns the
// name of a pod in deleteNS, if one was listed.
func (c *client) listPods(ctx context.Context, ns, deleteNS string) (string, error) {
	wsURL := "wss" + strings.TrimPrefix(c.base, "https") + "/ws"
	h := http.Header{}
	h.Set("Origin", c.origin)
	// coder/websocket wants the context, not http.Client.Timeout, to bound the dial.
	hc := &http.Client{Transport: c.hc.Transport, Jar: c.hc.Jar}
	conn, resp, err := wsDial(ctx, wsURL, &websocket.DialOptions{HTTPClient: hc, HTTPHeader: h})
	if err != nil {
		if resp != nil {
			return "", fmt.Errorf("dial: HTTP %d: %w", resp.StatusCode, err)
		}
		return "", fmt.Errorf("dial: %w", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "")
	conn.SetReadLimit(16 << 20)
	sub, _ := json.Marshal(map[string]string{"op": "sub", "id": "1", "gvr": "v1/pods", "ns": ns})
	if err := conn.Write(ctx, websocket.MessageText, sub); err != nil {
		return "", err
	}
	target := ""
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return target, err
		}
		var f struct {
			ID      string `json:"id"`
			T       string `json:"t"`
			Code    int    `json:"code"`
			Message string `json:"message"`
			More    bool   `json:"more"`
			Rows    []struct {
				NS   string `json:"ns"`
				Name string `json:"name"`
			} `json:"rows"`
		}
		if err := json.Unmarshal(data, &f); err != nil {
			return target, err
		}
		switch f.T {
		case "err":
			return target, fmt.Errorf("err frame %d: %s", f.Code, f.Message)
		case "rows":
			for _, r := range f.Rows {
				c.sum.Pods++
				if len(c.sum.PodSample) < 5 {
					c.sum.PodSample = append(c.sum.PodSample, r.NS+"/"+r.Name)
				}
				if target == "" && r.NS == deleteNS {
					target = r.Name
				}
			}
			if !f.More {
				return target, nil
			}
		}
	}
}

// cross sends this session's cookie to another instance's /api/me.
func (c *client) cross(ctx context.Context, other string) (int, error) {
	u, err := url.Parse(c.base)
	if err != nil {
		return 0, err
	}
	var cookie *http.Cookie
	for _, ck := range c.hc.Jar.Cookies(u.JoinPath("api")) {
		if strings.HasSuffix(ck.Name, "-k9w") {
			cookie = ck
		}
	}
	if cookie == nil {
		return 0, errors.New("no session cookie in the jar")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(other, "/")+"/api/me", nil)
	if err != nil {
		return 0, err
	}
	req.AddCookie(cookie)
	// A plain client: no jar, so only the copied cookie is sent.
	resp, err := (&http.Client{Transport: c.hc.Transport, Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return resp.StatusCode, nil
}
