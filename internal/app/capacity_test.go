package app

import (
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/store"
)

func TestCapacityWarnings(t *testing.T) {
	got := capacityWarnings([]store.SecretUsage{
		{Secret: "k9w-users", Bytes: 900 << 10, Limit: store.SecretLimit},
		{Secret: "k9w-clusters", Bytes: 100, Limit: store.SecretLimit},
	})
	if len(got) != 1 || got[0].Kind != "StateAlmostFull" || !strings.Contains(got[0].Message, "k9w-users is 87% full") {
		t.Fatalf("%+v", got)
	}
}
