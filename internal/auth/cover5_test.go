package auth

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"testing"
	"time"
)

func TestBadSessionsAndNoteBadSession(t *testing.T) {
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	var b badSessions

	// First time sees cookie -> true; within badSessionQuiet -> false.
	if !b.first("tok-1", now) {
		t.Fatal("first call should return true")
	}
	if b.first("tok-1", now.Add(time.Second)) {
		t.Fatal("repeat within quiet window should return false")
	}
	// After quiet window -> true again.
	if !b.first("tok-1", now.Add(badSessionQuiet)) {
		t.Fatal("after quiet window should return true")
	}
	// Overflow maxBadSessions resets the map.
	for i := range maxBadSessions + 2 {
		if !b.first("tok-overflow-"+strconv.Itoa(i), now) {
			t.Fatalf("overflow item %d returned false", i)
		}
	}

	// noteBadSession: no cookie -> ignored; bad cookie -> reported once within quiet window.
	var noted []string
	s := &Service{
		cookieName: "k9w_session",
		now:        func() time.Time { return now },
		badSession: func(user string, ip netip.Addr) { noted = append(noted, user+":"+ip.String()) },
	}
	rNoCookie := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	rNoCookie.RemoteAddr = "192.0.2.10:1234"
	s.noteBadSession(rNoCookie, "")
	if len(noted) != 0 {
		t.Fatalf("no cookie noted: %v", noted)
	}

	rBad := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	rBad.RemoteAddr = "192.0.2.10:1234"
	rBad.AddCookie(&http.Cookie{Name: "k9w_session", Value: "forged"})
	s.noteBadSession(rBad, "alice")
	s.noteBadSession(rBad, "alice") // suppressed by quiet window
	if len(noted) != 1 || noted[0] != "alice:192.0.2.10" {
		t.Fatalf("noted = %v, want [alice:192.0.2.10]", noted)
	}
}
