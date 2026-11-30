package audit

import (
	"fmt"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var ringT0 = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// fill writes n events through a Logger into every writer, event i at ringT0+i s.
func fill(t *testing.T, n int, ws ...interface{ Write([]byte) (int, error) }) {
	t.Helper()
	for i := 0; i < n; i++ {
		for _, w := range ws {
			l := &Logger{w: w, now: time.Now}
			user := "alice"
			if i%2 == 1 {
				user = "bob"
			}
			l.Record(Event{Time: ringT0.Add(time.Duration(i) * time.Second), User: user, SourceIP: netip.MustParseAddr("10.0.0.1"),
				Action: Login, Resource: "users", Name: fmt.Sprintf("n%d", i), Outcome: Success})
		}
	}
}

func TestRingKeepsTheNewestAndDropsTheOldest(t *testing.T) {
	r := NewRing(3, ringT0)
	fill(t, 5, r)
	got, more := r.Query(Query{})
	if more || len(got) != 3 {
		t.Fatalf("got %d more=%v", len(got), more)
	}
	for i, want := range []string{"n4", "n3", "n2"} {
		if got[i].Name != want {
			t.Fatalf("row %d is %s, want %s (newest first)", i, got[i].Name, want)
		}
	}
	if !r.Since().Equal(ringT0) {
		t.Fatalf("since %v", r.Since())
	}
}

func TestRingDefaultCapacity(t *testing.T) {
	r := NewRing(0, ringT0)
	fill(t, RingSize+10, r)
	got, more := r.Query(Query{Limit: 1000})
	if !more || len(got) != 1000 || got[0].Name != fmt.Sprintf("n%d", RingSize+9) {
		t.Fatalf("got %d more=%v first=%s", len(got), more, got[0].Name)
	}
}

func TestRingIgnoresJunkAndSplitsLines(t *testing.T) {
	r := NewRing(10, ringT0)
	if n, err := r.Write([]byte("not json\n\n")); n != 10 || err != nil {
		t.Fatalf("%d %v", n, err)
	}
	fill(t, 2, r)
	if got, _ := r.Query(Query{}); len(got) != 2 {
		t.Fatalf("got %d", len(got))
	}
	two := `{"time":"2026-01-02T03:04:05Z","user":"a","action":"login","outcome":"success"}` + "\n" +
		`{"time":"2026-01-02T03:04:06Z","user":"b","action":"logout","outcome":"success"}` + "\n"
	_, _ = r.Write([]byte(two))
	if got, _ := r.Query(Query{}); len(got) != 4 || got[0].User != "b" {
		t.Fatalf("got %+v", got)
	}
}

// The Ring answers a Query like Read answers it over the same lines.
func TestRingQueryMatchesRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	f, err := OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r := NewRing(100, ringT0)
	fill(t, 20, f, r)

	queries := []Query{
		{},
		{Limit: 5},
		{User: "bob"},
		{User: "bob", Limit: 3},
		{Action: "login", Outcome: "success", Limit: 7},
		{Outcome: "failure"},
		{Q: "N1", Limit: 4},
		{Q: "10.0.0"},
		{Before: ringT0.Add(10 * time.Second)},
		{Before: ringT0.Add(10 * time.Second), User: "alice", Limit: 2},
	}
	for _, q := range queries {
		want, wantMore, err := Read(path, q)
		if err != nil {
			t.Fatal(err)
		}
		got, more := r.Query(q)
		if more != wantMore || fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("query %+v:\n ring %v more=%v\n file %v more=%v", q, got, more, want, wantMore)
		}
	}
}

// What the Logger refuses to write never reaches the Ring either.
func TestRingHoldsOnlySanitisedFields(t *testing.T) {
	r := NewRing(10, ringT0)
	l := &Logger{w: r, now: time.Now}
	l.Record(Event{Time: ringT0, User: "alice\nbob", Action: Login, Resource: "users", Outcome: Failure, Detail: strings.Repeat("x", 500)})
	got, _ := r.Query(Query{})
	if len(got) != 1 || got[0].User != invalid || got[0].Detail != invalid {
		t.Fatalf("%+v", got)
	}
}
