package audit

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/netguard"
)

// WebhookOptions configure a Webhook. Zero limits take the defaults.
type WebhookOptions struct {
	// URL receives the batches: https, or http to a loopback address. The
	// caller has checked it (config.ParseWebhookURL).
	URL string
	// TokenFile holds a bearer token. It is read for every request, so that a
	// rotated token is picked up.
	TokenFile string
	// CAFile holds the PEM certificates trusted for the server instead of the
	// system roots.
	CAFile string
	// Format is FormatNDJSON (also when empty) or FormatLoki.
	Format string
	// LokiTenant is sent as X-Scope-OrgID; empty sends none.
	LokiTenant string
	// AllowHTTP accepts a plain http URL that is not a loopback address. The
	// events then cross the network unencrypted.
	AllowHTTP bool
	// Policy decides which addresses may be dialed; nil is the strictest one.
	Policy *netguard.Policy
	Logger *slog.Logger

	QueueSize   int           // events waiting to be sent (10000); newer ones are dropped
	BatchEvents int           // events per request (100)
	BatchBytes  int           // bytes per request (256 KiB), never less than one event
	Linger      time.Duration // how long a batch waits to fill (1 s)
	MinBackoff  time.Duration // first wait after a failure (1 s), doubled per failure
	MaxBackoff  time.Duration // longest wait (1 min)
	Timeout     time.Duration // one request (15 s)
	FlushWait   time.Duration // what Close may take to send what is queued (5 s)
}

// Webhook posts audit lines to an HTTP endpoint, as newline-delimited JSON or in
// the format of Loki. It
// is an io.Writer for the Logger. Write never blocks and never fails: events
// wait in a bounded queue, a request that fails is retried with backoff, and
// what does not fit is dropped and counted. The counts are logged, never the
// events. The log on stdout stays the complete one.
type Webhook struct {
	o      WebhookOptions
	client *http.Client

	mu      sync.Mutex
	queue   [][]byte
	closed  bool
	sent    uint64
	dropped uint64
	// droppedReads are the reads left out for want of room (Reads).
	droppedReads uint64

	more    chan struct{} // the queue grew, or Close was called
	closing chan struct{} // closed by Close
	done    chan struct{} // closed when the sender ended
	ctx     context.Context
	cancel  context.CancelFunc

	// of the sender only
	reported         uint64
	reportedReads    uint64
	dropLog, failLog time.Time
}

// webhookLogEvery spaces the warnings of a webhook that is failing.
const webhookLogEvery = time.Minute

// NewWebhook checks the files and the URL and starts the sender.
func NewWebhook(o WebhookOptions) (*Webhook, error) {
	u, err := url.Parse(o.URL)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, errors.New("audit webhook: invalid URL")
	}
	def := func(v *int, d int) {
		if *v <= 0 {
			*v = d
		}
	}
	defd := func(v *time.Duration, d time.Duration) {
		if *v <= 0 {
			*v = d
		}
	}
	def(&o.QueueSize, 10000)
	def(&o.BatchEvents, 100)
	def(&o.BatchBytes, 256<<10)
	defd(&o.Linger, time.Second)
	defd(&o.MinBackoff, time.Second)
	defd(&o.MaxBackoff, time.Minute)
	defd(&o.Timeout, 15*time.Second)
	defd(&o.FlushWait, 5*time.Second)
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.TokenFile != "" {
		if _, err := readToken(o.TokenFile); err != nil {
			return nil, fmt.Errorf("audit webhook: token file: %w", err)
		}
	}
	var roots *x509.CertPool
	if o.CAFile != "" {
		pem, err := os.ReadFile(o.CAFile)
		if err != nil {
			return nil, fmt.Errorf("audit webhook: CA file: %w", err)
		}
		roots = x509.NewCertPool()
		if !roots.AppendCertsFromPEM(pem) {
			return nil, errors.New("audit webhook: CA file: no PEM certificate in it")
		}
	}
	w := &Webhook{o: o, client: webhookClient(o.Policy, u.Scheme, roots, o.AllowHTTP),
		more: make(chan struct{}, 1), closing: make(chan struct{}), done: make(chan struct{})}
	w.ctx, w.cancel = context.WithCancel(context.Background())
	go w.run()
	return w, nil
}

// webhookClient dials through the network policy, follows no redirect, and
// for plain http connects to loopback addresses only, unless allowHTTP.
func webhookClient(p *netguard.Policy, scheme string, roots *x509.CertPool, allowHTTP bool) *http.Client {
	if p == nil {
		p = &netguard.Policy{}
	}
	t := &http.Transport{
		// The environment's proxy applies; its address and the destination
		// are both checked.
		Proxy:               p.GuardProxy(http.ProxyFromEnvironment),
		DialContext:         p.DialContext,
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
		TLSHandshakeTimeout: 10 * time.Second,
		IdleConnTimeout:     90 * time.Second,
		ForceAttemptHTTP2:   true,
	}
	if scheme == "http" {
		t.Proxy = nil
	}
	if scheme == "http" && !allowHTTP {
		t.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := p.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			if a, ok := c.RemoteAddr().(*net.TCPAddr); !ok || !a.IP.IsLoopback() {
				_ = c.Close()
				return nil, errors.New("audit webhook: plain http is for loopback addresses only")
			}
			return c, nil
		}
	}
	return &http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error {
		// A redirect would send the events and the token somewhere nobody
		// configured.
		return http.ErrUseLastResponse
	}}
}

// Write implements io.Writer for one audit line.
func (w *Webhook) Write(p []byte) (int, error) {
	w.mu.Lock()
	if w.closed || len(w.queue) >= w.o.QueueSize {
		w.dropped++
		w.mu.Unlock()
		return len(p), nil
	}
	w.queue = append(w.queue, bytes.Clone(p))
	w.mu.Unlock()
	w.signal()
	return len(p), nil
}

// Reads is the writer for lines that give way to the others: one is dropped, and
// counted on its own, once half of the queue is taken.
func (w *Webhook) Reads() io.Writer { return webhookReads{w} }

type webhookReads struct{ w *Webhook }

func (r webhookReads) Write(p []byte) (int, error) {
	r.w.mu.Lock()
	full := r.w.closed || len(r.w.queue) >= r.w.o.QueueSize/2
	if full {
		r.w.droppedReads++
	}
	r.w.mu.Unlock()
	if full {
		return len(p), nil
	}
	return r.w.Write(p)
}

func (w *Webhook) signal() {
	select {
	case w.more <- struct{}{}:
	default:
	}
}

// Counts returns how many events were delivered and how many were dropped.
func (w *Webhook) Counts() (sent, dropped uint64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.sent, w.dropped
}

// Close sends what is queued, for at most FlushWait, and stops. Events written
// afterwards are dropped.
func (w *Webhook) Close() error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		<-w.done
		return nil
	}
	w.closed = true
	w.mu.Unlock()
	close(w.closing)
	t := time.AfterFunc(w.o.FlushWait, w.cancel)
	defer t.Stop()
	<-w.done
	w.cancel()
	return nil
}

func (w *Webhook) pending() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.queue)
}

// take removes the next batch from the queue.
func (w *Webhook) take() [][]byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, size := 0, 0
	for n < len(w.queue) && n < w.o.BatchEvents && (n == 0 || size+len(w.queue[n]) <= w.o.BatchBytes) {
		size += len(w.queue[n])
		n++
	}
	batch := append([][]byte(nil), w.queue[:n]...)
	clear(w.queue[:n])
	w.queue = w.queue[n:]
	return batch
}

func (w *Webhook) run() {
	defer close(w.done)
	defer func() {
		// What is left when the time of Close ran out is lost: count it.
		w.mu.Lock()
		w.dropped += uint64(len(w.queue))
		w.queue = nil
		w.mu.Unlock()
		w.dropLog = time.Time{}
		w.report()
		w.client.CloseIdleConnections()
	}()
	for {
		if w.pending() == 0 {
			select {
			case <-w.closing:
				if w.pending() == 0 {
					return
				}
			case <-w.more:
				continue
			}
		}
		w.linger()
		if !w.deliver(w.take()) {
			return
		}
		w.report()
	}
}

// linger waits for a batch to fill, unless k9w is stopping.
func (w *Webhook) linger() {
	t := time.NewTimer(w.o.Linger)
	defer t.Stop()
	for w.pending() < w.o.BatchEvents {
		select {
		case <-t.C:
			return
		case <-w.closing:
			return
		case <-w.more:
		}
	}
}

// deliver sends a batch, retrying until it is accepted or refused for good. It
// returns false when Close ran out of time.
func (w *Webhook) deliver(batch [][]byte) bool {
	if len(batch) == 0 {
		return true
	}
	body := bytes.Join(batch, nil)
	if w.o.Format == FormatLoki {
		body = lokiBody(batch, time.Now())
	}
	count := func(field *uint64) {
		w.mu.Lock()
		*field += uint64(len(batch))
		w.mu.Unlock()
	}
	backoff := w.o.MinBackoff
	for {
		if w.ctx.Err() != nil {
			count(&w.dropped)
			return false
		}
		status, retryAfter, err := w.post(body)
		switch {
		case err == nil && status >= 200 && status < 300:
			count(&w.sent)
			return true
		case err == nil && (status == http.StatusBadRequest || status == http.StatusRequestEntityTooLarge ||
			status == http.StatusUnsupportedMediaType || status == http.StatusUnprocessableEntity):
			// Sending the same again cannot succeed.
			count(&w.dropped)
			w.o.Logger.Warn("audit webhook: the receiver refused a batch; it is dropped (the log on stdout has it)", "status", status, "events", len(batch))
			return true
		}
		if now := time.Now(); now.Sub(w.failLog) >= webhookLogEvery {
			w.failLog = now
			args := []any{"queued", w.pending()}
			if err != nil {
				args = append(args, "err", err.Error())
			} else {
				args = append(args, "status", status)
			}
			w.o.Logger.Warn("audit webhook: delivery fails; retrying", args...)
		}
		w.report()
		wait := backoff/2 + rand.N(backoff/2+1)
		if retryAfter > wait {
			wait = min(retryAfter, w.o.MaxBackoff)
		}
		backoff = min(2*backoff, w.o.MaxBackoff)
		t := time.NewTimer(wait)
		select {
		case <-t.C:
		case <-w.closing:
			// Stopping: no long waits; try again shortly.
			t.Stop()
			select {
			case <-time.After(min(wait, 500*time.Millisecond)):
			case <-w.ctx.Done():
			}
		}
	}
}

// post sends one request. The error never carries the URL, which may hold a
// secret in its path, nor anything the receiver answered.
func (w *Webhook) post(body []byte) (status int, retryAfter time.Duration, err error) {
	ctx, cancel := context.WithTimeout(w.ctx, w.o.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.o.URL, bytes.NewReader(body))
	if err != nil {
		return 0, 0, errors.New("cannot build the request")
	}
	req.Header.Set("Content-Type", "application/x-ndjson")
	if w.o.Format == FormatLoki {
		req.Header.Set("Content-Type", "application/json")
		if w.o.LokiTenant != "" {
			req.Header.Set("X-Scope-OrgID", w.o.LokiTenant)
		}
	}
	req.Header.Set("User-Agent", "k9w-audit")
	if w.o.TokenFile != "" {
		token, err := readToken(w.o.TokenFile)
		if err != nil {
			return 0, 0, fmt.Errorf("token file: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := w.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return 0, 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	if s, perr := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After"))); perr == nil && s > 0 {
		retryAfter = time.Duration(min(s, 3600)) * time.Second
	}
	return resp.StatusCode, retryAfter, nil
}

// report logs how many events were dropped since the last report.
func (w *Webhook) report() {
	w.mu.Lock()
	dropped, reads := w.dropped, w.droppedReads
	w.mu.Unlock()
	if dropped == w.reported && reads == w.reportedReads || time.Since(w.dropLog) < webhookLogEvery {
		return
	}
	w.o.Logger.Warn("audit webhook: events were dropped; the log on stdout has them", "dropped", dropped-w.reported, "dropped_total", dropped,
		"reads_dropped", reads-w.reportedReads, "reads_dropped_total", reads)
	w.reported, w.reportedReads, w.dropLog = dropped, reads, time.Now()
}

// readToken reads a bearer token. Errors do not carry its content.
func readToken(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 8<<10+1))
	if err != nil {
		return "", err
	}
	t := strings.TrimSpace(string(b))
	if t == "" || len(b) > 8<<10 || strings.ContainsFunc(t, func(r rune) bool { return r <= ' ' || r >= 0x7f }) {
		return "", errors.New("it must hold one token of printable characters, at most 8 KiB")
	}
	return t, nil
}
