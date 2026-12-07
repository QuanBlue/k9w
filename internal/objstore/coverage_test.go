package objstore

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type errBody struct{ err error }

func (e errBody) Read([]byte) (int, error) { return 0, e.err }
func (e errBody) Close() error             { return nil }

func TestAudienceCoverage(t *testing.T) {
	// claimsOf edge cases: bad base64, bad json, non-string/non-array aud.
	if _, ok := claimsOf([]byte("a.!!!.c")); ok {
		t.Error("bad base64 accepted")
	}
	if _, ok := claimsOf([]byte("a." + base64.RawURLEncoding.EncodeToString([]byte("{")) + ".c")); ok {
		t.Error("bad json accepted")
	}
	if _, ok := claimsOf([]byte("a." + base64.RawURLEncoding.EncodeToString([]byte(`{"aud":123}`)) + ".c")); ok {
		t.Error("numeric aud accepted")
	}

	// CheckTokenFileAudience: missing token file passes; readable token + apiTokenFile rejects matching audience.
	dir := t.TempDir()
	if err := CheckTokenFileAudience(filepath.Join(dir, "missing"), "", nil); err != nil {
		t.Fatalf("missing token file: %v", err)
	}
	mkJWT := func(payload string) []byte {
		return []byte("h." + base64.RawURLEncoding.EncodeToString([]byte(payload)) + ".s")
	}
	tokFile := filepath.Join(dir, "web-tok")
	apiFile := filepath.Join(dir, "api-tok")
	_ = os.WriteFile(tokFile, mkJWT(`{"iss":"https://issuer","aud":["custom-api"]}`), 0o600)
	_ = os.WriteFile(apiFile, mkJWT(`{"iss":"https://cluster","aud":["custom-api"]}`), 0o600)
	if err := CheckTokenFileAudience(tokFile, apiFile, nil); err == nil {
		t.Fatal("expected audience rejection when matching apiTokenFile")
	}
}

func TestSigV4Coverage(t *testing.T) {
	if got := canonicalURI(&url.URL{Opaque: "/a%20b"}); got != "/a%20b" {
		t.Errorf("opaque canonicalURI = %q", got)
	}
	if got := canonicalURI(&url.URL{Scheme: "https", Host: "s3.example"}); got != "/" {
		t.Errorf("empty path canonicalURI = %q", got)
	}
	if got := canonicalURI(&url.URL{Opaque: "%ZZ"}); got != "%ZZ" {
		t.Errorf("bad escape canonicalURI = %q", got)
	}
	req, _ := http.NewRequest(http.MethodGet, "https://s3.example/k", nil)
	req.Host = ""
	req.Header.Set("Authorization", "skip")
	req.Header.Set("User-Agent", "skip")
	req.Header.Set("Content-Length", "0")
	req.Header.Set("X-Test", "  a   b  ")
	signed, block := canonicalHeaders(req)
	if signed != "host;x-test" || !strings.Contains(block, "host:s3.example\n") || !strings.Contains(block, "x-test:a b\n") {
		t.Fatalf("canonicalHeaders: signed=%q block=%q", signed, block)
	}
}

func TestCredsCoverage(t *testing.T) {
	// Files.Kind and unreadable session-token (directory).
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, FileAccessKeyID), []byte("ak"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, FileSecretAccessKey), []byte("sk"), 0o600)
	_ = os.Mkdir(filepath.Join(dir, FileSessionToken), 0o700)
	f := Files{Dir: dir}
	if f.Kind() != "files" {
		t.Errorf("Files.Kind = %q", f.Kind())
	}
	if _, err := f.Retrieve(context.Background()); err == nil {
		t.Fatal("expected error reading session-token directory")
	}

	// Static provider.
	st := Static{Creds: Credentials{AccessKeyID: "a", SecretAccessKey: "b"}}
	if st.Kind() != "admin console" || st.String() != "objstore.Static{redacted}" || st.GoString() != "objstore.Static{redacted}" {
		t.Errorf("Static metadata: %q %q %q", st.Kind(), st.String(), st.GoString())
	}
	if c, err := st.Retrieve(context.Background()); err != nil || c.AccessKeyID != "a" {
		t.Fatalf("Static.Retrieve: %+v %v", c, err)
	}
	if _, err := (Static{Err: errors.New("locked")}).Retrieve(context.Background()); err == nil {
		t.Fatal("expected Static error")
	}

	// Env provider.
	e := Env{Getenv: func(k string) string {
		switch k {
		case "AWS_ACCESS_KEY_ID":
			return "ak"
		case "AWS_SECRET_ACCESS_KEY":
			return "sk"
		default:
			return ""
		}
	}}
	if e.Kind() != "environment" {
		t.Errorf("Env.Kind = %q", e.Kind())
	}
	if c, err := e.Retrieve(context.Background()); err != nil || c.AccessKeyID != "ak" {
		t.Fatalf("Env.Retrieve: %+v %v", c, err)
	}
	if _, err := (Env{Getenv: func(string) string { return "" }}).Retrieve(context.Background()); err == nil {
		t.Fatal("expected Env missing error")
	}

	// WebIdentity: Kind, missing token file, default region/endpoint, zero Expiration, nil ctx.
	tokFile := filepath.Join(t.TempDir(), "tok")
	_ = os.WriteFile(tokFile, []byte("plain-non-jwt-token"), 0o600)
	wi := &WebIdentity{
		RoleARN:   "arn:aws:iam::123:role/r",
		TokenFile: filepath.Join(t.TempDir(), "missing"),
		HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body: io.NopCloser(strings.NewReader(`<AssumeRoleWithWebIdentityResponse><AssumeRoleWithWebIdentityResult><Credentials>
					<AccessKeyId>AKIA</AccessKeyId><SecretAccessKey>SEC</SecretAccessKey><SessionToken>TOK</SessionToken>
				</Credentials></AssumeRoleWithWebIdentityResult></AssumeRoleWithWebIdentityResponse>`)),
			}, nil
		})},
	}
	if wi.Kind() != "web identity" {
		t.Errorf("WebIdentity.Kind = %q", wi.Kind())
	}
	if _, err := wi.Retrieve(context.Background()); err == nil || !strings.Contains(err.Error(), "cannot read the token file") {
		t.Fatalf("missing token file: %v", err)
	}
	wi.TokenFile = tokFile
	var nilCtx context.Context
	if _, err := wi.Retrieve(nilCtx); err == nil {
		t.Fatal("expected NewRequestWithContext error for nil ctx")
	}
	c, err := wi.Retrieve(context.Background())
	if err != nil || c.AccessKeyID != "AKIA" || c.Expires.IsZero() {
		t.Fatalf("WebIdentity default region + zero exp: %+v %v", c, err)
	}

	// scrubURLError on non-url.Error, clean truncation, STSTransport missing CAFile.
	plainErr := errors.New("plain")
	if scrubURLError(plainErr) != plainErr {
		t.Error("scrubURLError changed plain error")
	}
	if got := clean("abcdef", 3); got != "abc..." {
		t.Errorf("clean = %q", got)
	}
	if _, err := STSTransport(filepath.Join(t.TempDir(), "nope.pem")); err == nil {
		t.Fatal("expected STSTransport error for missing CAFile")
	}
}

func TestClientCoverage(t *testing.T) {
	creds := Static{Creds: Credentials{AccessKeyID: "ak", SecretAccessKey: "sk"}}

	// New validation & options: invalid bucket, Dial/Proxy, bad/missing CAFile.
	if _, err := New(Config{Endpoint: "https://s3.example", Bucket: "BAD!", Creds: creds}); err == nil {
		t.Fatal("expected invalid bucket error")
	}
	if _, err := New(Config{Endpoint: "https://s3.example", Bucket: "good-bucket", Creds: creds, CAFile: filepath.Join(t.TempDir(), "missing.pem")}); err == nil {
		t.Fatal("expected missing CAFile error")
	}
	badCA := filepath.Join(t.TempDir(), "bad.pem")
	_ = os.WriteFile(badCA, []byte("not pem"), 0o600)
	if _, err := New(Config{Endpoint: "https://s3.example", Bucket: "good-bucket", Creds: creds, CAFile: badCA}); err == nil {
		t.Fatal("expected invalid PEM CAFile error")
	}

	// Redirect refused by default CheckRedirect + 3xx readError message, plus Dial/Proxy/UserAgent/getters.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bkt/redir":
			http.Redirect(w, r, "http://other.invalid/x", http.StatusMovedPermanently)
		case "/bkt/del404":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`<Error><Code>NoSuchKey</Code></Error>`))
		case "/bkt/del500":
			w.WriteHeader(http.StatusInternalServerError)
		case "/bkt/":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<not-valid-xml`))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	cl, err := New(Config{
		Endpoint:  srv.URL,
		Bucket:    "bkt",
		PathStyle: true,
		AllowHTTP: true,
		Creds:     creds,
		UserAgent: "k9w-test",
		Dial:      (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		Proxy:     func(*http.Request) (*url.URL, error) { return nil, nil },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if cl.Bucket() != "bkt" || cl.Endpoint() != srv.URL || cl.CredentialsKind() != "admin console" {
		t.Errorf("getters: %q %q %q", cl.Bucket(), cl.Endpoint(), cl.CredentialsKind())
	}
	if _, _, err := cl.Get(context.Background(), "redir"); err == nil || !strings.Contains(err.Error(), "redirected") {
		t.Fatalf("redirect error: %v", err)
	}
	if _, err := cl.Head(context.Background(), "redir"); err == nil {
		t.Fatal("expected Head error")
	}
	if err := cl.Delete(context.Background(), "del404"); err != nil {
		t.Fatalf("Delete NoSuchKey should be nil, got %v", err)
	}
	if err := cl.Delete(context.Background(), "del500"); err == nil {
		t.Fatal("expected Delete 500 error")
	}
	if _, err := cl.List(context.Background(), ""); err == nil || !strings.Contains(err.Error(), "unreadable answer") {
		t.Fatalf("List bad XML: %v", err)
	}

	// Put > MaxPut returns error without touching memory.
	oversized := make([]byte, MaxPut+1)
	if err := cl.Put(context.Background(), "big", oversized, PutOptions{}); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Fatalf("oversized Put: %v", err)
	}

	// do() errors: Creds.Retrieve error, nil ctx, transport error, List body read error.
	clFailCreds, _ := New(Config{Endpoint: srv.URL, Bucket: "bkt", PathStyle: true, AllowHTTP: true, Creds: Static{Err: errors.New("no creds")}})
	if _, err := clFailCreds.List(context.Background(), ""); err == nil || !strings.Contains(err.Error(), "no creds") {
		t.Fatalf("creds fail: %v", err)
	}
	var nilCtx context.Context
	if _, _, err := cl.Get(nilCtx, "k"); err == nil {
		t.Fatal("expected nil ctx error")
	}
	clNetErr, _ := New(Config{
		Endpoint: srv.URL, Bucket: "bkt", PathStyle: true, AllowHTTP: true, Creds: creds,
		HTTP: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("dial failed")
		})},
	})
	if _, _, err := clNetErr.Get(context.Background(), "k"); err == nil || !strings.Contains(err.Error(), "dial failed") {
		t.Fatalf("net err: %v", err)
	}
	clBodyErr, _ := New(Config{
		Endpoint: srv.URL, Bucket: "bkt", PathStyle: true, AllowHTTP: true, Creds: creds,
		HTTP: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: errBody{err: errors.New("stream broke")}}, nil
		})},
	})
	if _, err := clBodyErr.List(context.Background(), ""); err == nil || !strings.Contains(err.Error(), "stream broke") {
		t.Fatalf("list body err: %v", err)
	}

	// ParseURL invalid key and FormatSize.
	if _, _, err := ParseURL("s3://valid-bucket/bad key"); err == nil {
		t.Fatal("expected ParseURL invalid key error")
	}
	if FormatSize(2<<20) != "2.0 MiB" || FormatSize(3<<10) != "3.0 KiB" || FormatSize(42) != "42 B" {
		t.Errorf("FormatSize: %q %q %q", FormatSize(2<<20), FormatSize(3<<10), FormatSize(42))
	}
}
