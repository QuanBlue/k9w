package alerts

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// A server that keeps the old 4000-character post size refuses a longer
// answer with 400: Send posts it in 4000-character parts and keeps that size,
// and Edit refuses an answer over it so the caller sends it instead.
func TestMMSendSplitsWhenServerKeepsSmallPostSize(t *testing.T) {
	ctx := t.Context()
	fm := newFakeMM(t)
	var sizes []int
	fm.onREST = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v4/posts" {
			return false
		}
		b, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(b))
		var body struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(b, &body)
		n := utf8.RuneCountInString(body.Message)
		sizes = append(sizes, n)
		if n > mmSafePostChars {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"id":"model.post.is_valid.msg.app_error","message":"Invalid message","status_code":400}`))
			return true
		}
		return false
	}
	gate := newMMTokenGate(mmGateLimits{ReqsPerMin: 600, Burst: 100, PostsPerMin: 100, Now: time.Now})
	c, err := newMMClient(fm.URL, "", testMMToken, fm.Client(), gate)
	if err != nil {
		t.Fatal(err)
	}
	m := &mmMessenger{c: c, botUserID: testMMBotID}
	long := strings.Repeat("secret line with `/secret ns/name`\n", 300) // ~10 500 characters
	if _, err := m.Send(ctx, testMMChanID, long, "", nil); err != nil {
		t.Fatalf("Send: %v (sizes %v)", err, sizes)
	}
	if c.limit() != mmSafePostChars {
		t.Fatalf("limit after a refusal = %d, want %d", c.limit(), mmSafePostChars)
	}
	for _, n := range sizes[1:] {
		if n > mmSafePostChars {
			t.Fatalf("posted a part of %d characters after the refusal: %v", n, sizes)
		}
	}
	if err := m.Edit(ctx, testMMChanID, "post1", long, nil); err == nil {
		t.Fatal("Edit of an answer over the learnt size must fail so the caller sends it")
	}
}
