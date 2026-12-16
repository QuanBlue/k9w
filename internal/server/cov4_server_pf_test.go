package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/portforward"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestC4Srv_PortForwardHostsOfABadOrigin(t *testing.T) {
	c := &config.Config{PortForwardOrigin: "http://[::1"}
	c.Features.PortForward = true
	if got := portForwardHosts(c); got != nil {
		t.Fatalf("%v", got)
	}
}

func TestC4Srv_LimitRefusals(t *testing.T) {
	for _, tt := range []struct {
		err    error
		status int
		code   string
		msg    string
	}{
		{portforward.ErrUserLimit, 429, "too_many_port_forwards", "you have too many"},
		{portforward.ErrServerLimit, 429, "too_many_port_forwards", "this server has too many"},
		{portforward.ErrClosed, 503, "unavailable", "shutting down"},
		{portforward.ErrUnavailable, 503, "unavailable", portForwardUnavailable},
		{errors.New("anything else"), 500, "internal", "cannot start the port forward"},
	} {
		var rf *refusal
		if !errors.As(limitRefusal(tt.err), &rf) || rf.status != tt.status || rf.code != tt.code || !strings.Contains(rf.msg, tt.msg) {
			t.Errorf("%v: %+v", tt.err, rf)
		}
	}
}

func c4SrvPF(t *testing.T, auth Authenticator, change func(*Options), flags ...string) (*writeEnv, *pfCluster) {
	t.Helper()
	c := newPFCluster(t)
	e := newEnvWith(t, c.srv.URL, false, auth, change, append([]string{"--feature-port-forward"}, flags...)...)
	t.Cleanup(e.s.Close)
	return e, c
}

// c4SrvFlakyAuth is pfAuth whose Identify fails from its failFrom-th call on
// (0: never), and whose session binding can be refused.
type c4SrvFlakyAuth struct {
	*pfAuth
	calls    atomic.Int32
	failFrom atomic.Int32
	noBind   bool
}

func (a *c4SrvFlakyAuth) Identify(r *http.Request) (kube.Identity, error) {
	n := a.calls.Add(1)
	if f := a.failFrom.Load(); f > 0 && n >= f {
		return kube.Identity{}, errors.New("the session store did not answer")
	}
	return a.pfAuth.Identify(r)
}

func (a *c4SrvFlakyAuth) BindSession(r *http.Request) (string, time.Time, func(context.Context) error, error) {
	if a.noBind {
		return "", time.Time{}, nil, errors.New("no session")
	}
	return a.pfAuth.BindSession(r)
}

func newC4SrvFlakyAuth() *c4SrvFlakyAuth {
	return &c4SrvFlakyAuth{pfAuth: &pfAuth{writeAuth: writeAuth{stepUp: true}, session: "s1", ended: map[string]error{}}}
}

func TestC4Srv_StartPortForwardFailures(t *testing.T) {
	t.Run("the account cannot be identified again", func(t *testing.T) {
		// Count the calls of one start, then fail the last of them.
		probe := newC4SrvFlakyAuth()
		e2, _ := c4SrvPF(t, probe, nil)
		e2.do("POST", "/api/portforward", webPod, true)
		per := probe.calls.Load()
		probe.calls.Store(0)
		probe.failFrom.Store(per)
		w := e2.do("POST", "/api/portforward", webPod, true)
		if w.Code == 201 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		if got := len(listForwards(e2.s)); got != 1 {
			t.Errorf("%d forwards, only the first should exist", got)
		}
	})
	t.Run("the session cannot be bound", func(t *testing.T) {
		auth := newC4SrvFlakyAuth()
		auth.noBind = true
		e, _ := c4SrvPF(t, auth, nil)
		w := e.do("POST", "/api/portforward", webPod, true)
		if w.Code != 401 || errorCode(t, w) != "unauthenticated" {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
	t.Run("shared forwards need an authenticator that shares sessions", func(t *testing.T) {
		e, _ := c4SrvPF(t, newC4SrvFlakyAuth(), nil)
		// New refuses this combination; a server that got here anyway fails closed.
		e.s.pfShared = true
		w := e.do("POST", "/api/portforward", webPod, true)
		if w.Code != http.StatusServiceUnavailable || len(listForwards(e.s)) != 0 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
}

// c4SrvBadShare is sharingAuth whose session cannot be shared.
type c4SrvBadShare struct{ sharingAuth }

func (c4SrvBadShare) ShareSession(*http.Request) ([]byte, error) {
	return nil, errors.New("no session")
}

// c4SrvBackend is a store that can stop answering.
type c4SrvBackend struct {
	*store.MemoryBackend
	failLoad, failSave atomic.Bool
}

func (b *c4SrvBackend) Load(ctx context.Context) (store.Snapshot, error) {
	if b.failLoad.Load() {
		return store.Snapshot{}, errors.New("the store is down")
	}
	return b.MemoryBackend.Load(ctx)
}

func (b *c4SrvBackend) Save(ctx context.Context, base store.Snapshot, data map[string][]byte) error {
	if b.failSave.Load() {
		return errors.New("the store is down")
	}
	return b.MemoryBackend.Save(ctx, base, data)
}

func c4SrvSharedPF(t *testing.T, auth Authenticator) (*writeEnv, *c4SrvBackend) {
	t.Helper()
	backend := &c4SrvBackend{MemoryBackend: store.NewMemoryBackend()}
	e, _ := c4SrvPF(t, auth, func(o *Options) { o.PortForwards = portforward.NewRecords(backend, nil) })
	return e, backend
}

func TestC4Srv_SharedPortForwardFailures(t *testing.T) {
	newAuth := func() sharingAuth {
		return sharingAuth{&pfAuth{writeAuth: writeAuth{stepUp: true}, session: "s1", ended: map[string]error{}}}
	}
	t.Run("the session cannot be shared", func(t *testing.T) {
		e, _ := c4SrvSharedPF(t, c4SrvBadShare{newAuth()})
		w := e.do("POST", "/api/portforward", webPod, true)
		if w.Code != 401 || errorCode(t, w) != "unauthenticated" {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
	t.Run("the store does not take the forward", func(t *testing.T) {
		e, backend := c4SrvSharedPF(t, newAuth())
		backend.failSave.Store(true)
		w := e.do("POST", "/api/portforward", webPod, true)
		if w.Code != 503 || errorCode(t, w) != "unavailable" {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
	t.Run("the store cannot be read to list or stop", func(t *testing.T) {
		e, backend := c4SrvSharedPF(t, newAuth())
		f := (&pfEnv{writeEnv: e}).start(t, webPod)
		backend.failLoad.Store(true)
		// A server that never read the store cannot list.
		e3, b3 := c4SrvSharedPF(t, newAuth())
		b3.failLoad.Store(true)
		if w := e3.do("GET", "/api/portforward", "", false); w.Code != 503 || errorCode(t, w) != "unavailable" {
			t.Errorf("list: %d %s", w.Code, w.Body)
		}
		if w := e.do("DELETE", "/api/portforward/"+f.ID+"0", "", true); w.Code != 503 || errorCode(t, w) != "unavailable" {
			t.Errorf("stop: %d %s", w.Code, w.Body)
		}
		if lines := pfAudit(e.rec); !strings.Contains(lines[len(lines)-1], "failure") {
			t.Errorf("audit %q", lines)
		}
	})
}

// ---- the check made before every proxied request ----

func TestC4Srv_CheckForwardEndings(t *testing.T) {
	e, _ := c4SrvPF(t, newC4SrvFlakyAuth(), nil, "--protected-namespaces=vault")
	account := c4SrvEditor
	res, err := e.s.clusters.Resolve(account)
	if err != nil {
		t.Fatal(err)
	}
	key := res.Identity.Key()
	reason := func(err error) string {
		var ended *portforward.Ended
		if !errors.As(err, &ended) {
			return "no ending: " + errString(err)
		}
		return ended.Reason
	}
	ctx := context.Background()
	if got := e.s.checkForward(account, key, res.Factory, "default", nil)(ctx); got != nil {
		t.Fatalf("a good forward: %v", got)
	}
	if got := reason(e.s.checkForward(kube.Identity{Username: "nobody"}, key, res.Factory, "default", nil)(ctx)); got != portforward.ReasonAccess {
		t.Errorf("an account with no access: %s", got)
	}
	gone := account
	gone.Cluster = "removed"
	if got := reason(e.s.checkForward(gone, key, res.Factory, "default", nil)(ctx)); got != portforward.ReasonCluster {
		t.Errorf("a cluster that was removed: %s", got)
	}
	other := kube.NewDevFactoryForConfig(nil)
	if got := reason(e.s.checkForward(account, key, other, "default", nil)(ctx)); got != portforward.ReasonCluster {
		t.Errorf("credentials that were replaced: %s", got)
	}
	if got := reason(e.s.checkForward(account, key+"x", res.Factory, "default", nil)(ctx)); got != portforward.ReasonAccess {
		t.Errorf("another identity: %s", got)
	}
	if got := reason(e.s.checkForward(account, key, res.Factory, "vault", nil)(ctx)); got != portforward.ReasonAccess {
		t.Errorf("a protected namespace: %s", got)
	}
}

func errString(err error) string {
	if err == nil {
		return "<nil>"
	}
	return err.Error()
}

// ---- adoption of a forward made by another replica ----

// c4SrvAdopt seals a forward the way startPortForward does, lets edit change
// the record and the binding, and asks s to adopt it.
func c4SrvAdopt(t *testing.T, a *pfEnv, edit func(r *portforward.Record, b *forwardBinding)) (portforward.Spec, error) {
	t.Helper()
	sharer := a.s.auth.(SessionSharer)
	account := kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}}
	res, err := a.s.clusters.Resolve(account)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	r := portforward.Record{ID: "0a1b2c", Token: "tok", User: "alice", Session: "s1",
		Target: portforward.Target{Namespace: "default", Pod: "web-0", Port: 8080}, Created: now, Expires: now.Add(time.Hour)}
	b := forwardBinding{User: r.User, SessionID: r.Session, Target: r.Target, Created: r.Created, Expires: r.Expires,
		Session: []byte("s1"), Account: account, Identity: res.Identity.Key(), Credentials: a.s.clusters.CredentialsID(""), PodUID: "uid-1"}
	edit(&r, &b)
	data, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if r.Sealed == nil {
		if r.Sealed, err = sharer.Seal(forwardAAD(r), data); err != nil {
			t.Fatal(err)
		}
	}
	return a.s.resumeForward(context.Background(), r)
}

func TestC4Srv_AdoptionRefusals(t *testing.T) {
	a, _, _ := pfReplicas(t)
	ended := func(t *testing.T, err error, reason string) {
		t.Helper()
		var e *portforward.Ended
		if !errors.As(err, &e) || e.Reason != reason {
			t.Errorf("got %v, want an ending for %s", err, reason)
		}
	}
	t.Run("a good record is adopted", func(t *testing.T) {
		spec, err := c4SrvAdopt(t, a, func(*portforward.Record, *forwardBinding) {})
		if err != nil || spec.Check == nil || spec.Target.Pod != "web-0" {
			t.Fatalf("%+v %v", spec, err)
		}
	})
	t.Run("sealed for another key: refused, not ended", func(t *testing.T) {
		_, err := c4SrvAdopt(t, a, func(r *portforward.Record, _ *forwardBinding) { r.Sealed = []byte("junk") })
		var e *portforward.Ended
		if err == nil || errors.As(err, &e) {
			t.Fatalf("%v", err)
		}
	})
	t.Run("the binding is not the record", func(t *testing.T) {
		_, err := c4SrvAdopt(t, a, func(_ *portforward.Record, b *forwardBinding) { b.User = "mallory" })
		ended(t, err, portforward.ReasonSession)
	})
	t.Run("the sealed data is not a binding", func(t *testing.T) {
		sharer := a.s.auth.(SessionSharer)
		r := portforward.Record{ID: "0a1b2c", Token: "tok", User: "alice"}
		r.Sealed, _ = sharer.Seal(forwardAAD(r), []byte("not json"))
		_, err := a.s.resumeForward(context.Background(), r)
		ended(t, err, portforward.ReasonSession)
	})
	t.Run("another session", func(t *testing.T) {
		_, err := c4SrvAdopt(t, a, func(_ *portforward.Record, b *forwardBinding) { b.Session = []byte("s2") })
		ended(t, err, portforward.ReasonSession)
	})
	t.Run("the access changed", func(t *testing.T) {
		_, err := c4SrvAdopt(t, a, func(_ *portforward.Record, b *forwardBinding) { b.Identity = "not the key" })
		ended(t, err, portforward.ReasonAccess)
	})
	t.Run("the account has no access any more", func(t *testing.T) {
		_, err := c4SrvAdopt(t, a, func(_ *portforward.Record, b *forwardBinding) { b.Account.Groups = nil })
		ended(t, err, portforward.ReasonAccess)
	})
	t.Run("the cluster is gone", func(t *testing.T) {
		_, err := c4SrvAdopt(t, a, func(r *portforward.Record, b *forwardBinding) {
			r.Target.Cluster, b.Target.Cluster, b.Account.Cluster = "removed", "removed", "removed"
		})
		ended(t, err, portforward.ReasonCluster)
	})
	t.Run("the credentials changed", func(t *testing.T) {
		_, err := c4SrvAdopt(t, a, func(_ *portforward.Record, b *forwardBinding) { b.Credentials = "other" })
		ended(t, err, portforward.ReasonCluster)
	})
	t.Run("no client for the account", func(t *testing.T) {
		_, err := c4SrvAdopt(t, a, func(r *portforward.Record, b *forwardBinding) {
			r.User, b.User, b.Account.Username = "bad:name", "bad:name", "bad:name"
			res, rerr := a.s.clusters.Resolve(b.Account)
			if rerr != nil {
				t.Fatal(rerr)
			}
			b.Identity = res.Identity.Key()
		})
		ended(t, err, portforward.ReasonAccess)
	})
	t.Run("an authenticator that cannot share sessions", func(t *testing.T) {
		plain, _ := c4SrvPF(t, newC4SrvFlakyAuth(), nil)
		if _, err := plain.s.resumeForward(context.Background(), portforward.Record{}); err == nil || !strings.Contains(err.Error(), "cannot share sessions") {
			t.Fatalf("%v", err)
		}
	})
}

func TestC4Srv_AdoptionWhenTheStoreCannotBeReloaded(t *testing.T) {
	backend := &c4SrvBackend{MemoryBackend: store.NewMemoryBackend()}
	auth := sharingAuth{&pfAuth{writeAuth: writeAuth{stepUp: true}, session: "s1", ended: map[string]error{}}}
	cluster := newPFCluster(t)
	e := newEnvWith(t, cluster.srv.URL, false, auth, func(o *Options) {
		st, err := clusters.NewStore(backend, make([]byte, store.KeySize), nil)
		if err != nil {
			t.Fatal(err)
		}
		o.Clusters = clusters.New(o.Kube, st, clusters.Options{Groups: clusters.StaticGroups{"k9w:viewer", "k9w:editor"}})
		o.PortForwards = portforward.NewRecords(backend, nil)
	}, "--feature-port-forward")
	t.Cleanup(e.s.Close)
	backend.failLoad.Store(true)
	// The record does not match what this replica knows, so it reads the store again: it cannot.
	a := &pfEnv{writeEnv: e}
	sharer := e.s.auth.(SessionSharer)
	now := time.Now().UTC().Truncate(time.Second)
	r := portforward.Record{ID: "0a1b2c", Token: "tok", User: "alice", Session: "s1", Target: portforward.Target{Namespace: "default", Pod: "p", Port: 80}, Created: now, Expires: now.Add(time.Hour)}
	b := forwardBinding{User: "alice", SessionID: "s1", Target: r.Target, Created: now, Expires: r.Expires, Session: []byte("s1"),
		Account: kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}}, Identity: "stale"}
	data, _ := json.Marshal(b)
	r.Sealed, _ = sharer.Seal(forwardAAD(r), data)
	_, err := a.s.resumeForward(context.Background(), r)
	if err == nil || !strings.Contains(err.Error(), "the store is down") {
		t.Fatalf("%v", err)
	}
	var ended *portforward.Ended
	if errors.As(err, &ended) {
		t.Fatalf("an ending, not a refusal: %v", err)
	}
	_ = bytes.MinRead
}
