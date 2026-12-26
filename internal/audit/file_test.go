package audit

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestFileRotates(t *testing.T) {
	p := filepath.Join(t.TempDir(), "audit.jsonl")
	f, err := openFile(p, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	l := New(f)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range 10 {
		l.Record(Event{Time: base.Add(time.Duration(i) * time.Second), User: "alice", Action: Login, Outcome: Success})
	}
	st, err := os.Stat(p)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("stat %v mode %v", err, st)
	}
	if _, err := os.Stat(p + ".1"); err != nil {
		t.Fatalf("no rotated file: %v", err)
	}
	// Rotation keeps only one predecessor, so the oldest events may be gone,
	// but what remains is complete and newest first.
	got, _, err := Read(p, Query{})
	if err != nil || len(got) == 0 {
		t.Fatalf("read: %v %v", got, err)
	}
	if got[0].Time != base.Add(9*time.Second).Format(time.RFC3339Nano) {
		t.Fatalf("newest = %s", got[0].Time)
	}
	for i := 1; i < len(got); i++ {
		if got[i].Time >= got[i-1].Time {
			t.Fatalf("not newest first: %v", got)
		}
	}
}

func TestFileConcurrent(t *testing.T) {
	p := filepath.Join(t.TempDir(), "audit.jsonl")
	f, err := OpenFile(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	l := New(f)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				l.Record(Event{User: "bob", Action: Logout, Outcome: Success})
			}
		}()
	}
	wg.Wait()
	got, more, err := Read(p, Query{Limit: 1000})
	if err != nil || len(got) != 400 || more {
		t.Fatalf("got %d more=%v err=%v", len(got), more, err)
	}
}

func TestReadFilters(t *testing.T) {
	p := filepath.Join(t.TempDir(), "audit.jsonl")
	f, err := OpenFile(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	l := New(f)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range 5 {
		l.Record(Event{Time: base.Add(time.Duration(i) * time.Minute), User: "alice", Action: Login, Outcome: Success})
	}
	l.Record(Event{Time: base.Add(10 * time.Minute), User: "bob", Action: ObjectDelete, Resource: "v1/pods", Namespace: "Prod", Name: "web-1", Outcome: Denied})

	check := func(q Query, want int, more bool) []Entry {
		t.Helper()
		got, m, err := Read(p, q)
		if err != nil || len(got) != want || m != more {
			t.Fatalf("%+v: got %d more=%v err=%v, want %d more=%v", q, len(got), m, err, want, more)
		}
		return got
	}
	check(Query{}, 6, false)
	check(Query{Limit: 2}, 2, true)
	check(Query{User: "alice"}, 5, false)
	check(Query{Action: "delete"}, 1, false)
	check(Query{Outcome: "denied"}, 1, false)
	check(Query{Q: "PROD"}, 1, false)
	check(Query{Q: "nomatch"}, 0, false)
	// Paging: strictly older than the last event of the first page.
	first := check(Query{Limit: 3}, 3, true)
	bt, _ := time.Parse(time.RFC3339Nano, first[2].Time)
	rest := check(Query{Before: bt}, 3, false)
	if rest[0].Time >= first[2].Time {
		t.Fatalf("page overlap: %v %v", rest[0], first[2])
	}
	// Missing files and a partial last line are fine.
	if got, _, err := Read(filepath.Join(t.TempDir(), "none"), Query{}); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	_, _ = fmt.Fprint(f, `{"time":"2026`)
	check(Query{}, 6, false)
}

func TestActions(t *testing.T) {
	a := Actions()
	if len(a) < 30 || a[0] != "login" {
		t.Fatalf("%v", a)
	}
	for _, action := range []string{"security_read", "security_scan", "security_accept", "security_unaccept", "security_switch"} {
		if !slices.Contains(a, action) {
			t.Errorf("missing audit filter %q", action)
		}
	}
}

// A cluster admin's query keeps the events of its clusters: an action's
// cluster= note, or a change of the cluster itself; nothing else.
func TestQueryClusters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	lines := []string{
		`{"time":"2026-12-04T10:00:00Z","user":"ann","action":"scale","resource":"apps/v1/deployments","namespace":"dev","name":"web","outcome":"success","detail":"cluster=prod"}`,
		`{"time":"2026-12-04T10:01:00Z","user":"ann","action":"scale","resource":"apps/v1/deployments","namespace":"dev","name":"web","outcome":"success","detail":"cluster=default"}`,
		`{"time":"2026-12-04T10:02:00Z","user":"root","action":"cluster_update","resource":"clusters","name":"prod","outcome":"success"}`,
		`{"time":"2026-12-04T10:03:00Z","user":"ann","action":"login","resource":"","outcome":"success"}`,
		`{"time":"2026-12-04T10:04:00Z","user":"pat","action":"user_add","resource":"users","name":"bob","outcome":"success","detail":"cluster=prod"}`,
		`{"time":"2026-12-04T10:05:00Z","user":"ann","action":"scale","resource":"apps/v1/deployments","name":"x","outcome":"success","detail":"cluster=production"}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, _, err := Read(path, Query{Clusters: []string{"prod"}})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range got {
		names = append(names, e.Action+":"+EntryCluster(e))
	}
	if strings.Join(names, ",") != "user_add:prod,cluster_update:prod,scale:prod" {
		t.Fatalf("%v", names)
	}
	if got, _, _ := Read(path, Query{Clusters: []string{}}); len(got) != 0 {
		t.Fatalf("an empty scope reads %d events", len(got))
	}
	if got, _, _ := Read(path, Query{}); len(got) != len(lines) {
		t.Fatalf("no scope reads %d events", len(got))
	}
}
