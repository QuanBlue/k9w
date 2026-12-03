package ai

import (
	"testing"
	"time"
)

func TestKeepUsedToday(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	enc := func(d *usageDoc) map[string][]byte {
		d.Version = usageVersion
		raw, err := encodeUsage(d)
		if err != nil {
			t.Fatal(err)
		}
		return map[string][]byte{usageDataKey: raw}
	}
	old := &usageDoc{}
	old.addTokens(dayKey(now), "alice", 3150)
	old.addTokens(dayKey(now), "bob", 900)
	cur := &usageDoc{Cool: map[string]int64{"alice": now.Add(time.Hour).UnixMilli()}}
	cur.addTokens(dayKey(now), "alice", 5250)
	cur.addTokens(dayKey(now), "carol", 7)
	out, err := KeepUsedToday(enc(old), enc(cur), now)
	if err != nil {
		t.Fatal(err)
	}
	d, err := decodeUsage(out[usageDataKey])
	if err != nil {
		t.Fatal(err)
	}
	got := d.Days[dayKey(now)]
	if got["alice"] != 5250 || got["bob"] != 900 || got["carol"] != 7 || d.Cool["alice"] == 0 {
		t.Fatalf("%v %v", got, d.Cool)
	}
}
