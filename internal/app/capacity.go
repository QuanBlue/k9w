package app

import (
	"fmt"

	"github.com/QuanBlue/k9w/internal/diag"
	"github.com/QuanBlue/k9w/internal/store"
)

// capacityWarnings reports to administrators the state Secrets that are near
// the 1 MiB Kubernetes allows, before a write is refused.
func capacityWarnings(usage []store.SecretUsage) []diag.Finding {
	var out []diag.Finding
	for _, u := range usage {
		if float64(u.Bytes) < store.CapacityWarnAt*float64(u.Limit) {
			continue
		}
		out = append(out, diag.Finding{Severity: diag.SevWarn, Kind: "StateAlmostFull",
			Message: fmt.Sprintf("Secret %s is %d%% full (%d of %d bytes); at 100%% changes to it are refused", u.Secret, u.Percent(), u.Bytes, u.Limit)})
	}
	return out
}
