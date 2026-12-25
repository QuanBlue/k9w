package audit

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/netguard"
)

func TestActionOutcomeAndDetail(t *testing.T) {
	if got := ActionOf("login"); got != Login {
		t.Fatalf("ActionOf(login) = %v, want %v", got, Login)
	}
	if got := OutcomeOf("success"); got != Success {
		t.Fatalf("OutcomeOf(success) = %v, want %v", got, Success)
	}
	if got := OutcomeOf("bogus"); got != Unknown {
		t.Fatalf("OutcomeOf(bogus) = %v, want %v", got, Unknown)
	}
	Nop{}.Record(Event{})
	var buf bytes.Buffer
	l := New(&buf)
	l.Record(Event{Action: Login, Outcome: Success, Detail: "via=ai, proposal=abc"})
	if !strings.Contains(buf.String(), `"detail":"via=ai, proposal=abc"`) {
		t.Fatalf("unexpected log line: %s", buf.String())
	}
}

type failWriter struct {
	err error
}

func (f failWriter) Write([]byte) (int, error) { return 0, f.err }

func TestFanout(t *testing.T) {
	var okBuf bytes.Buffer
	var failCount int
	wantErr := errors.New("disk full")
	w := Fanout(func(err error) {
		if !errors.Is(err, wantErr) {
			t.Errorf("got err %v, want %v", err, wantErr)
		}
		failCount++
	}, failWriter{err: wantErr}, &okBuf)

	n, err := w.Write([]byte("line1\n"))
	if err != nil || n != 6 {
		t.Fatalf("Write 1 = (%d, %v)", n, err)
	}
	// Second write within a minute should be rate-limited on the failed callback.
	n, err = w.Write([]byte("line2\n"))
	if err != nil || n != 6 {
		t.Fatalf("Write 2 = (%d, %v)", n, err)
	}
	if failCount != 1 {
		t.Fatalf("failCount = %d, want 1", failCount)
	}
	if okBuf.String() != "line1\nline2\n" {
		t.Fatalf("okBuf = %q", okBuf.String())
	}
}

func TestFileEdgeCases(t *testing.T) {
	dir := t.TempDir()

	// OpenFile error (missing parent directory)
	if _, err := OpenFile(filepath.Join(dir, "missing", "audit.jsonl")); err == nil {
		t.Fatal("expected OpenFile error")
	}

	// Path, Close twice, Write after Close
	p := filepath.Join(dir, "audit.jsonl")
	f, err := openFile(p, 10)
	if err != nil {
		t.Fatalf("openFile: %v", err)
	}
	if f.Path() != p {
		t.Fatalf("Path() = %q, want %q", f.Path(), p)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := f.Write([]byte("after close\n")); err == nil {
		t.Fatal("expected error writing to closed file")
	}

	// Rotate failure where rename fails (target .1 is a non-empty directory) -> reopens old file and returns rename err.
	rotPath := filepath.Join(dir, "rot.jsonl")
	rotTarget := rotPath + ".1"
	if err := os.MkdirAll(filepath.Join(rotTarget, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	rf, err := openFile(rotPath, 5)
	if err != nil {
		t.Fatal(err)
	}
	defer rf.Close()
	if _, err := rf.Write([]byte("12345\n")); err != nil {
		t.Fatalf("initial write: %v", err)
	}
	if _, err := rf.Write([]byte("triggers rotate\n")); err == nil {
		t.Fatal("expected rotate rename error")
	}

	// Rotate failure where both rename and reopen fail (parent dir removed).
	subDir := filepath.Join(dir, "gone")
	if err := os.Mkdir(subDir, 0o700); err != nil {
		t.Fatal(err)
	}
	gp := filepath.Join(subDir, "g.jsonl")
	gf, err := openFile(gp, 1)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = gf.Write([]byte("ab\n"))
	_ = os.RemoveAll(subDir)
	if _, err := gf.Write([]byte("cd\n")); err == nil {
		t.Fatal("expected rotate reopen error")
	}

	// Read error: non-ErrNotExist open error (file/sub -> ENOTDIR)
	notDir := filepath.Join(dir, "regular")
	_ = os.WriteFile(notDir, []byte("x"), 0o600)
	if _, _, err := Read(filepath.Join(notDir, "audit.jsonl"), Query{}); err == nil {
		t.Fatal("expected Read open error (ENOTDIR)")
	}

	// Read error: ReadAt on a directory fails with EISDIR
	if _, _, err := Read(dir, Query{}); err == nil {
		t.Fatal("expected Read directory error")
	}
}

func TestWebhookEdgeCases(t *testing.T) {
	// webhookClient with nil policy
	if c := webhookClient(nil, "https", nil, false); c == nil {
		t.Fatal("expected non-nil client")
	}

	// Retry-After header + backoff path
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	wh, err := NewWebhook(WebhookOptions{
		URL:        srv.URL,
		Policy:     &netguard.Policy{AllowLoopback: true},
		Linger:     time.Millisecond,
		MinBackoff: time.Millisecond,
		MaxBackoff: 10 * time.Millisecond,
		Timeout:    time.Second,
		FlushWait:  2 * time.Second,
		Logger:     slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewWebhook: %v", err)
	}
	// deliver(nil) returns true immediately
	if !wh.deliver(nil) {
		t.Fatal("deliver(nil) = false, want true")
	}
	_, _ = wh.Write([]byte(`{"action":"login"}` + "\n"))
	if err := wh.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	sent, dropped := wh.Counts()
	if sent != 1 || dropped != 0 || attempts.Load() < 2 {
		t.Fatalf("sent=%d dropped=%d attempts=%d", sent, dropped, attempts.Load())
	}

	// post with invalid URL and post with directory as TokenFile (hits readToken ReadAll error + post token error)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wBadURL := &Webhook{
		o:      WebhookOptions{URL: "://bad", Timeout: time.Second},
		client: srv.Client(),
		ctx:    ctx,
	}
	if _, _, err := wBadURL.post([]byte("x")); err == nil || !strings.Contains(err.Error(), "cannot build the request") {
		t.Fatalf("expected build request error, got %v", err)
	}

	wBadTok := &Webhook{
		o:      WebhookOptions{URL: srv.URL, TokenFile: t.TempDir(), Timeout: time.Second},
		client: srv.Client(),
		ctx:    ctx,
	}
	if _, _, err := wBadTok.post([]byte("x")); err == nil || !strings.Contains(err.Error(), "token file:") {
		t.Fatalf("expected token file error, got %v", err)
	}
	Nop{}.Record(Event{})
	_ = io.Discard
}
