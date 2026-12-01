package stats

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReplicasAddUp(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 5, 1, 12, 30, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	open := func(replica string) *Collector {
		c, err := NewReplica(dir, replica, clock, nil)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	// A file of the time before there were replicas, two replicas, junk.
	old := open("")
	old.Tool("get")
	a, b := open("k9w-a"), open("k9w-b")
	a.Tool("get")
	a.Turn(TurnRec{User: "ann", Model: "p/m", Ask: true, In: 10, Out: 1, Outcome: OutDone})
	b.Turn(TurnRec{User: "ann", Model: "p/m", Ask: true, In: 5, Out: 2, Outcome: OutDone})
	a.Sample(3)
	b.Sample(4)
	for _, c := range []*Collector{old, a, b} {
		if err := c.Flush(); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{"stats-broken.json": "{", "stats-null.json": `{"version":1,"hours":[null]}`, "notes.json": "x"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []*Collector{a, b} {
		res, err := c.Snapshot("24h", nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		tot := res.Totals
		if tot.Turns != 2 || tot.Questions != 2 || tot.TokensIn != 15 || tot.TokensOut != 3 || tot.ToolCalls != 2 || tot.Sessions != 7 {
			t.Fatalf("%+v", tot)
		}
		if len(res.Top.Users) != 1 || res.Top.Users[0].TokensIn != 15 || !res.Persisted {
			t.Fatalf("%+v %v", res.Top.Users, res.Persisted)
		}
	}
	// A query does not change the numbers a replica writes.
	if err := a.Flush(); err != nil {
		t.Fatal(err)
	}
	d, ok := readDoc(filepath.Join(dir, "stats-k9w-a.json"))
	if !ok || len(d.Hours) != 1 || d.Hours[0].SessMax != 3 || d.Hours[0].Pairs[0].In != 10 {
		t.Fatalf("%+v %v", d, ok)
	}
	// A restarted replica continues from its own file; a plain collector (local
	// mode) reads only its own.
	if res, _ := open("k9w-a").Snapshot("24h", nil, 0); res.Totals.Turns != 2 {
		t.Fatalf("%+v", res.Totals)
	}
	local, err := New(dir, clock, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res, _ := local.Snapshot("24h", nil, 0); res.Totals.Turns != 0 || res.Totals.ToolCalls != 1 {
		t.Fatalf("%+v", res.Totals)
	}
}

func TestOldReplicaFilesAreRemoved(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	for name, age := range map[string]time.Duration{"stats-old.json": Retention + time.Hour, "stats-new.json": time.Hour, "stats-me.json": Retention + time.Hour, "other.json": Retention + time.Hour} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(`{"version":1}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := NewReplica(dir, "me", nil, nil); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"stats-old.json": false, "stats-new.json": true, "stats-me.json": true, "other.json": true} {
		_, err := os.Stat(filepath.Join(dir, name))
		if (err == nil) != want {
			t.Errorf("%s: %v", name, err)
		}
	}
}
