package auth

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// The way out of the sign-in waits (D2 of assessment 1): `k9w user unlock`,
// the unlock button of the admin console, and passwd and reset-2fa, which
// clear them too. Waits also end by themselves (30 minutes at most per pair or
// device, an hour for the cap of a name).

// clearDelays forgets the waits of name after a change that proves the owner
// (a new password, a 2FA reset). A failure is logged: the waits end by
// themselves.
func (s *Service) clearDelays(ctx context.Context, name string) {
	if err := s.guard.unlock(ctx, strings.ToLower(name)); err != nil {
		s.log.Warn("auth: clearing the sign-in waits of an account", "user", name, "err", err)
	}
}

// Unlock forgets the sign-in waits of a name, on every replica.
func (s *Service) Unlock(ctx context.Context, name string) error {
	return s.guard.unlock(ctx, strings.ToLower(name))
}

// ClearSignInDelays forgets the sign-in waits of name in the logins store b,
// for `k9w user unlock` (and passwd, reset-2fa) outside the server. csrfKey
// is the CSRF key of the installation (store.Keys.CSRF), from which the keys
// of the document derive. It reports whether there was anything to forget. A
// running server reads the change within a second or two.
func ClearSignInDelays(ctx context.Context, b store.Backend, csrfKey []byte, name string) (bool, error) {
	g := newLoginGuard(b, RateLimits{}.withDefaults(), csrfKey, -1, time.Now, slog.New(slog.DiscardHandler))
	nk := g.nameKey(strings.ToLower(name))
	found := false
	_, err := g.commit(ctx, []func(*loginState){func(s *loginState) { found = s.unlock(nk) || found }})
	return found, err
}

// SignInDelay is an account that must wait before signing in, in some way.
type SignInDelay struct {
	Username string `json:"username"`
	// Until is when the last wait of a pair or device of the account ends.
	Until time.Time `json:"until,omitzero"`
	// Addresses and Devices count the waiting pairs (devices that are not
	// known, per address) and known devices.
	Addresses int `json:"addresses"`
	Devices   int `json:"devices"`
	// OverCap: the failures per hour reached the cap, so every device that is
	// not known waits (until CapUntil).
	OverCap  bool      `json:"overCap"`
	CapUntil time.Time `json:"capUntil,omitzero"`
	// Failures since the account's last successful sign-in.
	Failures int `json:"failures"`
}

// SignInStatus is what the admin console shows about the sign-in limits.
type SignInStatus struct {
	Delayed []SignInDelay `json:"delayed"`
	// UnknownNames counts names that are not accounts with a wait.
	UnknownNames   int             `json:"unknownNames"`
	Cap            int             `json:"cap"`
	CapPer         string          `json:"capPer"`
	UntrustedProxy *UntrustedProxy `json:"untrustedProxy,omitempty"`
	// Passkeys is what the host name means for the stored passkeys.
	Passkeys *PasskeyHosts `json:"passkeys,omitempty"`
}

// SignInStatus returns the accounts that wait now, the names over their cap in
// the last hour included.
func (s *Service) SignInStatus(ctx context.Context) (SignInStatus, error) {
	out := SignInStatus{Delayed: []SignInDelay{}, Cap: s.limits.NameCap, CapPer: s.limits.NameCapPer.String(), UntrustedProxy: s.UntrustedProxyWarning()}
	st, err := s.guard.snapshot()
	if err != nil {
		return out, err
	}
	us, err := s.users.List(ctx)
	if err != nil {
		return out, err
	}
	now := s.now()
	byKey := map[string]*SignInDelay{}
	for _, u := range us {
		byKey[s.guard.nameKey(strings.ToLower(u.Username))] = &SignInDelay{Username: u.Username}
	}
	unknown := map[string]bool{}
	note := func(m map[string]*waitRec, device bool) {
		for _, r := range m {
			until := st.until(r, now)
			if !now.Before(until) {
				continue
			}
			d := byKey[r.Name]
			if d == nil {
				unknown[r.Name] = true
				continue
			}
			if device {
				d.Devices++
			} else {
				d.Addresses++
			}
			if until.After(d.Until) {
				d.Until = until
			}
		}
	}
	note(st.pairs, false)
	note(st.devices, true)
	for k, n := range st.names {
		over := st.overCap(st.level(n, now))
		d := byKey[k]
		if d == nil {
			if over {
				unknown[k] = true
			}
			continue
		}
		d.Failures = n.Since
		if over || n.Capped != 0 {
			d.OverCap = over
			if w := st.capWait(k, 0, now); w > 0 {
				d.CapUntil = now.Add(w)
			}
		}
	}
	for _, d := range byKey {
		if d.Addresses > 0 || d.Devices > 0 || d.OverCap || !d.CapUntil.IsZero() {
			out.Delayed = append(out.Delayed, *d)
		}
	}
	slices.SortFunc(out.Delayed, func(a, b SignInDelay) int { return strings.Compare(a.Username, b.Username) })
	out.UnknownNames = len(unknown)
	return out, nil
}

// Warning is a problem of the sign-in that administrators should see (the
// cluster diagnostic, the Users view).
type Warning struct {
	Kind    string
	Message string
}

// SignInWarnings returns the untrusted proxy and the accounts over their cap.
func (s *Service) SignInWarnings(ctx context.Context) []Warning {
	var out []Warning
	if p := s.UntrustedProxyWarning(); p != nil {
		out = append(out, Warning{Kind: "UntrustedProxy", Message: fmt.Sprintf(
			"requests from %s carry X-Forwarded-For or Forwarded, but it is not in --trusted-proxies: every client behind it shares one address. Set trustedProxies to the proxy's addresses; until then the sign-in limit per address is relaxed for it", p.Peer)})
	}
	if h, err := s.PasskeyHostStats(ctx); err == nil && h.Orphaned > 0 {
		msg := fmt.Sprintf("%d passkeys were made for another host name than the external URL and cannot be used", h.Orphaned)
		if len(h.Stranded) > 0 {
			msg += "; these accounts have no other second factor besides recovery codes: " + strings.Join(h.Stranded, ", ")
		}
		out = append(out, Warning{Kind: "PasskeyHostName", Message: msg + ". Go back to the old host name, or have the owners add new passkeys (an admin can reset their two-factor)"})
	}
	st, err := s.SignInStatus(ctx)
	if err != nil {
		return out
	}
	var capped []string
	for _, d := range st.Delayed {
		if d.OverCap {
			capped = append(capped, d.Username)
		}
	}
	if len(capped) > 0 {
		out = append(out, Warning{Kind: "SignInCap", Message: fmt.Sprintf(
			"more than %d failed sign-ins per %s on %s: new devices must wait, known devices still sign in. Someone may be guessing passwords; see the login audit lines", st.Cap, st.CapPer, strings.Join(capped, ", "))})
	}
	return out
}

func (s *Service) adminSignIn(w http.ResponseWriter, r *http.Request, _ Session) error {
	st, err := s.SignInStatus(r.Context())
	if err != nil {
		s.log.Error("admin: reading the sign-in limits", "err", err)
		return ErrUnavailable
	}
	if hosts, err := s.PasskeyHostStats(r.Context()); err == nil && hosts.Here+hosts.Orphaned > 0 {
		st.Passkeys = &hosts
	}
	writeJSON(w, http.StatusOK, st)
	return nil
}
