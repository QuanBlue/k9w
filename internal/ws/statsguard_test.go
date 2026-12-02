package ws

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

// statsServer serves a socket whose handler can be changed before the first dial.
func statsServer(t *testing.T, mut func(*Handler)) *httptest.Server {
	t.Helper()
	ms := newMetricsSource(newFakeSource())
	ms.node = map[string]kube.Usage{"a": {CPU: 1, Mem: 1}}
	ms.alloc = map[string]kube.Usage{"a": {CPU: 4, Mem: 4}}
	h := usageHub(ms)
	t.Cleanup(h.Close)
	srv := httptest.NewUnstartedServer(nil)
	srv.Start()
	t.Cleanup(srv.Close)
	hd := &Handler{
		Hub: h, Origin: srv.URL, MaxSubs: 4,
		Identify: func(*http.Request) (kube.Identity, error) { return kube.DevIdentity(), nil },
	}
	if mut != nil {
		mut(hd)
	}
	srv.Config.Handler = hd
	return srv
}

// The stats op starts a poll against the API server like a sub does, so it is
// gated by the session check and the identity's rate bucket as sub and logs are.
func TestStatsOpRechecksSession(t *testing.T) {
	var revoked atomic.Bool
	srv := statsServer(t, func(h *Handler) {
		h.Dev = false
		h.StepUp = func(*http.Request) error { return nil }
		h.RecheckInterval = time.Hour
		h.Recheck = func(*http.Request) error {
			if revoked.Load() {
				return io.ErrClosedPipe
			}
			return nil
		}
	})
	c, _, err := dial(t, srv.URL, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	revoked.Store(true)
	write(t, c, `{"op":"stats","id":"s"}`)
	expectClosed(t, c)
}

func TestStatsOpIsRateLimited(t *testing.T) {
	srv := statsServer(t, nil)
	c, _, err := dial(t, srv.URL, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	for range subBurst + 10 {
		write(t, c, `{"op":"stats","id":"s"}`)
	}
	for range 4 * subBurst {
		f, _, ok := readAny(t, c, 2*time.Second)
		if !ok {
			break
		}
		if f.T == "err" && f.Reason == "rate_limited" {
			return
		}
	}
	t.Fatal("stats ops were not rate limited")
}
