package ai

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func c4aibCAPEM(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "c4aib ca"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

// c4aibProm is a client of a test server answering with h.
func c4aibProm(t *testing.T, secret string, h http.HandlerFunc) *promClient {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &promClient{base: srv.URL, hc: srv.Client(), timeout: 5 * time.Second, secret: secret}
}

func TestC4AIB_NewPromClient(t *testing.T) {
	// A configuration that was not checked has no timeout: the default is used.
	c, err := newPromClient(nil, &PrometheusConfig{URL: "http://prom:9090/"}, "", nil)
	if err != nil || c.timeout != DefaultPromTimeout || c.base != "http://prom:9090" {
		t.Fatalf("%+v %v", c, err)
	}
	// An invalid CA stops the client from being built.
	if _, err := newPromClient(nil, &PrometheusConfig{URL: "http://prom:9090", CAPEM: "junk"}, "", nil); err == nil || !strings.Contains(err.Error(), "not valid PEM") {
		t.Errorf("bad CA: %v", err)
	}
	if got := (&promError{"http", "msg"}).Error(); got != "msg" {
		t.Errorf("Error: %q", got)
	}
}

func TestC4AIB_NewPromHTTPTrustsTheExtraCA(t *testing.T) {
	pc := &PrometheusConfig{URL: "https://prom", CAPEM: c4aibCAPEM(t)}
	for name, sys := range map[string]func() (*x509.CertPool, error){
		"system roots": x509.SystemCertPool,
		"no system roots": func() (*x509.CertPool, error) {
			return nil, errors.New("no roots")
		},
		"nil pool": func() (*x509.CertPool, error) { return nil, nil },
	} {
		old := systemCertPool
		systemCertPool = sys
		hc, err := newPromHTTP(nil, pc)
		systemCertPool = old
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		tr, ok := hc.Transport.(*http.Transport)
		if !ok || tr.TLSClientConfig.RootCAs == nil || tr.TLSClientConfig.InsecureSkipVerify {
			t.Errorf("%s: the CA pool is not set: %+v", name, hc.Transport)
		}
	}
	if _, err := newPromHTTP(nil, &PrometheusConfig{CAPEM: "junk"}); err == nil || !strings.Contains(err.Error(), "not valid PEM") {
		t.Errorf("junk CA: %v", err)
	}
}

func TestC4AIB_PromDoErrors(t *testing.T) {
	// A URL that cannot be a request.
	bad := &promClient{base: "http://a b", hc: http.DefaultClient, timeout: time.Second}
	if _, perr := bad.do(context.Background(), "/x", nil); perr == nil || perr.Kind != "protocol" {
		t.Errorf("bad URL: %+v", perr)
	}

	const secret = "tok-123456"
	for name, c := range map[string]struct {
		h        http.HandlerFunc
		secret   string
		kind     string
		contains string
	}{
		"too many requests": {func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(429) }, "", "http", "slow down (HTTP 429)"},
		"other status":      {func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(418) }, "", "http", "answered HTTP 418"},
		"server error without secret": {func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(500)
			fmt.Fprint(w, `{"error":"oops"}`)
		}, "", "http", "HTTP 500: oops"},
		"server error with secret": {func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(500)
			fmt.Fprint(w, `{"error":"bad `+secret+` here"}`)
		}, secret, "http", "bad [redacted] here"},
		"truncated body": {func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "100")
			_, _ = w.Write([]byte("abc"))
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		}, "", "unreachable", "cannot reach"},
		"too large": {func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(make([]byte, maxPromBody+1))
		}, "", "too_large", "larger than 8 MiB"},
	} {
		pc := c4aibProm(t, c.secret, c.h)
		_, perr := pc.do(context.Background(), "/x", nil)
		if perr == nil || perr.Kind != c.kind || !strings.Contains(perr.Msg, c.contains) {
			t.Errorf("%s: %+v", name, perr)
		} else if c.secret != "" && strings.Contains(perr.Msg, c.secret) {
			t.Errorf("%s: the secret leaks: %s", name, perr.Msg)
		}
	}
}

func TestC4AIB_PromTransportPhrases(t *testing.T) {
	pc := &promClient{timeout: 3 * time.Second}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, c := range []struct {
		ctx        context.Context
		err        error
		kind, text string
	}{
		{context.Background(), &url.Error{Op: "Get", URL: "http://x", Err: errors.New("dial tcp: lookup x: no such host")}, "network", "does not resolve"},
		{context.Background(), errors.New("dial tcp 1.2.3.4:9090: connect: connection refused"), "network", "connection refused"},
		{context.Background(), errors.New("tls: failed to verify certificate: x509: certificate signed by unknown authority"), "tls", "not trusted"},
		{context.Background(), errors.New("tls: first record does not look like a TLS handshake"), "tls", "handshake"},
		{context.Background(), errors.New("http: server gave HTTP response to HTTPS client"), "tls", "handshake"},
		{context.Background(), errors.New("something else"), "unreachable", "cannot reach"},
		{cancelled, errors.New("context canceled"), "cancelled", "cancelled"},
	} {
		got := pc.transport(c.ctx, c.err)
		if got.Kind != c.kind || !strings.Contains(got.Msg, c.text) {
			t.Errorf("%v: %+v", c.err, got)
		}
	}
}

func TestC4AIB_PromQueryRangeInputsAndPoints(t *testing.T) {
	// A step that is too small for the range.
	pc := c4aibProm(t, "", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"pod":"a"},"values":[["x","1"],[1700000000,2],[1700000060,"NaN"],[1700000120,"+Inf"],[1700000180,"nope"],[1700000240,"3"]]}]}}`)
	})
	now := time.Now()
	if _, perr := pc.QueryRange(context.Background(), "up", now.Add(-time.Hour), now, 0); perr == nil || perr.Kind != "bad_query" {
		t.Errorf("zero step: %+v", perr)
	}
	// Malformed points are skipped; the good ones stay.
	series, perr := pc.QueryRange(context.Background(), "up", now.Add(-time.Hour), now, time.Minute)
	if perr != nil || len(series) != 1 || len(series[0].Points) != 1 || series[0].Points[0].V != 3 || series[0].Points[0].T != 1700000240 {
		t.Errorf("%+v %+v", series, perr)
	}
}

func TestC4AIB_PromBuildInfo(t *testing.T) {
	ok := func(data string) string { return `{"status":"success","data":` + data + `}` }
	type route map[string]func(w http.ResponseWriter)
	serve := func(rt route) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if f, found := rt[r.URL.Path]; found {
				f(w)
				return
			}
			w.WriteHeader(500)
		}
	}
	write := func(s string) func(http.ResponseWriter) {
		return func(w http.ResponseWriter) { fmt.Fprint(w, s) }
	}
	status := func(code int) func(http.ResponseWriter) {
		return func(w http.ResponseWriter) { w.WriteHeader(code) }
	}
	const info, query = "/api/v1/status/buildinfo", "/api/v1/query"
	for name, c := range map[string]struct {
		rt      route
		version string
		kind    string
	}{
		"a version": {route{info: write(ok(`{"version":"2.50.1"}`))}, "2.50.1", ""},
		// A version that is not printable text is not shown, but the server answers.
		"an unprintable version":                        {route{info: write(ok(`{"version":"bad\u0001"}`))}, "", ""},
		"no build info, the query works":                {route{info: status(404), query: write(ok(`{"resultType":"vector","result":[]}`))}, "", ""},
		"no build info, the query is refused":           {route{info: status(404), query: status(401)}, "", "auth"},
		"no build info, the query is not Prometheus":    {route{info: status(404), query: write("<html></html>")}, "", "protocol"},
		"build info is not Prometheus, the query works": {route{info: write("<html></html>"), query: write(ok(`{}`))}, "", ""},
	} {
		pc := c4aibProm(t, "", serve(c.rt))
		v, perr := pc.BuildInfo(context.Background())
		if c.kind == "" && perr != nil || c.kind != "" && (perr == nil || perr.Kind != c.kind) || v != c.version {
			t.Errorf("%s: %q %+v", name, v, perr)
		}
	}
}

// ---- prom_config.go ----

func TestC4AIB_PromConfigCheckLimits(t *testing.T) {
	for name, c := range map[string]struct {
		p    PrometheusConfig
		want string
	}{
		"long url":    {PrometheusConfig{URL: "http://" + strings.Repeat("a", maxPromURLLen)}, "at most 512 characters"},
		"big CA":      {PrometheusConfig{URL: "https://x", CAPEM: strings.Repeat("a", maxCAPEMBytes+1)}, "larger than"},
		"invalid url": {PrometheusConfig{URL: "http://a b"}, "not a valid URL"},
	} {
		if err := c.p.check(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestC4AIB_PromConfigResolve(t *testing.T) {
	files := map[string]string{
		"ca":        c4aibCAPEM(t),
		"badca":     "not a certificate",
		"bigca":     strings.Repeat("a", maxCAPEMBytes+1),
		"secret":    "  tok-123  \n",
		"empty":     "\n",
		"bigsecret": strings.Repeat("a", maxKeyFileBytes+1),
		"ctrl":      "a\x01b",
	}
	read := func(name string) ([]byte, error) {
		if s, ok := files[name]; ok {
			return []byte(s), nil
		}
		return nil, fmt.Errorf("open %s: no such file", name)
	}
	env := func(k string) string {
		return map[string]string{"TOK": " tok-env ", "CTRL": "a\x01b"}[k]
	}
	for name, c := range map[string]struct {
		p      PrometheusConfig
		want   string // error text, "" for none
		secret string
	}{
		"ca file read":    {PrometheusConfig{CAFile: "ca"}, "", ""},
		"ca missing":      {PrometheusConfig{CAFile: "nope"}, "caFile: cannot read nope", ""},
		"ca too big":      {PrometheusConfig{CAFile: "bigca"}, "caFile: bigca is larger than", ""},
		"ca not pem":      {PrometheusConfig{CAFile: "badca"}, "caFile: no PEM certificate found", ""},
		"secret file":     {PrometheusConfig{Auth: PrometheusAuth{Type: PromAuthBearer, SecretFile: "secret"}}, "", "tok-123"},
		"secret missing":  {PrometheusConfig{Auth: PrometheusAuth{Type: PromAuthBearer, SecretFile: "nope"}}, "auth.secretFile: cannot read nope", ""},
		"secret big":      {PrometheusConfig{Auth: PrometheusAuth{Type: PromAuthBearer, SecretFile: "bigsecret"}}, "auth.secretFile: bigsecret is larger than", ""},
		"secret empty":    {PrometheusConfig{Auth: PrometheusAuth{Type: PromAuthBearer, SecretFile: "empty"}}, "auth.secretFile: empty is empty", ""},
		"secret env":      {PrometheusConfig{Auth: PrometheusAuth{Type: PromAuthBearer, SecretEnv: "TOK"}}, "", "tok-env"},
		"env unset":       {PrometheusConfig{Auth: PrometheusAuth{Type: PromAuthBearer, SecretEnv: "UNSET"}}, "environment variable UNSET is empty or unset", ""},
		"no source":       {PrometheusConfig{Auth: PrometheusAuth{Type: PromAuthBasic}}, "is required for auth.type basic", ""},
		"unprintable":     {PrometheusConfig{Auth: PrometheusAuth{Type: PromAuthBearer, SecretFile: "ctrl"}}, "printable ASCII", ""},
		"unprintable env": {PrometheusConfig{Auth: PrometheusAuth{Type: PromAuthBearer, SecretEnv: "CTRL"}}, "printable ASCII", ""},
		"no auth":         {PrometheusConfig{}, "", ""},
	} {
		p := c.p
		if p.Auth.Type == "" {
			p.Auth.Type = PromAuthNone
		}
		err := p.resolve(env, read)
		if c.want == "" {
			if err != nil || p.secret != c.secret || p.Auth.SecretFile != "" || p.Auth.SecretEnv != "" || p.CAFile != "" {
				t.Errorf("%s: %v %+v", name, err, p)
			}
		} else if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// The CA file shows as CAPEM afterwards.
	p := PrometheusConfig{CAFile: "ca", Auth: PrometheusAuth{Type: PromAuthNone}}
	if err := p.resolve(env, read); err != nil || p.CAPEM != files["ca"] {
		t.Errorf("CAPEM: %v", err)
	}
}

func TestC4AIB_PromFingerprints(t *testing.T) {
	if promFP(nil) != "" || promDocFP(nil) != "" {
		t.Error("nil gives no fingerprint")
	}
	// A document that does not validate has none.
	if promDocFP(&PrometheusDoc{URL: ""}) != "" {
		t.Error("an invalid document has no fingerprint")
	}
	a := promDocFP(&PrometheusDoc{URL: "http://prom:9090", AuthType: PromAuthNone})
	b := promDocFP(&PrometheusDoc{URL: "http://prom:9090", AuthType: PromAuthBearer})
	if a == "" || b == "" || a == b {
		t.Errorf("fingerprints: %q %q", a, b)
	}
}
