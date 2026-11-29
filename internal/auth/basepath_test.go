package auth

import (
	"net/http"
	"strings"
	"testing"
)

func TestCookieFor(t *testing.T) {
	for _, tt := range []struct {
		base, name, path string
		ok               bool
	}{
		{"", CookieName, "/", true},
		{"/k9w", SubPathCookieName, "/k9w", true},
		{"/a/k9w", SubPathCookieName, "/a/k9w", true},
		{"/", "", "", false},
		{"k9w", "", "", false},
		{"/k9w/", "", "", false},
		{"/a//k9w", "", "", false},
		{"/a/../k9w", "", "", false},
		{"/a/k9w/..", "", "", false},
		{"/k9w;Domain=evil", "", "", false},
		{"/k9w,x", "", "", false},
		{"/w 9s", "", "", false},
		{"/k9w%2f", "", "", false},
	} {
		name, path, err := CookieFor(tt.base)
		if (err == nil) != tt.ok || name != tt.name || path != tt.path {
			t.Errorf("CookieFor(%q) = %q %q %v", tt.base, name, path, err)
		}
	}
}

// setCookie returns the Set-Cookie line for name, or "".
func setCookieLine(h http.Header, name string) string {
	for _, v := range h.Values("Set-Cookie") {
		if strings.HasPrefix(v, name+"=") {
			return v
		}
	}
	return ""
}

func TestSessionCookieAttributes(t *testing.T) {
	for _, tt := range []struct {
		base, name, other, path string
	}{
		{"", CookieName, SubPathCookieName, "Path=/"},
		{"/a/k9w", SubPathCookieName, CookieName, "Path=/a/k9w"},
	} {
		t.Run(tt.name+tt.base, func(t *testing.T) {
			h := newHarness(t, func(o *Options) { o.BasePath = tt.base; o.TOTPOptional = true })
			h.addUser("alice", []string{"k9w:viewer"}, false)
			b := h.browser()
			rr := b.login("alice", testPassword)
			if rr.Code != http.StatusOK {
				t.Fatalf("login %d %s", rr.Code, rr.Body)
			}
			line := setCookieLine(rr.Header(), tt.name)
			if line == "" || setCookieLine(rr.Header(), tt.other) != "" {
				t.Fatalf("Set-Cookie %v", rr.Header().Values("Set-Cookie"))
			}
			attrs := strings.Split(line, "; ")[1:]
			want := map[string]bool{tt.path: true, "HttpOnly": true, "Secure": true, "SameSite=Strict": true}
			for _, a := range attrs {
				if strings.HasPrefix(a, "Max-Age=") {
					continue
				}
				if !want[a] {
					t.Fatalf("unexpected attribute %q in %q", a, line)
				}
				delete(want, a)
			}
			if len(want) != 0 || strings.Contains(strings.ToLower(line), "domain") {
				t.Fatalf("missing %v in %q", want, line)
			}
			if rr, _ := b.me(); rr.Code != http.StatusOK {
				t.Fatalf("me %d", rr.Code)
			}

			// Logout clears the same name and path.
			rr = b.post("/api/auth/logout", "{}")
			if rr.Code/100 != 2 {
				t.Fatalf("logout %d %s", rr.Code, rr.Body)
			}
			line = setCookieLine(rr.Header(), tt.name)
			if !strings.Contains(line, "; "+tt.path+";") && !strings.HasSuffix(line, "; "+tt.path) || !strings.Contains(line, "Max-Age=0") {
				t.Fatalf("logout Set-Cookie %q", line)
			}
		})
	}
}

// A cookie sealed for one base path does not open under another, even with
// the same keys (two instances sharing a key store).
func TestCookieBoundToBasePath(t *testing.T) {
	a := newHarness(t, func(o *Options) { o.BasePath = "/a/k9w"; o.TOTPOptional = true })
	a.addUser("alice", []string{"k9w:viewer"}, false)
	ba := a.browser()
	ba.fullLogin("alice", "")

	m, err := New(Options{Users: a.users, Keys: a.keys, ExternalOrigin: testOrigin, BasePath: "/m/k9w", TOTPOptional: true, Now: a.clock.Now, PasswordParams: testParams})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.codec.open(ba.cookie); err == nil {
		t.Fatal("cookie of /a/k9w opened under /m/k9w")
	}
	root, err := New(Options{Users: a.users, Keys: a.keys, ExternalOrigin: testOrigin, TOTPOptional: true, Now: a.clock.Now, PasswordParams: testParams})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := root.codec.open(ba.cookie); err == nil {
		t.Fatal("cookie of /a/k9w opened at the root")
	}
	if _, err := a.svc.codec.open(ba.cookie); err != nil {
		t.Fatal("cookie does not open in its own instance")
	}
}
