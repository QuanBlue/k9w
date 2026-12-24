package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/QuanBlue/k9w/internal/alerts"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestSecurityNoticeAccountLookup(t *testing.T) {
	sw := &switchBackend{}
	e := newEnvDeps(t, "", func(d *Deps) { sw.Backend, d.UsersBackend = d.UsersBackend, sw })
	e.addUser("alice")
	a := alertsAuth{svc: e.app.Auth}
	ctx := context.Background()
	if id, ok, err := a.AccountID(ctx, "alice"); id == "" || !ok || err != nil {
		t.Fatalf("alice: %q %v %v", id, ok, err)
	}
	// No such account is an answer, a store that is away is an error.
	if id, ok, err := a.AccountID(ctx, "nobody"); id != "" || ok || err != nil {
		t.Fatalf("nobody: %q %v %v", id, ok, err)
	}
	sw.down.Store(true)
	if _, ok, err := a.AccountID(ctx, "alice"); ok || !errors.Is(err, auth.ErrUnavailable) {
		t.Fatalf("store away: %v %v", ok, err)
	}
}

func TestSecurityNoticeNeedsAUser(t *testing.T) {
	if user, _, ok := accountNoticeFromAudit(audit.Event{Action: audit.PasswordChange, Outcome: audit.Success}); ok {
		t.Fatalf("a notice for %q", user)
	}
}

func TestSecurityNoticeSwitchRefusals(t *testing.T) {
	sw := &switchBackend{}
	e := newEnvDeps(t, "", func(d *Deps) { sw.Backend, d.UsersBackend = d.UsersBackend, sw })
	e.addUser("alice")
	c := e.client()
	c.enroll("alice")
	rec := &audit.Recorder{}
	s := &telegramAPI{
		alerts: e.app.alerts, svc: e.app.Auth, audit: rec, now: e.clock.Now, log: slog.New(slog.DiscardHandler),
		noticeSwitchLimit: newNetLimiter(1, time.Minute),
	}
	call := func(cookie bool) resp {
		r := httptest.NewRequest(http.MethodPut, e.origin+"/api/auth/telegram/notices", strings.NewReader(`{"security":true}`))
		r.Header.Set("Origin", e.origin)
		r.Header.Set("Content-Type", "application/json")
		if cookie {
			r.AddCookie(&http.Cookie{Name: e.cookieName(), Value: c.cookie})
			r.Header.Set(auth.CSRFHeader, c.csrf)
		}
		w := httptest.NewRecorder()
		s.handleNotices(w, r)
		return resp{w.Code, w.Body.Bytes(), w.Header()}
	}
	expect(t, call(false), 401, "unauthenticated")

	// The account cannot be read after the session was accepted.
	sw.down.Store(true)
	expect(t, call(true), 503, "auth_unavailable")
	sw.down.Store(false)

	r := call(true)
	expect(t, r, 429, "rate_limited")
	if r.header.Get("Retry-After") != "60" {
		t.Fatalf("Retry-After %q", r.header.Get("Retry-After"))
	}
	if ev := rec.Events(); len(ev) != 0 {
		t.Fatalf("%+v", ev)
	}
}

func TestSecurityNoticeEmptyBodyOnly(t *testing.T) {
	s := &telegramAPI{}
	for name, c := range map[string]struct {
		body   io.Reader
		status int
		code   string
	}{
		"read error": {iotest.ErrReader(errors.New("cut")), 400, "bad_request"},
		"too large":  {strings.NewReader(strings.Repeat(" ", 4<<10+1)), 413, "body_too_large"},
		"two values": {strings.NewReader(`{} {}`), 400, "bad_request"},
	} {
		r := httptest.NewRequest(http.MethodPost, "/x", c.body)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		if s.decodeEmptyJSON(w, r) {
			t.Errorf("%s: accepted", name)
			continue
		}
		if got := (resp{w.Code, w.Body.Bytes(), w.Header()}); got.status != c.status || got.code() != c.code {
			t.Errorf("%s: %d %s", name, got.status, got.body)
		}
	}
}

func TestSecurityNoticeTestAnswersAPairingStoreThatIsAway(t *testing.T) {
	sw := &switchBackend{Backend: store.NewMemoryBackend()}
	e := newEnvDeps(t, "", func(d *Deps) { d.AlertsBackend = sw })
	e.addUser("alice")
	c := e.client()
	c.enroll("alice")
	rec := &audit.Recorder{}
	s := &telegramAPI{
		alerts: e.app.alerts, svc: e.app.Auth, audit: rec, now: e.clock.Now, log: slog.New(slog.DiscardHandler),
		noticeTestLimit: newNetLimiter(3, time.Minute),
	}
	sw.down.Store(true)
	r := httptest.NewRequest(http.MethodPost, e.origin+"/api/auth/telegram/notices/test", nil)
	r.Header.Set("Origin", e.origin)
	r.Header.Set(auth.CSRFHeader, c.csrf)
	r.AddCookie(&http.Cookie{Name: e.cookieName(), Value: c.cookie})
	w := httptest.NewRecorder()
	s.handleNoticesTest(w, r)
	expect(t, resp{w.Code, w.Body.Bytes(), w.Header()}, 503, "unavailable")
	if ev := rec.Events(); len(ev) != 0 {
		t.Fatalf("nothing was sent, yet: %+v", ev)
	}
	if got := s.noticeErr(alerts.ErrNotPaired); got.Code != "not_paired" {
		t.Fatalf("%+v", got)
	}
}
