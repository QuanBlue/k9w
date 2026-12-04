package auth

import (
	"errors"
	"fmt"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/roles"
	"slices"
	"strings"
	"sync/atomic"
)

// DefaultGroups is the default allowlist (spec 9).
var DefaultGroups = []string{"k9w:viewer", "k9w:editor", roles.SuperAdmin}

// maxGroupLen bounds a group name.
const maxGroupLen = 128

// GroupPolicy decides which groups may be impersonated. It is checked when a
// user is created and again every time a session becomes an identity, so a
// record edited behind k9w's back still cannot reach a privileged group.
//
// The allowlist can be replaced while the server runs (Set): it is shared with
// the Kubernetes client factory, so both see a change at once.
type GroupPolicy struct {
	allowed atomic.Pointer[map[string]bool]
}

var errReservedGroup = errors.New("groups starting with \"system:\" or \"kubeadm:\" can never be used")

// isReserved catches system:masters, system:authenticated,
// system:serviceaccounts, system:serviceaccount:<ns>:<name> and every other
// system: name, and kubeadm:cluster-admins (cluster-admin on kubeadm 1.29 and
// later) with the rest of kubeadm:. The match ignores case: Kubernetes compares
// case-sensitively, so "System:masters" is harmless there, but nobody needs it.
func isReserved(g string) bool { return kube.ReservedGroup(g) }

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
	if g == roles.ClusterAdmin {
		return fmt.Errorf("group %q is reserved: k9w impersonates it for the cluster admins of an access table", g)
	}
	if roles.Legacy(g) {
		return fmt.Errorf("group %q is the name of an older release: use %s, or a cluster-admin row in a cluster's access table", g, roles.SuperAdmin)
	}
	if strings.HasPrefix(g, "k9w:ns:") {
		return fmt.Errorf("group %q: the prefix \"k9w:ns:\" is reserved for the per-namespace roles of a cluster's access table", g)
	}
	return nil
}

// NewGroupPolicy builds a policy from an allowlist; nil or empty means
// DefaultGroups. A system: entry is a configuration error.
func NewGroupPolicy(allowed []string) (*GroupPolicy, error) {
	if len(allowed) == 0 {
		allowed = DefaultGroups
	}
	p := &GroupPolicy{}
	if err := p.Set(allowed); err != nil {
		return nil, err
	}
	return p, nil
}

// Set replaces the allowlist, atomically. An empty list or a bad name is an
// error and leaves the allowlist unchanged. The names of older releases are
// migrated first (roles.MigrateGroups).
func (p *GroupPolicy) Set(groups []string) error {
	groups, _ = roles.MigrateGroups(groups)
	if len(groups) == 0 {
		return errors.New("auth: allowlist: empty")
	}
	m := make(map[string]bool, len(groups))
	for _, g := range groups {
		if err := checkGroupName(g); err != nil {
			return fmt.Errorf("auth: allowlist: %w", err)
		}
		m[g] = true
	}
	p.allowed.Store(&m)
	return nil
}

// Validate accepts groups only if each is allowlisted, not reserved, and
// listed once. An empty list is valid (the user gets no group rights).
func (p *GroupPolicy) Validate(groups []string) error {
	allowed := *p.allowed.Load()
	seen := make(map[string]bool, len(groups))
	for _, g := range groups {
		// Checked independently of the allowlist on purpose.
		if err := checkGroupName(g); err != nil {
			return err
		}
		if !allowed[g] {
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
	allowed := *p.allowed.Load()
	out := make([]string, 0, len(allowed))
	for g := range allowed {
		out = append(out, g)
	}
	slices.Sort(out)
	return out
}
