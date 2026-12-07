package store

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"k8s.io/client-go/rest"
)

func TestC4Store_ConvFileBackendsStatFailures(t *testing.T) {
	boom := errors.New("boom")
	dir := t.TempDir()
	conv := filepath.Join(dir, "conv")
	old := osStat
	t.Cleanup(func() { osStat = old })

	osStat = func(string) (fs.FileInfo, error) { return nil, boom }
	if _, err := ConvFileBackends(conv); !errors.Is(err, boom) {
		t.Fatalf("stat err = %v", err)
	}

	// The path turns out not to be a directory.
	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	osStat = func(string) (fs.FileInfo, error) { return os.Stat(plain) }
	if _, err := ConvFileBackends(conv); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("err = %v, want not a directory", err)
	}
}

func TestC4Store_NewSecretBackendConfigErrors(t *testing.T) {
	// A CA bundle that is not PEM cannot make a client.
	_, err := NewSecretBackend(&rest.Config{Host: "https://example.invalid", TLSClientConfig: rest.TLSClientConfig{CAData: []byte("junk")}}, "k9w", "k9w-users")
	if err == nil {
		t.Fatal("expected a TLS config error")
	}
	// A host that is not a URL.
	_, err = NewSecretBackend(&rest.Config{Host: "http://bad host"}, "k9w", "k9w-users")
	if err == nil || !strings.Contains(err.Error(), "invalid API server URL") {
		t.Fatalf("err = %v, want invalid API server URL", err)
	}
}

func TestC4Store_InClusterBackendsKeysFailure(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	good := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(caFile, good, 0o600); err != nil {
		t.Fatal(err)
	}
	// The first client is built from a good CA file; once it exists the file
	// is damaged, so the second one (the keys Secret) cannot be built.
	cfg := &rest.Config{
		Host:            srv.URL,
		Proxy:           http.ProxyFromEnvironment, // makes the transport uncacheable, so the CA file is read again
		TLSClientConfig: rest.TLSClientConfig{CAFile: caFile},
		WrapTransport: func(rt http.RoundTripper) http.RoundTripper {
			if err := os.WriteFile(caFile, []byte("junk"), 0o600); err != nil {
				t.Error(err)
			}
			return rt
		},
	}
	old := inClusterConfigFn
	inClusterConfigFn = func() (*rest.Config, error) { return cfg, nil }
	t.Cleanup(func() { inClusterConfigFn = old })

	users, keys, err := InClusterBackends("k9w")
	if err == nil || users != nil || keys != nil {
		t.Fatalf("got %v %v %v, want an error and no backends", users, keys, err)
	}
}

func c4StoreBackend(t *testing.T, h http.HandlerFunc) *SecretBackend {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	b, err := NewSecretBackend(&rest.Config{Host: srv.URL}, "k9w", "k9w-users")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestC4Store_SecretResponseBodyFailures(t *testing.T) {
	ctx := context.Background()

	// The connection ends before the announced length.
	cut := c4StoreBackend(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("abc"))
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	})
	if _, err := cut.Load(ctx); err == nil || !strings.Contains(err.Error(), "unexpected EOF") {
		t.Fatalf("truncated body err = %v", err)
	}

	// A response above the limit is refused.
	big := c4StoreBackend(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("a", maxSecretResponse+1)))
	})
	if _, err := big.Load(ctx); err == nil || !strings.Contains(err.Error(), "response too large") {
		t.Fatalf("big body err = %v", err)
	}
}

func TestC4Store_SecretSaveEncodingFailures(t *testing.T) {
	ctx := context.Background()
	_, b := newFake(t, "")
	snap, err := b.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	old := jsonMarshal
	t.Cleanup(func() { jsonMarshal = old })

	// Fail the encoding of the metadata, then of the whole object.
	jsonMarshal = func(v any) ([]byte, error) {
		if _, ok := v.(map[string]json.RawMessage); ok {
			return nil, boom
		}
		return old(v)
	}
	if err := b.Save(ctx, snap, map[string][]byte{"a": {1}}); !errors.Is(err, boom) {
		t.Fatalf("metadata err = %v", err)
	}
	jsonMarshal = func(v any) ([]byte, error) {
		if _, ok := v.(secretObject); ok {
			return nil, boom
		}
		return old(v)
	}
	if err := b.Save(ctx, snap, map[string][]byte{"a": {1}}); !errors.Is(err, boom) {
		t.Fatalf("object err = %v", err)
	}
}
