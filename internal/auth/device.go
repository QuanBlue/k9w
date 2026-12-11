package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// The known-device cookie (D2, docs/security.md "Known devices"). A browser
// that completed a full sign-in, password and second factor, gets a cookie
// sealed with the session key (k9w-keys, so every replica opens it and it
// survives a restart) that names the account and a random device ID. Sign-in
// attempts that carry it for the typed name skip the limits per name and per
// address and have their own (ratelimit.go): someone who only knows the name
// cannot make the owner wait. The cookie is bound to the account's ID and
// session epoch, so a password change, a 2FA reset, "log out everywhere", an
// admin's revoke or disable and a group change all revoke it; the next full
// sign-in issues a new one. It authenticates nothing by itself.

const (
	// DeviceCookieName is the cookie at the root; under a base path it is
	// SubPathDeviceCookieName with the base path.
	DeviceCookieName        = "__Host-k9w-device"
	SubPathDeviceCookieName = "__Secure-k9w-device"
	// DeviceLife is how long a known device stays known without a sign-in.
	DeviceLife = 90 * 24 * time.Hour
	// maxDevices is how many accounts one browser remembers.
	maxDeviceEntries = 4
	deviceVersion    = 1
)

// deviceRandRead fills the device ID and the nonce of the cookie; a variable
// for the tests.
var deviceRandRead = rand.Read

// deviceMarshal encodes the entries of the cookie; a variable for the tests.
var deviceMarshal = json.Marshal

// deviceEntry is one account known on this browser.
type deviceEntry struct {
	User  string `json:"u"`
	UID   string `json:"uid"`
	Epoch uint64 `json:"e"`
	// ID is random per account and browser: the key of its limit.
	ID     string `json:"d"`
	Issued int64  `json:"iat"`
}

type devicePayload struct {
	V       int           `json:"v"`
	Entries []deviceEntry `json:"es"`
}

func (s *Service) deviceCookieName() string {
	if s.cookiePath == "/" {
		return DeviceCookieName
	}
	return SubPathDeviceCookieName
}

func (s *Service) deviceAAD() []byte {
	return []byte(s.deviceCookieName() + "\x00device-v1\x00" + s.cookiePath)
}

// readDevices returns the entries of the request's device cookie that have not
// expired; none when it is missing or does not open.
func (s *Service) readDevices(r *http.Request, now time.Time) []deviceEntry {
	c, err := r.Cookie(s.deviceCookieName())
	if err != nil || len(c.Value) > maxCookieLength {
		return nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil || len(raw) < 1 || raw[0] != cookieVersion {
		return nil
	}
	raw = raw[1:]
	for _, a := range s.codec.aeads {
		if len(raw) < a.NonceSize()+a.Overhead() {
			return nil
		}
		pt, err := a.Open(nil, raw[:a.NonceSize()], raw[a.NonceSize():], s.deviceAAD())
		if err != nil {
			continue
		}
		var p devicePayload
		if json.Unmarshal(pt, &p) != nil || p.V != deviceVersion {
			return nil
		}
		return slices.DeleteFunc(p.Entries, func(e deviceEntry) bool {
			iat := time.Unix(e.Issued, 0)
			return e.ID == "" || e.User == "" || now.Sub(iat) >= DeviceLife || iat.After(now.Add(clockSkew))
		})
	}
	return nil
}

// knownDevice returns the device ID of the request for the account name, or
// "" when the browser is not known for it (no cookie, another account, or the
// cookie was revoked).
func (s *Service) knownDevice(ctx context.Context, r *http.Request, name string, now time.Time) string {
	for _, e := range s.readDevices(r, now) {
		if e.User != name {
			continue
		}
		u, err := s.cachedUser(ctx, name, now)
		if err != nil || u.Disabled || u.ID != e.UID || u.SessionEpoch != e.Epoch {
			return ""
		}
		return e.ID
	}
	return ""
}

// hasKnownDevice reports whether the request already carries an unexpired
// known-device cookie matching u's username, ID and session epoch.
func (s *Service) hasKnownDevice(r *http.Request, u store.User, now time.Time) bool {
	for _, e := range s.readDevices(r, now) {
		if e.User == u.Username && e.UID == u.ID && e.Epoch == u.SessionEpoch {
			return true
		}
	}
	return false
}

// rememberDevice issues or renews the device cookie after a full sign-in of u.
// A browser keeps its device ID for an account while the entry is valid, so
// the limit of the device follows it.
func (s *Service) rememberDevice(w http.ResponseWriter, r *http.Request, u store.User, now time.Time) {
	entries := s.readDevices(r, now)
	id := ""
	entries = slices.DeleteFunc(entries, func(e deviceEntry) bool {
		if e.User != u.Username {
			return false
		}
		if e.UID == u.ID && e.Epoch == u.SessionEpoch {
			id = e.ID
		}
		return true
	})
	if id == "" {
		b := make([]byte, 16)
		if _, err := deviceRandRead(b); err != nil {
			s.log.Error("auth: making a device ID", "err", err)
			return
		}
		id = base64.RawURLEncoding.EncodeToString(b)
	}
	entries = append(entries, deviceEntry{User: u.Username, UID: u.ID, Epoch: u.SessionEpoch, ID: id, Issued: now.Unix()})
	if over := len(entries) - maxDeviceEntries; over > 0 {
		entries = entries[over:]
	}
	pt, err := deviceMarshal(devicePayload{V: deviceVersion, Entries: entries})
	if err != nil {
		return
	}
	a := s.codec.aeads[0]
	out := make([]byte, 1+a.NonceSize(), 1+a.NonceSize()+len(pt)+a.Overhead())
	out[0] = cookieVersion
	if _, err := deviceRandRead(out[1:]); err != nil {
		return
	}
	out = a.Seal(out, out[1:1+a.NonceSize()], pt, s.deviceAAD())
	name := s.deviceCookieName()
	h := w.Header()
	vals := h.Values("Set-Cookie")
	h.Del("Set-Cookie")
	for _, v := range vals {
		if !strings.HasPrefix(v, name+"=") {
			h.Add("Set-Cookie", v)
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: base64.RawURLEncoding.EncodeToString(out), Path: s.cookiePath,
		MaxAge: int(DeviceLife / time.Second), Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
}
