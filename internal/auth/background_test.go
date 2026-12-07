package auth

import (
	"context"
	"net/http"
	"testing"
	"time"
)

// Requests the page sends on its own, and the WebSocket upgrade, must not keep
// an unattended session alive, neither in the cookie nor for open sockets.
func TestBackgroundRequestsDoNotSlideIdleTimeout(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	b := h.browser()
	b.fullLogin("alice", secret)
	r, _ := http.NewRequest(http.MethodGet, testOrigin+"/api/me", nil)
	r.AddCookie(&http.Cookie{Name: CookieName, Value: b.cookie})
	sess, err := h.svc.Authenticate(r)
	if err != nil {
		t.Fatal(err)
	}
	start := b.cookie

	for range 5 {
		h.clock.Advance(5 * time.Minute)
		if c := b.do(http.MethodGet, "/api/me", "", BackgroundHeader, "1").Result().Cookies(); len(c) != 0 {
			t.Fatalf("background request set a cookie: %v", c)
		}
		if c := b.do(http.MethodGet, "/ws", "").Result().Cookies(); len(c) != 0 {
			t.Fatalf("upgrade set a cookie: %v", c)
		}
	}
	if b.cookie != start {
		t.Fatal("cookie changed")
	}
	// 25 minutes in: still valid. 31 minutes in: ended, despite the reads.
	if _, err := h.svc.Revalidate(context.Background(), sess); err != nil {
		t.Fatalf("before the timeout: %v", err)
	}
	h.clock.Advance(6 * time.Minute)
	if _, err := h.svc.Revalidate(context.Background(), sess); err != ErrUnauthenticated {
		t.Fatalf("socket after idle timeout: %v", err)
	}
	expect(t, b.do(http.MethodGet, "/api/me", "", BackgroundHeader, "1"), 401, "unauthenticated")
	if b.cookie != "" {
		t.Fatal("expired cookie not cleared")
	}
}

// Options.Activity hears the requests that slide the idle timeout, by account
// name, and no others.
func TestActivityCallback(t *testing.T) {
	var got []string
	h := newHarness(t, func(o *Options) { o.Activity = func(u string) { got = append(got, u) } })
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	b := h.browser()
	expect(t, b.do(http.MethodGet, "/api/me", ""), 401, "unauthenticated")
	b.fullLogin("alice", secret)
	got = nil
	b.do(http.MethodGet, "/api/me", "", BackgroundHeader, "1")
	b.do(http.MethodGet, "/ws", "")
	if len(got) != 0 {
		t.Fatalf("not activity: %v", got)
	}
	b.do(http.MethodGet, "/api/me", "")
	if len(got) != 1 || got[0] != "alice" {
		t.Fatalf("activity: %v", got)
	}
}
