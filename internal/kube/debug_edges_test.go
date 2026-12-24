package kube

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"
)

type netTimeout struct{}

func (netTimeout) Error() string   { return "i/o timeout" }
func (netTimeout) Timeout() bool   { return true }
func (netTimeout) Temporary() bool { return true }

func TestWhatCountsAsATimeout(t *testing.T) {
	for name, tt := range map[string]struct {
		err  error
		want bool
	}{
		"none":            {nil, false},
		"deadline":        {context.DeadlineExceeded, true},
		"network":         {&net.OpError{Op: "read", Err: netTimeout{}}, true},
		"gateway timeout": {&StatusError{Code: http.StatusGatewayTimeout}, true},
		"refused":         {&StatusError{Code: http.StatusForbidden}, false},
	} {
		if got := IsTimeout(tt.err); got != tt.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// A stream whose headers do not arrive in time is a deadline, even when the
// answer turns up after the clock ran out.
func TestStreamHeaderTimeout(t *testing.T) {
	old := DefaultReadTimeout
	DefaultReadTimeout = 20 * time.Millisecond
	t.Cleanup(func() { DefaultReadTimeout = old })
	for name, late := range map[string]func(*http.Request) (*http.Response, error){
		"no answer": func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		},
		"late answer": func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := &Client{hc: &http.Client{Transport: rtFunc(late)}, base: &url.URL{Scheme: "http", Host: "x"}}
			if _, err := c.getStream(context.Background(), []string{"api"}, nil, "application/json"); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("%v", err)
			}
		})
	}
	if _, err := deadClient(t).getStream(noCtx, []string{"api"}, nil, "application/json"); err == nil {
		t.Fatal("no context was accepted")
	}
}

func TestImpersonatedClientRefusals(t *testing.T) {
	if _, err := NewDevFactoryForConfig(&rest.Config{Host: "http://127.0.0.1:1"}).ImpersonatedClient(DevIdentity()); !errors.Is(err, ErrNoImpersonation) {
		t.Fatalf("dev: %v", err)
	}
	f, err := NewImpersonatingFactory(&rest.Config{Host: "http://127.0.0.1:1"}, "c", DefaultGroups, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.ImpersonatedClient(Identity{Username: "system:admin"}); !IsIdentityError(err) {
		t.Fatalf("system user: %v", err)
	}
	if c, err := f.ImpersonatedClient(Identity{Username: "ann", Cluster: "c", Groups: []string{DefaultGroups[0]}}); err != nil || c.cfg.Impersonate.UserName == "" {
		t.Fatalf("user: %v", err)
	}
}

func TestDebugNamesAndLimits(t *testing.T) {
	if got := (&DebugWaitError{Message: "m"}).Error(); got != "m" {
		t.Errorf("%q", got)
	}
	if got := buildDebugName("___", "abc"); got != "debug-abc" {
		t.Errorf("%q", got)
	}
	if got := ttlSeconds(time.Millisecond); got != 1 {
		t.Errorf("%d", got)
	}
	for msg, want := range map[string]string{
		"authorization failed":     "Registry refused the pull",
		"invalid reference format": "Invalid image name",
	} {
		if got := PullFailureHeadline("img", msg); !strings.HasPrefix(got, want) {
			t.Errorf("%s: %q", msg, got)
		}
	}
}

func TestInspectPodContainerStates(t *testing.T) {
	pod := func(state corev1.ContainerState) *corev1.Pod {
		return &corev1.Pod{
			Spec:   corev1.PodSpec{Containers: []corev1.Container{{Name: "other", Image: "o"}, {Name: "c", Image: "img"}}},
			Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "other"}, {Name: "c", State: state}}},
		}
	}
	waiting := func(reason, msg string) corev1.ContainerState {
		return corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason, Message: msg}}
	}
	for name, tt := range map[string]struct {
		pod    *corev1.Pod
		status string
		err    string
		reason string
	}{
		"pull":        {pod: pod(waiting("ErrImagePull", "401 Unauthorized")), err: "Registry login required", reason: "pull_failed"},
		"initialise":  {pod: pod(waiting("PodInitializing", "")), status: "pulling image img"},
		"other wait":  {pod: pod(waiting("Else", "")), status: "starting"},
		"no state":    {pod: pod(corev1.ContainerState{}), status: "starting"},
		"terminated":  {pod: pod(corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 2, Reason: "Error", Message: "bad"}}), err: "(Error, exit 2): bad"},
		"pod ended":   {pod: &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p"}, Status: corev1.PodStatus{Phase: corev1.PodFailed, Message: "evicted"}}, err: "pod p ended (Failed): evicted"},
		"unscheduled": {pod: &corev1.Pod{Status: corev1.PodStatus{Conditions: []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: corev1.PodReasonUnschedulable}}}}, status: "waiting for scheduling"},
		"no image":    {pod: &corev1.Pod{}, status: "starting"},
	} {
		running, status, err := inspectPodContainer(tt.pod, "c", ContainerRegular)
		if running || status != tt.status {
			t.Errorf("%s: %v %q", name, running, status)
		}
		var we *DebugWaitError
		if tt.err == "" && err != nil || tt.err != "" && (!errors.As(err, &we) || !strings.Contains(we.Message, tt.err) || we.Reason != tt.reason) {
			t.Errorf("%s: %v", name, err)
		}
	}
	bare := &corev1.Pod{Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "c", State: waiting("ContainerCreating", "")}}}}
	if _, status, _ := inspectPodContainer(bare, "c", ContainerRegular); status != "starting" {
		t.Errorf("%q", status)
	}
}

const waitingPod = `{"metadata":{"name":"p","resourceVersion":"1"}}`

func waitServer(t *testing.T, watches ...string) *Client {
	t.Helper()
	var n atomic.Int32
	return c4Client(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("watch") == "" {
			_, _ = io.WriteString(w, waitingPod)
			return
		}
		i := int(n.Add(1)) - 1
		_, _ = io.WriteString(w, watches[min(i, len(watches)-1)])
	})
}

// A watch that ends or expires reads the pod again; errors and unreadable
// events end the wait.
func TestWaitContainerRunningWatchEvents(t *testing.T) {
	running := `{"type":"MODIFIED","object":{"status":{"containerStatuses":[{"name":"c","state":{"running":{}}}]}}}`
	if err := waitServer(t, "", `{"type":"BOOKMARK","object":{}}`+running).WaitContainerRunning(context.Background(), "ns", "p", "c", ContainerRegular, nil); err != nil {
		t.Fatalf("after a reread: %v", err)
	}
	err := waitServer(t, `{"type":"ERROR","object":{"message":"boom"}}`).WaitContainerRunning(context.Background(), "ns", "p", "c", ContainerRegular, nil)
	if se, ok := AsStatus(err); !ok || se.Code != 500 || se.Message != "boom" {
		t.Fatalf("error event: %v", err)
	}
	for name, ev := range map[string]string{
		"garbage":    `{"type":` + "}",
		"bad object": `{"type":"ADDED","object":[]}`,
		"failed pod": `{"type":"ADDED","object":{"status":{"phase":"Failed"}}}`,
	} {
		if err := waitServer(t, ev).WaitContainerRunning(context.Background(), "ns", "p", "c", ContainerRegular, nil); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestWaitContainerRunningReadTimesOut(t *testing.T) {
	old := debugWaitTimeout
	debugWaitTimeout = 30 * time.Millisecond
	t.Cleanup(func() { debugWaitTimeout = old })
	c := c4Client(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	var we *DebugWaitError
	if err := c.WaitContainerRunning(context.Background(), "ns", "p", "c", ContainerRegular, nil); !errors.As(err, &we) || we.Reason != "start_timeout" {
		t.Fatalf("%v", err)
	}
	if err := deadClient(t).WaitContainerRunning(context.Background(), "ns", "p", "c", ContainerRegular, nil); err == nil || errors.As(err, &we) && we.Reason == "start_timeout" {
		t.Fatalf("unreachable server: %v", err)
	}
}

// Every debug write stops at the first thing that fails, and a read-only
// client writes nothing.
func TestDebugWriteFailures(t *testing.T) {
	ctx := context.Background()
	var methods []string
	body := `{"metadata":{"name":"p","labels":{"k9w.io/debug":"copy"}},"spec":{"containers":[{"name":"app","image":"i"}]}}`
	ok := func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)
		if strings.HasSuffix(r.URL.Path, "/secrets") || strings.Contains(r.URL.Path, "/serviceaccounts/") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = io.WriteString(w, body)
	}
	c := c4Client(t, ok)
	copyOpts := CopyOptions{Image: "busybox", Profile: ProfileGeneral}
	nodeOpts := NodeOptions{Image: "busybox", Profile: ProfileGeneral}

	if _, err := c.AddEphemeralContainer(ctx, "ns", "p", EphemeralSpec{Profile: "nope"}); err == nil {
		t.Error("unknown ephemeral profile")
	}
	if _, err := deadClient(t).AddEphemeralContainer(ctx, "ns", "p", EphemeralSpec{Profile: ProfileGeneral}); err == nil {
		t.Error("ephemeral on a dead server")
	}
	if _, _, err := deadClient(t).CreateDebugCopy(ctx, "ns", "p", copyOpts); err == nil {
		t.Error("copy on a dead server")
	}
	if _, _, err := c.CreateDebugCopy(ctx, "ns", "p", CopyOptions{AttachTo: "nope"}); err == nil {
		t.Error("copy attached to an unknown container")
	}
	if _, _, err := c.CreateDebugCopy(ctx, "ns", "p", CopyOptions{Profile: "nope"}); err == nil {
		t.Error("unknown copy profile")
	}
	if _, _, err := c.CreateNodeDebugPod(ctx, "", "n", nodeOpts); err == nil {
		t.Error("node pod without a namespace")
	}
	if _, _, err := c.CreateNodeDebugPod(ctx, "ns", "n", NodeOptions{Profile: "nope"}); err == nil {
		t.Error("unknown node profile")
	}
	for _, m := range methods {
		if m != http.MethodGet {
			t.Fatalf("an invalid request wrote: %v", methods)
		}
	}
	// The API server refuses the write itself.
	if _, _, err := c.CreateDebugCopy(ctx, "ns", "p", copyOpts); !hasStatus(err, 403) {
		t.Errorf("copy: %v", err)
	}
	if _, _, err := c.CreateNodeDebugPod(ctx, "ns", "n", nodeOpts); !hasStatus(err, 403) {
		t.Errorf("node: %v", err)
	}
	if err := c.DeleteDebugPod(ctx, "ns", "p"); !hasStatus(err, 403) {
		t.Errorf("delete: %v", err)
	}
	if err := deadClient(t).DeleteDebugPod(ctx, "ns", "p"); err == nil {
		t.Error("delete on a dead server")
	}
	gone := c4Client(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, body)
	})
	if err := gone.DeleteDebugPod(ctx, "ns", "p"); err != nil {
		t.Errorf("a pod already gone: %v", err)
	}

	swapMarshal(t, always)
	writes := len(methods)
	_, e1 := c.AddEphemeralContainer(ctx, "ns", "p", EphemeralSpec{Profile: ProfileGeneral})
	_, _, e2 := c.CreateDebugCopy(ctx, "ns", "p", copyOpts)
	_, _, e3 := c.CreateNodeDebugPod(ctx, "ns", "n", nodeOpts)
	e4 := c.DeleteDebugPod(ctx, "ns", "p")
	for i, err := range []error{e1, e2, e3, e4} {
		if !errors.Is(err, errMarshal) {
			t.Errorf("%d: %v", i, err)
		}
	}
	for _, m := range methods[writes:] {
		if m != http.MethodGet {
			t.Fatalf("wrote without a body: %v", methods[writes:])
		}
	}

	c.readOnly = true
	_, _, e5 := c.CreateDebugCopy(ctx, "ns", "p", copyOpts)
	_, _, e6 := c.CreateNodeDebugPod(ctx, "ns", "n", nodeOpts)
	if !errors.Is(e5, ErrReadOnly) || !errors.Is(e6, ErrReadOnly) {
		t.Errorf("%v %v", e5, e6)
	}
}

func hasStatus(err error, code int) bool {
	se, ok := AsStatus(err)
	return ok && se.Code == code
}

func TestAddEphemeralContainerAlreadyThere(t *testing.T) {
	var put string
	c := c4Client(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			b, _ := io.ReadAll(r.Body)
			put = string(b)
			return
		}
		_, _ = io.WriteString(w, `{"spec":{"ephemeralContainers":[{"name":"dbg"}]}}`)
	})
	name, err := c.AddEphemeralContainer(context.Background(), "ns", "p", EphemeralSpec{Name: "dbg", Profile: ProfileGeneral})
	if err != nil || name != "dbg" || strings.Count(put, `"name":"dbg"`) != 1 {
		t.Fatalf("%q %v %s", name, err, put)
	}
}

// The host root is mounted once, and leaves nothing behind when a profile
// without it is applied.
func TestHostRootMountIsKeptOnceAndRemoved(t *testing.T) {
	pod := &corev1.Pod{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "c"}}}}
	for range 2 {
		if err := ApplyDebugProfile(pod, "c", ProfileSysadmin, DebugModeNode); err != nil {
			t.Fatal(err)
		}
	}
	if len(pod.Spec.Volumes) != 1 || len(pod.Spec.Containers[0].VolumeMounts) != 1 {
		t.Fatalf("%+v", pod.Spec)
	}
	pod.Spec.Volumes = append(pod.Spec.Volumes, corev1.Volume{Name: "data"})
	pod.Spec.Containers[0].VolumeMounts = append(pod.Spec.Containers[0].VolumeMounts, corev1.VolumeMount{Name: "data"})
	c := &pod.Spec.Containers[0]
	removeHostRootMount(pod, c)
	if len(pod.Spec.Volumes) != 1 || pod.Spec.Volumes[0].Name != "data" || len(c.VolumeMounts) != 1 || c.VolumeMounts[0].Name != "data" {
		t.Fatalf("%+v", pod.Spec)
	}
	if err := ApplyDebugProfile(pod, "c", "nope", DebugModeNode); err == nil {
		t.Fatal("unknown profile")
	}
}

func TestDebugSweeperEdges(t *testing.T) {
	var none *DebugSweeper
	none.Start(context.Background())
	if n, err := none.SweepOnce(context.Background()); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	labels := map[string]string{DebugLabel: "copy", DebugManagedByLabel: FieldManager}
	done := func(name string, l map[string]string) corev1.Pod {
		return corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "a", Labels: l}, Status: corev1.PodStatus{Phase: corev1.PodFailed}}
	}
	cs := fake.NewClientset()
	// A server that ignores the selector must not get an unmanaged pod deleted.
	cs.PrependReactor("list", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, &corev1.PodList{Items: []corev1.Pod{done("gone", labels), done("locked", labels), done("app", nil)}}, nil
	})
	var deleted []string
	cs.PrependReactor("delete", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		name := a.(k8stesting.DeleteAction).GetName()
		deleted = append(deleted, name)
		if name == "gone" {
			return true, nil, apierrors.NewNotFound(schema.GroupResource{Resource: "pods"}, name)
		}
		return true, nil, errors.New("locked")
	})
	s := &DebugSweeper{Clientset: cs, Logger: slog.New(slog.DiscardHandler)}
	n, err := s.SweepOnce(context.Background())
	if err != nil || n != 0 || len(deleted) != 2 || deleted[0] != "gone" || deleted[1] != "locked" {
		t.Fatal(n, err, deleted)
	}
}

type warnings struct {
	slog.Handler
	got chan string
}

func (warnings) Enabled(context.Context, slog.Level) bool { return true }
func (w warnings) Handle(_ context.Context, r slog.Record) error {
	select {
	case w.got <- r.Message:
	default:
	}
	return nil
}

// The sweeper runs on its interval and says what it did or could not do.
func TestDebugSweeperRunsOnItsInterval(t *testing.T) {
	for name, want := range map[string]string{"sweeps": "deleted leftover", "cannot list": "sweep failed"} {
		t.Run(name, func(t *testing.T) {
			cs := fake.NewClientset(&corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "d", Namespace: "a", Labels: map[string]string{DebugLabel: "copy", DebugManagedByLabel: FieldManager}},
				Status:     corev1.PodStatus{Phase: corev1.PodFailed},
			})
			if name == "cannot list" {
				cs.PrependReactor("list", "pods", func(k8stesting.Action) (bool, runtime.Object, error) { return true, nil, errors.New("down") })
			}
			log := warnings{got: make(chan string, 1)}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			(&DebugSweeper{Clientset: cs, Interval: time.Millisecond, Logger: slog.New(log)}).Start(ctx)
			select {
			case msg := <-log.got:
				if !strings.Contains(msg, want) {
					t.Fatalf("%q", msg)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("nothing logged")
			}
		})
	}
	// Without an interval the default one is used.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	(&DebugSweeper{Clientset: fake.NewClientset()}).Start(ctx)
}

// A shell or attach on a remote cluster reports the address policy's refusal,
// and a raw command asks for no terminal.
func TestAttachAndRawExec(t *testing.T) {
	blocked := errors.New("address blocked by policy")
	c, err := newClient(&rest.Config{
		Host: "http://127.0.0.1:1",
		Dial: func(context.Context, string, string) (net.Conn, error) { return nil, blocked },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Attach(context.Background(), "ns", "p", "", ExecOptions{Container: "c", Stdout: io.Discard}); !errors.Is(err, blocked) {
		t.Fatalf("%v", err)
	}
	old := listen
	listen = func(string, string) (net.Listener, error) { return nil, errors.New("no port left") }
	defer func() { listen = old }()
	if _, err := c.Attach(context.Background(), "ns", "p", "c", ExecOptions{}); err == nil || !strings.Contains(err.Error(), "no port left") {
		t.Fatalf("%v", err)
	}
	listen = old
	var out strings.Builder
	code, err := execServer(t, "raw", `{"metadata":{},"status":"Success"}`).Exec(context.Background(), "ns", "p", ExecOptions{Raw: true, Command: []string{"cat"}, Stdout: &out, Stderr: io.Discard})
	if err != nil || code != 0 || out.String() != "raw" {
		t.Fatal(code, err, out.String())
	}
}
