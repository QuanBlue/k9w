package ws

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
)

const nodeDebugMsg = `{"op":"debug","id":"n1","mode":"node","node":"n1","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`

// slowCreate never gets its node debug pod made until the session ends.
type slowCreate struct {
	*fakeDebugStreamer
	creating chan struct{}
}

func (s slowCreate) CreateNodeDebugPod(ctx context.Context, _, _ string, _ kube.NodeOptions) (string, string, error) {
	close(s.creating)
	<-ctx.Done()
	return "", "", ctx.Err()
}

// A switch turned off while the debug pod is still being made ends the session
// with why, on the wire and in the audit log.
func TestDebugEndedWhileItsPodIsBeingMade(t *testing.T) {
	old := debugCreateGrace
	debugCreateGrace = 20 * time.Millisecond
	t.Cleanup(func() { debugCreateGrace = old })
	ds := newFakeDebugStreamer()
	slow := slowCreate{ds, make(chan struct{})}
	c, hd, aud := debugServer(t, ds, func(h *Handler) {
		h.DebugConfig.NodeEnabled = true
		h.Streams = func(kube.Identity) (Streamer, error) { return slow, nil }
	})
	write(t, c, nodeDebugMsg)
	if f := readDebugFrame(t, c); f.T != "debugStatus" {
		t.Fatalf("%+v", f)
	}
	<-slow.creating
	hd.CloseDebug(false)
	f := readDebugFrame(t, c)
	if f.T != "err" || f.ID != "n1" || f.Code != 403 || f.Reason != endFeatureOff || !strings.Contains(f.Message, "feature-debug is off") {
		t.Fatalf("%+v", f)
	}
	evs := waitAuditCount(t, aud, 1)
	if last := evs[len(evs)-1]; last.Reason != endFeatureOff || last.Outcome != "error" {
		t.Fatalf("audit %+v", last)
	}
	if n := len(ds.gotDeletes()); n != 0 {
		t.Fatalf("%d deletes of a pod that was not made", n)
	}
}

// lateCreate answers the create request with err (or a pod) only once the
// session has ended.
type lateCreate struct {
	*fakeDebugStreamer
	creating chan struct{}
	ended    chan struct{}
	err      error
	cut      atomic.Bool
}

func (s *lateCreate) CreateDebugCopy(ctx context.Context, _, _ string, o kube.CopyOptions) (string, string, error) {
	close(s.creating)
	select {
	case <-s.ended:
	case <-ctx.Done():
		s.cut.Store(true)
		return "", "", ctx.Err()
	}
	return o.PodName, o.ContainerName, s.err
}

// The user leaves while the debug pod is being made. The request is not cut
// off, so the pod that comes of it is deleted, and the audit log names it.
func TestDebugLeftWhileItsPodIsBeingMadeLeavesNoPod(t *testing.T) {
	unknown := fmt.Errorf("%w: %w", kube.ErrOutcomeUnknown, io.ErrUnexpectedEOF)
	for name, tt := range map[string]struct {
		err, deleteErr   error
		outcome, cleanup string
	}{
		"made":                          {nil, nil, endClosed, "deleted"},
		"no answer":                     {unknown, nil, "error", "deleted"},
		"no answer, and cannot be gone": {unknown, errors.New("boom"), "unknown", "failed"},
	} {
		t.Run(name, func(t *testing.T) {
			ds := newFakeDebugStreamer()
			ds.deleteErr = tt.deleteErr
			ds.waitFn = func(ctx context.Context, _, _, _ string, _ kube.ContainerKind, _ func(string)) error {
				<-ctx.Done()
				return ctx.Err()
			}
			late := &lateCreate{fakeDebugStreamer: ds, creating: make(chan struct{}), ended: make(chan struct{}), err: tt.err}
			c, _, aud := debugServer(t, ds, func(h *Handler) {
				h.Streams = func(kube.Identity) (Streamer, error) { return late, nil }
			})
			write(t, c, `{"op":"debug","id":"c1","mode":"copy","ns":"app","pod":"api-0","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`)
			<-late.creating
			write(t, c, `{"op":"close","id":"c1"}`)
			time.Sleep(50 * time.Millisecond) // the server takes the close first
			close(late.ended)

			n := 1
			if tt.err == nil {
				n = 2 // debug.start, debug.end
			}
			evs := waitAuditCount(t, aud, n)
			starts := aud.starts()
			if late.cut.Load() || len(starts) != 1 {
				t.Fatalf("cut off %v, starts %+v", late.cut.Load(), starts)
			}
			pod := starts[0].Pod
			if !strings.HasPrefix(pod, "api-0-debug-") || starts[0].Op == "" || starts[0].Outcome != "started" || evs[0].Op != starts[0].Op {
				t.Fatalf("start %+v, then %+v", starts[0], evs[0])
			}
			if last := evs[n-1]; last.Outcome != tt.outcome || last.Cleanup != tt.cleanup || last.Pod != pod {
				t.Fatalf("audit %+v", last)
			}
			if got := ds.gotDeletes(); len(got) != 1 || got[0] != "app/"+pod {
				t.Fatalf("deletes %v, want app/%s", got, pod)
			}
		})
	}
}

// An ephemeral container cannot be removed: without an answer the log says so.
func TestDebugEphemeralWithoutAnAnswerIsUnknown(t *testing.T) {
	ds := newFakeDebugStreamer()
	ds.addErr = fmt.Errorf("%w: %w", kube.ErrOutcomeUnknown, io.ErrUnexpectedEOF)
	c, _, aud := debugServer(t, ds, nil)
	write(t, c, `{"op":"debug","id":"d1","mode":"ephemeral","ns":"app","pod":"api-0","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`)
	ev := waitAuditCount(t, aud, 1)[0]
	st := aud.starts()
	if ev.Outcome != "unknown" || ev.Cleanup != "" || len(st) != 1 || ev.Container != st[0].Container || !strings.HasPrefix(ev.Container, "debugger-") {
		t.Fatalf("%+v after %+v", ev, st)
	}
	if n := len(ds.gotDeletes()); n != 0 {
		t.Fatalf("%d deletes of the user's own pod", n)
	}
}

// The periodic check closes debug sessions whose switch has gone off, for a
// switch that no one announced.
func TestPeriodicCheckClosesDebugSessions(t *testing.T) {
	for name, tt := range map[string]struct {
		set  func(h *Handler, off *atomic.Bool)
		want string
	}{
		"feature": {func(h *Handler, off *atomic.Bool) {
			h.DebugEnabledFn = func() bool { return !off.Load() }
		}, "feature-debug is off"},
		"cluster debug": {func(h *Handler, off *atomic.Bool) {
			h.ClusterDebugFn = func(string) ClusterDebug { return ClusterDebug{Enabled: !off.Load(), NodeEnabled: true} }
		}, "disabled on this cluster"},
		"cluster node debug": {func(h *Handler, off *atomic.Bool) {
			h.ClusterDebugFn = func(string) ClusterDebug { return ClusterDebug{Enabled: true, NodeEnabled: !off.Load()} }
		}, "node debug was disabled on this cluster"},
		"server node debug": {func(h *Handler, off *atomic.Bool) {
			h.DebugConfigFn = func() config.Debug {
				d := config.DefaultDebug()
				d.NodeEnabled = !off.Load()
				return d
			}
		}, "node debug was disabled on this server"},
	} {
		t.Run(name, func(t *testing.T) {
			ds := newFakeDebugStreamer()
			off := &atomic.Bool{}
			release := make(chan struct{})
			ds.attachFn = func(ctx context.Context, _, _, _ string, _ kube.ExecOptions) (int, error) {
				select {
				case <-ctx.Done():
				case <-release:
				}
				return 0, ctx.Err()
			}
			defer close(release)
			c, hd, _ := debugServer(t, ds, func(h *Handler) {
				h.DebugConfig.NodeEnabled = true
				tt.set(h, off)
			})
			write(t, c, nodeDebugMsg)
			for f := readDebugFrame(t, c); f.T != "debugStatus" || !strings.Contains(f.Text, "pulling"); f = readDebugFrame(t, c) {
				if f.T == "err" {
					t.Fatalf("%+v", f)
				}
			}
			off.Store(true)
			for _, conn := range hd.openConns(func(*conn) bool { return true }) {
				conn.checkAccess(context.Background(), map[any]int{})
			}
			f := readDebugFrame(t, c)
			for f.T == "debugReady" {
				f = readDebugFrame(t, c)
			}
			if f.T != "err" || f.Code != 403 || f.Reason != endFeatureOff || !strings.Contains(f.Message, tt.want) {
				t.Fatalf("%+v", f)
			}
		})
	}
}

// How a wait for the debug container fails decides what the person is told and
// what the audit log says.
func TestDebugWaitFailures(t *testing.T) {
	for name, tt := range map[string]struct {
		err     error
		code    int
		reason  string
		message string
		outcome string
		delErr  error
	}{
		"refused by the cluster": {err: &kube.StatusError{Code: 403, Message: "cannot watch"}, code: 403, reason: "rbac", message: "cannot watch", outcome: "denied: rbac"},
		"never started":          {err: &kube.DebugWaitError{Reason: "start_timeout", Message: "too slow"}, code: 504, reason: "start_timeout", message: "too slow", outcome: "error"},
		"unnamed wait error":     {err: &kube.DebugWaitError{Message: "gone"}, code: 502, message: "gone", outcome: "error"},
		"anything else":          {err: errors.New("dial tcp 10.0.0.1: refused"), code: 502, message: "cannot reach the Kubernetes API server", outcome: "error"},
		"and the clean-up fails": {err: errors.New("boom"), code: 502, outcome: "error", delErr: errors.New("no")},
	} {
		t.Run(name, func(t *testing.T) {
			ds := newFakeDebugStreamer()
			ds.deleteErr = tt.delErr
			ds.waitFn = func(context.Context, string, string, string, kube.ContainerKind, func(string)) error { return tt.err }
			c, _, aud := debugServer(t, ds, func(h *Handler) { h.DebugConfig.NodeEnabled = true })
			write(t, c, nodeDebugMsg)
			f := readDebugFrame(t, c)
			for f.T == "debugStatus" {
				f = readDebugFrame(t, c)
			}
			if f.T != "err" || f.Code != tt.code || f.Reason != tt.reason || !strings.Contains(f.Message, tt.message) {
				t.Fatalf("%+v", f)
			}
			wantCleanup := "deleted"
			if tt.delErr != nil {
				wantCleanup = "failed"
			}
			evs := waitAuditCount(t, aud, 2)
			if last := evs[len(evs)-1]; f.Cleanup != wantCleanup || last.Action != "debug.end" || last.Outcome != tt.outcome || last.Cleanup != wantCleanup {
				t.Fatalf("frame %+v audit %+v", f, last)
			}
		})
	}
}

// A wait interrupted by the person, the socket or a switch.
func TestDebugEndedWhileWaiting(t *testing.T) {
	for name, tt := range map[string]struct {
		end    func(t *testing.T, hd *Handler, send func(string), drop func())
		reason string
		frame  bool
	}{
		"closed by the person": {func(_ *testing.T, _ *Handler, send func(string), _ func()) { send(`{"op":"close","id":"n1"}`) }, endClosed, false},
		"the socket dropped":   {func(_ *testing.T, _ *Handler, _ func(string), drop func()) { drop() }, endDisconnected, false},
		"switched off":         {func(_ *testing.T, hd *Handler, _ func(string), _ func()) { hd.CloseDebug(true) }, endFeatureOff, true},
	} {
		t.Run(name, func(t *testing.T) {
			ds := newFakeDebugStreamer()
			waiting := make(chan struct{})
			ds.waitFn = func(ctx context.Context, _, _, _ string, _ kube.ContainerKind, _ func(string)) error {
				close(waiting)
				<-ctx.Done()
				return ctx.Err()
			}
			c, hd, aud := debugServer(t, ds, func(h *Handler) { h.DebugConfig.NodeEnabled = true })
			write(t, c, nodeDebugMsg)
			readDebugFrame(t, c)
			<-waiting
			tt.end(t, hd, func(s string) { write(t, c, s) }, func() { c.CloseNow() })
			if tt.frame {
				if f := readDebugFrame(t, c); f.T != "err" || f.Code != 403 || f.Reason != tt.reason || f.Cleanup != "deleted" {
					t.Fatalf("%+v", f)
				}
			}
			evs := waitAuditCount(t, aud, 2)
			if last := evs[len(evs)-1]; last.Reason != tt.reason || last.Cleanup != "deleted" {
				t.Fatalf("audit %+v", last)
			}
		})
	}
}

func TestDebugAttachAndCreateFailures(t *testing.T) {
	run := func(t *testing.T, ds *fakeDebugStreamer) (debugFrame, []AuditEvent, *recAuditor) {
		c, _, aud := debugServer(t, ds, func(h *Handler) { h.DebugConfig.NodeEnabled = true })
		write(t, c, nodeDebugMsg)
		f := readDebugFrame(t, c)
		for f.T == "debugStatus" || f.T == "debugReady" {
			f = readDebugFrame(t, c)
		}
		return f, aud.events(), aud
	}
	for name, tt := range map[string]struct {
		err             error
		code            int
		reason, outcome string
	}{
		"attach forbidden": {&kube.StatusError{Code: 403, Message: "no attach"}, 403, "rbac", "denied: rbac"},
		"attach broken":    {errors.New("stream reset"), 502, "", "error"},
	} {
		t.Run(name, func(t *testing.T) {
			ds := newFakeDebugStreamer()
			ds.attachFn = func(context.Context, string, string, string, kube.ExecOptions) (int, error) { return -1, tt.err }
			f, _, aud := run(t, ds)
			if f.T != "err" || f.Code != tt.code || f.Reason != tt.reason {
				t.Fatalf("%+v", f)
			}
			evs := waitAuditCount(t, aud, 2)
			if last := evs[len(evs)-1]; last.Outcome != tt.outcome {
				t.Fatalf("audit %+v", last)
			}
		})
	}
	t.Run("create fails", func(t *testing.T) {
		ds := newFakeDebugStreamer()
		ds.nodeErr = &kube.StatusError{Code: http.StatusConflict, Message: "name taken"}
		f, _, aud := run(t, ds)
		if f.T != "err" || f.Code != 409 || !strings.Contains(f.Message, "name taken") {
			t.Fatalf("%+v", f)
		}
		if evs := waitAuditCount(t, aud, 1); evs[len(evs)-1].Outcome != "error" {
			t.Fatalf("audit %+v", evs)
		}
	})
}

// A stream backend that cannot debug, and one that cannot be had.
func TestDebugWithoutADebugBackend(t *testing.T) {
	for name, tt := range map[string]struct {
		streams func(kube.Identity) (Streamer, error)
		code    int
	}{
		"no client":       {func(kube.Identity) (Streamer, error) { return nil, errors.New("no") }, 0},
		"no debug method": {func(kube.Identity) (Streamer, error) { return &fakeStreamer{}, nil }, 501},
	} {
		t.Run(name, func(t *testing.T) {
			c, _, aud := debugServer(t, newFakeDebugStreamer(), func(h *Handler) {
				h.DebugConfig.NodeEnabled = true
				h.Streams = tt.streams
			})
			write(t, c, nodeDebugMsg)
			f := readDebugFrame(t, c)
			if f.T != "err" || (tt.code != 0 && f.Code != tt.code) {
				t.Fatalf("%+v", f)
			}
			if evs := waitAuditCount(t, aud, 1); evs[0].Outcome != "error" {
				t.Fatalf("audit %+v", evs[0])
			}
		})
	}
}

func TestDebugMessageValidation(t *testing.T) {
	base := func(mode string) ClientMsg {
		return ClientMsg{ID: "1", Mode: mode, NS: "default", Pod: "p", Image: "busybox", Profile: "general"}
	}
	with := func(mode string, f func(*ClientMsg)) ClientMsg {
		m := base(mode)
		f(&m)
		return m
	}
	copyOpts := func(f func(*DebugCopyMsg)) ClientMsg {
		return with("copy", func(m *ClientMsg) { m.Copy = &DebugCopyMsg{}; f(m.Copy) })
	}
	tooMany := map[string]string{}
	for i := range maxDebugSetImages + 1 {
		tooMany[fmt.Sprintf("c%d", i)] = "busybox"
	}
	for want, m := range map[string]ClientMsg{
		"debug ids must be printable ASCII":  with("copy", func(m *ClientMsg) { m.ID = "\x01" }),
		"invalid namespace":                  with("copy", func(m *ClientMsg) { m.NS = "" }),
		"invalid pod name":                   with("copy", func(m *ClientMsg) { m.Pod = "../x" }),
		"invalid attachTo container name":    copyOpts(func(c *DebugCopyMsg) { c.AttachTo = "BAD" }),
		"too many setImage entries":          copyOpts(func(c *DebugCopyMsg) { c.SetImage = tooMany }),
		"invalid container name in setImage": copyOpts(func(c *DebugCopyMsg) { c.SetImage = map[string]string{"BAD": "busybox"} }),
		"invalid command in replaceCommand":  copyOpts(func(c *DebugCopyMsg) { c.ReplaceCommand = &DebugReplaceCommand{Container: "a"} }),
		"invalid image reference":            with("copy", func(m *ClientMsg) { m.Image = "BAD IMAGE" }),
		"invalid command":                    with("copy", func(m *ClientMsg) { m.Image = ""; m.Copy = &DebugCopyMsg{AttachTo: "app"} }),
	} {
		cmd := []string{"sh"}
		if want == "invalid command" {
			cmd = nil
		}
		if _, _, got := validateDebugMsg(m, cmd); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	// Attaching to a container of the copy needs no debug image; the size
	// defaults to 80x24.
	m := copyOpts(func(c *DebugCopyMsg) { c.AttachTo = "app" })
	m.Image = ""
	if cols, rows, msg := validateDebugMsg(m, []string{"sh"}); cols != 80 || rows != 24 || msg != "" {
		t.Errorf("%d x %d %q", cols, rows, msg)
	}
}

func TestDebugHelpers(t *testing.T) {
	for role, want := range map[string]string{
		config.DebugNodeRoleSuperAdmin:   "a super-admin",
		config.DebugNodeRoleClusterAdmin: "cluster-admin access on this cluster",
	} {
		if got := nodeDebugRoleText(role); got != want {
			t.Errorf("%s: %q", role, got)
		}
	}
	h := &Handler{DebugEnabledFn: func() bool { return true }, DebugConfigFn: func() config.Debug { return config.Debug{} }}
	c := &conn{h: h}
	d := c.debugConfig()
	if !c.debugEnabled() || d.NodeNamespace != config.DefaultDebugNodeNamespace || d.PodTTL != config.DefaultDebugPodTTL {
		t.Errorf("%+v", d)
	}
	h.ClusterDebugFn = func(string) ClusterDebug { return ClusterDebug{} }
	if cd := c.clusterDebug(d); cd.NodeNamespace != config.DefaultDebugNodeNamespace {
		t.Errorf("%+v", cd)
	}
	h.ClusterDebugFn = nil
	if cd := c.clusterDebug(config.Debug{}); cd.NodeNamespace != config.DefaultDebugNodeNamespace {
		t.Errorf("%+v", cd)
	}
	yes := true
	if !boolOrDefault(&yes, false) || boolOrDefault(nil, false) {
		t.Error("boolOrDefault")
	}
	if isPlainShellCommand([]string{"python"}) || !isPlainShellCommand([]string{"/bin/bash"}) {
		t.Error("plain shell")
	}
	gr := schema.GroupResource{Resource: "namespaces"}
	if isNamespaceNotFoundErr(kube.DebugModeCopy, errors.New("x"), "namespaces y") || !isNamespaceNotFoundErr(kube.DebugModeNode, apierrors.NewNotFound(gr, "ns"), `namespaces "ns" not found`) {
		t.Error("namespace not found")
	}
	if r, code, msg := classifyDebugCreateErr(kube.DebugModeNode, "ns", &kube.StatusError{Code: 403, Message: "violates PodSecurity"}); r != "pod_security" || code != 403 || !strings.Contains(msg, "ns") {
		t.Errorf("%s %d %s", r, code, msg)
	}
	if r, _, _ := classifyDebugCreateErr(kube.DebugModeCopy, "ns", errors.New("boom")); r != "" {
		t.Errorf("%q", r)
	}
	identity := identityErr(t)
	if kubeErrMsg(identity) != "not allowed for this user" || debugAttachErrMsg(identity) != "not allowed for this user" {
		t.Error("identity refusal")
	}
	if got := debugAttachErrMsg(&kube.StatusError{Message: "nope"}); got != "nope" {
		t.Errorf("%q", got)
	}
	long := "a" + strings.Repeat("é", 400) + "b"
	if got := debugAttachErrMsg(errors.New(long)); !strings.HasPrefix(got, "debug attach failed: ...é") || len(got) > 330 {
		t.Errorf("%d %q", len(got), got[:40])
	}
}

// identityErr is the factory's own refusal of an identity.
func identityErr(t *testing.T) error {
	t.Helper()
	f, err := kube.NewImpersonatingFactory(&rest.Config{Host: "http://127.0.0.1:1"}, "x", kube.DefaultGroups, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.For(kube.Identity{Username: "system:admin"})
	if !kube.IsIdentityError(err) {
		t.Fatalf("not an identity error: %v", err)
	}
	return err
}

// The hub's stream source hands every call to the cluster client.
func TestClientSourceDebugCallsReachTheCluster(t *testing.T) {
	f := kube.NewDevFactoryForConfig(&rest.Config{Host: "http://127.0.0.1:1"})
	cli, err := f.For(kube.DevIdentity())
	if err != nil {
		t.Fatal(err)
	}
	s := clientSource{cli}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, e1 := s.AddEphemeralContainer(ctx, "ns", "p", kube.EphemeralSpec{Image: "busybox"})
	_, _, e2 := s.CreateDebugCopy(ctx, "ns", "p", kube.CopyOptions{Image: "busybox"})
	_, _, e3 := s.CreateNodeDebugPod(ctx, "ns", "n", kube.NodeOptions{Image: "busybox"})
	e4 := s.WaitContainerRunning(ctx, "ns", "p", "c", kube.ContainerRegular, func(string) {})
	_, e5 := s.Attach(ctx, "ns", "p", "c", kube.ExecOptions{Stdin: strings.NewReader(""), Stdout: io.Discard})
	e6 := s.DeleteDebugPod(ctx, "ns", "p")
	for i, err := range []error{e1, e2, e3, e4, e5, e6} {
		if err == nil {
			t.Errorf("call %d did not reach the unreachable cluster", i+1)
		}
	}
}

type lockedBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func TestSlogAuditorWritesTargetAndDetail(t *testing.T) {
	var b lockedBuf
	SlogAuditor{Logger: slog.New(slog.NewTextHandler(&b, nil))}.Audit(context.Background(), AuditEvent{Action: "debug.start", Target: "app", Detail: "d=1"})
	if got := b.b.String(); !strings.Contains(got, "target=app") || !strings.Contains(got, `detail="d=1"`) {
		t.Fatal(got)
	}
}
