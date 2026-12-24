package am

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/prometheus/alertmanager/alert"
	"github.com/prometheus/common/model"
)

type fakeSource struct {
	alerts []*alert.Alert
	err    error
	ch     chan string
}

func newFake(err error, as ...*alert.Alert) *fakeSource {
	return &fakeSource{alerts: as, err: err, ch: make(chan string, 4)}
}

func (f *fakeSource) Snapshot(context.Context, string) ([]*alert.Alert, error) {
	return f.alerts, f.err
}
func (f *fakeSource) Changed() <-chan string { return f.ch }

func ext(name, pod string, ends time.Time) *alert.Alert {
	return alert.New(model.Alert{
		Labels:   model.LabelSet{LabelAlertname: model.LabelValue(name), "pod": model.LabelValue(pod)},
		StartsAt: t0, EndsAt: ends,
	}, t0, false)
}

func TestMultiSourceMergesAndKeepsTheLaterEnd(t *testing.T) {
	early, late := t0.Add(time.Minute), t0.Add(time.Hour)
	a1, a2 := ext("A", "one", early), ext("A", "one", late)
	b, c := ext("B", "one", early), ext("C", "two", late)
	m := MultiSource(newFake(nil, a1, b), nil, newFake(nil, a2, c))
	got, err := m.Snapshot(context.Background(), "default")
	if err != nil || len(got) != 3 {
		t.Fatalf("= %d alerts, %v", len(got), err)
	}
	for _, a := range got {
		if a.Fingerprint() == a1.Fingerprint() && !a.EndsAt.Equal(late) {
			t.Fatalf("duplicate kept with end %v, want %v", a.EndsAt, late)
		}
	}
	// On a tie the first source wins.
	x, y := ext("A", "one", late), ext("A", "one", late)
	got, _ = MultiSource(newFake(nil, x), newFake(nil, y)).Snapshot(context.Background(), "default")
	if len(got) != 1 || got[0] != x {
		t.Fatalf("tie: %v", got)
	}
}

func TestMultiSourceErrors(t *testing.T) {
	boom := errors.New("boom")
	a := ext("A", "one", t0.Add(time.Hour))
	got, err := MultiSource(newFake(boom), newFake(nil, a)).Snapshot(context.Background(), "default")
	if err != nil || len(got) != 1 {
		t.Fatalf("one source down: %v, %v", got, err)
	}
	if _, err = MultiSource(newFake(boom), newFake(boom)).Snapshot(context.Background(), "default"); !errors.Is(err, boom) {
		t.Fatalf("all down: %v", err)
	}
	if got, err = MultiSource().Snapshot(context.Background(), "default"); err != nil || len(got) != 0 {
		t.Fatalf("none: %v, %v", got, err)
	}
}

func TestMultiSourceFansInChanges(t *testing.T) {
	f1, f2 := newFake(nil), newFake(nil)
	m := MultiSource(f1, f2)
	ch := m.Changed()
	if m.Changed() != ch {
		t.Fatal("Changed must return the same channel")
	}
	f1.ch <- "prod"
	f2.ch <- "staging"
	seen := map[string]bool{}
	for range 2 {
		select {
		case id := <-ch:
			seen[id] = true
		case <-time.After(5 * time.Second):
			t.Fatalf("only %v arrived", seen)
		}
	}
	if !seen["prod"] || !seen["staging"] {
		t.Fatalf("seen %v", seen)
	}
	close(f1.ch) // a source that closes does not end the others
	f2.ch <- "again"
	select {
	case id := <-ch:
		if id != "again" {
			t.Fatalf("got %q", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("nothing after a source closed")
	}
}

func TestClip(t *testing.T) {
	if got := Clip("héllo", 2); got != "h" {
		t.Fatalf("Clip cut inside a rune: %q", got)
	}
	if got := Clip("abc", 10); got != "abc" {
		t.Fatalf("Clip = %q", got)
	}
}

func TestMultiSourceDropsChangesNobodyReads(t *testing.T) {
	f := &fakeSource{ch: make(chan string)}
	ch := MultiSource(f).Changed()
	// The channel holds 64. An unbuffered send returns once it is taken, so
	// after 66 more sends the 65th has been handled and dropped.
	for range 67 {
		f.ch <- "c"
	}
	close(f.ch)
	if len(ch) != 64 {
		t.Fatalf("buffered %d", len(ch))
	}
}
