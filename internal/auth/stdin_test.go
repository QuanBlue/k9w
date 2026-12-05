//go:build unix

package auth

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// D3 of the authorization test: the check for a piped password never blocks on
// an open stdin nobody writes to, and still refuses a password that was piped.
func TestNoPasswordOnStdinNeverBlocks(t *testing.T) {
	check := func(t *testing.T, f *os.File) (error, time.Duration) {
		t.Helper()
		done := make(chan error, 1)
		start := time.Now()
		go func() { done <- noPasswordOnStdin(f) }()
		select {
		case err := <-done:
			return err, time.Since(start)
		case <-time.After(5 * time.Second):
			t.Fatal("noPasswordOnStdin blocked")
			return nil, 0
		}
	}

	t.Run("open pipe without data", func(t *testing.T) {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		defer w.Close() // open for the whole check: an ssh or CI stdin
		err, d := check(t, r)
		if err != nil || d > 2*time.Second {
			t.Fatalf("%v after %v", err, d)
		}
	})
	t.Run("piped password", func(t *testing.T) {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		if _, err := w.WriteString("s3cret\n"); err != nil {
			t.Fatal(err)
		}
		w.Close()
		if err, _ := check(t, r); err == nil || !strings.Contains(err.Error(), "--password") {
			t.Fatalf("a piped password was not refused: %v", err)
		}
	})
	t.Run("piped password, writer still open", func(t *testing.T) {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		defer w.Close()
		if _, err := w.WriteString("s3cret"); err != nil {
			t.Fatal(err)
		}
		if err, _ := check(t, r); err == nil {
			t.Fatal("a piped password was not refused")
		}
	})
	t.Run("empty lines then end", func(t *testing.T) {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		w.WriteString("\n\r\n")
		w.Close()
		if err, _ := check(t, r); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("regular file", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "pw")
		if err := os.WriteFile(p, []byte("s3cret\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err, _ := check(t, f); err == nil {
			t.Fatal("a password in a file was not refused")
		}
	})
	t.Run("dev null", func(t *testing.T) {
		f, err := os.Open(os.DevNull)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err, d := check(t, f); err != nil || d > time.Second {
			t.Fatalf("%v after %v", err, d)
		}
	})
}
