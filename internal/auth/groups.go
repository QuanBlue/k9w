package auth

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// DefaultGroups is the default allowlist (spec 9).
var DefaultGroups = []string{"w9s:viewer", "w9s:editor", "w9s:admin"}

// maxGroupLen bounds a group name.
const maxGroupLen = 128

// GroupPolicy decides which groups may be impersonated. It is checked when a
// user is created and again every time a session becomes an identity, so a
// record edited behind w9s's back still cannot reach a privileged group.
type GroupPolicy struct {
	allowed map[string]bool
}

var errReservedGroup = errors.New("groups starting with \"system:\" can never be used")

// isReserved catches system:masters, system:authenticated,
// system:serviceaccounts, system:serviceaccount:<ns>:<name> and every other
// system: name. The match ignores case: Kubernetes compares case-sensitively,
// so "System:masters" is harmless there, but nobody needs it either.
func isReserved(g string) bool {
	return len(g) >= 7 && strings.EqualFold(g[:7], "system:")
}

func checkGroupName(g string) error {
	if g == "" || len(g) > maxGroupLen {
		return fmt.Errorf("group name must be 1-%d bytes", maxGroupLen)
	}
	for i := 0; i < len(g); i++ {
		if c := g[i]; c <= ' ' || c >= 0x7f || c == ',' {
			return fmt.Errorf("group %q contains a forbidden character", g)
		}
	}
	if isReserved(g) {
		return fmt.Errorf("group %q: %w", g, errReservedGroup)
	}
	return nil
}

// NewGroupPolicy builds a policy from an allowlist; nil or empty means
// DefaultGroups. A system: entry is a configuration error.
func NewGroupPolicy(allowed []string) (*GroupPolicy, error) {
	if len(allowed) == 0 {
		allowed = DefaultGroups
	}
	p := &GroupPolicy{allowed: map[string]bool{}}
	for _, g := range allowed {
		if err := checkGroupName(g); err != nil {
			return nil, fmt.Errorf("auth: allowlist: %w", err)
		}
		p.allowed[g] = true
	}
	return p, nil
}

// Validate accepts groups only if each is allowlisted, not reserved, and
// listed once. An empty list is valid (the user gets no group rights).
func (p *GroupPolicy) Validate(groups []string) error {
	seen := make(map[string]bool, len(groups))
	for _, g := range groups {
		// Checked independently of the allowlist on purpose.
		if err := checkGroupName(g); err != nil {
			return err
		}
		if !p.allowed[g] {
			return fmt.Errorf("group %q is not in the allowlist", g)
		}
		if seen[g] {
			return fmt.Errorf("group %q listed twice", g)
		}
		seen[g] = true
	}
	return nil
}

// Allowed returns the allowlist, sorted.
func (p *GroupPolicy) Allowed() []string {
	out := make([]string, 0, len(p.allowed))
	for g := range p.allowed {
		out = append(out, g)
	}
	slices.Sort(out)
	return out
}
