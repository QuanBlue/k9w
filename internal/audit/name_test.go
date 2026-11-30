package audit

import (
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
)

// An audit name is whatever kube.ValidName accepts, plus the empty name.
func TestCleanObjectNameAgreesWithValidName(t *testing.T) {
	for _, s := range []string{"", ".", "..", "a", "a b", "a/b", "a%2f", `a\b`, "system:node", "...", ".hidden", "a\x00b", "a\x7f"} {
		want := s == "" || kube.ValidName(s)
		if got := cleanObjectName(s) != invalid; got != want {
			t.Errorf("%q: audit accepts %v, ValidName says %v", s, got, want)
		}
	}
}
