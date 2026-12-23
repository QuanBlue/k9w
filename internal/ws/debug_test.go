package ws

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/roles"
)

type debugFrame struct {
	ID        string `json:"id"`
	T         string `json:"t"`
	Code      int    `json:"code"`
	Reason    string `json:"reason"`
	Message   string `json:"message"`
	Text      string `json:"text"`
	NS        string `json:"ns"`
	Pod       string `json:"pod"`
	Container string `json:"container"`
	Cleanup   string `json:"cleanup"`
}

func readDebugAny(t *testing.T, c *websocket.Conn, d time.Duration) (debugFrame, []byte, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	typ, b, err := readSkipTerm(ctx, c)
	if err != nil {
		return debugFrame{}, nil, false
	}
	if typ == websocket.MessageBinary {
		return debugFrame{}, b, true
	}
	var f debugFrame
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatalf("bad frame %s: %v", b, err)
	}
	return f, nil, true
}

func readDebugFrame(t *testing.T, c *websocket.Conn) debugFrame {
	t.Helper()
	f, bin, ok := readDebugAny(t, c, hangGuard)
	if !ok {
		t.Fatal("timed out waiting for debug text frame")
	}
	if bin != nil {
		t.Fatalf("expected text frame, got binary %q", bin)
	}
	return f
}

func sendBin(t *testing.T, c *websocket.Conn, id string, payload []byte) {
	t.Helper()
	if err := c.Write(context.Background(), websocket.MessageBinary, encodeBinary(id, payload)); err != nil {
		t.Fatalf("write binary %q: %v", id, err)
	}
}

type fakeDebugStreamer struct {
	*fakeStreamer

	mu sync.Mutex

	addCalls    int
	copyCalls   int
	nodeCalls   int
	waitCalls   int
	attachCalls int
	deleteCalls []string

	lastEphemeral kube.EphemeralSpec
	lastCopy      kube.CopyOptions
	lastNode      kube.NodeOptions
	lastNodeNS    string

	addErr    error
	copyErr   error
	nodeErr   error
	waitFn    func(ctx context.Context, ns, pod, ctr string, kind kube.ContainerKind, progress func(string)) error
	attachFn  func(ctx context.Context, ns, pod, ctr string, o kube.ExecOptions) (int, error)
	deleteErr error
	deletedCh chan string
}

func newFakeDebugStreamer() *fakeDebugStreamer {
	return &fakeDebugStreamer{
		fakeStreamer: &fakeStreamer{},
		deletedCh:    make(chan string, 16),
	}
}

func (f *fakeDebugStreamer) totalCreates() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.addCalls + f.copyCalls + f.nodeCalls
}

func (f *fakeDebugStreamer) AddEphemeralContainer(_ context.Context, ns, pod string, spec kube.EphemeralSpec) (string, error) {
	f.mu.Lock()
	f.addCalls++
	f.lastEphemeral = spec
	err := f.addErr
	f.mu.Unlock()
	if err != nil {
		return "", err
	}
	return "debugger-eph1", nil
}

func (f *fakeDebugStreamer) CreateDebugCopy(_ context.Context, ns, src string, o kube.CopyOptions) (string, string, error) {
	f.mu.Lock()
	f.copyCalls++
	f.lastCopy = o
	err := f.copyErr
	f.mu.Unlock()
	if err != nil {
		return "", "", err
	}
	ctr := "debugger-cpy1"
	if o.AttachTo != "" && o.AttachTo != "debug" {
		ctr = o.AttachTo
	}
	return src + "-debug-11111", ctr, nil
}

func (f *fakeDebugStreamer) CreateNodeDebugPod(_ context.Context, ns, node string, o kube.NodeOptions) (string, string, error) {
	f.mu.Lock()
	f.nodeCalls++
	f.lastNode = o
	f.lastNodeNS = ns
	err := f.nodeErr
	f.mu.Unlock()
	if err != nil {
		return "", "", err
	}
	return "node-debugger-" + node + "-11111", "debugger-nod1", nil
}

func (f *fakeDebugStreamer) WaitContainerRunning(ctx context.Context, ns, pod, container string, kind kube.ContainerKind, progress func(string)) error {
	f.mu.Lock()
	f.waitCalls++
	fn := f.waitFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, ns, pod, container, kind, progress)
	}
	if progress != nil {
		progress("pulling image busybox:1.36")
	}
	return nil
}

func (f *fakeDebugStreamer) Attach(ctx context.Context, ns, pod, container string, o kube.ExecOptions) (int, error) {
	f.mu.Lock()
	f.attachCalls++
	fn := f.attachFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, ns, pod, container, o)
	}
	return f.fakeStreamer.Exec(ctx, ns, pod, o)
}

func (f *fakeDebugStreamer) DeleteDebugPod(_ context.Context, ns, name string) error {
	f.mu.Lock()
	f.deleteCalls = append(f.deleteCalls, ns+"/"+name)
	err := f.deleteErr
	f.mu.Unlock()
	select {
	case f.deletedCh <- ns + "/" + name:
	default:
	}
	return err
}

func (f *fakeDebugStreamer) gotDeletes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.deleteCalls)
}

func debugServer(t *testing.T, ds *fakeDebugStreamer, opt func(*Handler)) (*websocket.Conn, *Handler, *recAuditor) {
	t.Helper()
	h := testHub(newFakeSource())
	t.Cleanup(h.Close)
	aud := &recAuditor{}
	srv := httptest.NewServer(nil)
	hd := &Handler{
		Hub:          h,
		Origin:       srv.URL,
		MaxSubs:      8,
		MaxExec:      2,
		Identify:     func(*http.Request) (kube.Identity, error) { return kube.DevIdentity(), nil },
		Streams:      func(kube.Identity) (Streamer, error) { return ds, nil },
		Auditor:      aud,
		Dev:          true,
		ExecEnabled:  true,
		DebugEnabled: true,
		DebugConfig:  config.DefaultDebug(),
		hangupWait:   30 * time.Millisecond,
	}
	if opt != nil {
		opt(hd)
	}
	srv.Config.Handler = hd
	t.Cleanup(srv.Close)
	c, _, err := dial(t, srv.URL, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	return c, hd, aud
}

func waitAuditCount(t *testing.T, aud *recAuditor, n int) []AuditEvent {
	t.Helper()
	deadline := time.Now().Add(hangGuard)
	for time.Now().Before(deadline) {
		evs := aud.events()
		if len(evs) >= n {
			return evs
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("got %d audit events, want >= %d: %+v", len(aud.events()), n, aud.events())
	return nil
}

func TestDebugGateOrder(t *testing.T) {
	// Gate 1: feature flags (beats step-up, bad image, bad profile, role).
	t.Run("gate1 feature_disabled", func(t *testing.T) {
		for name, tc := range map[string]struct {
			exec, dbg, node bool
			msg             string
			wantSubstr      string
		}{
			"exec off, debug on": {false, true, false, `{"op":"debug","id":"1","mode":"ephemeral","ns":"default","pod":"p","image":"evil:1","profile":"sysadmin","cols":80,"rows":24}`, "feature-exec"},
			"exec on, debug off": {true, false, false, `{"op":"debug","id":"1","mode":"copy","ns":"default","pod":"p","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`, "feature-debug"},
			"node off":           {true, true, false, `{"op":"debug","id":"1","mode":"node","node":"n1","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`, "Admin > Clusters > Edit > Debug"},
			"node on, debug off": {true, false, true, `{"op":"debug","id":"1","mode":"node","node":"n1","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`, "feature-debug"},
			"node on, exec off":  {false, true, true, `{"op":"debug","id":"1","mode":"node","node":"n1","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`, "feature-exec"},
		} {
			t.Run(name, func(t *testing.T) {
				ds := newFakeDebugStreamer()
				c, _, aud := debugServer(t, ds, func(h *Handler) {
					h.Dev = false // step-up would also fail if Gate 1 did not run first
					h.StepUp = func(*http.Request) error { return errors.New("no stepup") }
					h.ExecEnabled = tc.exec
					h.DebugEnabled = tc.dbg
					h.DebugConfig.NodeEnabled = tc.node
				})
				write(t, c, tc.msg)
				f := readDebugFrame(t, c)
				if f.T != "err" || f.Code != 403 || f.Reason != "feature_disabled" || !strings.Contains(f.Message, tc.wantSubstr) {
					t.Fatalf("got %+v, want 403 feature_disabled mentioning %q", f, tc.wantSubstr)
				}
				if ds.totalCreates() != 0 {
					t.Fatalf("created %d objects on refusal", ds.totalCreates())
				}
				evs := waitAuditCount(t, aud, 1)
				if evs[0].Action != "debug.start" || evs[0].Outcome != "denied: feature_disabled" {
					t.Fatalf("audit = %+v", evs[0])
				}
			})
		}
	})

	// Gate 2: two-factor step-up (beats bad image/profile/role).
	t.Run("gate2 stepup_required", func(t *testing.T) {
		ds := newFakeDebugStreamer()
		c, _, aud := debugServer(t, ds, func(h *Handler) {
			h.Dev = false
			h.StepUp = func(*http.Request) error { return errors.New("expired") }
		})
		write(t, c, `{"op":"debug","id":"1","mode":"ephemeral","ns":"default","pod":"p","image":"evil:1","profile":"sysadmin","cols":80,"rows":24}`)
		f := readDebugFrame(t, c)
		if f.T != "err" || f.Code != 401 || f.Reason != "stepup_required" {
			t.Fatalf("got %+v, want 401 stepup_required", f)
		}
		if ds.totalCreates() != 0 {
			t.Fatal("created on stepup refusal")
		}
		evs := waitAuditCount(t, aud, 1)
		if evs[0].Outcome != "denied: stepup_required" {
			t.Fatalf("audit = %+v", evs[0])
		}
	})

	// Gate 3: session re-check closes socket and audits.
	t.Run("gate3 session_invalid", func(t *testing.T) {
		ds := newFakeDebugStreamer()
		c, _, aud := debugServer(t, ds, func(h *Handler) {
			h.Recheck = func(*http.Request) error { return errors.New("revoked") }
		})
		write(t, c, `{"op":"debug","id":"1","mode":"ephemeral","ns":"default","pod":"p","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`)
		evs := waitAuditCount(t, aud, 1)
		if evs[0].Outcome != "denied: session_invalid" || ds.totalCreates() != 0 {
			t.Fatalf("audit=%+v creates=%d", evs[0], ds.totalCreates())
		}
	})

	// Gate 4: message validation.
	t.Run("gate4 validation", func(t *testing.T) {
		ds := newFakeDebugStreamer()
		c, _, aud := debugServer(t, ds, func(h *Handler) {
			h.DebugConfig.NodeEnabled = true
		})
		badMsgs := []string{
			`{"op":"debug","id":"1","mode":"bogus","ns":"default","pod":"p","image":"busybox:1.36","profile":"general"}`,
			`{"op":"debug","id":"1","mode":"ephemeral","ns":"default","pod":"p","image":"busybox:1.36","profile":"bogus"}`,
			`{"op":"debug","id":"1","mode":"ephemeral","ns":"","pod":"p","image":"busybox:1.36","profile":"general"}`,
			`{"op":"debug","id":"1","mode":"ephemeral","ns":"default","pod":"../x","image":"busybox:1.36","profile":"general"}`,
			`{"op":"debug","id":"1","mode":"ephemeral","ns":"default","pod":"p","target":"BAD","image":"busybox:1.36","profile":"general"}`,
			`{"op":"debug","id":"1","mode":"node","node":"../bad","image":"busybox:1.36","profile":"general"}`,
			`{"op":"debug","id":"1","mode":"ephemeral","ns":"default","pod":"p","image":"BAD IMAGE","profile":"general"}`,
			`{"op":"debug","id":"1","mode":"copy","ns":"default","pod":"p","image":"busybox:1.36","profile":"general","copy":{"setImage":{"app":"BAD IMAGE"}}}`,
			`{"op":"debug","id":"1","mode":"copy","ns":"default","pod":"p","image":"busybox:1.36","profile":"general","copy":{"replaceCommand":{"container":"BAD","command":["sh"]}}}`,
			`{"op":"debug","id":"1","mode":"ephemeral","ns":"default","pod":"p","image":"busybox:1.36","profile":"general","cols":9999,"rows":24}`,
		}
		for _, m := range badMsgs {
			write(t, c, m)
			f := readDebugFrame(t, c)
			if f.T != "err" || f.Code != 400 {
				t.Fatalf("%s -> %+v, want 400 err", m, f)
			}
		}
		if ds.totalCreates() != 0 {
			t.Fatalf("created %d objects on bad requests", ds.totalCreates())
		}
		waitAuditCount(t, aud, len(badMsgs))
	})

	// Gate 5: image allowlist (normalises docker.io/library/ and checks copy.setImage; beats Gate 6 sysadmin).
	t.Run("gate5 image_not_allowed", func(t *testing.T) {
		ds := newFakeDebugStreamer()
		c, _, aud := debugServer(t, ds, nil)

		// Disallowed main image + sysadmin -> image_not_allowed wins over profile_not_allowed.
		write(t, c, `{"op":"debug","id":"1","mode":"ephemeral","ns":"default","pod":"p","image":"evil/img:1","profile":"sysadmin","cols":80,"rows":24}`)
		if f := readDebugFrame(t, c); f.T != "err" || f.Code != 403 || f.Reason != "image_not_allowed" {
			t.Fatalf("main image got %+v", f)
		}

		// Allowed main image, disallowed copy.setImage -> image_not_allowed.
		write(t, c, `{"op":"debug","id":"2","mode":"copy","ns":"default","pod":"p","image":"docker.io/library/busybox:1.36","profile":"general","copy":{"setImage":{"app":"evil/img:2"}},"cols":80,"rows":24}`)
		if f := readDebugFrame(t, c); f.T != "err" || f.Code != 403 || f.Reason != "image_not_allowed" {
			t.Fatalf("setImage got %+v", f)
		}
		if ds.totalCreates() != 0 {
			t.Fatal("created on disallowed image")
		}
		evs := waitAuditCount(t, aud, 2)
		for _, ev := range evs {
			if ev.Outcome != "denied: image_not_allowed" {
				t.Fatalf("audit = %+v", ev)
			}
		}
	})

	// Gate 6: sysadmin profile refused unless enabled (beats Gate 7 role_required).
	t.Run("gate6 profile_not_allowed", func(t *testing.T) {
		ds := newFakeDebugStreamer()
		c, _, aud := debugServer(t, ds, func(h *Handler) {
			h.Dev = false
			h.StepUp = func(*http.Request) error { return nil }
			h.Identify = func(*http.Request) (kube.Identity, error) {
				return kube.Identity{Username: "ed", Groups: []string{"k9w:editor"}, Member: []string{"k9w:editor"}}, nil
			}
			h.DebugConfig.NodeEnabled = true
		})
		write(t, c, `{"op":"debug","id":"1","mode":"node","node":"n1","image":"busybox:1.36","profile":"sysadmin","cols":80,"rows":24}`)
		if f := readDebugFrame(t, c); f.T != "err" || f.Code != 403 || f.Reason != "profile_not_allowed" {
			t.Fatalf("got %+v, want 403 profile_not_allowed", f)
		}
		if ds.totalCreates() != 0 {
			t.Fatal("created on profile_not_allowed")
		}
		evs := waitAuditCount(t, aud, 1)
		if evs[0].Outcome != "denied: profile_not_allowed" {
			t.Fatalf("audit = %+v", evs[0])
		}
	})

	// Gate 7: node mode requires admin or cluster-admin of this cluster.
	t.Run("gate7 role_required", func(t *testing.T) {
		for name, id := range map[string]kube.Identity{
			"editor":          {Username: "ed", Groups: []string{"k9w:editor"}, Member: []string{"k9w:editor"}},
			"viewer":          {Username: "vw", Groups: []string{"k9w:viewer"}, Member: []string{"k9w:viewer"}},
			"ns-scoped admin": {Username: "na", Groups: []string{"k9w:ns:default:admin"}, Member: []string{"ops"}},
			"lowered super":   {Username: "su", Groups: []string{"k9w:editor"}, Member: []string{roles.SuperAdmin}},
		} {
			t.Run(name, func(t *testing.T) {
				ds := newFakeDebugStreamer()
				c, _, aud := debugServer(t, ds, func(h *Handler) {
					h.Dev = false
					h.StepUp = func(*http.Request) error { return nil }
					h.Identify = func(*http.Request) (kube.Identity, error) { return id, nil }
					h.DebugConfig.NodeEnabled = true
				})
				write(t, c, `{"op":"debug","id":"1","mode":"node","node":"n1","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`)
				if f := readDebugFrame(t, c); f.T != "err" || f.Code != 403 || f.Reason != "role_required" {
					t.Fatalf("got %+v, want 403 role_required", f)
				}
				if ds.totalCreates() != 0 {
					t.Fatal("created on role_required")
				}
				evs := waitAuditCount(t, aud, 1)
				if evs[0].Outcome != "denied: role_required" {
					t.Fatalf("audit = %+v", evs[0])
				}
			})
		}

		// debug-node-role: who passes IsNodeDebugAdmin under each value.
		clusterAdmin := kube.Identity{Groups: []string{roles.ClusterAdmin}, Member: []string{"ops"}}
		wideAdmin := kube.Identity{Groups: []string{"k9w:admin"}, Member: []string{"ops"}}
		super := kube.Identity{Groups: []string{"k9w:admin"}, Member: []string{roles.SuperAdmin}}
		editor := kube.Identity{Groups: []string{"k9w:editor"}, Member: []string{"ops"}}
		for _, tc := range []struct {
			role                       string
			cluster, wide, sup, editor bool
		}{
			{config.DebugNodeRoleAdmin, true, true, true, false},
			{"", true, true, true, false},
			{config.DebugNodeRoleClusterAdmin, true, false, true, false},
			{config.DebugNodeRoleSuperAdmin, false, false, true, false},
		} {
			got := [4]bool{IsNodeDebugAdmin(clusterAdmin, tc.role), IsNodeDebugAdmin(wideAdmin, tc.role), IsNodeDebugAdmin(super, tc.role), IsNodeDebugAdmin(editor, tc.role)}
			if want := [4]bool{tc.cluster, tc.wide, tc.sup, tc.editor}; got != want {
				t.Fatalf("role %q: got %v, want %v (cluster-admin, admin, super-admin, editor)", tc.role, got, want)
			}
		}
	})

	// Gate 8: protected namespace (both pod ns and debug-node-namespace).
	t.Run("gate8 namespace_protected", func(t *testing.T) {
		ds := newFakeDebugStreamer()
		var gotNS []string
		c, _, aud := debugServer(t, ds, func(h *Handler) {
			h.DebugConfig.NodeEnabled = true
			h.DebugConfig.NodeNamespace = "kube-system"
			h.Protect = func(_ kube.Identity, _, op, ns, _ string) string {
				if op == "debug" && (ns == "k9w" || ns == "kube-system") {
					gotNS = append(gotNS, ns)
					return "namespace " + ns + " is protected"
				}
				return ""
			}
		})
		write(t, c, `{"op":"debug","id":"1","mode":"ephemeral","ns":"k9w","pod":"p","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`)
		if f := readDebugFrame(t, c); f.T != "err" || f.Code != 403 || f.Reason != "namespace_protected" {
			t.Fatalf("ephemeral protected got %+v", f)
		}
		write(t, c, `{"op":"debug","id":"2","mode":"node","node":"n1","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`)
		if f := readDebugFrame(t, c); f.T != "err" || f.Code != 403 || f.Reason != "namespace_protected" {
			t.Fatalf("node protected got %+v", f)
		}
		if ds.totalCreates() != 0 || !slices.Equal(gotNS, []string{"k9w", "kube-system"}) {
			t.Fatalf("creates=%d gotNS=%v", ds.totalCreates(), gotNS)
		}
		evs := waitAuditCount(t, aud, 2)
		for _, ev := range evs {
			if ev.Outcome != "denied: namespace_protected" {
				t.Fatalf("audit = %+v", ev)
			}
		}
	})

	// Shell limit shared between exec and debug.
	t.Run("too_many_terminals shared with exec", func(t *testing.T) {
		ds := newFakeDebugStreamer()
		c, _, aud := debugServer(t, ds, func(h *Handler) {
			h.MaxExec = 1
			h.MaxExecPerUser = 1
		})
		// Open 1 exec session.
		write(t, c, `{"op":"exec","id":"e1","ns":"default","pod":"p","container":"c","command":["sh"],"cols":80,"rows":24}`)
		// Wait until exec is active by sending an echo and receiving stdout.
		sendBin(t, c, "e1", []byte("echo up\n"))
		_, bin, ok := readDebugAny(t, c, hangGuard)
		if !ok || bin == nil {
			t.Fatal("exec did not respond")
		}
		// Debug session must hit too_many_terminals and create nothing.
		write(t, c, `{"op":"debug","id":"d1","mode":"ephemeral","ns":"default","pod":"p","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`)
		if f := readDebugFrame(t, c); f.T != "err" || f.Code != 429 || f.Reason != "too_many_terminals" {
			t.Fatalf("got %+v, want 429 too_many_terminals", f)
		}
		if ds.totalCreates() != 0 {
			t.Fatal("created on too_many_terminals")
		}
		evs := waitAuditCount(t, aud, 2)
		found := false
		for _, ev := range evs {
			if ev.Action == "debug.start" && ev.Outcome == "denied: too_many_terminals" {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing too_many_terminals audit: %+v", evs)
		}
		write(t, c, `{"op":"close","id":"e1"}`)
	})
}

func TestDebugFlowsAndCleanup(t *testing.T) {
	t.Run("ephemeral full flow", func(t *testing.T) {
		ds := newFakeDebugStreamer()
		c, _, aud := debugServer(t, ds, nil)

		write(t, c, `{"op":"debug","id":"d1","mode":"ephemeral","ns":"default","pod":"web-0","target":"app","image":"docker.io/library/busybox:1.36","profile":"netadmin","command":["sh"],"cols":100,"rows":30}`)

		// Progress frames then debugReady before binary terminal data.
		f1 := readDebugFrame(t, c)
		f2 := readDebugFrame(t, c)
		f3 := readDebugFrame(t, c)
		if f1.T != "debugStatus" || f2.T != "debugStatus" || f2.Text != "pulling image busybox:1.36" {
			t.Fatalf("status frames: %+v, %+v", f1, f2)
		}
		if f3.T != "debugReady" || f3.NS != "default" || f3.Pod != "web-0" || f3.Container != "debugger-eph1" {
			t.Fatalf("ready frame: %+v", f3)
		}

		write(t, c, `{"op":"resize","id":"d1","cols":120,"rows":40}`)
		sendBin(t, c, "d1", []byte("echo ok\n"))
		_, bin, ok := readDebugAny(t, c, hangGuard)
		if !ok || bin == nil {
			t.Fatal("expected binary stdout")
		}
		id, payload, err := decodeBinary(bin)
		if err != nil || id != "d1" || string(payload) != "ok\r\n" {
			t.Fatalf("stdout = %q %q %v", id, payload, err)
		}

		sendBin(t, c, "d1", []byte("exit 0\n"))
		exitF := readDebugFrame(t, c)
		if exitF.T != "exit" || exitF.Code != 0 || exitF.Cleanup != "ephemeral" {
			t.Fatalf("exit frame = %+v", exitF)
		}
		if len(ds.gotDeletes()) != 0 {
			t.Fatalf("ephemeral must not delete pod: %v", ds.gotDeletes())
		}
		evs := waitAuditCount(t, aud, 2)
		if evs[0].Action != "debug.start" || evs[0].Outcome != "started" || evs[0].Container != "debugger-eph1" ||
			evs[1].Action != "debug.end" || evs[1].Cleanup != "ephemeral" || evs[1].ExitCode == nil || *evs[1].ExitCode != 0 {
			t.Fatalf("audit = %+v", evs)
		}
	})

	t.Run("copy pod deleted on exit", func(t *testing.T) {
		ds := newFakeDebugStreamer()
		c, _, aud := debugServer(t, ds, nil)

		write(t, c, `{"op":"debug","id":"c1","mode":"copy","ns":"app","pod":"api-0","image":"busybox:1.36","profile":"general","copy":{"setImage":{"main":"alpine:3.21"},"replaceCommand":{"container":"main","command":["sleep","infinity"]}},"cols":80,"rows":24}`)
		for {
			f := readDebugFrame(t, c)
			if f.T == "debugReady" {
				if f.Pod != "api-0-debug-11111" || f.Container != "debugger-cpy1" || f.NS != "app" {
					t.Fatalf("ready = %+v", f)
				}
				break
			}
		}
		// Copy defaults must be true when omitted in JSON.
		ds.mu.Lock()
		co := ds.lastCopy
		ds.mu.Unlock()
		if !co.ShareProcesses || !co.StripLabels || !co.StripProbes || co.SetImage["main"] != "alpine:3.21" || co.ReplaceCommand == nil || co.ReplaceCommand.Container != "main" {
			t.Fatalf("copy options = %+v", co)
		}

		sendBin(t, c, "c1", []byte("exit 7\n"))
		exitF := readDebugFrame(t, c)
		if exitF.T != "exit" || exitF.Code != 7 || exitF.Cleanup != "deleted" {
			t.Fatalf("exit = %+v", exitF)
		}
		if !slices.Equal(ds.gotDeletes(), []string{"app/api-0-debug-11111"}) {
			t.Fatalf("deletes = %v", ds.gotDeletes())
		}
		evs := waitAuditCount(t, aud, 2)
		if evs[1].Action != "debug.end" || evs[1].Cleanup != "deleted" {
			t.Fatalf("audit = %+v", evs[1])
		}
	})

	t.Run("node cleanup failed reported on final frame", func(t *testing.T) {
		ds := newFakeDebugStreamer()
		ds.deleteErr = errors.New("boom")
		c, _, aud := debugServer(t, ds, func(h *Handler) {
			h.DebugConfig.NodeEnabled = true
			h.DebugConfig.NodeNamespace = "ops"
		})
		write(t, c, `{"op":"debug","id":"n1","mode":"node","node":"worker-1","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`)
		for {
			f := readDebugFrame(t, c)
			if f.T == "debugReady" {
				if f.NS != "ops" || f.Pod != "node-debugger-worker-1-11111" {
					t.Fatalf("ready = %+v", f)
				}
				break
			}
		}
		sendBin(t, c, "n1", []byte("exit 0\n"))
		exitF := readDebugFrame(t, c)
		if exitF.T != "exit" || exitF.Cleanup != "failed" {
			t.Fatalf("exit = %+v, want cleanup=failed", exitF)
		}
		evs := waitAuditCount(t, aud, 2)
		if evs[1].Cleanup != "failed" || evs[1].Outcome != "error" {
			t.Fatalf("audit = %+v", evs[1])
		}
	})

	t.Run("copy pod deleted on client close", func(t *testing.T) {
		ds := newFakeDebugStreamer()
		c, _, aud := debugServer(t, ds, nil)
		write(t, c, `{"op":"debug","id":"cl","mode":"copy","ns":"default","pod":"web-0","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`)
		for readDebugFrame(t, c).T != "debugReady" {
		}
		write(t, c, `{"op":"close","id":"cl"}`)
		select {
		case got := <-ds.deletedCh:
			if got != "default/web-0-debug-11111" {
				t.Fatalf("deleted %q", got)
			}
		case <-time.After(hangGuard):
			t.Fatal("copy pod was not deleted on close")
		}
		evs := waitAuditCount(t, aud, 2)
		if evs[1].Action != "debug.end" || evs[1].Reason != endClosed || evs[1].Cleanup != "deleted" {
			t.Fatalf("audit = %+v", evs[1])
		}
	})

	t.Run("copy pod deleted on disconnect", func(t *testing.T) {
		ds := newFakeDebugStreamer()
		c, _, aud := debugServer(t, ds, nil)
		write(t, c, `{"op":"debug","id":"dc","mode":"copy","ns":"default","pod":"web-0","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`)
		for readDebugFrame(t, c).T != "debugReady" {
		}
		_ = c.CloseNow()
		select {
		case got := <-ds.deletedCh:
			if got != "default/web-0-debug-11111" {
				t.Fatalf("deleted %q", got)
			}
		case <-time.After(hangGuard):
			t.Fatal("copy pod was not deleted on disconnect")
		}
		evs := waitAuditCount(t, aud, 2)
		if evs[1].Reason != endDisconnected || evs[1].Cleanup != "deleted" {
			t.Fatalf("audit = %+v", evs[1])
		}
	})

	t.Run("copy pod deleted on server shutdown", func(t *testing.T) {
		ds := newFakeDebugStreamer()
		c, hd, _ := debugServer(t, ds, nil)
		write(t, c, `{"op":"debug","id":"sd","mode":"copy","ns":"default","pod":"web-0","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`)
		for readDebugFrame(t, c).T != "debugReady" {
		}
		ctx, cancel := context.WithTimeout(context.Background(), hangGuard)
		defer cancel()
		if err := hd.Shutdown(ctx); err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
		if !slices.Equal(ds.gotDeletes(), []string{"default/web-0-debug-11111"}) {
			t.Fatalf("Shutdown did not wait for pod cleanup: %v", ds.gotDeletes())
		}
	})

	t.Run("idle timeout and CloseDebug carry cleanup on final err frame", func(t *testing.T) {
		ds := newFakeDebugStreamer()
		c, _, _ := debugServer(t, ds, func(h *Handler) {
			h.ExecIdleTimeout = 40 * time.Millisecond
		})
		write(t, c, `{"op":"debug","id":"it","mode":"copy","ns":"default","pod":"web-0","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`)
		for readDebugFrame(t, c).T != "debugReady" {
		}
		f := readDebugFrame(t, c)
		if f.T != "err" || f.Code != 408 || f.Reason != "idle_timeout" || f.Cleanup != "deleted" {
			t.Fatalf("idle frame = %+v", f)
		}

		// CloseDebug(false) (feature-debug turned off) ends ALL debug sessions including node.
		ds2 := newFakeDebugStreamer()
		c2, hd2, _ := debugServer(t, ds2, func(h *Handler) {
			h.DebugConfig.NodeEnabled = true
		})
		write(t, c2, `{"op":"debug","id":"cd","mode":"node","node":"n1","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`)
		for readDebugFrame(t, c2).T != "debugReady" {
		}
		hd2.CloseDebug(false)
		f2 := readDebugFrame(t, c2)
		if f2.T != "err" || f2.Code != 403 || f2.Reason != "feature_disabled" || f2.Cleanup != "deleted" {
			t.Fatalf("CloseDebug(false) node frame = %+v", f2)
		}

		// CloseDebug(true) (debug-node-enabled turned off) closes node sessions but NOT copy/ephemeral.
		ds3 := newFakeDebugStreamer()
		c3, hd3, _ := debugServer(t, ds3, func(h *Handler) {
			h.DebugConfig.NodeEnabled = true
		})
		write(t, c3, `{"op":"debug","id":"cp","mode":"copy","ns":"default","pod":"web-0","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`)
		for readDebugFrame(t, c3).T != "debugReady" {
		}
		write(t, c3, `{"op":"debug","id":"nd","mode":"node","node":"n1","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`)
		for readDebugFrame(t, c3).T != "debugReady" {
		}
		hd3.CloseDebug(true)
		f3 := readDebugFrame(t, c3)
		if f3.ID != "nd" || f3.T != "err" || f3.Code != 403 || f3.Reason != "feature_disabled" || f3.Cleanup != "deleted" {
			t.Fatalf("CloseDebug(true) frame = %+v", f3)
		}
		// Copy session must still be live after CloseDebug(true).
		sendBin(t, c3, "cp", []byte("exit 0\n"))
		f3Copy := readDebugFrame(t, c3)
		if f3Copy.ID != "cp" || f3Copy.T != "exit" || f3Copy.Cleanup != "deleted" {
			t.Fatalf("copy session should survive CloseDebug(true), got %+v", f3Copy)
		}
	})

	t.Run("wait failures clean up copy pod and map reasons", func(t *testing.T) {
		for name, tc := range map[string]struct {
			err        error
			wantCode   int
			wantReason string
		}{
			"pull_failed":   {&kube.DebugWaitError{Reason: "pull_failed", Message: "ErrImagePull"}, 502, "pull_failed"},
			"start_timeout": {&kube.DebugWaitError{Reason: "start_timeout", Message: "timed out"}, 504, "start_timeout"},
			"rbac":          {&kube.StatusError{Code: 403, Reason: "Forbidden", Message: "denied"}, 403, "rbac"},
		} {
			t.Run(name, func(t *testing.T) {
				ds := newFakeDebugStreamer()
				ds.waitFn = func(context.Context, string, string, string, kube.ContainerKind, func(string)) error {
					return tc.err
				}
				c, _, _ := debugServer(t, ds, nil)
				write(t, c, `{"op":"debug","id":"w1","mode":"copy","ns":"default","pod":"web-0","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`)
				var final debugFrame
				for {
					f := readDebugFrame(t, c)
					if f.T == "err" {
						final = f
						break
					}
				}
				if final.Code != tc.wantCode || final.Reason != tc.wantReason || final.Cleanup != "deleted" {
					t.Fatalf("final = %+v, want code=%d reason=%q cleanup=deleted", final, tc.wantCode, tc.wantReason)
				}
				if len(ds.gotDeletes()) != 1 {
					t.Fatalf("copy pod not cleaned up: %v", ds.gotDeletes())
				}
			})
		}
	})

	t.Run("rbac on create", func(t *testing.T) {
		var refused atomic.Int32
		ds := newFakeDebugStreamer()
		ds.addErr = &kube.StatusError{Code: 403, Reason: "Forbidden", Message: "pods/ephemeralcontainers forbidden"}
		c, _, aud := debugServer(t, ds, func(h *Handler) {
			h.Refused = func(*http.Request, bool, string, AuditEvent) { refused.Add(1) }
		})
		write(t, c, `{"op":"debug","id":"r1","mode":"ephemeral","ns":"default","pod":"web-0","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`)
		_ = readDebugFrame(t, c) // debugStatus
		f := readDebugFrame(t, c)
		if f.T != "err" || f.Code != 403 || f.Reason != "rbac" {
			t.Fatalf("got %+v, want 403 rbac", f)
		}
		if refused.Load() != 1 {
			t.Fatalf("refused count = %d", refused.Load())
		}
		evs := waitAuditCount(t, aud, 1)
		if evs[0].Outcome != "denied: rbac" {
			t.Fatalf("audit = %+v", evs[0])
		}
	})

	t.Run("per-cluster debug settings, namespace, protection, PSA and missing namespace errors", func(t *testing.T) {
		// Per-cluster enabled=false refuses ephemeral even when global feature-debug=true.
		ds := newFakeDebugStreamer()
		c, _, _ := debugServer(t, ds, func(h *Handler) {
			h.ClusterDebugFn = func(cluster string) ClusterDebug {
				return ClusterDebug{Enabled: false, NodeEnabled: true, NodeNamespace: "ops"}
			}
		})
		write(t, c, `{"op":"debug","id":"c1","mode":"ephemeral","ns":"default","pod":"web-0","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`)
		f := readDebugFrame(t, c)
		if f.T != "err" || f.Code != 403 || f.Reason != "feature_disabled" || !strings.Contains(f.Message, "Admin > Clusters > Edit > Debug") {
			t.Fatalf("cluster off frame = %+v", f)
		}

		// Per-cluster NodeNamespace is checked against Gate 8 Protect and passed to CreateNodeDebugPod.
		var protectedNS string
		ds2 := newFakeDebugStreamer()
		c2, _, _ := debugServer(t, ds2, func(h *Handler) {
			h.ClusterDebugFn = func(cluster string) ClusterDebug {
				return ClusterDebug{Enabled: true, NodeEnabled: true, NodeNamespace: "k9w-system"}
			}
			h.Protect = func(_ kube.Identity, _, _, ns, _ string) string {
				protectedNS = ns
				if ns == "k9w-system" {
					return "namespace k9w-system is protected"
				}
				return ""
			}
		})
		write(t, c2, `{"op":"debug","id":"p1","mode":"node","node":"worker-1","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`)
		f2 := readDebugFrame(t, c2)
		if f2.T != "err" || f2.Code != 403 || f2.Reason != "namespace_protected" || protectedNS != "k9w-system" {
			t.Fatalf("protected per-cluster ns: frame=%+v checkedNS=%q", f2, protectedNS)
		}

		// PSA 403 maps to reason="pod_security" naming the per-cluster namespace and fix.
		ds3 := newFakeDebugStreamer()
		ds3.nodeErr = &kube.StatusError{Code: 403, Reason: "Forbidden", Message: `pods "k9w-dbg-node-1" is forbidden: violates PodSecurity "restricted:latest": host namespaces`}
		c3, _, aud3 := debugServer(t, ds3, func(h *Handler) {
			h.ClusterDebugFn = func(string) ClusterDebug {
				return ClusterDebug{Enabled: true, NodeEnabled: true, NodeNamespace: "locked-ns"}
			}
		})
		write(t, c3, `{"op":"debug","id":"psa1","mode":"node","node":"worker-1","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`)
		_ = readDebugFrame(t, c3) // debugStatus
		f3 := readDebugFrame(t, c3)
		if f3.T != "err" || f3.Code != 403 || f3.Reason != "pod_security" || !strings.Contains(f3.Message, "locked-ns") || !strings.Contains(f3.Message, "pod-security.kubernetes.io/enforce=privileged") {
			t.Fatalf("PSA frame = %+v", f3)
		}
		if ds3.lastNodeNS != "locked-ns" {
			t.Fatalf("CreateNodeDebugPod ns = %q, want locked-ns", ds3.lastNodeNS)
		}
		evs3 := waitAuditCount(t, aud3, 1)
		if evs3[0].Outcome != "denied: pod_security" || evs3[0].Namespace != "locked-ns" {
			t.Fatalf("PSA audit = %+v", evs3[0])
		}

		// Missing namespace 404 maps to reason="namespace_not_found" naming the namespace and fix.
		ds4 := newFakeDebugStreamer()
		ds4.nodeErr = &kube.StatusError{Code: 404, Reason: "NotFound", Message: `namespaces "ghost-ns" not found`}
		c4, _, _ := debugServer(t, ds4, func(h *Handler) {
			h.ClusterDebugFn = func(string) ClusterDebug {
				return ClusterDebug{Enabled: true, NodeEnabled: true, NodeNamespace: "ghost-ns"}
			}
		})
		write(t, c4, `{"op":"debug","id":"nf1","mode":"node","node":"worker-1","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`)
		_ = readDebugFrame(t, c4) // debugStatus
		f4 := readDebugFrame(t, c4)
		if f4.T != "err" || f4.Code != 404 || f4.Reason != "namespace_not_found" || !strings.Contains(f4.Message, "ghost-ns") || !strings.Contains(f4.Message, "kubectl create namespace ghost-ns") {
			t.Fatalf("missing ns frame = %+v", f4)
		}
	})

	t.Run("CloseClusterDebug tears down only matching cluster", func(t *testing.T) {
		ds := newFakeDebugStreamer()
		var hd *Handler
		h := &Handler{
			Origin:       "https://k9w.example.com",
			Streams:      func(kube.Identity) (Streamer, error) { return ds, nil },
			ExecEnabled:  true,
			DebugEnabled: true,
			DebugConfig:  config.DefaultDebug(),
			Dev:          true,
			hangupWait:   20 * time.Millisecond,
			ClusterDebugFn: func(string) ClusterDebug {
				return ClusterDebug{Enabled: true, NodeEnabled: true, NodeNamespace: "default"}
			},
			Identify: func(r *http.Request) (kube.Identity, error) {
				cl := r.URL.Query().Get("cluster")
				return kube.Identity{Username: "root", Cluster: cl, Groups: []string{roles.SuperAdmin}}, nil
			},
		}
		hd = h
		srv := httptest.NewServer(h)
		t.Cleanup(srv.Close)
		dialCluster := func(cl string) *websocket.Conn {
			ctx, cancel := context.WithTimeout(context.Background(), hangGuard)
			defer cancel()
			conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"?cluster="+cl, &websocket.DialOptions{
				HTTPHeader: http.Header{"Origin": {"https://k9w.example.com"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = conn.CloseNow() })
			return conn
		}
		cA := dialCluster("ops")
		cB := dialCluster("prod")
		write(t, cA, `{"op":"debug","id":"a1","mode":"node","node":"n1","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`)
		for readDebugFrame(t, cA).T != "debugReady" {
		}
		write(t, cB, `{"op":"debug","id":"b1","mode":"node","node":"n1","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`)
		for readDebugFrame(t, cB).T != "debugReady" {
		}
		// Turning off node debug on "ops" ends a1 but leaves b1 on "prod" alive.
		hd.CloseClusterDebug("ops", true)
		fA := readDebugFrame(t, cA)
		if fA.ID != "a1" || fA.T != "err" || fA.Reason != "feature_disabled" || fA.Cleanup != "deleted" {
			t.Fatalf("ops frame = %+v", fA)
		}
		sendBin(t, cB, "b1", []byte("exit 0\n"))
		fB := readDebugFrame(t, cB)
		if fB.ID != "b1" || fB.T != "exit" || fB.Cleanup != "deleted" {
			t.Fatalf("prod frame should stay alive, got %+v", fB)
		}
	})
}

func TestWrapDebugShellCommand(t *testing.T) {
	wrapCases := []struct {
		cmd        []string
		wantRunner string
	}{
		{[]string{"sh"}, "sh"},
		{[]string{"bash"}, "bash"},
		{[]string{"ash"}, "ash"},
		{[]string{"zsh"}, "/bin/sh"},
		{[]string{"dash"}, "dash"},
		{[]string{"/bin/sh"}, "/bin/sh"},
		{[]string{"/usr/bin/bash"}, "/usr/bin/bash"},
		{[]string{"/bin/ash"}, "/bin/ash"},
		{[]string{"/usr/bin/zsh"}, "/bin/sh"},
	}
	for _, tc := range wrapCases {
		got := wrapDebugShellCommand(tc.cmd, "web-0")
		if len(got) != 6 || got[0] != tc.wantRunner || got[1] != "-c" || got[2] != debugShellScript || got[3] != "k9w" || got[4] != "web-0" || got[5] != tc.cmd[0] {
			t.Fatalf("wrapDebugShellCommand(%v) = %#v", tc.cmd, got)
		}
	}

	noWrapCases := [][]string{
		nil,
		{""},
		{"sh", "-l"},
		{"sh", "-c", "echo hi"},
		{"bash", "--norc"},
		{"sleep", "infinity"},
		{"/bin/sleep", "10"},
		{"cat", "/etc/os-release"},
		{"./sh"},
		{"../bin/sh"},
		{"sh;id"},
	}
	for _, cmd := range noWrapCases {
		got := wrapDebugShellCommand(cmd, "web-0")
		if !slices.Equal(got, cmd) {
			t.Fatalf("wrapDebugShellCommand(%v) = %v, want unchanged", cmd, got)
		}
	}

	hostile := `web$(touch /tmp/pwn)` + "`id`" + `;rm -rf /`
	got := wrapDebugShellCommand([]string{"sh"}, hostile)
	if strings.Contains(got[2], hostile) || strings.Contains(got[2], "touch /tmp/pwn") {
		t.Fatalf("hostile pod name was interpolated into wrapper script: %q", got[2])
	}
	if got[4] != hostile {
		t.Fatalf("host positional arg = %q, want %q", got[4], hostile)
	}

	t.Run("server wraps plain shell per mode and keeps audit Command as real program", func(t *testing.T) {
		ds := newFakeDebugStreamer()
		c, _, aud := debugServer(t, ds, func(h *Handler) {
			h.DebugConfig.NodeEnabled = true
		})

		// Ephemeral with bash wraps command with m.Pod and audits "bash".
		write(t, c, `{"op":"debug","id":"w1","mode":"ephemeral","ns":"default","pod":"web-0","image":"busybox:1.36","profile":"general","command":["bash"],"cols":80,"rows":24}`)
		for readDebugFrame(t, c).T != "debugReady" {
		}
		sendBin(t, c, "w1", []byte("exit 0\n"))
		_ = readDebugFrame(t, c)
		ds.mu.Lock()
		ephCmd := ds.lastEphemeral.Command
		ds.mu.Unlock()
		if !slices.Equal(ephCmd, wrapDebugShellCommand([]string{"bash"}, "web-0")) {
			t.Fatalf("ephemeral cmd = %#v", ephCmd)
		}

		// Node debug with omitted command defaults to sh, wraps with m.Node, and audits "sh".
		write(t, c, `{"op":"debug","id":"w2","mode":"node","node":"worker-7","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`)
		for readDebugFrame(t, c).T != "debugReady" {
		}
		sendBin(t, c, "w2", []byte("exit 0\n"))
		_ = readDebugFrame(t, c)
		ds.mu.Lock()
		nodeCmd := ds.lastNode.Command
		ds.mu.Unlock()
		if !slices.Equal(nodeCmd, wrapDebugShellCommand([]string{"sh"}, "worker-7")) {
			t.Fatalf("node cmd = %#v", nodeCmd)
		}

		// Non-shell command in copy pod runs unchanged and audits "sleep".
		write(t, c, `{"op":"debug","id":"w3","mode":"copy","ns":"default","pod":"api-1","image":"busybox:1.36","profile":"general","command":["sleep","infinity"],"cols":80,"rows":24}`)
		for readDebugFrame(t, c).T != "debugReady" {
		}
		sendBin(t, c, "w3", []byte("exit 0\n"))
		_ = readDebugFrame(t, c)
		ds.mu.Lock()
		copyCmd := ds.lastCopy.Command
		ds.mu.Unlock()
		if !slices.Equal(copyCmd, []string{"sleep", "infinity"}) {
			t.Fatalf("copy non-shell cmd = %#v", copyCmd)
		}

		evs := waitAuditCount(t, aud, 6)
		var starts []string
		for _, ev := range evs {
			if ev.Action == "debug.start" && ev.Outcome == "started" {
				starts = append(starts, ev.Command)
			}
		}
		if !slices.Equal(starts, []string{"bash", "sh", "sleep"}) {
			t.Fatalf("audit start commands = %v, want [bash sh sleep]", starts)
		}
	})
}
