package objstore

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestObjstoreCover5(t *testing.T) {
	t.Run("jitter non-positive returns zero", func(t *testing.T) {
		if got := jitter(0); got != 0 {
			t.Fatalf("jitter(0) = %v, want 0", got)
		}
		if got := jitter(-time.Second); got != 0 {
			t.Fatalf("jitter(-1s) = %v, want 0", got)
		}
	})

	t.Run("holds returns false on HEAD error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		t.Cleanup(srv.Close)
		c, err := New(Config{
			Endpoint: srv.URL, Bucket: "bkt", Region: "us-east-1",
			PathStyle: true, AllowHTTP: true,
			Creds: staticCreds{Credentials{AccessKeyID: "ak", SecretAccessKey: "sk"}},
			HTTP:  srv.Client(),
		})
		if err != nil {
			t.Fatal(err)
		}
		if c.holds(context.Background(), "missing", []byte("abc")) {
			t.Fatal("holds returned true on 404")
		}
	})
}
