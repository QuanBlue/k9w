package audit

import (
	"bytes"
	"encoding/pem"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/netguard"
)

// receiver is a webhook endpoint. status decides the answer of request n
// (from 1); nil answers 200.
type receiver struct {
	mu      sync.Mutex
	status  func(n int) int
	n       int
	batches [][]string // the accepted ones
	auth    []string
	types   []string
	block   chan struct{}
}

func (r *receiver) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	// The body first: only then does the server notice a client that leaves.
	body, _ := io.ReadAll(req.Body)
	if r.block != nil {
		select {
		case <-r.block:
		case <-req.Context().Done():
			return
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.n++
	r.auth = append(r.auth, req.Header.Get("Authorization"))
	r.types = append(r.types, req.Header.Get("Content-Type"))
	code := 200
	if r.status != nil {
		code = r.status(r.n)
	}
	if code == 200 {
		r.batches = append(r.batches, strings.Split(strings.TrimSuffix(string(body), "\n"), "\n"))
	}
	w.WriteHeader(code)
}

func (r *receiver) lines() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, b := range r.batches {
		out = append(out, b...)
	}
	return out
}

func (r *receiver) requests() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.n
}

var loopback = &netguard.Policy{AllowLoopback: true}

type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func startHook(t *testing.T, o WebhookOptions) (*Webhook, *logBuffer) {
	t.Helper()
	logs := &logBuffer{}
	if o.Policy == nil {
		o.Policy = loopback
	}
	o.Logger = slog.New(slog.NewTextHandler(logs, nil))
	if o.MinBackoff == 0 {
		o.MinBackoff, o.MaxBackoff = time.Millisecond, 10*time.Millisecond
	}
	if o.Linger == 0 {
		o.Linger = 20 * time.Millisecond
	}
	w, err := NewWebhook(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	return w, logs
}

func send(w *Webhook, n int) {
	for i := range n {
		_, _ = w.Write([]byte(`{"name":"event-` + strconv.Itoa(i) + `"}` + "\n"))
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("timed out waiting for " + what)
		}
	}
}

func TestWebhookBatchesInOrder(t *testing.T) {
	r := &receiver{}
	srv := httptest.NewServer(r)
	defer srv.Close()
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("first-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w, _ := startHook(t, WebhookOptions{URL: srv.URL + "/in", TokenFile: token, BatchEvents: 10, Linger: 100 * time.Millisecond})
	send(w, 25)
	eventually(t, "all events", func() bool { return len(r.lines()) == 25 })
	for i, l := range r.lines() {
		if l != `{"name":"event-`+strconv.Itoa(i)+`"}` {
			t.Fatalf("line %d is %s", i, l)
		}
	}
	r.mu.Lock()
	for _, b := range r.batches {
		if len(b) > 10 {
			t.Errorf("a batch of %d", len(b))
		}
	}
	if len(r.batches) > 5 || r.auth[0] != "Bearer first-token" || r.types[0] != "application/x-ndjson" {
		t.Errorf("%d batches, %q %q", len(r.batches), r.auth[0], r.types[0])
	}
	r.mu.Unlock()
	// A rotated token is used by the next request.
	if err := os.WriteFile(token, []byte("second-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	send(w, 1)
	eventually(t, "the next event", func() bool { return len(r.lines()) == 26 })
	r.mu.Lock()
	defer r.mu.Unlock()
	if got := r.auth[len(r.auth)-1]; got != "Bearer second-token" {
		t.Errorf("%q", got)
	}
}

func TestWebhookByteBound(t *testing.T) {
	r := &receiver{}
	srv := httptest.NewServer(r)
	defer srv.Close()
	w, _ := startHook(t, WebhookOptions{URL: srv.URL, BatchBytes: 50})
	send(w, 6) // about 19 bytes each
	_, _ = w.Write([]byte(`{"name":"` + strings.Repeat("x", 100) + `"}` + "\n"))
	eventually(t, "all events", func() bool { return len(r.lines()) == 7 })
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, b := range r.batches {
		if len(b) > 2 {
			t.Errorf("batch of %d events", len(b))
		}
	}
}

func TestWebhookRetries(t *testing.T) {
	r := &receiver{status: func(n int) int {
		return []int{500, 503, 429, 401, 302, 200, 200, 200}[min(n, 8)-1]
	}}
	srv := httptest.NewServer(r)
	defer srv.Close()
	w, logs := startHook(t, WebhookOptions{URL: srv.URL})
	send(w, 3)
	eventually(t, "delivery after the failures", func() bool { return len(r.lines()) == 3 })
	eventually(t, "the counts", func() bool { s, d := w.Counts(); return s == 3 && d == 0 })
	if !strings.Contains(logs.String(), "retrying") || strings.Count(logs.String(), "retrying") != 1 {
		t.Errorf("one warning for the outage: %s", logs)
	}
}

func TestWebhookDropsRefusedBatches(t *testing.T) {
	r := &receiver{status: func(n int) int {
		if n == 1 {
			return 400
		}
		return 200
	}}
	srv := httptest.NewServer(r)
	defer srv.Close()
	w, logs := startHook(t, WebhookOptions{URL: srv.URL, BatchEvents: 2})
	send(w, 4)
	eventually(t, "the second batch", func() bool { return len(r.lines()) == 2 })
	eventually(t, "the counts", func() bool { s, d := w.Counts(); return s == 2 && d == 2 })
	if l := logs.String(); strings.Contains(l, "event-0") {
		t.Errorf("a dropped event is in the log: %s", l)
	}
}

func TestWebhookNeverBlocksAndCountsDrops(t *testing.T) {
	r := &receiver{block: make(chan struct{})}
	srv := httptest.NewServer(r)
	defer srv.Close()
	w, logs := startHook(t, WebhookOptions{URL: srv.URL, QueueSize: 5, BatchEvents: 1, Linger: time.Millisecond, FlushWait: 50 * time.Millisecond})
	started := time.Now()
	send(w, 1000)
	if d := time.Since(started); d > time.Second {
		t.Fatalf("writing took %s", d)
	}
	_, dropped := w.Counts()
	if dropped < 990 {
		t.Fatalf("dropped %d of 1000 with a queue of 5", dropped)
	}
	// Close gives up after FlushWait and counts what is left.
	started = time.Now()
	_ = w.Close()
	if d := time.Since(started); d > 2*time.Second {
		t.Fatalf("close took %s", d)
	}
	if sent, dropped := w.Counts(); sent != 0 || dropped != 1000 {
		t.Fatalf("sent %d, dropped %d", sent, dropped)
	}
	send(w, 1) // after Close: dropped, no panic
	l := logs.String()
	if !strings.Contains(l, "dropped") || strings.Contains(l, "event-") || strings.Contains(l, srv.URL) {
		t.Errorf("log: %s", l)
	}
}

func TestWebhookFlushesOnClose(t *testing.T) {
	r := &receiver{}
	srv := httptest.NewServer(r)
	defer srv.Close()
	w, _ := startHook(t, WebhookOptions{URL: srv.URL, Linger: time.Minute, BatchEvents: 4})
	send(w, 10)
	_ = w.Close()
	if n := len(r.lines()); n != 10 {
		t.Fatalf("%d of 10 sent at close", n)
	}
}

func TestWebhookFollowsNoRedirect(t *testing.T) {
	other := &receiver{}
	target := httptest.NewServer(other)
	defer target.Close()
	var hits sync.WaitGroup
	hits.Add(1)
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(hits.Done)
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	w, _ := startHook(t, WebhookOptions{URL: srv.URL, FlushWait: 20 * time.Millisecond})
	send(w, 1)
	hits.Wait()
	_ = w.Close()
	if other.requests() != 0 {
		t.Fatal("the redirect was followed")
	}
}

func TestWebhookTLSWithCAFile(t *testing.T) {
	r := &receiver{}
	srv := httptest.NewTLSServer(r)
	defer srv.Close()
	// Without the CA the certificate is refused.
	w, logs := startHook(t, WebhookOptions{URL: srv.URL, FlushWait: 100 * time.Millisecond})
	send(w, 1)
	eventually(t, "a failure", func() bool { return strings.Contains(logs.String(), "certificate") })
	_ = w.Close()
	if r.requests() != 0 {
		t.Fatal("an unverified server got events")
	}
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	w, _ = startHook(t, WebhookOptions{URL: srv.URL, CAFile: ca})
	send(w, 1)
	eventually(t, "delivery", func() bool { return len(r.lines()) == 1 })
}

func TestWebhookAddressPolicy(t *testing.T) {
	r := &receiver{}
	srv := httptest.NewServer(r)
	defer srv.Close()
	// The strictest policy refuses loopback: nothing is sent.
	w, logs := startHook(t, WebhookOptions{URL: srv.URL, Policy: &netguard.Policy{}, FlushWait: 50 * time.Millisecond})
	send(w, 1)
	eventually(t, "the refusal", func() bool { return strings.Contains(logs.String(), "SSRF") })
	_ = w.Close()
	// Cloud metadata is refused whatever the URL says.
	w, logs = startHook(t, WebhookOptions{URL: "https://169.254.169.254/in", FlushWait: 50 * time.Millisecond})
	send(w, 1)
	eventually(t, "the refusal", func() bool { return strings.Contains(logs.String(), "SSRF") })
	_ = w.Close()
	if r.requests() != 0 {
		t.Fatal("a refused address got a request")
	}
}

func TestWebhookStartupChecks(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad")
	if err := os.WriteFile(bad, []byte("two tokens"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, o := range map[string]WebhookOptions{
		"no url":        {},
		"scheme":        {URL: "ftp://x"},
		"missing token": {URL: "https://x", TokenFile: filepath.Join(dir, "none")},
		"bad token":     {URL: "https://x", TokenFile: bad},
		"missing CA":    {URL: "https://x", CAFile: filepath.Join(dir, "none")},
		"bad CA":        {URL: "https://x", CAFile: bad},
	} {
		w, err := NewWebhook(o)
		if err == nil {
			_ = w.Close()
			t.Errorf("%s: accepted", name)
		} else if strings.Contains(err.Error(), "two tokens") {
			t.Errorf("%s: the error shows the file's content", name)
		}
	}
}
