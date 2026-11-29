package clusters

import "github.com/QuanBlue/k9w/internal/netguard"

// The address policy of remote clusters is the shared one of internal/netguard
// (the model providers of internal/ai use it too); see its documentation for
// the rules. These aliases keep the names the cluster code and its tests use.
type (
	// NetPolicy decides which addresses k9w may connect to on behalf of a remote
	// cluster (SSRF protection, docs/security.md).
	NetPolicy = netguard.Policy
	// Resolver is the part of *net.Resolver the policy uses.
	Resolver = netguard.Resolver
	// BlockedError says which address was refused and why.
	BlockedError = netguard.BlockedError
)

// ErrBlocked is the error of a refused address. Compare with errors.Is.
var ErrBlocked = netguard.ErrBlocked

// IsBlocked reports whether err comes from the network policy.
func IsBlocked(err error) bool { return netguard.IsBlocked(err) }
