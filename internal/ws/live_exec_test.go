package ws

import (
	"context"
	"io"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

func pipeLogs() (*fakeStreamer, *io.PipeWriter) {
	pr, pw := io.Pipe()
	fs := &fakeStreamer{logs: func(ctx context.Context, _, _ string, _ kube.LogOptions) (io.ReadCloser, error) {
		go func() { <-ctx.Done(); _ = pw.Close() }()
		return pr, nil
	}}
	return fs, pw
}

// CloseShells ends open shells with 403 feature_disabled and audits the end
// reason, while leaving log streams and subscriptions on the same socket alive.
func TestCloseShellsEndsOnlyShells(t *testing.T) {
	fs, logW := pipeLogs()
	aud := &recAuditor{}
	src := newFakeSource([]kube.Row{testRow("u1", "a", "x")})
	url, hd := limitServer(t, limitHub(src, HubOptions{}), func(h *Handler) {
		h.Streams = func(kube.Identity) (Streamer, error) { return fs, nil }
		h.ExecEnabled, h.Dev, h.Auditor = true, true, aud
	})
	c, _, err := dial(t, url, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })

	openShell(t, c, "sh")
	write(t, c, `{"op":"logs","id":"lg","ns":"team-a","pod":"p","container":"app","follow":true}`)
	write(t, c, `{"op":"sub","id":"tb","gvr":"v1/configmaps","ns":"team-a"}`)

	// Wait for the subscription snapshot and its underlying watch stream.
	var watchStream *fakeStream
	for {
		f := readFrame(t, c)
		if f.ID == "tb" && f.T == "rows" {
			break
		}
	}
	select {
	case watchStream = <-src.streams:
	case <-time.After(hangGuard):
		t.Fatal("timed out waiting for watch stream")
	}

	// Confirm the log stream is active before CloseShells.
	if _, err := io.WriteString(logW, "before-close\n"); err != nil {
		t.Fatal(err)
	}
	for {
		f := readFrame(t, c)
		if f.ID == "lg" && f.T == "log" && slices.Contains(f.Lines, "before-close") {
			break
		}
	}

	hd.CloseShells()

	// The shell gets err 403 feature_disabled.
	for {
		f := readFrame(t, c)
		if f.ID == "sh" {
			if f.T != "err" || f.Code != http.StatusForbidden || f.Reason != "feature_disabled" {
				t.Fatalf("shell close frame = %+v, want err 403 feature_disabled", f)
			}
			break
		}
		if f.T == "err" {
			t.Fatalf("unexpected error frame for non-shell stream: %+v", f)
		}
	}

	var end AuditEvent
	waitUntil(t, "exec.end feature_disabled", func() (ok bool) {
		end, ok = ended(aud)
		return ok
	})
	if end.Outcome != "feature_disabled" || end.Reason != "feature_disabled" {
		t.Fatalf("exec.end audit = %+v, want outcome/reason feature_disabled", end)
	}
	waitUntil(t, "shell slot released", func() bool {
		hd.mu.Lock()
		defer hd.mu.Unlock()
		return hd.shells["dev"] == 0
	})

	// Both the log stream and the watch subscription stay open and deliver data.
	if _, err := io.WriteString(logW, "after-close\n"); err != nil {
		t.Fatal(err)
	}
	watchStream.ev <- kube.Event{Type: kube.Added, Rows: []kube.Row{testRow("u2", "b", "y")}}

	gotLog, gotSub := false, false
	deadline := time.Now().Add(hangGuard)
	for !(gotLog && gotSub) {
		f, _, ok := readAny(t, c, time.Until(deadline))
		if !ok {
			t.Fatalf("timed out waiting for remaining streams (log=%v sub=%v)", gotLog, gotSub)
		}
		if f.T == "err" {
			t.Fatalf("non-shell stream errored after CloseShells: %+v", f)
		}
		if f.ID == "lg" && f.T == "log" && slices.Contains(f.Lines, "after-close") {
			gotLog = true
		}
		if f.ID == "tb" && (f.T == "diff" || f.T == "rows") {
			gotSub = true
		}
	}
	if n := hd.Hub.Watches(); n != 1 {
		t.Fatalf("watches = %d, want 1", n)
	}
}

// A shell that slipped past CloseShells is closed by the periodic access
// re-check when ExecEnabledFn turns false, even while RBAC still allows exec.
func TestAccessRecheckEndsShellWhenExecDisabled(t *testing.T) {
	fs, logW := pipeLogs()
	as := &accessStreamer{fakeStreamer: fs}
	aud := &recAuditor{}
	var execOn atomic.Bool
	execOn.Store(true)

	c, _ := streamServer(t, fs, func(h *Handler) {
		h.Streams = func(kube.Identity) (Streamer, error) { return as, nil }
		h.ExecEnabledFn = execOn.Load
		h.AccessInterval = 20 * time.Millisecond
		h.Auditor = aud
	})

	openShell(t, c, "sh")
	write(t, c, `{"op":"logs","id":"lg","ns":"team-a","pod":"p","container":"app","follow":true}`)
	if _, err := io.WriteString(logW, "log-up\n"); err != nil {
		t.Fatal(err)
	}
	for {
		f := readFrame(t, c)
		if f.ID == "lg" && f.T == "log" {
			break
		}
	}

	// Switch exec off without calling CloseShells.
	execOn.Store(false)

	for {
		f := readFrame(t, c)
		if f.ID == "sh" {
			if f.T != "err" || f.Code != http.StatusForbidden || f.Reason != "feature_disabled" {
				t.Fatalf("recheck frame = %+v, want err 403 feature_disabled", f)
			}
			break
		}
		if f.T == "err" {
			t.Fatalf("unexpected error frame: %+v", f)
		}
	}

	waitUntil(t, "exec.end feature_disabled", func() bool {
		e, ok := ended(aud)
		return ok && e.Outcome == "feature_disabled"
	})

	// The log stream on the same socket still works.
	if _, err := io.WriteString(logW, "still-here\n"); err != nil {
		t.Fatal(err)
	}
	for {
		f := readFrame(t, c)
		if f.T == "err" {
			t.Fatalf("log stream closed unexpectedly: %+v", f)
		}
		if f.ID == "lg" && f.T == "log" && slices.Contains(f.Lines, "still-here") {
			break
		}
	}
}

// Shortening ExecIdleFn applies to a shell that was opened under the longer timeout.
func TestShortenedExecIdleAppliesToOpenShell(t *testing.T) {
	fs := &fakeStreamer{}
	aud := &recAuditor{}
	var idle atomic.Int64
	// 3s initial timeout -> 300ms ticker; shortening to 40ms must end well before 3s.
	idle.Store(int64(3 * time.Second))

	c, _ := streamServer(t, fs, func(h *Handler) {
		h.ExecEnabled = true
		h.ExecMaxLifetime = time.Hour
		h.ExecIdleFn = func() time.Duration { return time.Duration(idle.Load()) }
		h.Auditor = aud
	})

	openShell(t, c, "sh")
	idle.Store(int64(40 * time.Millisecond))

	f, _, ok := readAny(t, c, 1500*time.Millisecond)
	if !ok {
		t.Fatal("open shell did not expire after ExecIdleFn was shortened")
	}
	if f.T != "err" || f.ID != "sh" || f.Code != http.StatusRequestTimeout || f.Reason != "idle_timeout" {
		t.Fatalf("frame = %+v, want err 408 idle_timeout", f)
	}
	waitUntil(t, "exec.end idle_timeout", func() bool {
		e, ok := ended(aud)
		return ok && e.Outcome == "idle_timeout"
	})
}
