package audit

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func writeEvents(t *testing.T, w *File, user string, start time.Time, step time.Duration, n int) {
	t.Helper()
	l := New(w)
	for i := range n {
		l.Record(Event{Time: start.Add(time.Duration(i) * step), User: user, Action: Login, Outcome: Success, Name: fmt.Sprintf("%s-%03d", user, i)})
	}
}

func names(es []Entry) []string {
	var out []string
	for _, e := range es {
		out = append(out, e.Name)
	}
	return out
}

func TestReplicaPath(t *testing.T) {
	for base, want := range map[string]string{
		"/data/audit.jsonl": "/data/audit-k9w-1.jsonl",
		"/data/audit":       "/data/audit-k9w-1",
		"/a.b/log.json":     "/a.b/log-k9w-1.json",
	} {
		if got := ReplicaPath(base, "k9w-1"); got != want {
			t.Errorf("%s: %s, want %s", base, got, want)
		}
	}
}

func TestReadReplicasMergesByTime(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "audit.jsonl")
	start := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	// Two replicas writing in turns, one of them rotating; an old single
	// replica file; files that are not audit files of ours.
	open := func(path string, max int64) *File {
		f, err := openFile(path, max)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
		return f
	}
	a := open(ReplicaPath(base, "k9w-a"), 1<<20)
	b := open(ReplicaPath(base, "k9w-b"), 300)                         // a few lines per file
	writeEvents(t, a, "ann", start, 2*time.Minute, 4)                  // minutes 0 2 4 6
	writeEvents(t, b, "bob", start.Add(time.Minute), 2*time.Minute, 4) // minutes 1 3 5 7
	writeEvents(t, open(base, 1<<20), "old", start.Add(-time.Hour), time.Second, 1)
	for _, junk := range []string{"audit-UPPER.jsonl", "audit-.jsonl", "stats-k9w-a.json", "audit.jsonl.bak"} {
		if err := os.WriteFile(filepath.Join(dir, junk), []byte(`{"time":"2030-01-01T00:00:00Z","name":"junk"}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(ReplicaPath(base, "k9w-b") + ".1"); err != nil {
		t.Fatal("the test wants a rotated file:", err)
	}

	got, more, files, err := ReadReplicas(base, Query{})
	if err != nil || files != 3 {
		t.Fatal(files, err)
	}
	// b keeps only its current and previous file: the newest of both writers
	// must be there, in order.
	n := names(got)
	if !slices.Equal(n[:4], []string{"bob-003", "ann-003", "bob-002", "ann-002"}) || n[len(n)-1] != "old-000" || more {
		t.Fatalf("%v %v", n, more)
	}
	if !slices.IsSortedFunc(got, func(x, y Entry) int { return strings.Compare(y.Time, x.Time) }) {
		t.Fatalf("not newest first: %v", got)
	}

	// Paging by time across the files.
	page, more, _, err := ReadReplicas(base, Query{Limit: 3})
	if err != nil || !more || !slices.Equal(names(page), []string{"bob-003", "ann-003", "bob-002"}) {
		t.Fatalf("%v %v %v", names(page), more, err)
	}
	before, _ := time.Parse(time.RFC3339Nano, page[2].Time)
	page, _, _, err = ReadReplicas(base, Query{Limit: 2, Before: before})
	if err != nil || !slices.Equal(names(page), []string{"ann-002", "bob-001"}) {
		t.Fatalf("%v %v", names(page), err)
	}
	only, more, _, err := ReadReplicas(base, Query{User: "ann"})
	if err != nil || len(only) != 4 || more {
		t.Fatalf("%v %v", names(only), err)
	}
}

func TestReadReplicasEmptyAndMissing(t *testing.T) {
	got, more, files, err := ReadReplicas(filepath.Join(t.TempDir(), "audit.jsonl"), Query{})
	if err != nil || more || files != 0 || len(got) != 0 {
		t.Fatal(got, more, files, err)
	}
	if _, _, _, err := ReadReplicas("/nonexistent-k9w/audit.jsonl", Query{}); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestPruneReplicas(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "audit.jsonl")
	now := time.Now()
	touch := func(p string, age time.Duration) {
		if err := os.WriteFile(p, []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	own := ReplicaPath(base, "me")
	touch(base, 100*24*time.Hour)
	touch(own, 100*24*time.Hour)
	for i := range KeepReplicaFiles + 3 {
		p := ReplicaPath(base, fmt.Sprintf("old-%02d", i))
		touch(p, time.Duration(i+2)*24*time.Hour)
		touch(p+".1", time.Duration(i+3)*24*time.Hour)
	}
	removed, err := PruneReplicas(base, own, now)
	if err != nil || removed != 3 {
		t.Fatal(removed, err)
	}
	for p, want := range map[string]bool{base: true, own: true, ReplicaPath(base, "old-00"): true,
		ReplicaPath(base, "old-29"): true, ReplicaPath(base, "old-30"): false, ReplicaPath(base, "old-32") + ".1": false} {
		_, err := os.Stat(p)
		if (err == nil) != want {
			t.Errorf("%s: exists %v, want %v", filepath.Base(p), err == nil, want)
		}
	}
	// Recent files stay, however many.
	dir = t.TempDir()
	base = filepath.Join(dir, "audit.jsonl")
	for i := range KeepReplicaFiles + 3 {
		touch(ReplicaPath(base, fmt.Sprintf("new-%02d", i)), time.Hour)
	}
	if removed, err := PruneReplicas(base, ReplicaPath(base, "me"), now); err != nil || removed != 0 {
		t.Fatal(removed, err)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestFanoutSurvivesAFailingSink(t *testing.T) {
	var got strings.Builder
	told := 0
	w := Fanout(func(error) { told++ }, failingWriter{}, &got)
	l := New(w)
	l.Record(Event{Action: Login, Outcome: Success})
	l.Record(Event{Action: Logout, Outcome: Success})
	if strings.Count(got.String(), "\n") != 2 || told != 1 {
		t.Fatalf("%q told %d", got.String(), told)
	}
}
