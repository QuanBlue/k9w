package secscan

import (
	"context"
	"testing"
)

func TestProgressReachesTheCallerOfTheScan(t *testing.T) {
	var got []Progress
	ctx := WithProgress(context.Background(), func(p Progress) { got = append(got, p) })
	progress(ctx, PhaseEndpoints, 2, 5)
	progress(context.Background(), PhaseImages, 0, 0) // nobody listens
	if len(got) != 1 || got[0] != (Progress{Phase: PhaseEndpoints, Done: 2, Total: 5}) {
		t.Fatalf("progress: %+v", got)
	}
}
