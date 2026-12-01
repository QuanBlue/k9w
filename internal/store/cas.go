package store

import (
	"context"
	"math/rand/v2"
	"time"
)

// CASAttempts bounds the compare-and-swap loops of the state several replicas
// write at the same time.
const CASAttempts = 12

// CASBackoff waits before try number attempt of such a loop (0, the first,
// does not wait): a little longer each time, with jitter, so that replicas
// writing the same object stop colliding.
func CASBackoff(ctx context.Context, attempt int) error {
	if attempt == 0 {
		return nil
	}
	d := time.Duration(attempt)*5*time.Millisecond + rand.N(time.Duration(attempt)*10*time.Millisecond)
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
