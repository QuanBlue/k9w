package store

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
)

// SecretLimit is the largest data a Kubernetes Secret holds, all values
// together.
const SecretLimit = 1 << 20

// CapacityWarnAt is the share of SecretLimit from which a state Secret is
// reported to the administrators.
const CapacityWarnAt = 0.8

// ErrFull: the state Secret cannot hold the write. It is matched with
// errors.Is; the concrete error is a *FullError.
var ErrFull = errors.New("store: the state Secret is full")

// FullError is a write the API server refused because the Secret would pass
// SecretLimit.
type FullError struct{ Secret string }

func (e *FullError) Error() string {
	return fmt.Sprintf("store: secret %s is full (a Secret holds %d bytes at most)", e.Secret, SecretLimit)
}

// Is makes errors.Is(err, ErrFull) true.
func (e *FullError) Is(target error) bool { return target == ErrFull }

// SecretUsage is how much of a state Secret was used the last time this
// process read or wrote it.
type SecretUsage struct {
	Secret string `json:"secret"`
	Bytes  int    `json:"bytes"`
	Limit  int    `json:"limit"`
}

// Percent is the share of the limit in use, rounded down.
func (u SecretUsage) Percent() int { return u.Bytes * 100 / max(u.Limit, 1) }

var usage sync.Map // secret namespace/name -> SecretUsage

func noteUsage(namespace, name string, data map[string][]byte) {
	n := 0
	for _, v := range data {
		n += len(v)
	}
	usage.Store(namespace+"/"+name, SecretUsage{Secret: name, Bytes: n, Limit: SecretLimit})
}

// Usage lists the state Secrets this process has seen, fullest first. The
// conversation, history and event shards are left out: they drop their oldest entries
// themselves. Local mode keeps files, which have no such limit.
func Usage() []SecretUsage {
	var out []SecretUsage
	usage.Range(func(_, v any) bool {
		if u := v.(SecretUsage); !strings.HasPrefix(u.Secret, ConvSecretPrefix) && !strings.HasPrefix(u.Secret, HistorySecretPrefix) &&
			!strings.HasPrefix(u.Secret, EventsSecretPrefix) {
			out = append(out, u)
		}
		return true
	})
	slices.SortFunc(out, func(a, b SecretUsage) int {
		return cmp.Or(cmp.Compare(b.Bytes, a.Bytes), cmp.Compare(a.Secret, b.Secret))
	})
	return out
}
