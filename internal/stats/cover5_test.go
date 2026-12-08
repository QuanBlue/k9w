package stats

import (
	"fmt"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
)

func TestStatsCover5(t *testing.T) {
	t.Run("capped folds Use", func(t *testing.T) {
		n := names{users: map[string]struct{}{"alice": {}}}
		b := &Bucket{
			T:   3600,
			Use: map[string]Use{"alice": {S: 120, N: 2}},
		}
		out := n.capped(b)
		if got := out.Use["alice"]; got != (Use{S: 120, N: 2}) {
			t.Fatalf("Use[alice] = %+v", got)
		}
	})

	t.Run("document shrink drops Recent then SecRecent", func(t *testing.T) {
		d := &document{
			Recent:    map[string][]span{"alice": {{100, 200}}},
			SecRecent: map[string]map[int64]int{"probe 1.2.3.4": {10: 1}},
			SecMarked: map[string]int64{"probe 1.2.3.4": 10},
		}
		if !d.shrink() || d.Recent != nil || d.SecRecent == nil {
			t.Fatalf("first shrink: Recent=%v SecRecent=%v", d.Recent, d.SecRecent)
		}
		if !d.shrink() || d.SecRecent != nil || d.SecMarked != nil {
			t.Fatalf("second shrink: SecRecent=%v SecMarked=%v", d.SecRecent, d.SecMarked)
		}
	})

	t.Run("nil Collector SetAlert and SuspectedAttack ignored", func(t *testing.T) {
		var nilC *Collector
		nilC.SetAlert(func(Alert) {})

		now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
		c, err := New("", func() time.Time { return now }, nil)
		if err != nil {
			t.Fatal(err)
		}
		c.Record(audit.Event{Action: audit.SuspectedAttack, User: "alice", Outcome: audit.Denied})
		if len(c.hours) != 0 {
			t.Fatalf("SuspectedAttack should not create a bucket, got %d", len(c.hours))
		}
	})

	t.Run("trackLocked prunes beyond secKeepMin", func(t *testing.T) {
		now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
		c, err := New("", func() time.Time { return now }, nil)
		if err != nil {
			t.Fatal(err)
		}
		for i := range secKeepMin + 3 {
			now = time.Date(2026, 12, 8, 10, i, 0, 0, time.UTC)
			c.Security(SecForbidden, "alice", "192.0.2.1")
		}
		m := c.sec[classOver+" alice"]
		if len(m) > secKeepMin {
			t.Fatalf("len(m) = %d, want <= %d", len(m), secKeepMin)
		}
	})

	t.Run("flagName ignores empty name", func(t *testing.T) {
		var m map[string]int
		flagName(&m, "", 5)
		if m != nil {
			t.Fatalf("m = %v, want nil", m)
		}
	})

	t.Run("accountSecurity skips unknown/empty and caps at maxSecSubjects", func(t *testing.T) {
		now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
		minNow := now.Unix() / 60
		d := &document{SecRecent: map[string]map[int64]int{}}
		for i := range maxSecSubjects {
			d.SecRecent[fmt.Sprintf("%s 10.0.%d.%d", classProbe, i/256, i%256)] = map[int64]int{minNow: 1}
		}
		b := &batch{
			sec: map[string]map[int64]int{
				"unknown x":                 {minNow: 1},
				classProbe + " empty":       {},
				classProbe + " 192.0.2.250": {minNow: 1},
			},
		}
		hours := map[int64]*Bucket{}
		alerts := d.accountSecurity(b, hours, now)
		if len(alerts) != 0 {
			t.Fatalf("alerts = %v", alerts)
		}
		if _, ok := d.SecRecent[classProbe+" 192.0.2.250"]; ok {
			t.Fatal("subject added past maxSecSubjects")
		}
	})

	t.Run("addUse zero, unwrittenUse pending, pruneRecent maxSpans", func(t *testing.T) {
		b := &Bucket{}
		b.addUse("alice", Use{})
		if b.Use != nil {
			t.Fatalf("zero Use mutated bucket: %v", b.Use)
		}

		now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
		c, err := New("", func() time.Time { return now }, nil)
		if err != nil {
			t.Fatal(err)
		}
		c.pending = &batch{
			seq: 5,
			use: map[string][]span{"alice": {{now.Unix() - 60, now.Unix()}}},
		}
		got := c.unwrittenUse(0)
		if len(got) == 0 {
			t.Fatal("expected unwrittenUse to include pending stretches")
		}

		spans := make([]span, maxSpans+5)
		base := now.Unix() - 10
		for i := range spans {
			spans[i] = span{base + int64(i), base + int64(i) + 1}
		}
		recent := map[string][]span{"alice": spans}
		pruneRecent(recent, now)
		if len(recent["alice"]) != maxSpans {
			t.Fatalf("len(recent) = %d, want %d", len(recent["alice"]), maxSpans)
		}
	})
}
