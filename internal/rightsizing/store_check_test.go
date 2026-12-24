package rightsizing

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/promcache"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestCheckAndForSecretTellDamageFromANewerVersion(t *testing.T) {
	good := []byte(`{"version":1,"series":{}}`)
	newer := []byte(`{"version":99}`)
	for _, c := range []struct {
		name string
		raw  []byte
		ok   bool
		is   error
	}{
		{"good", good, true, nil},
		{"newer", newer, false, store.ErrNewerSchema},
		{"damaged", []byte("junk"), false, nil},
	} {
		check := Check(map[string][]byte{DataKey: c.raw})
		out, err := ForSecret(c.raw)
		for _, err := range []error{check, err} {
			if (err == nil) != c.ok || c.is != nil && !errors.Is(err, c.is) {
				t.Errorf("%s: %v", c.name, err)
			}
		}
		if c.ok && len(out) == 0 {
			t.Errorf("%s: nothing to store", c.name)
		}
	}
	if err := Check(nil); err != nil {
		t.Error(err)
	}
}

// A caller that goes away does not wait for the shared query, and an engine
// paused meanwhile still keeps the answer.
func TestSharedQueryOutlivesItsCallerAndAPause(t *testing.T) {
	e := New(Options{})
	release := make(chan struct{})
	q := func(context.Context, string) ([]promcache.Sample, error) {
		<-release
		return nil, errors.New("down")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := e.fromProm(ctx, "s", q, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	e.promMu.Lock()
	call := e.promCalls[promCacheKey{"s", time.Hour}]
	e.promMu.Unlock()
	e.Pause()
	close(release)
	<-call.done
	if call.err == nil || len(e.prom) != 1 {
		t.Fatal(call.err, len(e.prom))
	}
}
