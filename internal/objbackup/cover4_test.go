package objbackup

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// A state that cannot be encoded (a year past 9999) is not saved: the error
// comes back and the stored entry stays as it was.
func TestUpdateEncodeError(t *testing.T) {
	b := store.NewMemoryBackend()
	ctx := context.Background()
	if _, err := update(ctx, b, func(s *State) error { s.Attempts = 1; return nil }); err != nil {
		t.Fatal(err)
	}
	_, err := update(ctx, b, func(s *State) error {
		s.Done = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "year") {
		t.Fatalf("err = %v", err)
	}
	snap, err := b.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if s := decodeState(snap.Data); s.Attempts != 1 || !s.Done.IsZero() {
		t.Fatalf("stored %+v", s)
	}
}
