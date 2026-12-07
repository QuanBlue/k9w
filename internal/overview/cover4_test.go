package overview

import (
	"slices"
	"testing"
	"time"
)

func TestCountPodUnknownPhase(t *testing.T) {
	var pc PodCounts
	for _, phase := range []string{"Unknown", ""} {
		var p podJSON
		p.Status.Phase = phase
		countPod(&pc, p)
	}
	if pc.Total != 2 || pc.Unknown != 2 || pc.Running+pc.Pending+pc.Failed+pc.Succeeded+pc.CrashLoop != 0 {
		t.Fatalf("counts %+v", pc)
	}
}

func TestWarningTimelineSkipsAndClamps(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	ev := func(typ string, at time.Time) eventJSON {
		var e eventJSON
		e.Type, e.LastTimestamp = typ, at
		return e
	}
	got, _ := warningTimeline([]eventJSON{
		ev("Normal", now),                       // not a warning
		ev("Warning", time.Time{}),              // no time
		ev("Warning", now.Add(time.Minute)),     // in the future (clock skew): the newest slot
		ev("", now.Add(-EventWindow-time.Hour)), // older than the window
		ev("", now.Add(-EventWindow)),           // the oldest slot
	}, now)
	want := make([]int, Buckets)
	want[Buckets-1] = 1
	want[0] = 1
	if !slices.Equal(got, want) {
		t.Fatalf("timeline %v, want %v", got, want)
	}
}
