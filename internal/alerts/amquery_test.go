package alerts

import (
	"context"
	"errors"
	"testing"

	"github.com/QuanBlue/k9w/internal/alerts/am"
)

func TestGroupsInvalidReceiverReturnsErrInvalid(t *testing.T) {
	e := newEnv(t, nil)
	_, err := e.s.Groups(context.Background(), primaryID, am.AlertFilter{
		Active: true, Silenced: true, Inhibited: true, Unprocessed: true,
		Receiver: "(",
	})
	if !errors.Is(err, am.ErrInvalid) {
		t.Fatalf("Groups with invalid receiver regex: err = %v, want am.ErrInvalid", err)
	}
}
