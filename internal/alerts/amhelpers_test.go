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
	raw, err := readRaw(t.Context(), s.amStore(), clusterKey(cluster, keyNflog))
	if err != nil {
		t.Fatal(err)
	}
	l, err := am.LoadLog(raw, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	eng := am.NewEngine(s.amConfigFor(t.Context(), cluster, st).cfg)
	a := alertOf(o, st, s.now(), time.Hour)
	for _, r := range eng.Routes(a.Labels) {
		if told, ok := l.Get(r.GroupKey, am.Receiver(r.Opts.Receiver, channel), builtinFP(o, st)); ok {
			return told, true
		}
	}
	return am.Told{}, false
}
