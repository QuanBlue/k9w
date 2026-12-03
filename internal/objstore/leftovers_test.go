package objstore

import (
	"context"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

const stsAnswer = `<AssumeRoleWithWebIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/">
  <AssumeRoleWithWebIdentityResult>
    <Credentials>
      <AccessKeyId>ASIAEXAMPLE</AccessKeyId>
      <SecretAccessKey>temp-secret</SecretAccessKey>
      <SessionToken>temp-token</SessionToken>
      <Expiration>2099-12-02T03:00:00Z</Expiration>
    </Credentials>
  </AssumeRoleWithWebIdentityResult>
</AssumeRoleWithWebIdentityResponse>`

// The web identity token goes to an https STS endpoint only: the check is the
// exchange's own, not only the server's configuration and the chart's.
func TestWebIdentityNeedsHTTPSEndpoint(t *testing.T) {
	var hits atomic.Int32
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.WriteString(w, stsAnswer)
	}))
	defer plain.Close()
	// The token file does not exist: the endpoint is refused before it is read.
	tok := filepath.Join(t.TempDir(), "no-such-token")
	for _, ep := range []string{plain.URL, "http://sts.example", "ftp://sts.example", "https://", "sts.example", "https://user:pw@sts.example", "https://sts.example/?a=b"} {
		w := &WebIdentity{RoleARN: "arn:aws:iam::123456789012:role/r", TokenFile: tok, STSEndpoint: ep}
		_, err := w.Retrieve(context.Background())
		if err == nil || strings.Contains(err.Error(), "token file") || strings.Contains(err.Error(), "pw") {
			t.Errorf("%q: %v", ep, err)
		}
	}
	if hits.Load() != 0 {
		t.Fatal("an http STS endpoint was called")
	}
	for _, c := range []struct {
		ep       string
		loopback bool
		ok       bool
	}{
		{"https://sts.eu-west-1.amazonaws.com", false, true},
		{"https://sts.internal:8443/", false, true},
		{"http://127.0.0.1:9000", false, false},
		{"http://127.0.0.1:9000", true, true},
		{"http://[::1]:9000", true, true},
		{"http://localhost:9000", true, true},
		{"http://sts.example", true, false},
		{"http://10.0.0.1", true, false},
	} {
		if err := CheckSTSEndpoint(c.ep, c.loopback); (err == nil) != c.ok {
			t.Errorf("%q loopback=%v: %v", c.ep, c.loopback, err)
		}
	}
}

// The region goes into the STS host and the default S3 endpoint: letters,
// digits and '-' only.
func TestRegionIsValidated(t *testing.T) {
	for r, ok := range map[string]bool{
		"us-east-1": true, "eu-west-3": true, "auto": true, "us-gov-west-1": true, "cn-north-1": true,
		"": false, "US-EAST-1": false, "a.b": false, "us-east-1.evil.example/x": false, "a b": false, "a@b": false,
		"us-east-1\n": false, strings.Repeat("a", 65): false,
	} {
		if ValidRegion(r) != ok {
			t.Errorf("ValidRegion(%q) = %v", r, !ok)
		}
	}
	creds := staticCreds{Credentials{AccessKeyID: "a", SecretAccessKey: "b"}}
	if _, err := New(Config{Endpoint: "https://s3.example", Bucket: "bkt", Region: "x.evil.example/", Creds: creds}); err == nil {
		t.Error("New accepted a region with dots and a slash")
	}
	if _, err := New(Config{Endpoint: "https://s3.example", Bucket: "bkt", Region: "auto", Creds: creds}); err != nil {
		t.Errorf("auto: %v", err)
	}
	// With no STS endpoint the host is built from the region.
	w := &WebIdentity{RoleARN: "arn:aws:iam::123456789012:role/r", TokenFile: filepath.Join(t.TempDir(), "none"), Region: "x.evil.example/y"}
	if _, err := w.Retrieve(context.Background()); err == nil || strings.Contains(err.Error(), "token file") {
		t.Errorf("web identity region: %v", err)
	}
}

func certFile(t *testing.T, s *httptest.Server) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "ca.crt")
	if err := os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// The STS exchange has its own roots: the system's, plus an STS CA file when
// one is set. The storage's CA does not vouch for the endpoint that receives
// the token.
func TestSTSDoesNotTrustTheStorageCA(t *testing.T) {
	sts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, stsAnswer) }))
	defer sts.Close()
	sts.Config.ErrorLog = nil
	other := httptest.NewTLSServer(http.NotFoundHandler()) // another private CA: the storage's
	defer other.Close()
	stsCA, storageCA := certFile(t, sts), certFile(t, other)
	tok := filepath.Join(t.TempDir(), "token")
	_ = os.WriteFile(tok, []byte("jwt"), 0o600)
	client := func(cfg Config) *WebIdentity {
		t.Helper()
		w := &WebIdentity{RoleARN: "arn:aws:iam::123456789012:role/r", TokenFile: tok, STSEndpoint: sts.URL}
		cfg.Endpoint, cfg.Bucket, cfg.PathStyle, cfg.Creds = "https://s3.example", "bkt", true, w
		if _, err := New(cfg); err != nil {
			t.Fatal(err)
		}
		return w
	}
	// The storage's CA file is the STS certificate: still not trusted for STS.
	if _, err := client(Config{CAFile: stsCA}).Retrieve(context.Background()); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("the storage CA vouched for STS: %v", err)
	}
	// Nothing configured: the system roots do not know it either.
	if _, err := client(Config{}).Retrieve(context.Background()); err == nil {
		t.Fatal("an unknown CA was trusted")
	}
	// A CA file for STS, whatever the storage's CA is.
	c, err := client(Config{CAFile: storageCA, STSCAFile: stsCA}).Retrieve(context.Background())
	if err != nil || c.AccessKeyID != "ASIAEXAMPLE" {
		t.Fatalf("with the STS CA file: %v", err)
	}
	// A bad STS CA file is refused when the client is made.
	bad := filepath.Join(t.TempDir(), "bad.crt")
	_ = os.WriteFile(bad, []byte("not pem"), 0o600)
	w := &WebIdentity{RoleARN: "arn:aws:iam::123456789012:role/r", TokenFile: tok, STSEndpoint: sts.URL}
	if _, err := New(Config{Endpoint: "https://s3.example", Bucket: "bkt", PathStyle: true, Creds: w, STSCAFile: bad}); err == nil {
		t.Error("a file without a certificate was accepted")
	}
}

func TestDefaultSTSEndpoint(t *testing.T) {
	for region, want := range map[string]string{
		"us-east-1":      "https://sts.us-east-1.amazonaws.com",
		"us-gov-west-1":  "https://sts.us-gov-west-1.amazonaws.com",
		"cn-north-1":     "https://sts.cn-north-1.amazonaws.com.cn",
		"cn-northwest-1": "https://sts.cn-northwest-1.amazonaws.com.cn",
	} {
		if got := defaultSTSEndpoint(region); got != want {
			t.Errorf("%s: %s, want %s", region, got, want)
		}
	}
}
