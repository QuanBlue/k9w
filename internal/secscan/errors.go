package secscan

import "errors"

// ErrNotProbed: the cluster cannot be probed, for example because the credential
// has no services/proxy right.
var ErrNotProbed = errors.New("secscan: this cluster cannot be probed")
