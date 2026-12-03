package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/QuanBlue/k9w/internal/netguard"
)

// maxSSEEvent caps one server-sent event. A model API never sends anything
// close to this in one event, so a larger one means a broken or hostile server.
const maxSSEEvent = 1 << 20

// maxErrorBody is how much of a failed HTTP response is read for its message.
const maxErrorBody = 64 << 10

// errSSEEventTooLarge is returned by sseReader.Next when one event passes
// maxSSEEvent bytes.
var errSSEEventTooLarge = errors.New("server-sent event larger than 1 MiB")

// sseReader reads Server-Sent Events from a stream: lines of "field: value",
// events ended by a blank line, ":" comment lines ignored.
type sseReader struct {
	br *bufio.Reader
}

// newSSEReader wraps r.
func newSSEReader(r io.Reader) *sseReader {
	return &sseReader{br: bufio.NewReaderSize(r, 32<<10)}
}

// readLine returns the next line without its line ending (LF or CRLF). budget
// is how many more bytes the current event may take; a longer line gives
// errSSEEventTooLarge. At the end of the stream a last line without a line
// ending is returned with a nil error, and the next call gives io.EOF.
func (s *sseReader) readLine(budget int) (string, error) {
	var buf []byte
	for {
		part, err := s.br.ReadSlice('\n')
		buf = append(buf, part...)
		if len(buf) > budget+2 {
			return "", errSSEEventTooLarge
		}
		switch {
		case err == nil:
			return strings.TrimRight(string(buf), "\r\n"), nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF):
			if len(buf) == 0 {
				return "", io.EOF
			}
			return strings.TrimRight(string(buf), "\r\n"), nil
		default:
			return "", err
		}
	}
}

// Next returns the next event: its name ("" when the server sent none) and its
// data, with the lines of a multi-line data field joined by "\n". An event with
// no data field is skipped. At the end of the stream it returns io.EOF; a final
// event not followed by a blank line is still delivered first.
func (s *sseReader) Next() (event, data string, err error) {
	var (
		name  string
		lines []string
		size  int
	)
	for {
		line, err := s.readLine(maxSSEEvent - size)
		if err != nil {
			if errors.Is(err, io.EOF) && len(lines) > 0 {
				return name, strings.Join(lines, "\n"), nil
			}
			return "", "", err
		}
		size += len(line) + 1
		if size > maxSSEEvent {
			return "", "", errSSEEventTooLarge
		}
		if line == "" {
			if len(lines) > 0 {
				return name, strings.Join(lines, "\n"), nil
			}
			name = ""
			continue
		}
		if line[0] == ':' {
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			name = value
		case "data":
			lines = append(lines, value)
		}
	}
}

// ---- helpers shared by both provider adapters ----

// sseIdleTimeout is how long a stream may stay silent before the call is
// abandoned. A variable so tests can shorten it.
var sseIdleTimeout = 120 * time.Second

// noRedirects returns a copy of hc that never follows a redirect: the request
// carries the API key, and a provider has no reason to send it elsewhere.
func noRedirects(hc *http.Client) *http.Client {
	c := *hc
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}

// redirectError is what a 3xx answer from a provider becomes.
func redirectError(status int) *ProviderError {
	return &ProviderError{Code: "protocol", Status: status, Message: "the provider answered with a redirect"}
}

// idleBody wraps a response body: when a Read stays blocked longer than d, it
// calls cancel (which aborts the request and so unblocks the Read) and records
// that it did. The timer runs only while a Read is waiting, and Close stops it.
type idleBody struct {
	rc    io.ReadCloser
	d     time.Duration
	timer *time.Timer
	fired atomic.Bool
}

func newIdleBody(rc io.ReadCloser, d time.Duration, cancel context.CancelFunc) *idleBody {
	b := &idleBody{rc: rc, d: d}
	b.timer = time.AfterFunc(d, func() { b.fired.Store(true); cancel() })
	b.timer.Stop()
	return b
}

func (b *idleBody) Read(p []byte) (int, error) {
	b.timer.Reset(b.d)
	n, err := b.rc.Read(p)
	b.timer.Stop()
	return n, err
}

func (b *idleBody) Close() error {
	b.timer.Stop()
	return b.rc.Close()
}

// idleError is the error of a stream that went silent.
func idleError() *ProviderError {
	return &ProviderError{Code: "timeout", Message: "the provider stopped sending data", Retryable: true}
}

// DefaultNetPolicy is the address policy of the model providers when the
// application gives none: link-local and cloud metadata addresses are refused
// (always), loopback and private ranges are allowed (a self-hosted model server
// on localhost or the LAN is the common case).
func DefaultNetPolicy() *netguard.Policy {
	return &netguard.Policy{AllowLoopback: true, AllowFlag: "--ai-allow-cidrs", DenyFlag: "--ai-deny-cidrs"}
}

// GuardedClient is the HTTP client of every model provider call (chat, model
// lists, checks): bounded dial, TLS handshake and wait for response headers,
// but no overall timeout, because a model stream can run for minutes. The
// caller's context ends a stream. Every connection goes through the address
// policy p (nil: DefaultNetPolicy), on the address that is dialed.
//
// The proxy of the environment (HTTPS_PROXY, NO_PROXY) is honoured, because
// some deployments reach the providers only through one. The dialer then checks
// the address of the proxy, and the destination is checked before the proxy is
// asked to connect to it (netguard.Policy.GuardProxy).
func GuardedClient(p *netguard.Policy) *http.Client {
	if p == nil {
		p = DefaultNetPolicy()
	}
	return noRedirects(&http.Client{Transport: &http.Transport{
		Proxy:                 p.GuardProxy(http.ProxyFromEnvironment),
		DialContext:           dialWithin(p.DialContext, aiDialTimeout),
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 120 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		ForceAttemptHTTP2:     true,
	}})
}

// aiDialTimeout bounds connecting to a provider, all its addresses together. An
// unreachable one fails the turn in about half a minute (three tries) instead
// of leaving the person with a spinner. The wait for the answer stays long: a
// local model server may take minutes to load a model.
const aiDialTimeout = 10 * time.Second

func dialWithin(dial func(context.Context, string, string) (net.Conn, error), d time.Duration) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		ctx, cancel := context.WithTimeout(ctx, d)
		defer cancel()
		return dial(ctx, network, addr)
	}
}

// newStreamClient is the client used when the caller gives none.
func newStreamClient() *http.Client { return GuardedClient(nil) }

// redact removes the API key from s.
func redact(s, key string) string {
	if key == "" {
		return s
	}
	return strings.ReplaceAll(s, key, "[redacted]")
}

// transportError turns an error from http.Client.Do or a stream read into the
// error Complete returns: the context's error when the context ended, else a
// ProviderError.
func transportError(ctx context.Context, err error, key string) error {
	if cerr := ctx.Err(); cerr != nil {
		return fmt.Errorf("model request: %w", cerr)
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return &ProviderError{Code: "timeout", Message: redact(err.Error(), key), Retryable: true}
	}
	return &ProviderError{Code: "network", Message: redact(err.Error(), key), Retryable: true}
}

// httpError maps a non-2xx response to a ProviderError. body is the start of
// the response body; both Anthropic ({"error":{"type","message"}}) and OpenAI
// ({"error":{"message","type","code"}}, or {"error":"text"} on some local
// servers) shapes are understood.
func httpError(status int, body []byte, key string) *ProviderError {
	pe := &ProviderError{Status: status}
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		pe.Code = "auth"
	case status == http.StatusNotFound:
		pe.Code = "not_found"
	case status == http.StatusRequestTimeout:
		pe.Code, pe.Retryable = "timeout", true
	case status == http.StatusTooManyRequests:
		pe.Code, pe.Retryable = "rate_limited", true
	case status >= 500:
		pe.Code, pe.Retryable = "overloaded", true
	default:
		pe.Code = "bad_request"
	}
	msg, typ := parseErrorBody(body)
	switch {
	case msg == "":
		msg = fmt.Sprintf("HTTP %d %s", status, http.StatusText(status))
	case typ != "":
		msg = fmt.Sprintf("%s (%s)", msg, typ)
	}
	pe.Message = redact(msg, key)
	return pe
}

// parseErrorBody extracts message and type from an API error body; both are
// empty when the body is not the usual JSON.
func parseErrorBody(body []byte) (msg, typ string) {
	var env struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(bytes.TrimSpace(body), &env) != nil || len(env.Error) == 0 {
		return "", ""
	}
	var text string
	if json.Unmarshal(env.Error, &text) == nil {
		return text, ""
	}
	var obj struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	}
	if json.Unmarshal(env.Error, &obj) != nil {
		return "", ""
	}
	return obj.Message, obj.Type
}
