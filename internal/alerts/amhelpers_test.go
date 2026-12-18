package alerts

import (
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/alerts/am"
)

// storedTold reads what the stored notification log of cluster records for
// o on channel. ok is false when the log has no record.
func storedTold(t *testing.T, s *Service, cluster string, o *Open, channel string) (am.Told, bool) {
	t.Helper()
	st := DefaultSettings()
	raw, err := readRaw(t.Context(), s.o.Backend, clusterKey(cluster, keyNflog))
	if err != nil {
		t.Fatal(err)
	}
	l, err := am.LoadLog(raw, logRetention(st))
	if err != nil {
		t.Fatal(err)
	}
	eng, err := am.NewEngine(am.DefaultConfig(s.amTiming(st)), s.log)
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	a := alertOf(o, st, s.now(), time.Hour)
	for _, gk := range eng.GroupKeys(a.Labels) {
		if told, ok := l.Get(gk, am.Receiver(am.DefaultReceiver, channel), builtinFP(o, st)); ok {
			return told, true
		}
	}
	return am.Told{}, false
}
