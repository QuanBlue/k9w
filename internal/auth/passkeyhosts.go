package auth

// A passkey is bound to the host name of the external URL it was made at (its
// relying party ID). Changing the host name leaves every stored passkey in place
// but unusable, so k9w says so where an administrator looks: a warning at start,
// in the admin console, and before a change of external-url is saved.

import (
	"context"
	"slices"

	"github.com/QuanBlue/k9w/internal/store"
)

// userPasskeys counts the passkeys of one account.
type userPasskeys struct {
	// here work at this host name; elsewhere were made for another one.
	here, elsewhere, suspect int
}

func (s *Service) passkeyStats(u store.User) userPasskeys {
	var n userPasskeys
	for _, p := range u.Passkeys {
		k, err := openPasskey(s.keys.TOTP, u, p)
		switch {
		case err != nil:
		case !k.Suspect.IsZero():
			n.suspect++
		case k.RPID == s.rp.id:
			n.here++
		default:
			n.elsewhere++
		}
	}
	return n
}

// PasskeyHosts says what a change of host name does, or did, to passkeys.
type PasskeyHosts struct {
	// RPID is the host name passkeys work at now; empty when they cannot be
	// used here at all.
	RPID string `json:"rpId,omitempty"`
	// Here is how many passkeys work now, HereAccounts how many accounts have
	// one: a change of host name stops them all.
	Here         int `json:"here"`
	HereAccounts int `json:"hereAccounts"`
	// HereOnly are the accounts that would be left with recovery codes only.
	HereOnly []string `json:"hereOnly,omitempty"`
	// Orphaned passkeys were made for another host name and cannot be used;
	// Stranded are the accounts that have no other second factor.
	Orphaned int      `json:"orphaned"`
	Stranded []string `json:"stranded,omitempty"`
}

// PasskeyHostStats reads the accounts and counts their passkeys by host name.
func (s *Service) PasskeyHostStats(ctx context.Context) (PasskeyHosts, error) {
	us, err := s.users.List(ctx)
	if err != nil {
		return PasskeyHosts{}, err
	}
	out := PasskeyHosts{RPID: s.rp.id}
	for _, u := range us {
		if u.Disabled {
			continue
		}
		n := s.passkeyStats(u)
		if n.here > 0 {
			out.Here += n.here
			out.HereAccounts++
			if !u.TOTP.Enabled {
				out.HereOnly = append(out.HereOnly, u.Username)
			}
		}
		out.Orphaned += n.elsewhere
		if n.elsewhere > 0 && n.here == 0 && !u.TOTP.Enabled {
			out.Stranded = append(out.Stranded, u.Username)
		}
	}
	slices.Sort(out.HereOnly)
	slices.Sort(out.Stranded)
	return out, nil
}

// WarnOrphanedPasskeys logs the passkeys that the current host name left
// unusable. Call it at start.
func (s *Service) WarnOrphanedPasskeys(ctx context.Context) {
	st, err := s.PasskeyHostStats(ctx)
	if err != nil || st.Orphaned == 0 {
		return
	}
	s.log.Warn("auth: some passkeys were made for another host name than the external URL and cannot be used. Going back to the old host name brings them back; else their owners sign in with a code or recovery code and add new ones, or an admin resets their two-factor",
		"passkeys", st.Orphaned, "accounts_without_other_factor", st.Stranded)
}
