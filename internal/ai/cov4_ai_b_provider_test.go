package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/netguard"
)

// c4aibRT is a RoundTripper that never touches the network.
type c4aibRT func(r *http.Request) (*http.Response, error)

func (f c4aibRT) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func c4aibResp(code int, body io.Reader) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(body)}
}

func TestC4AIB_ListModelsDefaultBases(t *testing.T) {
	var urls []string
	hc := &http.Client{Transport: c4aibRT(func(r *http.Request) (*http.Response, error) {
		urls = append(urls, r.URL.String())
		return c4aibResp(200, strings.NewReader(`{"data":[{"id":"m1"}]}`)), nil
	})}
	got, err := ListModels(context.Background(), "anthropic", "", false, "key", hc)
	if err != nil || modelIDs(got) != "m1" {
		t.Fatalf("anthropic: %v %v", got, err)
	}
	got, err = ListModels(context.Background(), "openai", "", false, "", hc)
	if err != nil || modelIDs(got) != "m1" {
		t.Fatalf("openai: %v %v", got, err)
	}
	if len(urls) != 2 || urls[0] != anthropicDefaultBase+"/v1/models?limit=1000" || urls[1] != openAIDefaultBase+"/models" {
		t.Errorf("default bases: %v", urls)
	}
	if got := (&ModelsError{Message: "m"}).Error(); got != "m" {
		t.Errorf("Error: %q", got)
	}
}

func TestC4AIB_ListModelsBadAnswers(t *testing.T) {
	huge := strings.Repeat("a", maxModelsBody+1)
	for name, c := range map[string]struct {
		resp func() (*http.Response, error)
		want string
	}{
		"other client error": {func() (*http.Response, error) { return c4aibResp(418, strings.NewReader("")), nil }, "refused the request (HTTP 418)"},
		"read error": {func() (*http.Response, error) {
			return c4aibResp(200, errReader{errors.New("connection reset")}), nil
		}, "cannot reach the server"},
		"too large": {func() (*http.Response, error) { return c4aibResp(200, strings.NewReader(huge)), nil }, "model list is too large"},
	} {
		hc := &http.Client{Transport: c4aibRT(func(*http.Request) (*http.Response, error) { return c.resp() })}
		_, err := ListModels(context.Background(), TypeOpenAICompatible, "https://llm.example/v1", false, "k", hc)
		var me *ModelsError
		if !errors.As(err, &me) || me.Invalid || !strings.Contains(me.Message, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestC4AIB_ModelsTransportClasses(t *testing.T) {
	ctx := context.Background()
	blocked := &netguard.BlockedError{Addr: netip.MustParseAddr("169.254.169.254"), Reason: "metadata"}
	if got := modelsTransport(ctx, &net.OpError{Op: "dial", Err: blocked}, ""); !strings.Contains(got, "network policy") {
		t.Errorf("blocked: %q", got)
	}
	if got := modelsTransport(ctx, errors.New("x509: certificate signed by unknown authority"), ""); got != "the server's certificate is not trusted" {
		t.Errorf("certificate: %q", got)
	}
}

func TestC4AIB_ListModelsUntrustedCertificate(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	t.Cleanup(srv.Close)
	_, err := ListModels(context.Background(), TypeOpenAICompatible, srv.URL, false, "", &http.Client{})
	var me *ModelsError
	if !errors.As(err, &me) || me.Message != "the server's certificate is not trusted" {
		t.Errorf("%v", err)
	}
}

// ---- openai.go ----

func TestC4AIB_OpenAIBuildBody(t *testing.T) {
	o := NewOpenAI("http://llm", "", nil).(*openAI)
	b, err := o.buildBody(Request{Model: "m", Tools: []ToolDef{{Name: "t", Description: "d"}}})
	if err != nil || !strings.Contains(string(b), `"parameters":{"type":"object"}`) {
		t.Errorf("a tool without a schema gets an empty object schema: %s %v", b, err)
	}
	// An invalid schema cannot be encoded: the call fails before any request.
	_, err = NewOpenAI("http://127.0.0.1:1", "", nil).Complete(context.Background(),
		Request{Model: "m", Tools: []ToolDef{{Name: "t", Schema: json.RawMessage(`{bad`)}}}, nil)
	if err == nil || !strings.Contains(err.Error(), "encode model request") {
		t.Errorf("bad schema: %v", err)
	}
}

func TestC4AIB_OpenAIBadRequestURL(t *testing.T) {
	_, err := NewOpenAI("http://a b", testKey, nil).Complete(context.Background(), simpleRequest(), nil)
	var pe *ProviderError
	if !errors.As(err, &pe) || pe.Code != "bad_request" || strings.Contains(pe.Message, testKey) {
		t.Errorf("%v", err)
	}
}

func TestC4AIB_OpenAIStreamProblems(t *testing.T) {
	for name, c := range map[string]struct {
		datas []string
		code  string
		text  string
	}{
		"event too large": {[]string{strings.Repeat("x", maxSSEEvent+10)}, "protocol", "too large"},
		"not JSON":        {[]string{"not json"}, "protocol", "not JSON"},
		"done at once":    {[]string{"[DONE]"}, "protocol", "ended before it finished"},
	} {
		srv := openAIStream(t, c.datas...)
		_, err := NewOpenAI(srv.URL, testKey, nil).Complete(context.Background(), simpleRequest(), nil)
		var pe *ProviderError
		if !errors.As(err, &pe) || pe.Code != c.code || !strings.Contains(pe.Message, c.text) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestC4AIB_OpenAIStreamErrorKinds(t *testing.T) {
	for _, c := range []struct {
		msg, typ   string
		code, msg2 string
		retry      bool
	}{
		{"busy", "server_error", "overloaded", "busy (server_error)", true},
		{"busy", "overloaded_error", "overloaded", "busy (overloaded_error)", true},
		{"bad field", "invalid_request_error", "bad_request", "bad field (invalid_request_error)", false},
		{"no key " + testKey, "authentication_error", "auth", "no key [redacted] (authentication_error)", false},
		{"nope", "permission_denied", "auth", "nope (permission_denied)", false},
		{"slow down", "rate_limit_exceeded", "rate_limited", "slow down (rate_limit_exceeded)", true},
		{"", "", "protocol", "error in model stream", false},
		{"", "weird", "protocol", "error in model stream", false},
	} {
		pe := openAIStreamError(c.msg, c.typ, testKey)
		if pe.Code != c.code || pe.Message != c.msg2 || pe.Retryable != c.retry {
			t.Errorf("%q/%q: %+v", c.msg, c.typ, pe)
		}
	}
}

// ---- sse.go ----

func TestC4AIB_SSEOneLineFillsTheWholeBudget(t *testing.T) {
	// A single line of exactly the budget passes the line check but not the
	// event size check (the line ending counts too).
	r := newSSEReader(strings.NewReader(strings.Repeat("a", maxSSEEvent) + "\n"))
	if _, _, err := r.Next(); !errors.Is(err, errSSEEventTooLarge) {
		t.Errorf("%v", err)
	}
}

func TestC4AIB_ProviderErrorMapping(t *testing.T) {
	// A network timeout is retryable and says so.
	err := transportError(context.Background(), &net.DNSError{Err: "i/o timeout", IsTimeout: true}, testKey)
	var pe *ProviderError
	if !errors.As(err, &pe) || pe.Code != "timeout" || !pe.Retryable {
		t.Errorf("timeout: %v", err)
	}
	if pe := httpError(http.StatusRequestTimeout, nil, ""); pe.Code != "timeout" || !pe.Retryable || pe.Message != "HTTP 408 Request Timeout" {
		t.Errorf("408: %+v", pe)
	}
	// An error that is neither a string nor an object has no message.
	if msg, typ := parseErrorBody([]byte(`{"error":[1,2]}`)); msg != "" || typ != "" {
		t.Errorf("array error: %q %q", msg, typ)
	}
}
