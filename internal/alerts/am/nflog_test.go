package am

import (
	"strings"
	"testing"
	"time"

	pb "github.com/prometheus/alertmanager/nflog/nflogpb"
	"github.com/prometheus/common/model"
)

func newLog(t *testing.T) *Log {
	t.Helper()
	l, err := LoadLog(nil, 5*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestLoadLogRefusesGarbage(t *testing.T) {
	if _, err := LoadLog([]byte{0xff, 0xff, 0xff}, time.Hour); err == nil || !strings.Contains(err.Error(), "notification log cannot be read") {
		t.Fatalf("%v", err)
	}
}

func TestFingerprintKey(t *testing.T) {
	cases := []struct {
		in   string
		want model.Fingerprint
		ok   bool
	}{
		{"s:00000000000000ff", 255, true},
		{"s:", 0, false},
		{"sxff", 0, false},
		{"s:zz", 0, false},
	}
	for _, c := range cases {
		if got, ok := FingerprintKey(c.in); ok != c.ok || (ok && got != c.want) {
			t.Errorf("%q: %d %v", c.in, got, ok)
		}
	}
}

func TestLogResolvedForgetAndSameInstantUpdates(t *testing.T) {
	l := newLog(t)
	r, other := Receiver(DefaultReceiver, "tg"), Receiver(DefaultReceiver, "mm")
	if err := l.Set("g", r, 1, Told{Sent: t0}, t0); err != nil {
		t.Fatal(err)
	}
	// A second write at the same time must still replace the entry.
	if err := l.Set("g", r, 1, Told{Sent: t0, Resolved: true}, t0); err != nil {
		t.Fatal(err)
	}
	if got, ok := l.Get("g", r, 1); !ok || !got.Resolved {
		t.Fatalf("resolved: %+v %v", got, ok)
	}
	es, err := l.Entries()
	if err != nil || len(es) != 1 {
		t.Fatal(es, err)
	}
	if e := es[0].Entry; len(e.FiringAlerts) != 0 || len(e.ResolvedAlerts) != 1 || e.ResolvedAlerts[0] != 1 {
		t.Fatalf("firing %v resolved %v", e.FiringAlerts, e.ResolvedAlerts)
	}
	// A channel without a record is skipped.
	if err := l.Forget("g", []*pb.Receiver{other, r}, 1, t0); err != nil {
		t.Fatal(err)
	}
	if _, ok := l.Get("g", r, 1); ok {
		t.Fatal("still there after Forget")
	}
}

func TestLogSeedKeepsWhatIsKnown(t *testing.T) {
	l := newLog(t)
	r := Receiver(DefaultReceiver, "tg")
	if err := l.Set("g", r, 1, Told{Fails: 2}, t0); err != nil {
		t.Fatal(err)
	}
	if err := l.Seed([]SeedEntry{{"g", r, 1, Told{Fails: 9}}, {"g", r, 2, Told{Sent: t0}}}, t0); err != nil {
		t.Fatal(err)
	}
	if got, _ := l.Get("g", r, 1); got.Fails != 2 {
		t.Errorf("known record overwritten: %+v", got)
	}
	if got, ok := l.Get("g", r, 2); !ok || !got.Sent.Equal(t0) {
		t.Errorf("new record: %+v %v", got, ok)
	}
}

func TestLogSetReportsAReceiverItCannotStore(t *testing.T) {
	l := newLog(t)
	bad := Receiver(DefaultReceiver, "\xff")
	if err := l.Set("g", bad, 1, Told{Sent: t0}, t0); err == nil {
		t.Fatal("invalid UTF-8 was stored")
	}
	if err := l.Seed([]SeedEntry{{"g", bad, 1, Told{}}}, t0); err == nil {
		t.Fatal("seed ignored the error")
	}
	if l.Dirty() {
		t.Fatal("a failed write marked the log dirty")
	}
}

func TestLogErrorsFromAnEntryThatCannotBeWritten(t *testing.T) {
	l := newLog(t)
	r := Receiver(DefaultReceiver, "tg")
	if err := l.Set("g", r, 1, Told{Sent: t0}, t0); err != nil {
		t.Fatal(err)
	}
	// Damage the entry in memory: a data key that is not UTF-8 (and not an alert).
	l.entry("g", r).ReceiverData["\xff"] = &pb.ReceiverDataValue{}
	if err := l.Forget("g", []*pb.Receiver{r}, 1, t0); err == nil {
		t.Error("Forget: no error")
	}
	if err := l.Prune(func(model.Fingerprint) bool { return false }, t0); err == nil {
		t.Error("Prune: no error")
	}
	if err := l.Rewrite(func(*pb.Entry) bool { return true }); err == nil {
		t.Error("Rewrite: no error")
	}
	if _, err := l.Snapshot(); err == nil {
		t.Error("Snapshot: no error")
	}
}

func TestLogRewrite(t *testing.T) {
	l := newLog(t)
	keepR, dropR := Receiver(DefaultReceiver, "keep"), Receiver(DefaultReceiver, "drop")
	for _, r := range []*pb.Receiver{keepR, dropR} {
		if err := l.Set("g", r, 1, Told{Sent: t0}, t0); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := l.Snapshot()
	l, _ = LoadLog(raw, 5*time.Hour)

	if err := l.Rewrite(func(*pb.Entry) bool { return true }); err != nil || l.Dirty() {
		t.Fatalf("nothing dropped: %v, dirty %v", err, l.Dirty())
	}
	if err := l.Rewrite(func(e *pb.Entry) bool { return e.Receiver.Integration == "keep" }); err != nil || !l.Dirty() {
		t.Fatalf("drop: %v, dirty %v", err, l.Dirty())
	}
	if _, ok := l.Get("g", dropR, 1); ok {
		t.Error("dropped entry is still there")
	}
	if _, ok := l.Get("g", keepR, 1); !ok {
		t.Error("kept entry is gone")
	}

	drop := func(change func(*pb.Entry)) error {
		if err := l.Set("h", keepR, 1, Told{Sent: t0}, t0); err != nil {
			t.Fatal(err)
		}
		return l.Rewrite(func(e *pb.Entry) bool {
			if string(e.GroupKey) == "g" {
				return false
			}
			change(e)
			return true
		})
	}
	if err := drop(func(e *pb.Entry) { e.Receiver.Integration = "\xff" }); err == nil {
		t.Error("an entry that cannot be written was accepted")
	}
	if err := drop(func(e *pb.Entry) { e.Receiver = nil }); err == nil {
		t.Error("an entry without a receiver was accepted")
	}
}

func TestLogSetRefusesNoReceiver(t *testing.T) {
	l := newLog(t)
	if err := l.Set("g", nil, 1, Told{Sent: t0}, t0); err == nil || l.Dirty() {
		t.Fatalf("err %v, dirty %v", err, l.Dirty())
	}
}

func TestDecodeEntriesRefusesGarbage(t *testing.T) {
	if es, err := decodeEntries([]byte{0xff, 0xff, 0xff}); err == nil || es != nil {
		t.Fatalf("%v %v", es, err)
	}
}
