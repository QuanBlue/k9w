package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/portforward"
	"github.com/QuanBlue/k9w/internal/store"
)

type liveFeatures struct {
	mu sync.RWMutex
	f  config.Features
}

func (l *liveFeatures) get() config.Features {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.f
}

func (l *liveFeatures) set(f config.Features) {
	l.mu.Lock()
	l.f = f
	l.mu.Unlock()
}

func newLivePFEnv(t *testing.T, cluster *pfCluster, auth Authenticator, lf *liveFeatures, extra func(*Options)) *pfEnv {
	t.Helper()
	e := newEnvWith(t, cluster.srv.URL, false, auth, func(o *Options) {
		o.FeaturesFn = lf.get
		if extra != nil {
			extra(o)
		}
	}, "--feature-port-forward")
	web := httptest.NewServer(e.s.Handler())
	t.Cleanup(web.Close)
	t.Cleanup(e.s.Close)
	pfa, _ := auth.(*pfAuth)
	if sa, ok := auth.(sharingAuth); ok {
		pfa = sa.pfAuth
	}
	return &pfEnv{writeEnv: e, cluster: cluster, auth: pfa, web: web}
}

func TestPortForwardFeaturesChangedEndsOpen(t *testing.T) {
	t.Run("ends HTTP and upgraded WebSocket and refuses new forwards", func(t *testing.T) {
		on := config.Features{PortForward: true}
		off := config.Features{PortForward: false}
		lf := &liveFeatures{f: on}
		cluster := newPFCluster(t)
		auth := &pfAuth{writeAuth: writeAuth{stepUp: true}, session: "s1", ended: map[string]error{}}
		e := newLivePFEnv(t, cluster, auth, lf, nil)

		f := e.start(t, webPod)
		if res, body := e.get(t, appHost, f.path); res.StatusCode != 200 || !strings.Contains(body, "hello from the pod") {
			t.Fatalf("HTTP before switch off: %d %q", res.StatusCode, body)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		conn, _, err := websocket.Dial(ctx, e.web.URL+f.path+"ws", &websocket.DialOptions{
			Host: appHost, HTTPHeader: http.Header{"Origin": {"null"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer conn.CloseNow()
		if err := conn.Write(ctx, websocket.MessageText, []byte("ping")); err != nil {
			t.Fatal(err)
		}
		if _, b, err := conn.Read(ctx); err != nil || string(b) != "ping" {
			t.Fatalf("WS before switch off: %q %v", b, err)
		}

		lf.set(off)
		e.s.FeaturesChanged(on, off)

		// The upgraded WebSocket ends when the feature switches off.
		if _, _, err := conn.Read(ctx); err == nil || ctx.Err() != nil {
			t.Fatalf("upgraded WebSocket outlived PortForward off: %v", err)
		}

		// The forward URL answers 404 and the pod is not reached.
		var beforeReqs int
		cluster.set(func() { beforeReqs = len(cluster.appRequests) })
		res, body := e.get(t, appHost, f.path)
		if res.StatusCode != 404 || !strings.Contains(body, `"not_found"`) {
			t.Fatalf("URL after switch off: %d %q", res.StatusCode, body)
		}
		var afterReqs int
		cluster.set(func() { afterReqs = len(cluster.appRequests) })
		if afterReqs != beforeReqs {
			t.Fatalf("request reached pod after PortForward off (%d -> %d)", beforeReqs, afterReqs)
		}

		if got := lastAudit(t, e.rec); !strings.Contains(got, "op=stop id="+f.ID+" end=feature-disabled") {
			t.Fatalf("audit = %q, want op=stop id=%s end=feature-disabled", got, f.ID)
		}
		if len(listForwards(e.s)) != 0 {
			t.Fatalf("forwards still open: %+v", listForwards(e.s))
		}

		// New forwards are refused 403 feature_disabled.
		if w := e.do("POST", "/api/portforward", webPod, true); w.Code != 403 || errorCode(t, w) != "feature_disabled" {
			t.Fatalf("POST after off: %d %s", w.Code, w.Body)
		}
	})

	t.Run("route blocks /_pf/ immediately when FeaturesFn turns off", func(t *testing.T) {
		lf := &liveFeatures{f: config.Features{PortForward: true}}
		cluster := newPFCluster(t)
		auth := &pfAuth{writeAuth: writeAuth{stepUp: true}, session: "s1", ended: map[string]error{}}
		e := newLivePFEnv(t, cluster, auth, lf, nil)

		f := e.start(t, webPod)
		if res, _ := e.get(t, appHost, f.path); res.StatusCode != 200 {
			t.Fatalf("before off: %d", res.StatusCode)
		}

		// Flip FeaturesFn off without calling FeaturesChanged yet: the route gate
		// itself refuses /_pf/ with 404 and does not reach the pod.
		lf.set(config.Features{PortForward: false})
		var beforeReqs int
		cluster.set(func() { beforeReqs = len(cluster.appRequests) })
		res, body := e.get(t, appHost, f.path)
		if res.StatusCode != 404 || !strings.Contains(body, `"not_found"`) {
			t.Fatalf("route with PortForward off: %d %q", res.StatusCode, body)
		}
		var afterReqs int
		cluster.set(func() { afterReqs = len(cluster.appRequests) })
		if afterReqs != beforeReqs {
			t.Fatalf("request reached pod while FeaturesFn.PortForward=false")
		}
	})
}

func TestPortForwardFeaturesChangedSharedRecords(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cluster := newPFCluster(t)
	auth := &pfAuth{writeAuth: writeAuth{stepUp: true}, session: "s1", ended: map[string]error{}}
	backend := store.NewMemoryBackend()
	on := config.Features{PortForward: true}
	off := config.Features{PortForward: false}
	lfA := &liveFeatures{f: on}
	lfB := &liveFeatures{f: on}

	a := newLivePFEnv(t, cluster, sharingAuth{auth}, lfA, func(o *Options) {
		o.PortForwards = portforward.NewRecords(backend, nil)
	})
	b := newLivePFEnv(t, cluster, sharingAuth{auth}, lfB, func(o *Options) {
		o.PortForwards = portforward.NewRecords(backend, nil)
	})

	f := a.start(t, webPod)
	// Replica B sees and serves the shared forward.
	if res, body := b.get(t, appHost, f.path); res.StatusCode != 200 || !strings.Contains(body, "hello from the pod") {
		t.Fatalf("replica B before switch off: %d %q", res.StatusCode, body)
	}
	if list, err := b.s.pf.List(ctx, "alice"); err != nil || len(list) != 1 || list[0].ID != f.ID {
		t.Fatalf("replica B list before off = %+v, %v", list, err)
	}

	connA, _, err := websocket.Dial(ctx, a.web.URL+f.path+"ws", &websocket.DialOptions{
		Host: appHost, HTTPHeader: http.Header{"Origin": {"null"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer connA.CloseNow()
	if err := connA.Write(ctx, websocket.MessageText, []byte("ping")); err != nil {
		t.Fatal(err)
	}
	if _, msg, err := connA.Read(ctx); err != nil || string(msg) != "ping" {
		t.Fatalf("replica A WS before off: %q %v", msg, err)
	}

	// Switch PortForward off on replica A: StopAll deletes the shared record too.
	lfA.set(off)
	a.s.FeaturesChanged(on, off)

	if _, _, err := connA.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatalf("replica A WS outlived switch off: %v", err)
	}
	if res, _ := a.get(t, appHost, f.path); res.StatusCode != 404 {
		t.Fatalf("replica A URL after off: %d", res.StatusCode)
	}
	if got := lastAudit(t, a.rec); !strings.Contains(got, "op=stop id="+f.ID+" end=feature-disabled") {
		t.Fatalf("replica A audit = %q", got)
	}
	if w := a.do("POST", "/api/portforward", webPod, true); w.Code != 403 || errorCode(t, w) != "feature_disabled" {
		t.Fatalf("replica A POST after off: %d %s", w.Code, w.Body)
	}

	// The shared record is gone immediately for a second Manager reading the backend,
	// and replica B drops its adopted copy once its record cache refreshes.
	second := portforward.New(portforward.Options{Shared: portforward.NewRecords(backend, nil)})
	t.Cleanup(second.Close)
	if list, err := second.List(ctx, "alice"); err != nil || len(list) != 0 {
		t.Fatalf("second Manager list after StopAll = %+v, %v; want empty", list, err)
	}
	b.waitStatus(t, f.path, 404)
	if list, err := b.s.pf.List(ctx, "alice"); err != nil || len(list) != 0 {
		t.Fatalf("replica B list after cache refresh = %+v, %v; want empty", list, err)
	}
}

// Off live answers like off at start: 403 on the list and on a stop, with no
// failed stop in the audit log.
func TestPortForwardListAndDeleteWhenLiveOff(t *testing.T) {
	lf := &liveFeatures{f: config.Features{PortForward: true}}
	auth := &pfAuth{writeAuth: writeAuth{stepUp: true}, session: "s1", ended: map[string]error{}}
	e := newLivePFEnv(t, newPFCluster(t), auth, lf, nil)
	if w := e.do("GET", "/api/portforward", "", true); w.Code != 200 {
		t.Fatalf("list while on: %d %s", w.Code, w.Body)
	}
	lf.set(config.Features{})
	for _, r := range [][2]string{{"GET", "/api/portforward"}, {"DELETE", "/api/portforward/abc"}} {
		if w := e.do(r[0], r[1], "", true); w.Code != 403 || errorCode(t, w) != "feature_disabled" {
			t.Errorf("%s %s while off: %d %s", r[0], r[1], w.Code, w.Body)
		}
	}
	if l := pfAudit(e.rec); len(l) != 0 {
		t.Errorf("audit = %q, want none", l)
	}
}
