package ws

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
)

// An API server failure keeps its code and reason in the err and stale bodies.
func TestAPIServerFailureBodies(t *testing.T) {
	for name, tt := range map[string]struct {
		err  error
		want []string
	}{
		"timeout with a message": {&kube.StatusError{Code: 504, Reason: "Timeout", Message: "too slow"}, []string{`"code":504`, ReasonAPIServerTimeout, "too slow"}},
		"timeout":                {context.DeadlineExceeded, []string{`"code":504`, ReasonAPIServerTimeout, "did not answer in time"}},
		"unavailable":            {&kube.StatusError{Code: 503, Message: "down"}, []string{`"code":503`, ReasonAPIServerUnavailable, "down"}},
		"other status":           {&kube.StatusError{Code: 409, Message: "conflict"}, []string{`"code":409`, "conflict"}},
		"unreachable":            {errors.New("dial"), []string{`"code":503`, ReasonAPIServerUnavailable, "cannot reach"}},
	} {
		t.Run(name, func(t *testing.T) {
			bodies := map[string]string{"err": string(failBody(tt.err)), "stale": string(staleFrom(tt.err))}
			// streams report an unknown failure through errFrame, not here.
			if _, ok := kube.AsStatus(tt.err); ok || kube.IsTimeout(tt.err) {
				bodies["stream"] = string(streamErrFrame("s1", tt.err))
			}
			for kind, got := range bodies {
				for _, want := range tt.want {
					if !strings.Contains(got, want) {
						t.Errorf("%s: %s lacks %q", kind, got, want)
					}
				}
			}
		})
	}
}

func TestDebugCreateRefusalTexts(t *testing.T) {
	reason, code, msg := classifyDebugCreateErr(kube.DebugModeCopy, "team", &kube.StatusError{Code: 403, Message: "violates PodSecurity baseline"})
	if reason != "pod_security" || code != http.StatusForbidden || !strings.Contains(msg, "restricted profile") || !strings.Contains(msg, `"team"`) {
		t.Errorf("%s %d %s", reason, code, msg)
	}
	missing := apierrors.NewNotFound(schema.GroupResource{Resource: "namespaces"}, "team")
	if !isNamespaceNotFoundErr(kube.DebugModeCopy, missing, `namespaces "team" not found`) ||
		isNamespaceNotFoundErr(kube.DebugModeCopy, missing, `pods "p" not found`) {
		t.Error("only a missing namespace counts in copy mode")
	}
}

// The per-connection cap still holds when the per-user quota has room, and the
// quota taken for the refused session is given back.
func TestConnectionTerminalCapRefusesAndAudits(t *testing.T) {
	for name, tt := range map[string]struct {
		msg    ClientMsg
		action string
	}{
		"shell": {ClientMsg{ID: "x", NS: "a", Pod: "p", Command: []string{"sh"}}, "exec"},
		"debug": {ClientMsg{ID: "x", NS: "a", Pod: "p", Mode: "ephemeral", Image: config.DefaultDebug().Images[0].Image, Profile: "general", Command: []string{"sh"}}, "debug"},
	} {
		t.Run(name, func(t *testing.T) {
			aud := &recAuditor{}
			c := unitConn(context.Background())
			defer c.cancel()
			c.id = kube.DevIdentity()
			c.h = &Handler{
				Streams: func(kube.Identity) (Streamer, error) { return newFakeDebugStreamer(), nil },
				Auditor: aud, Dev: true, ExecEnabled: true, DebugEnabled: true, DebugConfig: config.DefaultDebug(),
				MaxExec: 2, MaxExecPerUser: 2,
			}
			// Ended shells that still await their last frame.
			for _, id := range []string{"a", "b"} {
				c.streams[id] = &ioStream{id: id, exec: true}
			}
			if tt.action == "exec" {
				c.exec(tt.msg)
			} else {
				c.debug(tt.msg)
			}
			got := queued(t, c)
			if len(got) != 1 || got[0].T != "err" || got[0].Code != http.StatusTooManyRequests || got[0].Reason != ReasonTooManyTerminals {
				t.Fatalf("%+v", got)
			}
			evs := aud.events()
			if len(evs) != 1 || !strings.HasPrefix(evs[0].Action, tt.action) || evs[0].Outcome != "denied: "+ReasonTooManyTerminals {
				t.Fatalf("audit %+v", evs)
			}
			for range 2 {
				if _, _, ok := c.h.takeShell(c.id.Username); !ok {
					t.Fatal("the refused session kept its slot")
				}
			}
		})
	}
}

func TestNodeDebugRefusedWhileDebugIsOffSaysHowToTurnItOn(t *testing.T) {
	ds := newFakeDebugStreamer()
	c, _, aud := debugServer(t, ds, func(h *Handler) {
		h.ClusterDebugFn = func(string) ClusterDebug { return ClusterDebug{} }
	})
	write(t, c, nodeDebugMsg)
	f := readDebugFrame(t, c)
	if f.T != "err" || f.Code != 403 || f.Reason != "feature_disabled" || !strings.Contains(f.Message, "Node debug") {
		t.Fatalf("%+v", f)
	}
	if evs := waitAuditCount(t, aud, 1); evs[0].Outcome != "denied: feature_disabled" {
		t.Fatalf("audit %+v", evs)
	}
}

// A debug session is checked for attach on its own pod; one whose pod is not
// made yet is left alone.
func TestAccessCheckOfDebugSessions(t *testing.T) {
	as := &accessStreamer{fakeStreamer: &fakeStreamer{}}
	c := accessConn(t, func(kube.Identity) (Streamer, error) { return as, nil }, false)
	c.streams["pending"] = &ioStream{id: "pending", debug: true, exec: true, ns: "a"}
	c.streams["run"] = &ioStream{id: "run", debug: true, exec: true, ns: "a", pod: "dbg"}
	c.checkAccess(context.Background(), map[any]int{})
	if len(as.asked) == 0 || slices.ContainsFunc(as.asked, func(q kube.Access) bool { return q.Subresource != "attach" || q.Name != "dbg" }) {
		t.Fatalf("asked %+v", as.asked)
	}
}

// A debug session that ends by itself or with its cluster records why, and the
// pod is deleted.
func TestDebugEndReasons(t *testing.T) {
	ds := newFakeDebugStreamer()
	up := make(chan struct{})
	ds.attachFn = func(ctx context.Context, _, _, _ string, _ kube.ExecOptions) (int, error) {
		close(up)
		<-ctx.Done()
		return 0, ctx.Err()
	}
	c, hd, aud := debugServer(t, ds, func(h *Handler) { h.DebugConfig.NodeEnabled = true })
	write(t, c, nodeDebugMsg)
	<-up
	for _, conn := range hd.openConns(func(*conn) bool { return true }) {
		conn.clusterGone()
	}
	evs := waitAuditCount(t, aud, 2)
	if last := evs[len(evs)-1]; last.Action != "debug.end" || last.Outcome != endCluster || last.Reason != endCluster || last.Cleanup != "deleted" {
		t.Fatalf("audit %+v", last)
	}
}

// A client that leaves while the pod is being made is recorded as disconnected.
func TestDebugClientLeavesWhileThePodIsMade(t *testing.T) {
	ds := newFakeDebugStreamer()
	slow := slowCreate{ds, make(chan struct{})}
	c, _, aud := debugServer(t, ds, func(h *Handler) {
		h.DebugConfig.NodeEnabled = true
		h.Streams = func(kube.Identity) (Streamer, error) { return slow, nil }
	})
	write(t, c, nodeDebugMsg)
	<-slow.creating
	c.CloseNow()
	evs := waitAuditCount(t, aud, 1)
	if last := evs[len(evs)-1]; last.Reason != endDisconnected || last.Outcome != "error" {
		t.Fatalf("audit %+v", last)
	}
}

// Nothing is queued for a connection that is closing.
func TestDebugFinalFrameDroppedForAClosingConnection(t *testing.T) {
	c := unitConn(context.Background())
	c.cancel()
	st := &ioStream{id: "d"}
	c.streams["d"] = st
	c.sendDebugFinal(st, errFrame("d", 500, "x"))
	if got := queued(t, c); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}
