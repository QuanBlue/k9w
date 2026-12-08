package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
	"github.com/QuanBlue/k9w/internal/volstats"
)

// scriptedStore is a store.Backend whose errors and hooks a test controls.
type scriptedStore struct {
	mu            sync.Mutex
	data          map[string][]byte // nil returns Snapshot{Data: nil}
	loadErr       error
	failLoadAt    int // if > 0, return loadErr only on this 1-based Load call
	failLoadsFrom int // if > 0, return loadErr on this 1-based Load call and after
	saveErr       error
	saveErrs      int // if > 0, fail this many Saves; 0 means always when saveErr != nil
	loads         int
	saves         int
	onLoad        func(n int)
	onSave        func(n int)
}

func (s *scriptedStore) Load(context.Context) (store.Snapshot, error) {
	s.mu.Lock()
	s.loads++
	n := s.loads
	hook := s.onLoad
	err := s.loadErr
	fail := err != nil && (s.failLoadAt == 0 && s.failLoadsFrom == 0 ||
		s.failLoadAt > 0 && n == s.failLoadAt ||
		s.failLoadsFrom > 0 && n >= s.failLoadsFrom)
	var d map[string][]byte
	if !fail && s.data != nil {
		d = make(map[string][]byte, len(s.data))
		for k, v := range s.data {
			d[k] = append([]byte(nil), v...)
		}
	}
	s.mu.Unlock()
	if hook != nil {
		hook(n)
	}
	if fail {
		return store.Snapshot{}, err
	}
	return store.Snapshot{Data: d}, nil
}

func (s *scriptedStore) Save(_ context.Context, _ store.Snapshot, data map[string][]byte) error {
	s.mu.Lock()
	s.saves++
	n := s.saves
	hook := s.onSave
	err := s.saveErr
	fail := err != nil && (s.saveErrs == 0 || n <= s.saveErrs)
	s.mu.Unlock()
	if hook != nil {
		hook(n)
	}
	if fail {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data = make(map[string][]byte, len(data))
	for k, v := range data {
		s.data[k] = append([]byte(nil), v...)
	}
	return nil
}

func (s *scriptedStore) set(fn func(*scriptedStore)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(s)
}

type hookAI struct {
	mu        sync.Mutex
	answer    Answer
	forgetErr error
	onAsk     func(Question)
	questions []Question
}

func (a *hookAI) Ask(_ context.Context, q Question) Answer {
	a.mu.Lock()
	a.questions = append(a.questions, q)
	fn := a.onAsk
	ans := a.answer
	a.mu.Unlock()
	if fn != nil {
		fn(q)
	}
	return ans
}

func (a *hookAI) Models() []string { return []string{"p/m"} }

func (a *hookAI) Forget(context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.forgetErr
}

type trackedVolumes struct {
	mu       sync.Mutex
	snap     map[string]volstats.Usage
	acquires atomic.Int32
	releases atomic.Int32
}

func (v *trackedVolumes) Acquire() func() {
	v.acquires.Add(1)
	var once sync.Once
	return func() { once.Do(func() { v.releases.Add(1) }) }
}

func (v *trackedVolumes) Snapshot() (map[string]volstats.Usage, <-chan struct{}) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.snap, nil
}

// ---- format.go ----

func TestFormatEdges(t *testing.T) {
	if got := clipRunes("abc", 3); got != "abc" {
		t.Fatalf("equal length: %q", got)
	}
	if got := clipRunes("héllo world", 4); got != "héll…" {
		t.Fatalf("clipped: %q", got)
	}
	if got := Render("   \n\t  "); got != nil {
		t.Fatalf("blank render: %v", got)
	}
	// clipChunk with a single over-long line (no newline) drops everything.
	if got := clipChunk(strings.Repeat("x", maxMessage)); got != "" {
		t.Fatalf("single-line clipChunk: %q", got)
	}
	// clipChunk dropping lines inside an unclosed <pre> restores </pre>.
	openPre := preOpen + strings.Repeat("line\n", 1000) + preClose
	clipped := clipChunk(openPre)
	if !strings.HasSuffix(clipped, preClose) || strings.Count(clipped, preOpen) != strings.Count(clipped, preClose) {
		t.Fatalf("unbalanced clipChunk: len=%d opens=%d closes=%d", len(clipped), strings.Count(clipped, preOpen), strings.Count(clipped, preClose))
	}
}

// ---- settings.go ----

func TestSettingsNormaliseAndValidateEdges(t *testing.T) {
	// Zero value normalises every field and missing rule to defaults.
	got, err := (Settings{}).Validate()
	if err != nil {
		t.Fatalf("zero settings: %v", err)
	}
	if got.RepeatHours != 4 || got.MaxPerHour != 20 || got.Identity.Role != RoleViewer || got.Identity.Namespaces == nil {
		t.Fatalf("normalised defaults: %+v", got)
	}
	if got.Rules[KindPVCUsage].Threshold != 90 || got.Rules[KindCertExpiry].Threshold != 14 {
		t.Fatalf("normalised thresholds: %+v", got.Rules)
	}

	// Explicit rule with Threshold 0 gets its default threshold; valid namespaces
	// are trimmed and deduplicated.
	s := Settings{
		Rules: map[string]Rule{
			KindPVCUsage: {Enabled: true, Threshold: 0, Include: []string{"", " prod ", "prod", "staging"}},
		},
	}
	got, err = s.Validate()
	if err != nil {
		t.Fatalf("threshold/ns normalise: %v", err)
	}
	if got.Rules[KindPVCUsage].Threshold != 90 || !slices.Equal(got.Rules[KindPVCUsage].Include, []string{"prod", "staging"}) {
		t.Fatalf("rule: %+v", got.Rules[KindPVCUsage])
	}

	// Too many namespaces.
	manyNS := make([]string, maxNamespaceList+1)
	for i := range manyNS {
		manyNS[i] = fmt.Sprintf("ns-%d", i)
	}

	for name, change := range map[string]func(*Settings){
		"bad include": func(s *Settings) {
			r := s.Rules[KindCrashLoop]
			r.Include = []string{"Bad_NS"}
			s.Rules[KindCrashLoop] = r
		},
		"bad exclude": func(s *Settings) {
			r := s.Rules[KindCrashLoop]
			r.Exclude = []string{"Bad_NS"}
			s.Rules[KindCrashLoop] = r
		},
		"too many ns":        func(s *Settings) { s.Identity.Namespaces = manyNS },
		"maxPerHour low":     func(s *Settings) { s.MaxPerHour = -1 },
		"maxPerHour high":    func(s *Settings) { s.MaxPerHour = 601 },
		"model name too big": func(s *Settings) { s.Model = strings.Repeat("m", 257) },
	} {
		st := DefaultSettings()
		change(&st)
		if _, err := st.Validate(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: got %v, want ErrInvalid", name, err)
		}
	}
}

// ---- state.go ----

func TestStateMutateReadAndCheck(t *testing.T) {
	ctx := t.Context()

	// Check validates settings, link, and runtime.
	if err := Check(map[string][]byte{
		keySettings: []byte(`{"repeatHours":4}`),
		keyLink:     []byte(`{"chatId":1}`),
		keyRuntime:  []byte(`{"offset":2}`),
	}); err != nil {
		t.Fatalf("valid Check: %v", err)
	}
	for _, key := range []string{keySettings, keyLink, keyRuntime} {
		if err := Check(map[string][]byte{key: []byte("{")}); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("Check bad %s: %v", key, err)
		}
	}

	// read propagates backend Load errors.
	if _, err := read[Link](ctx, &scriptedStore{loadErr: errors.New("down")}, keyLink); err == nil {
		t.Error("read ignored Load error")
	}

	// mutate propagates Load errors.
	if err := mutate(ctx, &scriptedStore{loadErr: errors.New("down")}, keyLink, func(*Link) error { return nil }); err == nil {
		t.Error("mutate ignored Load error")
	}

	// Corrupt settings are refused; corrupt runtime starts over.
	badSettings := &scriptedStore{data: map[string][]byte{keySettings: []byte("{")}}
	if err := mutate(ctx, badSettings, keySettings, func(*Settings) error { return nil }); err == nil {
		t.Error("corrupt settings overwritten")
	}
	badRuntime := &scriptedStore{data: map[string][]byte{keyRuntime: []byte("{")}}
	if err := mutate(ctx, badRuntime, keyRuntime, func(rt *runtime) error { rt.Offset = 7; return nil }); err != nil {
		t.Fatalf("corrupt runtime: %v", err)
	}
	if rt, err := read[runtime](ctx, badRuntime, keyRuntime); err != nil || rt.Offset != 7 {
		t.Fatalf("replaced runtime: %+v %v", rt, err)
	}

	// Callback error (other than errKeep) is returned without saving.
	wantErr := errors.New("stop")
	b := &scriptedStore{}
	if err := mutate(ctx, b, keyLink, func(*Link) error { return wantErr }); !errors.Is(err, wantErr) || b.saves != 0 {
		t.Fatalf("fn err: %v saves=%d", err, b.saves)
	}

	// Unmarshalable value returns json.Marshal error without saving.
	if err := mutate(ctx, b, "num", func(v *float64) error { *v = math.NaN(); return nil }); err == nil || b.saves != 0 {
		t.Fatalf("marshal err: %v saves=%d", err, b.saves)
	}

	// Snapshot with nil Data map initializes map before saving.
	nilMap := &scriptedStore{}
	if err := mutate(ctx, nilMap, keyLink, func(l *Link) error { l.ChatID = 9; return nil }); err != nil || nilMap.data[keyLink] == nil {
		t.Fatalf("nil data map: %v", err)
	}

	// Repeated conflicts exhaust store.CASAttempts.
	busy := &scriptedStore{data: map[string][]byte{}, saveErr: store.ErrConflict}
	if err := mutate(ctx, busy, keyLink, func(l *Link) error { l.ChatID = 1; return nil }); !errors.Is(err, store.ErrConflict) || busy.saves != store.CASAttempts {
		t.Fatalf("conflicts: %v saves=%d", err, busy.saves)
	}

	// Context cancellation during CASBackoff aborts immediately.
	cctx, cancel := context.WithCancel(ctx)
	cancelled := &scriptedStore{data: map[string][]byte{}, saveErr: store.ErrConflict, onSave: func(int) { cancel() }}
	if err := mutate(cctx, cancelled, keyLink, func(l *Link) error { l.ChatID = 1; return nil }); !errors.Is(err, context.Canceled) || cancelled.saves != 1 {
		t.Fatalf("backoff cancel: %v saves=%d", err, cancelled.saves)
	}
}

// ---- guard.go ----

type fullReader struct {
	calls         []string
	resources     []kube.APIResource
	lookupErr     error
	table         *kube.Table
	listErr       error
	podMetrics    map[string]kube.Usage
	podMetricsErr error
	nodeMetrics   map[string]kube.Usage
	helmRels      []kube.HelmInfo
	helmErr       error
	helmHist      []kube.HelmInfo
	canListErr    error
}

func (r *fullReader) Resources(context.Context) ([]kube.APIResource, error) {
	r.calls = append(r.calls, "resources")
	return r.resources, nil
}
func (r *fullReader) Lookup(_ context.Context, gvr kube.GVR) (kube.APIResource, bool, error) {
	r.calls = append(r.calls, "lookup "+gvr.Resource)
	if r.lookupErr != nil {
		return kube.APIResource{}, false, r.lookupErr
	}
	return kube.APIResource{Namespaced: gvr.Resource != "nodes"}, true, nil
}
func (r *fullReader) ListTable(_ context.Context, gvr kube.GVR, ns string, _ kube.Selectors, _ string) (*kube.Table, error) {
	r.calls = append(r.calls, "list "+gvr.Resource+" "+ns)
	return r.table, r.listErr
}
func (r *fullReader) GetObject(_ context.Context, gvr kube.GVR, ns, name string) (kube.Object, error) {
	r.calls = append(r.calls, "get "+gvr.Resource+" "+ns+"/"+name)
	return kube.Object{"name": name}, nil
}
func (r *fullReader) Describe(_ context.Context, gvr kube.GVR, ns, name string) (string, error) {
	r.calls = append(r.calls, "describe "+gvr.Resource+" "+ns+"/"+name)
	return "desc", nil
}
func (r *fullReader) Logs(_ context.Context, ns, pod string, _ kube.LogOptions) (io.ReadCloser, error) {
	r.calls = append(r.calls, "logs "+ns+"/"+pod)
	return io.NopCloser(strings.NewReader("logline")), nil
}
func (r *fullReader) PodMetrics(_ context.Context, ns string, _ kube.Selectors) (map[string]kube.Usage, error) {
	r.calls = append(r.calls, "podmetrics "+ns)
	return r.podMetrics, r.podMetricsErr
}
func (r *fullReader) NodeMetrics(context.Context, kube.Selectors) (map[string]kube.Usage, error) {
	r.calls = append(r.calls, "nodemetrics")
	return r.nodeMetrics, nil
}
func (r *fullReader) HelmReleases(_ context.Context, ns string) ([]kube.HelmInfo, string, error) {
	r.calls = append(r.calls, "helmreleases "+ns)
	return r.helmRels, "rv1", r.helmErr
}
func (r *fullReader) HelmHistory(_ context.Context, ns, name string) ([]kube.HelmInfo, error) {
	r.calls = append(r.calls, "helmhistory "+ns+"/"+name)
	return r.helmHist, nil
}
func (r *fullReader) HelmGet(context.Context, string, string, int) (*kube.HelmRelease, error) {
	r.calls = append(r.calls, "helmget")
	return nil, nil
}
func (r *fullReader) RollbackAccess(context.Context, string, string, string) ([]kube.Access, error) {
	r.calls = append(r.calls, "rollbackaccess")
	return nil, nil
}
func (r *fullReader) CanList(_ context.Context, gvr kube.GVR, ns string) error {
	r.calls = append(r.calls, "canlist "+gvr.Resource+" "+ns)
	return r.canListErr
}

func makeRow(ns, name string) kube.Row {
	var row kube.Row
	row.Object.Metadata.Namespace = ns
	row.Object.Metadata.Name = name
	return row
}

func TestGuardReaderFullCoverage(t *testing.T) {
	ctx := t.Context()
	pods := kube.GVR{Version: "v1", Resource: "pods"}
	namespaces := kube.GVR{Version: "v1", Resource: "namespaces"}

	inner := &fullReader{
		resources:   []kube.APIResource{{Resource: "pods"}},
		table:       &kube.Table{Rows: []kube.Row{makeRow("web", "p1"), makeRow("kube-system", "p2")}},
		podMetrics:  map[string]kube.Usage{"web/p1": {CPU: 10}, "kube-system/p2": {CPU: 20}, "badkey": {CPU: 30}},
		nodeMetrics: map[string]kube.Usage{"node-1": {CPU: 50}},
		helmRels:    []kube.HelmInfo{{Namespace: "web", Name: "r1"}, {Namespace: "kube-system", Name: "r2"}},
		helmHist:    []kube.HelmInfo{{Namespace: "web", Name: "r1", Revision: 1}},
	}
	scoped := GuardReader(inner, []string{"web"})
	unscoped := GuardReader(inner, nil)

	// Resources & Lookup pass through.
	if res, err := scoped.Resources(ctx); err != nil || len(res) != 1 {
		t.Fatalf("Resources: %v %v", res, err)
	}
	if ar, ok, err := scoped.Lookup(ctx, pods); err != nil || !ok || !ar.Namespaced {
		t.Fatalf("Lookup: %+v %v %v", ar, ok, err)
	}

	// ListTable filters namespaced rows by Namespace when scoped and ns=="".
	tbl, err := scoped.ListTable(ctx, pods, "", kube.Selectors{}, "")
	if err != nil || len(tbl.Rows) != 1 || tbl.Rows[0].Meta().Name != "p1" {
		t.Fatalf("scoped pod list: %+v %v", tbl, err)
	}
	// ListTable on namespaces filters rows by Name.
	inner.table = &kube.Table{Rows: []kube.Row{makeRow("", "web"), makeRow("", "kube-system")}}
	tbl, err = scoped.ListTable(ctx, namespaces, "", kube.Selectors{}, "")
	if err != nil || len(tbl.Rows) != 1 || tbl.Rows[0].Meta().Name != "web" {
		t.Fatalf("scoped namespace list: %+v %v", tbl, err)
	}
	// ListTable with explicit allowed namespace returns directly without filtering.
	if tbl, err := scoped.ListTable(ctx, pods, "web", kube.Selectors{}, ""); err != nil || len(tbl.Rows) != 2 {
		t.Fatalf("explicit ns list: %+v %v", tbl, err)
	}
	// ListTable propagates Lookup error.
	inner.lookupErr = errors.New("discovery down")
	if _, err := scoped.ListTable(ctx, pods, "", kube.Selectors{}, ""); err == nil {
		t.Error("expected Lookup error")
	}
	inner.lookupErr = nil

	// Describe and Logs allowed paths.
	if d, err := scoped.Describe(ctx, pods, "web", "p1"); err != nil || d != "desc" {
		t.Fatalf("Describe: %q %v", d, err)
	}
	if rc, err := scoped.Logs(ctx, "web", "p1", kube.LogOptions{}); err != nil {
		t.Fatalf("Logs: %v", err)
	} else {
		_ = rc.Close()
	}

	// PodMetrics: outside scope refused, explicit inside scope direct, unscoped direct,
	// scoped all-ns filtered, error propagated.
	if _, err := scoped.PodMetrics(ctx, "kube-system", kube.Selectors{}); err == nil {
		t.Error("PodMetrics outside scope allowed")
	}
	if m, err := scoped.PodMetrics(ctx, "web", kube.Selectors{}); err != nil || len(m) != 3 {
		t.Fatalf("PodMetrics explicit ns: %v %v", m, err)
	}
	if m, err := unscoped.PodMetrics(ctx, "", kube.Selectors{}); err != nil || len(m) != 3 {
		t.Fatalf("PodMetrics unscoped: %v %v", m, err)
	}
	if m, err := scoped.PodMetrics(ctx, "", kube.Selectors{}); err != nil || len(m) != 1 || m["web/p1"].CPU != 10 {
		t.Fatalf("PodMetrics scoped filter: %v %v", m, err)
	}
	inner.podMetricsErr = errors.New("metrics down")
	if _, err := scoped.PodMetrics(ctx, "", kube.Selectors{}); err == nil {
		t.Error("PodMetrics error lost")
	}
	inner.podMetricsErr = nil

	// NodeMetrics allowed when unscoped.
	if m, err := unscoped.NodeMetrics(ctx, kube.Selectors{}); err != nil || m["node-1"].CPU != 50 {
		t.Fatalf("NodeMetrics unscoped: %v %v", m, err)
	}

	// HelmReleases: outside scope refused, unscoped direct, scoped filtered, error propagated.
	if _, _, err := scoped.HelmReleases(ctx, "kube-system"); err == nil {
		t.Error("HelmReleases outside scope allowed")
	}
	if rels, rv, err := unscoped.HelmReleases(ctx, ""); err != nil || rv != "rv1" || len(rels) != 2 {
		t.Fatalf("HelmReleases unscoped: %v %q %v", rels, rv, err)
	}
	if rels, _, err := scoped.HelmReleases(ctx, ""); err != nil || len(rels) != 1 || rels[0].Name != "r1" {
		t.Fatalf("HelmReleases scoped: %v %v", rels, err)
	}
	inner.helmErr = errors.New("helm err")
	if _, _, err := scoped.HelmReleases(ctx, ""); err == nil {
		t.Error("HelmReleases error lost")
	}
	inner.helmErr = nil

	// HelmHistory: outside scope refused, inside scope forwarded.
	if _, err := scoped.HelmHistory(ctx, "kube-system", "r2"); err == nil {
		t.Error("HelmHistory outside scope allowed")
	}
	if h, err := scoped.HelmHistory(ctx, "web", "r1"); err != nil || len(h) != 1 {
		t.Fatalf("HelmHistory inside scope: %v %v", h, err)
	}

	// CanList: outside scope refused, inside scope forwarded.
	if err := scoped.CanList(ctx, pods, "kube-system"); err == nil {
		t.Error("CanList outside scope allowed")
	}
	if err := scoped.CanList(ctx, pods, "web"); err != nil {
		t.Fatalf("CanList inside scope: %v", err)
	}
}

// ---- telegram.go ----

func TestTelegramClientEdges(t *testing.T) {
	ctx := t.Context()

	// DefaultAPIBase when base is empty; custom http.Client copied.
	c, err := newClient("", testToken, &http.Client{Timeout: 5 * time.Second})
	if err != nil || c.base != DefaultAPIBase || c.hc.Timeout != 5*time.Second {
		t.Fatalf("newClient defaults: %+v %v", c, err)
	}

	// tgUser.display falls back to Username.
	if got := (tgUser{Username: "opsbot"}).display(); got != "opsbot" {
		t.Fatalf("display: %q", got)
	}

	// Scripted Telegram server for redirects, bad JSON, zero error code, bad result,
	// 429 retry-after, URL button rejection, and 403 error.
	var redirectHits atomic.Int32
	var mode atomic.Value
	var calls atomic.Int32
	got429 := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirected" {
			redirectHits.Add(1)
			_, _ = io.WriteString(w, `{"ok":true,"result":{}}`)
			return
		}
		n := calls.Add(1)
		switch mode.Load().(string) {
		case "redirect":
			http.Redirect(w, r, "/redirected", http.StatusFound)
		case "bad-json":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, "<html>502</html>")
		case "zero-code":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"ok":false,"description":"boom"}`)
		case "bad-result":
			_, _ = io.WriteString(w, `{"ok":true,"result":"not-a-user"}`)
		case "429-ok":
			if n == 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, `{"ok":false,"error_code":429,"description":"Too Many Requests","parameters":{"retry_after":0}}`)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":77}}`)
		case "429-wait":
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"ok":false,"error_code":429,"description":"Too Many Requests","parameters":{"retry_after":10}}`)
			w.(http.Flusher).Flush()
			select {
			case got429 <- struct{}{}:
			default:
			}
		case "url-reject":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if rm, ok := body["reply_markup"].(map[string]any); ok {
				raw, _ := json.Marshal(rm)
				if strings.Contains(string(raw), `"url"`) {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, `{"ok":false,"error_code":400,"description":"Bad Request: inline keyboard button URL is invalid"}`)
					return
				}
			}
			_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":88}}`)
		case "403":
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"ok":false,"error_code":403,"description":"Forbidden: bot was kicked"}`)
		}
	}))
	t.Cleanup(srv.Close)

	c, err = newClient(srv.URL, testToken, srv.Client())
	if err != nil {
		t.Fatal(err)
	}

	// Unmarshalable params and invalid method.
	if err := c.call(ctx, "x", math.NaN(), nil); err == nil || !strings.Contains(err.Error(), "encode") {
		t.Fatalf("bad params: %v", err)
	}
	if err := c.call(ctx, "bad\nmethod", struct{}{}, nil); err == nil || !strings.Contains(err.Error(), "build") {
		t.Fatalf("bad method: %v", err)
	}

	// Redirect is refused (not followed).
	mode.Store("redirect")
	if _, err := c.getMe(ctx); err == nil || redirectHits.Load() != 0 {
		t.Fatalf("redirect: err=%v hits=%d", err, redirectHits.Load())
	}

	// Non-JSON response.
	mode.Store("bad-json")
	if _, err := c.getMe(ctx); err == nil || !strings.Contains(err.Error(), "HTTP 502") {
		t.Fatalf("bad json: %v", err)
	}

	// ok=false with error_code 0 falls back to HTTP status code.
	mode.Store("zero-code")
	_, err = c.getMe(ctx)
	var ae *apiError
	if !errors.As(err, &ae) || ae.Code != http.StatusInternalServerError {
		t.Fatalf("zero code: %v", err)
	}

	// Result shape mismatch.
	mode.Store("bad-result")
	if _, err := c.getMe(ctx); err == nil || !strings.Contains(err.Error(), "unexpected answer") {
		t.Fatalf("bad result: %v", err)
	}

	// send: 429 retry succeeds on second try.
	mode.Store("429-ok")
	calls.Store(0)
	if id, err := c.send(ctx, groupID, "hi", 0, nil); err != nil || id != 77 || calls.Load() != 2 {
		t.Fatalf("429 retry: id=%d err=%v calls=%d", id, err, calls.Load())
	}

	// send: 429 retry respects ctx cancellation.
	mode.Store("429-wait")
	cctx, cancel := context.WithCancel(ctx)
	go func() {
		<-got429
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	if _, err := c.send(cctx, groupID, "hi", 0, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("429 cancel: %v", err)
	}

	// send: URL button rejected -> strips URL button, keeps callback button.
	mode.Store("url-reject")
	if id, err := c.send(ctx, groupID, "hi", 0, []button{{Text: "Ask", Data: "ask:1"}, {Text: "Open", URL: "http://127.0.0.1"}}); err != nil || id != 88 {
		t.Fatalf("url reject mixed: id=%d err=%v", id, err)
	}
	// send: only URL button -> drops reply_markup completely.
	if id, err := c.send(ctx, groupID, "hi", 0, []button{{Text: "Open", URL: "http://127.0.0.1"}}); err != nil || id != 88 {
		t.Fatalf("url reject only url: id=%d err=%v", id, err)
	}

	// send: non-retryable apiError returns immediately.
	mode.Store("403")
	calls.Store(0)
	if _, err := c.send(ctx, groupID, "hi", 0, nil); !errors.As(err, &ae) || ae.Code != 403 || calls.Load() != 1 {
		t.Fatalf("403: err=%v calls=%d", err, calls.Load())
	}
}

// ---- check.go ----

func TestCheckEdges(t *testing.T) {
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)

	// readError branches.
	forb := apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "", errors.New("denied"))
	if got := readError(forb); !strings.Contains(got, "ServiceAccount") {
		t.Fatalf("forbidden: %q", got)
	}
	if got := readError(context.DeadlineExceeded); !strings.Contains(got, "in time") {
		t.Fatalf("deadline: %q", got)
	}

	// pages follows continuation tokens and stops after maxListPages.
	var seen []string
	err := pages(func(o metav1.ListOptions) (string, error) {
		seen = append(seen, o.Continue)
		if o.Continue == "" {
			return "tok1", nil
		}
		return "", nil
	})
	if err != nil || !slices.Equal(seen, []string{"", "tok1"}) {
		t.Fatalf("pages: %v %v", seen, err)
	}
	if err := pages(func(metav1.ListOptions) (string, error) { return "more", nil }); err == nil || !strings.Contains(err.Error(), "too many") {
		t.Fatalf("maxListPages: %v", err)
	}

	// cutKey without slash.
	if _, _, ok := cutKey("noslash"); ok {
		t.Error("cutKey accepted key without slash")
	}

	// certEnd edges: empty/non-PEM, bad DER, non-cert block before cert.
	if _, ok := certEnd([]byte("not pem")); ok {
		t.Error("non-PEM accepted")
	}
	badDER := []byte("-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n")
	if _, ok := certEnd(badDER); ok {
		t.Error("bad DER accepted")
	}
	prefixed := append([]byte("-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n"), certPEM(t, now.Add(24*time.Hour))...)
	if end, ok := certEnd(prefixed); !ok || !end.Equal(now.Add(24*time.Hour)) {
		t.Fatalf("prefixed PEM: %v %v", end, ok)
	}

	// Pod with invalid FieldsV1 raw JSON causes json.Marshal error -> skipped safely;
	// Failed pod with empty Reason and Terminated FinishedAt uses "phase Failed".
	badPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "a",
			Name:      "bad-json",
			ManagedFields: []metav1.ManagedFieldsEntry{{
				FieldsV1: metav1.NewFieldsV1("{"),
			}},
		},
	}
	failedPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "a", Name: "term-failed"},
		Status: corev1.PodStatus{
			Phase: corev1.PodFailed,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:  "app",
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{FinishedAt: metav1.NewTime(now.Add(-time.Hour))}},
			}},
		},
	}
	// Expired TLS secret + non-TLS secret.
	expiredSec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "a", Name: "old-tls"},
		Type:       corev1.SecretTypeTLS,
		Data:       map[string][]byte{corev1.TLSCertKey: certPEM(t, now.Add(-24*time.Hour))},
	}
	opaqueSec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "a", Name: "plain"},
		Type:       corev1.SecretTypeOpaque,
		Data:       map[string][]byte{corev1.TLSCertKey: certPEM(t, now.Add(-24*time.Hour))},
	}
	cs := fake.NewClientset(badPod, failedPod, expiredSec, opaqueSec)
	st := DefaultSettings()
	for _, k := range []string{KindPVCUsage, KindCertExpiry} {
		r := st.Rules[k]
		r.Enabled = true
		st.Rules[k] = r
	}
	// Non-nil volumes with nil Snapshot -> "no volume statistics yet".
	vols := &trackedVolumes{snap: nil}
	found, bad := checker{cs: cs, volumes: vols, now: now}.collect(t.Context(), st)
	if bad[KindPVCUsage] != "no volume statistics yet" {
		t.Fatalf("nil snap: %v", bad)
	}
	// Check pod failed default reason and expired cert wording.
	var foundSummary []string
	for _, f := range found {
		foundSummary = append(foundSummary, f.key()+"="+f.Detail)
	}
	joined := strings.Join(foundSummary, "; ")
	if !strings.Contains(joined, "podfailed|a|term-failed=phase Failed") || !strings.Contains(joined, "certexpiry|a|old-tls=expired on") {
		t.Fatalf("unexpected findings: %s", joined)
	}

	// Capacity <= 0 and key without slash are skipped.
	vols.snap = map[string]volstats.Usage{"a/zero": {Used: 10, Capacity: 0}, "noslash": {Used: 99, Capacity: 100}}
	found, bad = checker{cs: cs, volumes: vols, now: now}.collect(t.Context(), st)
	if bad[KindPVCUsage] != "" {
		t.Fatalf("unexpected pvc error: %v", bad)
	}
	for _, f := range found {
		if f.Kind == KindPVCUsage {
			t.Fatalf("unexpected pvc finding: %+v", f)
		}
	}

	// Nodes and Secrets list errors populate failed map.
	cs.PrependReactor("list", "nodes", func(k8stesting.Action) (bool, k8sruntime.Object, error) {
		return true, nil, errors.New("nodes boom")
	})
	cs.PrependReactor("list", "secrets", func(k8stesting.Action) (bool, k8sruntime.Object, error) {
		return true, nil, errors.New("secrets boom")
	})
	_, bad = checker{cs: cs, volumes: vols, now: now}.collect(t.Context(), st)
	if bad[KindNodeNotReady] != "nodes boom" || bad[KindCertExpiry] != "secrets boom" {
		t.Fatalf("list errors: %v", bad)
	}
}

// ---- service.go ----

func TestServiceEdgesAndElect(t *testing.T) {
	ctx := t.Context()

	// New without Backend fails; New with minimal Options fills defaults.
	if _, err := New(Options{}); err == nil {
		t.Fatal("New without Backend succeeded")
	}
	minSvc, err := New(Options{Backend: store.NewMemoryBackend()})
	if err != nil || minSvc.o.Audit == nil || minSvc.log == nil || minSvc.now == nil {
		t.Fatalf("minimal New: %+v %v", minSvc, err)
	}
	// Close on nil or never-started Service is a no-op.
	var nilSvc *Service
	nilSvc.Close()
	minSvc.Close()

	// Close does not clear lease held by another replica.
	shared := store.NewMemoryBackend()
	e := newEnv(t, func(o *Options) {
		o.Backend = shared
		o.LeaseTTL = 30 * time.Millisecond
		o.Tick = 10 * time.Millisecond
	})
	if err := mutate(ctx, shared, keyLease, func(l *lease) error {
		l.Holder, l.Seq = "other-replica", 5
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	e.s.Start()
	// Stop immediately before LeaseTTL expires; other replica's lease stays intact.
	e.s.Close()
	if l, _ := read[lease](ctx, shared, keyLease); l.Holder != "other-replica" {
		t.Fatalf("Close cleared another holder's lease: %+v", l)
	}

	// client() errors: empty TokenFile, missing file, directory (read error), blank file.
	dir := t.TempDir()
	blankFile := filepath.Join(dir, "blank")
	if err := os.WriteFile(blankFile, []byte("  \n\t "), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tf := range map[string]string{
		"empty":   "",
		"missing": filepath.Join(dir, "nope"),
		"dir":     dir,
		"blank":   blankFile,
	} {
		s, err := New(Options{Backend: store.NewMemoryBackend(), TokenFile: tf})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.client(); err == nil {
			t.Errorf("client(%s): expected error", name)
		}
	}

	// link() refuses invalid / non-http / dotless hostnames.
	for _, u := range []string{"", "://bad", "ftp://a.b", "http://localhost:8080"} {
		s, _ := New(Options{Backend: store.NewMemoryBackend(), PublicURL: u})
		if got := s.link(); got != "" {
			t.Errorf("link(%q) = %q, want empty", u, got)
		}
	}

	// View() error paths on 1st (settings), 2nd (link), and 3rd (runtime) Load.
	for failAt := 1; failAt <= 3; failAt++ {
		st := &scriptedStore{loadErr: errors.New("load fail"), failLoadAt: failAt}
		s, _ := New(Options{Backend: st})
		if _, err := s.View(ctx); err == nil {
			t.Errorf("View failLoadAt=%d: expected error", failAt)
		}
	}

	// View() reports TokenProblem when token is missing, and counts open unresolved non-security alerts.
	eNoTok := newEnv(t, func(o *Options) { o.TokenFile = "" })
	_ = mutate(ctx, eNoTok.s.o.Backend, keyRuntime, func(rt *runtime) error {
		rt.Open = map[string]*Open{
			"a": {Kind: KindCrashLoop, Name: "p1"},
			"b": {Kind: KindCrashLoop, Name: "p2", Resolved: true},
			"c": {Kind: KindSecurity, Name: "s1"},
		}
		return nil
	})
	v, err := eNoTok.s.View(ctx)
	if err != nil || v.TokenSet || v.TokenProblem == "" || v.Open != 1 {
		t.Fatalf("View: %+v %v", v, err)
	}

	// PutSettings returns ErrInvalid on bad settings.
	bad := DefaultSettings()
	bad.RepeatHours = 999
	if _, err := eNoTok.s.PutSettings(ctx, bad); !errors.Is(err, ErrInvalid) {
		t.Fatalf("PutSettings invalid: %v", err)
	}

	// Unlink propagates keyLink save error; forget logs runtime mutate error and AI.Forget error.
	logs := &syncBuffer{}
	fai := &hookAI{forgetErr: errors.New("ai forget fail")}
	ss := &scriptedStore{saveErr: errors.New("store fail")}
	sFail, _ := New(Options{Backend: ss, AI: fai, Logger: slog.New(slog.NewTextHandler(logs, nil))})
	if err := sFail.Unlink(ctx); err == nil {
		t.Error("Unlink ignored store error")
	}
	sFail.forget(ctx)
	if out := logs.String(); !strings.Contains(out, "cannot clear the state") || !strings.Contains(out, "cannot delete the conversations") {
		t.Fatalf("forget logs: %s", out)
	}

	// SendTest: load error, ErrNotLinked, client error, success, and delivery log failure.
	sLoadErr, _ := New(Options{Backend: &scriptedStore{loadErr: errors.New("boom")}})
	if err := sLoadErr.SendTest(ctx); err == nil {
		t.Error("SendTest ignored load error")
	}
	eTest := newEnv(t, nil)
	if err := eTest.s.SendTest(ctx); !errors.Is(err, ErrNotLinked) {
		t.Fatalf("SendTest unlinked: %v", err)
	}
	eTest.linkGroup(t)
	// Success path.
	if err := eTest.s.SendTest(ctx); err != nil {
		t.Fatalf("SendTest success: %v", err)
	}
	if msgs := eTest.tg.messages(); len(msgs) != 1 || !strings.Contains(msgs[0].Text, "test message") {
		t.Fatalf("SendTest msgs: %+v", msgs)
	}
	// Missing token error.
	eTest.s.o.TokenFile = ""
	if err := eTest.s.SendTest(ctx); !errors.Is(err, errNoToken) {
		t.Fatalf("SendTest no token: %v", err)
	}
	// Delivery log mutate failure logs warning but SendTest still succeeds.
	ssLog := &scriptedStore{}
	eLogFail := newEnv(t, func(o *Options) { o.Backend = ssLog })
	eLogFail.linkGroup(t)
	ssLog.set(func(s *scriptedStore) { s.saveErr = errors.New("write err") })
	if err := eLogFail.s.SendTest(ctx); err != nil {
		t.Fatalf("SendTest with delivery log failure: %v", err)
	}
	if !strings.Contains(eLogFail.logs.String(), "cannot write the delivery log") {
		t.Fatalf("missing delivery log warning: %s", eLogFail.logs.String())
	}

	// logDelivery trims to maxDeliveries.
	var rt runtime
	for range maxDeliveries + 5 {
		eTest.s.logDelivery(&rt, Delivery{Kind: "test", Result: "sent"})
	}
	if len(rt.Deliveries) != maxDeliveries {
		t.Fatalf("deliveries len=%d, want %d", len(rt.Deliveries), maxDeliveries)
	}
}

func TestElectPauseAndStoreFailureStepDown(t *testing.T) {
	ss := &scriptedStore{}
	var paused atomic.Bool
	e := newEnv(t, func(o *Options) {
		o.Backend = ss
		o.LeaseTTL = 30 * time.Millisecond
		o.Tick = 10 * time.Millisecond
		o.PollTimeout = time.Second
		o.Paused = paused.Load
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.s.elect(ctx)
	}()

	// Wait until leader starts polling.
	waitFor(t, "leader polls", func() bool { return e.tg.pollCount() > 0 })

	// Pause stops leader goroutines.
	paused.Store(true)
	waitFor(t, "pause stops polling", func() bool {
		c1 := e.tg.pollCount()
		time.Sleep(25 * time.Millisecond)
		return e.tg.pollCount() == c1
	})

	// Resume re-acquires leadership.
	before := e.tg.pollCount()
	paused.Store(false)
	waitFor(t, "resumed leader polls", func() bool { return e.tg.pollCount() > before })

	// Store failure + clock advancing past 2/3 LeaseTTL forces step-down.
	ss.set(func(s *scriptedStore) { s.saveErr = errors.New("store unavailable") })
	e.clock.add(time.Minute)
	waitFor(t, "step-down on store failure", func() bool {
		c1 := e.tg.pollCount()
		time.Sleep(25 * time.Millisecond)
		return e.tg.pollCount() == c1
	})

	cancel()
	<-done
}

// ---- engine.go ----

func TestEngineEventsAndReconcileEdges(t *testing.T) {
	ctx := t.Context()

	// nil Notify is a no-op.
	var nilSvc *Service
	nilSvc.Notify(Event{Name: "x"})

	// Notify drops when buffer (64) is full and logs warning.
	e := newEnv(t, nil)
	for i := range 65 {
		e.s.Notify(Event{Name: fmt.Sprintf("ev-%d", i)})
	}
	if !strings.Contains(e.logs.String(), "too many events") {
		t.Fatalf("expected drop warning: %s", e.logs.String())
	}

	// collectEvents: unlinked skips, linked stores and trims >maxInbox, store failure logs.
	eCol := newEnv(t, nil)
	cctx, ccancel := context.WithCancel(ctx)
	colDone := make(chan struct{})
	go func() {
		defer close(colDone)
		eCol.s.collectEvents(cctx)
	}()
	// While unlinked, event is ignored.
	eCol.s.Notify(Event{Name: "ignored"})
	waitFor(t, "event drained while unlinked", func() bool { return len(eCol.s.events) == 0 })
	eCol.linkGroup(t)
	// Pre-fill inbox near maxInbox so adding 2 triggers trimming.
	_ = mutate(ctx, eCol.s.o.Backend, keyRuntime, func(rt *runtime) error {
		rt.Inbox = make([]Event, maxInbox)
		return nil
	})
	eCol.s.Notify(Event{Name: "kept-1"})
	eCol.s.Notify(Event{Name: "kept-2"})
	waitFor(t, "inbox trimmed", func() bool {
		rt, _ := read[runtime](ctx, eCol.s.o.Backend, keyRuntime)
		return len(rt.Inbox) == maxInbox && rt.Inbox[maxInbox-1].Name == "kept-2"
	})
	ccancel()
	<-colDone

	// collectEvents with failing store logs warning.
	ssCol := &scriptedStore{saveErr: errors.New("inbox write fail")}
	// Seed link so l.ChatID != 0.
	linkBytes, _ := json.Marshal(Link{ChatID: groupID})
	ssCol.data = map[string][]byte{keyLink: linkBytes}
	eColFail := newEnv(t, func(o *Options) { o.Backend = ssCol })
	cctx2, ccancel2 := context.WithCancel(ctx)
	colDone2 := make(chan struct{})
	go func() {
		defer close(colDone2)
		eColFail.s.collectEvents(cctx2)
	}()
	eColFail.s.Notify(Event{Name: "fail-ev"})
	waitFor(t, "collectEvents warning", func() bool { return strings.Contains(eColFail.logs.String(), "cannot keep an event") })
	ccancel2()
	<-colDone2

	// engine() loop: acquires volumes when PVC rule enabled, releases when disabled,
	// and releases on defer when ctx ends; also logs settings load error.
	vols := &trackedVolumes{snap: map[string]volstats.Usage{"a/pvc": {Used: 95, Capacity: 100}}}
	cs := fake.NewClientset()
	eEng := newEnv(t, func(o *Options) {
		o.Cluster = func() (kubernetes.Interface, error) { return cs, nil }
		o.Volumes = vols
		o.Tick = 5 * time.Millisecond
		o.CheckEvery = 5 * time.Millisecond
	})
	eEng.linkGroup(t)
	st := DefaultSettings()
	pvcRule := st.Rules[KindPVCUsage]
	pvcRule.Enabled = true
	st.Rules[KindPVCUsage] = pvcRule
	if _, err := eEng.s.PutSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	ectx, ecancel := context.WithCancel(ctx)
	engDone := make(chan struct{})
	go func() {
		defer close(engDone)
		eEng.s.engine(ectx)
	}()
	waitFor(t, "volumes acquired", func() bool { return vols.acquires.Load() >= 1 })
	// Disable PVC rule -> engine releases volumes.
	pvcRule.Enabled = false
	st.Rules[KindPVCUsage] = pvcRule
	if _, err := eEng.s.PutSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "volumes released on disable", func() bool { return vols.releases.Load() >= 1 })
	// Re-enable PVC rule -> engine acquires again, then cancel triggers defer release.
	pvcRule.Enabled = true
	st.Rules[KindPVCUsage] = pvcRule
	if _, err := eEng.s.PutSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "volumes re-acquired", func() bool { return vols.acquires.Load() >= 2 })
	ecancel()
	<-engDone
	if vols.releases.Load() != 2 {
		t.Fatalf("expected 2 releases (1 disable + 1 defer), got %d", vols.releases.Load())
	}

	// engine() logs warning when settings() fails.
	eEngErr := newEnv(t, func(o *Options) {
		o.Backend = &scriptedStore{loadErr: errors.New("settings down")}
		o.Tick = 5 * time.Millisecond
	})
	ectx2, ecancel2 := context.WithCancel(ctx)
	engDone2 := make(chan struct{})
	go func() {
		defer close(engDone2)
		eEngErr.s.engine(ectx2)
	}()
	waitFor(t, "engine settings error log", func() bool { return strings.Contains(eEngErr.logs.String(), "cannot read the settings") })
	ecancel2()
	<-engDone2
}

func TestCheckReconcileDueAndFlushEdges(t *testing.T) {
	ctx := t.Context()

	// check(): Cluster() returns error -> marks enabled non-security rules failed.
	e := newEnv(t, func(o *Options) {
		o.Cluster = func() (kubernetes.Interface, error) { return nil, errors.New("no client") }
	})
	st := DefaultSettings()
	e.s.check(ctx, st)
	rt, _ := read[runtime](ctx, e.s.o.Backend, keyRuntime)
	if rt.Status.RuleErrors[KindCrashLoop] != "no Kubernetes client" || rt.Status.RuleErrors[KindSecurity] != "" {
		t.Fatalf("cluster err status: %+v", rt.Status.RuleErrors)
	}

	// check(): ctx cancelled inside Cluster() returns early without writing.
	cctx, ccancel := context.WithCancel(ctx)
	ss := &scriptedStore{}
	eCan := newEnv(t, func(o *Options) {
		o.Backend = ss
		o.Cluster = func() (kubernetes.Interface, error) { ccancel(); return nil, errors.New("x") }
	})
	eCan.s.check(cctx, st)
	if ss.saves != 0 {
		t.Fatalf("saved after ctx cancel: %d", ss.saves)
	}

	// check(): mutate failure logs warning.
	ssFail := &scriptedStore{saveErr: errors.New("save fail")}
	eChkFail := newEnv(t, func(o *Options) { o.Backend = ssFail })
	eChkFail.s.check(ctx, st)
	if !strings.Contains(eChkFail.logs.String(), "cannot store the open alerts") {
		t.Fatalf("missing check warn: %s", eChkFail.logs.String())
	}

	// reconcile(): maxOpen limit, security alerts untouched, disabled rule removed,
	// unsent alert cleared past ResolveAfter removed without resolved flag.
	rt2 := &runtime{Open: map[string]*Open{
		"sec":      {Kind: KindSecurity, Name: "ev", FirstSeen: e.clock.now(), LastSeen: e.clock.now()},
		"unsent":   {Kind: KindCrashLoop, Namespace: "a", Name: "u", FirstSeen: e.clock.now().Add(-time.Hour), LastSeen: e.clock.now().Add(-time.Hour)},
		"disabled": {Kind: KindPVCUsage, Namespace: "a", Name: "d", FirstSeen: e.clock.now(), LastSeen: e.clock.now()},
	}}
	for i := range maxOpen {
		rt2.Open[fmt.Sprintf("fill-%d", i)] = &Open{Kind: KindSecurity, Name: fmt.Sprintf("f-%d", i)}
	}
	e.s.reconcile(rt2, st, []Finding{{Kind: KindCrashLoop, Namespace: "a", Name: "overflow"}}, map[string]string{})
	if _, ok := rt2.Open[Finding{Kind: KindCrashLoop, Namespace: "a", Name: "overflow"}.key()]; ok {
		t.Error("exceeded maxOpen")
	}
	if _, ok := rt2.Open["sec"]; !ok {
		t.Error("security alert deleted by reconcile")
	}
	if _, ok := rt2.Open["disabled"]; ok {
		t.Error("disabled rule alert kept")
	}
	if _, ok := rt2.Open["unsent"]; ok {
		t.Error("unsent expired alert kept")
	}

	// due(): 15 firing alerts with distinct FirstSeen timestamps so since.Before(g.oldest) runs,
	// and >maxLines (25) tests html() truncation and delivery() truncation to 10 items.
	rtMany := &runtime{Open: map[string]*Open{}}
	base := e.clock.now().Add(-time.Hour)
	for i := range 25 {
		k := fmt.Sprintf("crashloop|a|p%02d", i)
		rtMany.Open[k] = &Open{
			Kind: KindCrashLoop, Namespace: "a", Name: fmt.Sprintf("p%02d", i),
			Detail: "loop", FirstSeen: base.Add(time.Duration(i) * time.Second),
		}
	}
	msgs := e.s.due(rtMany, st)
	if len(msgs) != 1 || len(msgs[0].lines) != 25 {
		t.Fatalf("due: %+v", msgs)
	}
	html := msgs[0].html()
	if !strings.Contains(html, "… and 5 more") {
		t.Fatalf("html not truncated: %s", html)
	}
	del := msgs[0].delivery("sent", "")
	if del.Count != 25 || len(del.Items) != 10 {
		t.Fatalf("delivery truncation: %+v", del)
	}

	// takeInbox skips disabled security rule, non-security kind, and >=maxOpen.
	stNoSec := DefaultSettings()
	rSec := stNoSec.Rules[KindSecurity]
	rSec.Enabled = false
	stNoSec.Rules[KindSecurity] = rSec
	rtInbox := &runtime{Inbox: []Event{{Kind: KindSecurity, Name: "a"}, {Kind: KindCrashLoop, Name: "b"}}}
	if !e.s.takeInbox(rtInbox, stNoSec) || len(rtInbox.Open) != 0 {
		t.Fatalf("disabled security inbox: %+v", rtInbox.Open)
	}

	// flush() error paths:
	// 1) first mutate fails
	eF1 := newEnv(t, func(o *Options) { o.Backend = &scriptedStore{loadErr: errors.New("load fail")} })
	eF1.s.flush(ctx, st, groupID)
	if !strings.Contains(eF1.logs.String(), "cannot read what is due") {
		t.Fatalf("flush load err: %s", eF1.logs.String())
	}

	// 2) s.client() fails when something is due
	eF2 := newEnv(t, func(o *Options) { o.TokenFile = "" })
	_ = mutate(ctx, eF2.s.o.Backend, keyRuntime, func(rt *runtime) error {
		rt.Open = map[string]*Open{"k": {Kind: KindCrashLoop, Namespace: "a", Name: "p", FirstSeen: eF2.clock.now().Add(-time.Hour)}}
		return nil
	})
	eF2.s.flush(ctx, st, groupID)

	// 3) c.send fails: first failure logged, repeated same failure deduplicated.
	eF3 := newEnv(t, nil)
	eF3.tg.fail["sendMessage"] = "Bad Request: chat not found"
	_ = mutate(ctx, eF3.s.o.Backend, keyRuntime, func(rt *runtime) error {
		rt.Open = map[string]*Open{"k": {Kind: KindCrashLoop, Namespace: "a", Name: "p", FirstSeen: eF3.clock.now().Add(-time.Hour)}}
		return nil
	})
	eF3.s.flush(ctx, st, groupID)
	eF3.s.flush(ctx, st, groupID)
	rt3, _ := read[runtime](ctx, eF3.s.o.Backend, keyRuntime)
	if len(rt3.Deliveries) != 1 || rt3.Deliveries[0].Result != "failed" || !strings.Contains(eF3.logs.String(), "cannot send to Telegram") {
		t.Fatalf("flush send fail: %+v logs=%s", rt3.Deliveries, eF3.logs.String())
	}

	// 4) second mutate fails after send succeeds -> logs warning.
	ssF4 := &scriptedStore{}
	eF4 := newEnv(t, func(o *Options) { o.Backend = ssF4 })
	_ = mutate(ctx, ssF4, keyRuntime, func(rt *runtime) error {
		rt.Open = map[string]*Open{"k": {Kind: KindCrashLoop, Namespace: "a", Name: "p", FirstSeen: eF4.clock.now().Add(-time.Hour)}}
		return nil
	})
	ssF4.set(func(s *scriptedStore) { s.saveErr = errors.New("record fail") })
	eF4.s.flush(ctx, st, groupID)
	if !strings.Contains(eF4.logs.String(), "cannot record a sent message") {
		t.Fatalf("flush record fail: %s", eF4.logs.String())
	}

	// 5) ctx cancelled during c.send -> returns early without recording.
	var cancelSend context.CancelFunc
	srvCancel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancelSend()
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"ok":false,"error_code":500,"description":"err"}`)
	}))
	t.Cleanup(srvCancel.Close)
	eF5 := newEnv(t, func(o *Options) { o.APIBase = srvCancel.URL })
	_ = mutate(ctx, eF5.s.o.Backend, keyRuntime, func(rt *runtime) error {
		rt.Open = map[string]*Open{"k": {Kind: KindCrashLoop, Namespace: "a", Name: "p", FirstSeen: eF5.clock.now().Add(-time.Hour)}}
		return nil
	})
	var fctx context.Context
	fctx, cancelSend = context.WithCancel(ctx)
	defer cancelSend()
	eF5.s.flush(fctx, st, groupID)
	rt5, _ := read[runtime](ctx, eF5.s.o.Backend, keyRuntime)
	if len(rt5.Deliveries) != 0 {
		t.Fatalf("recorded after ctx cancel: %+v", rt5.Deliveries)
	}
}

// ---- bot.go ----

func TestBotPollAndHelperEdges(t *testing.T) {
	ctx := t.Context()

	// command() with newline and with another bot's username.
	if cmd, rest, ok := command("/ask\nwhat broke", "mybot"); !ok || cmd != "/ask" || rest != "what broke" {
		t.Fatalf("newline cmd: %q %q %v", cmd, rest, ok)
	}
	if _, _, ok := command("/ask@otherbot hi", "mybot"); ok {
		t.Fatal("accepted command for another bot")
	}

	// mention() with empty botName.
	if text, ok := mention("@bot hi", ""); ok || text != "@bot hi" {
		t.Fatalf("empty botName mention: %q %v", text, ok)
	}

	// auditName "." and "..".
	if auditName(".") != "_" || auditName("..") != "_" {
		t.Fatalf("auditName dots: %q %q", auditName("."), auditName(".."))
	}

	// poll() with 429 retry_after > 1s backoff sets wait = ae.RetryAfter and exits on ctx cancel.
	srv429 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/getMe") {
			_, _ = io.WriteString(w, `{"ok":true,"result":{"id":42,"is_bot":true,"username":"b"}}`)
			return
		}
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"ok":false,"error_code":429,"description":"slow down","parameters":{"retry_after":5}}`)
	}))
	t.Cleanup(srv429.Close)
	pctx, pollCtxCancel := context.WithCancel(ctx)
	ss429 := &scriptedStore{onSave: func(int) { pollCtxCancel() }}
	e429 := newEnv(t, func(o *Options) { o.APIBase = srv429.URL; o.Backend = ss429 })
	e429.s.poll(pctx)
	if !strings.Contains(e429.logs.String(), "slow down") {
		t.Fatalf("429 poll logs: %s", e429.logs.String())
	}

	// setStatus logs warning on store error.
	eStat := newEnv(t, func(o *Options) { o.Backend = &scriptedStore{saveErr: errors.New("status err")} })
	eStat.s.setStatus(ctx, "bot", nil)
	if !strings.Contains(eStat.logs.String(), "cannot write the status") {
		t.Fatalf("setStatus logs: %s", eStat.logs.String())
	}

	// pollOnce: read[runtime] error, and mutate offset error.
	ePO := newEnv(t, func(o *Options) { o.Backend = &scriptedStore{loadErr: errors.New("rt err")} })
	c, _ := ePO.s.client()
	if err := ePO.s.pollOnce(ctx, c, botSelf{id: 42, name: "b"}); err == nil {
		t.Error("pollOnce ignored read error")
	}
	ssPO := &scriptedStore{}
	ePO2 := newEnv(t, func(o *Options) { o.Backend = ssPO })
	ePO2.tg.queue(update(groupID, 1, "hi"))
	// Fail the second Save (first is setStatus, second is offset).
	ssPO.set(func(s *scriptedStore) {
		s.onSave = func(n int) {
			if n == 1 {
				s.mu.Lock()
				s.saveErr = errors.New("offset fail")
				s.mu.Unlock()
			}
		}
	})
	c2, _ := ePO2.s.client()
	if err := ePO2.s.pollOnce(ctx, c2, botSelf{id: 42, name: "b"}); err == nil {
		t.Error("pollOnce ignored offset save error")
	}

	// reply() logs warning on send error.
	eRep := newEnv(t, nil)
	eRep.tg.fail["sendMessage"] = "Bad Request: fail"
	cr, _ := eRep.s.client()
	eRep.s.reply(ctx, cr, groupID, 0, "hi")
	if !strings.Contains(eRep.logs.String(), "cannot reply in Telegram") {
		t.Fatalf("reply logs: %s", eRep.logs.String())
	}

	// notLinked when full (>=maxNotLinked) sends nothing.
	eFull := newEnv(t, nil)
	_ = mutate(ctx, eFull.s.o.Backend, keyRuntime, func(rt *runtime) error {
		rt.NotLinked = map[string]time.Time{}
		for i := range maxNotLinked {
			rt.NotLinked[fmt.Sprint(i)] = eFull.clock.now()
		}
		return nil
	})
	cf, _ := eFull.s.client()
	eFull.s.notLinked(ctx, cf, 99999)
	if len(eFull.tg.messages()) != 0 {
		t.Fatalf("sent when NotLinked full: %+v", eFull.tg.messages())
	}
}

func TestBotOnMessageCallbackEnqueueAndAnswerEdges(t *testing.T) {
	ctx := t.Context()

	// onMessage: read[Link] error logs warning.
	eLinkErr := newEnv(t, func(o *Options) { o.Backend = &scriptedStore{loadErr: errors.New("link err")} })
	cLE, _ := eLinkErr.s.client()
	eLinkErr.s.onMessage(ctx, cLE, botSelf{id: 42, name: "k9w_test_bot"}, &tgMessage{Chat: tgChat{ID: groupID}, From: &tgUser{ID: 1}, Text: "hi"})
	if !strings.Contains(eLinkErr.logs.String(), "cannot read the linked group") {
		t.Fatalf("link err log: %s", eLinkErr.logs.String())
	}

	// onMessage: ignored messages (nil From, bot sender, blank text),
	// wrong /link code from already-linked group, re-linking a new group calls forget(),
	// /ask empty, /help, /start, bare @mention, reply to non-thread bot message (alert).
	e := newEnv(t, nil)
	e.linkGroup(t)
	noFrom := update(groupID, 1, "no from")
	noFrom.Message.From = nil
	botSender := update(groupID, 9, "/ask hi")
	botSender.Message.From = &tgUser{ID: 9, IsBot: true, Username: "otherbot"}
	blankText := update(groupID, 1, "   ")
	e.deliver(t, noFrom, botSender, blankText)
	if len(e.tg.messages()) != 0 || len(e.ai.questions) != 0 {
		t.Fatalf("ignored messages produced output: msgs=%+v qs=%+v", e.tg.messages(), e.ai.questions)
	}

	// Wrong /link code from already-linked group.
	e.deliver(t, update(groupID, 1, "/link BADCODE"))
	if m := last(t, e); !strings.Contains(m.Text, "not valid") {
		t.Fatalf("wrong code in linked group: %+v", m)
	}

	// /ask empty, /help, /start, bare @mention -> helpText.
	before := len(e.tg.messages())
	e.deliver(t,
		update(groupID, 1, "/ask"),
		update(groupID, 1, "/help"),
		update(groupID, 1, "/start"),
		update(groupID, 1, "@k9w_test_bot"),
	)
	if got := e.tg.messages()[before:]; len(got) != 4 {
		t.Fatalf("help replies: %d", len(got))
	} else {
		for i, m := range got {
			if m.Text != helpText {
				t.Errorf("help reply %d: %q", i, m.Text)
			}
		}
	}

	// Reply to bot message NOT in rt.Threads passes its text as q.Data.
	rep := update(groupID, 7, "what happened?")
	rep.Message.ReplyTo = &tgMessage{MessageID: 77777, From: &tgUser{ID: 42}, Text: "Crash loop on web"}
	e.deliver(t, rep)
	if len(e.ai.questions) != 1 || e.ai.questions[0].Data != "Crash loop on web" || e.ai.questions[0].Conv != "" {
		t.Fatalf("reply to alert: %+v", e.ai.questions)
	}

	// Linking a DIFFERENT group calls forget().
	code, _, err := e.s.LinkCode(ctx)
	if err != nil {
		t.Fatal(err)
	}
	e.deliver(t, update(-100888, 9, "/link "+code))
	if e.ai.forgotten != 1 {
		t.Fatalf("expected forget() when relinking to another group, got %d", e.ai.forgotten)
	}

	// /link code with useCode store error logs warning.
	ssLink := &scriptedStore{}
	eUseErr := newEnv(t, func(o *Options) { o.Backend = ssLink })
	code2, _, _ := eUseErr.s.LinkCode(ctx)
	ssLink.set(func(s *scriptedStore) { s.saveErr = errors.New("useCode fail") })
	cUE, _ := eUseErr.s.client()
	eUseErr.s.onMessage(ctx, cUE, botSelf{id: 42, name: "k9w_test_bot"}, &tgMessage{
		MessageID: 1, From: &tgUser{ID: 1}, Chat: tgChat{ID: groupID, Type: "supergroup", Title: "G"}, Text: "/link " + code2,
	})
	if !strings.Contains(eUseErr.logs.String(), "cannot link the group") {
		t.Fatalf("useCode error log: %s", eUseErr.logs.String())
	}

	// onCallback: non-"ask:" data, unknown delivery ID, and answerCallback error.
	eCB := newEnv(t, nil)
	eCB.linkGroup(t)
	eCB.deliver(t,
		tgUpdate{UpdateID: 6001, Callback: &tgCallback{ID: "c1", From: tgUser{ID: 1}, Data: "other", Message: &tgMessage{MessageID: 1, Chat: tgChat{ID: groupID}}}},
		tgUpdate{UpdateID: 6002, Callback: &tgCallback{ID: "c2", From: tgUser{ID: 1}, Data: "ask:missing", Message: &tgMessage{MessageID: 1, Chat: tgChat{ID: groupID}}}},
	)
	if len(eCB.tg.callbacks) != 2 || eCB.tg.callbacks[0] != "" || !strings.Contains(eCB.tg.callbacks[1], "too old") {
		t.Fatalf("callbacks: %v", eCB.tg.callbacks)
	}
	eCB.tg.fail["answerCallbackQuery"] = "Bad Request: query is too old"
	cCB, _ := eCB.s.client()
	eCB.s.onCallback(ctx, cCB, &tgCallback{ID: "c3", From: tgUser{ID: 1}, Data: "other", Message: &tgMessage{MessageID: 1, Chat: tgChat{ID: groupID}}})
	if !strings.Contains(eCB.logs.String(), "cannot answer a button") {
		t.Fatalf("callback err log: %s", eCB.logs.String())
	}

	// record(): multiple tools and >150 char truncation with ",more".
	manyTools := make([]string, 20)
	for i := range manyTools {
		manyTools[i] = fmt.Sprintf("tool_name_%02d", i)
	}
	eCB.s.record(ask{chat: groupID, text: "hi", user: tgUser{ID: 1, FirstName: "A"}}, audit.Success, manyTools, "")
	lastEv := eCB.audit.events[len(eCB.audit.events)-1]
	if !strings.Contains(lastEv.Detail, "tool_name_00,tool_name_01") || !strings.HasSuffix(lastEv.Detail, ",more") {
		t.Fatalf("record tools: %q", lastEv.Detail)
	}

	// enqueue(): settings error logs warning; full asks queue replies busy.
	eEnqErr := newEnv(t, func(o *Options) { o.Backend = &scriptedStore{loadErr: errors.New("st err")} })
	cEE, _ := eEnqErr.s.client()
	eEnqErr.s.enqueue(ctx, cEE, ask{chat: groupID, text: "hi", user: tgUser{ID: 1}})
	if !strings.Contains(eEnqErr.logs.String(), "cannot read the settings") {
		t.Fatalf("enqueue settings err: %s", eEnqErr.logs.String())
	}

	eBusy := newEnv(t, func(o *Options) { o.QuestionsPerHour, o.QuestionsPerMinute = 100, 100 })
	eBusy.linkGroup(t)
	cB, _ := eBusy.s.client()
	for range cap(eBusy.s.asks) + 1 {
		eBusy.s.enqueue(ctx, cB, ask{chat: groupID, text: "hi", user: tgUser{ID: 1}})
	}
	if m := last(t, eBusy); !strings.Contains(m.Text, "earlier questions") {
		t.Fatalf("busy reply: %+v", m)
	}

	// answer(ctx) loop processes queued question, sends typing action, and stops on cancel.
	typingSent := make(chan struct{})
	var typingOnce sync.Once
	srvType := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/sendChatAction") {
			typingOnce.Do(func() { close(typingSent) })
			_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
			return
		}
		_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":101,"chat":{"id":-100555}}}`)
	}))
	t.Cleanup(srvType.Close)
	aiType := &hookAI{
		answer: Answer{Conv: "conv-t", Text: "ok"},
		onAsk:  func(Question) { <-typingSent },
	}
	eAns := newEnv(t, func(o *Options) {
		o.APIBase = srvType.URL
		o.AI = aiType
	})
	eAns.linkGroup(t)
	actx, acancel := context.WithCancel(ctx)
	ansDone := make(chan struct{})
	go func() {
		defer close(ansDone)
		eAns.s.answer(actx)
	}()
	eAns.s.asks <- ask{chat: groupID, replyTo: 1, text: "hi", user: tgUser{ID: 1}}
	waitFor(t, "answer thread saved", func() bool {
		rt, _ := read[runtime](ctx, eAns.s.o.Backend, keyRuntime)
		return len(rt.Threads) == 1 && rt.Threads[0].Conv == "conv-t"
	})
	acancel()
	<-ansDone

	// answerOne edges:
	// 1) group unlinked while question waited -> returns without calling AI.
	eA1 := newEnv(t, nil)
	eA1.s.answerOne(ctx, ask{chat: groupID, text: "hi", user: tgUser{ID: 1}})
	if len(eA1.ai.questions) != 0 {
		t.Fatal("answered for unlinked group")
	}

	// 2) s.client() fails -> returns without calling AI.
	eA2 := newEnv(t, func(o *Options) { o.TokenFile = "" })
	eA2.linkGroup(t)
	eA2.s.answerOne(ctx, ask{chat: groupID, text: "hi", user: tgUser{ID: 1}})
	if len(eA2.ai.questions) != 0 {
		t.Fatal("answered without bot token")
	}

	// 3) Empty answer -> fallback text, empty Conv -> skips thread save.
	eA3 := newEnv(t, nil)
	eA3.linkGroup(t)
	eA3.ai.answer = Answer{Conv: "", Text: "   "}
	eA3.s.answerOne(ctx, ask{chat: groupID, text: "hi", user: tgUser{ID: 1}})
	if m := last(t, eA3); m.Text != "I have no answer to that." {
		t.Fatalf("empty answer fallback: %+v", m)
	}

	// 4) send failure -> logs warning, breaks, skips thread save.
	eA4 := newEnv(t, nil)
	eA4.linkGroup(t)
	eA4.tg.fail["sendMessage"] = "Bad Request: fail"
	eA4.s.answerOne(ctx, ask{chat: groupID, text: "hi", user: tgUser{ID: 1}})
	if !strings.Contains(eA4.logs.String(), "cannot send an answer") {
		t.Fatalf("send answer fail log: %s", eA4.logs.String())
	}

	// 5) Threads trimmed when exceeding maxThreads.
	eA5 := newEnv(t, nil)
	eA5.linkGroup(t)
	_ = mutate(ctx, eA5.s.o.Backend, keyRuntime, func(rt *runtime) error {
		rt.Threads = make([]thread, maxThreads)
		return nil
	})
	eA5.s.answerOne(ctx, ask{chat: groupID, text: "hi", user: tgUser{ID: 1}})
	rtA5, _ := read[runtime](ctx, eA5.s.o.Backend, keyRuntime)
	if len(rtA5.Threads) != maxThreads || rtA5.Threads[maxThreads-1].Conv != "conv-1" {
		t.Fatalf("threads trim: len=%d", len(rtA5.Threads))
	}

	// 6) mutate failure when saving thread -> logs warning.
	ssA6 := &scriptedStore{}
	eA6 := newEnv(t, func(o *Options) { o.Backend = ssA6 })
	eA6.linkGroup(t)
	ssA6.set(func(s *scriptedStore) { s.saveErr = errors.New("thread save err") })
	eA6.s.answerOne(ctx, ask{chat: groupID, text: "hi", user: tgUser{ID: 1}})
	if !strings.Contains(eA6.logs.String(), "cannot remember the thread") {
		t.Fatalf("thread save fail log: %s", eA6.logs.String())
	}
}

func TestTokenAndSwitchCoverage(t *testing.T) {
	ctx := t.Context()

	// Check refuses invalid token JSON.
	if err := Check(map[string][]byte{keyToken: []byte("{")}); err == nil {
		t.Fatal("Check accepted corrupt token JSON")
	}

	// token() error when stored token record cannot be decoded.
	ssTok := &scriptedStore{data: map[string][]byte{keyToken: []byte("{")}}
	eTok := webEnv(t, func(o *Options) { o.Backend = ssTok })
	if _, _, err := eTok.s.token(ctx); err == nil || !strings.Contains(err.Error(), "cannot be read") {
		t.Fatalf("corrupt token record: %v", err)
	}

	// SetToken seal failure when TokenKey has invalid length (non-empty, != store.KeySize).
	eBadKey := webEnv(t, func(o *Options) { o.TokenKey = []byte("too-short") })
	if err := eBadKey.s.SetToken(ctx, testToken, "root"); err == nil || !strings.Contains(err.Error(), "cannot seal") {
		t.Fatalf("bad token key: %v", err)
	}

	// Enabled() success and store-failure fallback, plus SetEnabled() store failure.
	ssSw := &scriptedStore{}
	eSw := webEnv(t, func(o *Options) { o.Backend = ssSw; o.Enabled = true })
	if on, err := eSw.s.Enabled(ctx); err != nil || !on {
		t.Fatalf("Enabled default: %v %v", on, err)
	}
	if err := eSw.s.SetEnabled(ctx, false, "root"); err != nil {
		t.Fatal(err)
	}
	if on, err := eSw.s.Enabled(ctx); err != nil || on {
		t.Fatalf("Enabled after off: %v %v", on, err)
	}
	ssSw.set(func(s *scriptedStore) {
		s.loadErr = errors.New("switch load down")
		s.saveErr = errors.New("switch save down")
	})
	if on, err := eSw.s.Enabled(ctx); err == nil || on {
		t.Fatalf("Enabled load fail: %v %v", on, err)
	}
	if err := eSw.s.SetEnabled(ctx, true, "root"); err == nil {
		t.Fatal("SetEnabled accepted save failure")
	}

	// View: invalid token format in token file fails newClient; switch load error fails View.
	badFile := filepath.Join(t.TempDir(), "bad-token")
	if err := os.WriteFile(badFile, []byte("not-a-telegram-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	eBadFile := newEnv(t, func(o *Options) { o.TokenFile = badFile })
	v, err := eBadFile.s.View(ctx)
	if err != nil || v.TokenSet || v.TokenSource != SourceFile || v.TokenProblem == "" {
		t.Fatalf("View bad token file: %+v %v", v, err)
	}
	// With TokenFile set, View loads settings(1), link(2), runtime(3), switch(4).
	ssView := &scriptedStore{loadErr: errors.New("switch read fail"), failLoadAt: 4}
	eViewErr := newEnv(t, func(o *Options) { o.Backend = ssView })
	if _, err := eViewErr.s.View(ctx); err == nil || !strings.Contains(err.Error(), "switch read fail") {
		t.Fatalf("View switch load error: %v", err)
	}

	// supervise: logs warning when reading the switch fails while running.
	ssSup := &scriptedStore{loadErr: errors.New("switch backend down")}
	eSup := webEnv(t, func(o *Options) { o.Backend = ssSup; o.Enabled = false })
	eSup.s.Start()
	waitFor(t, "supervise logs switch read failure", func() bool {
		return strings.Contains(eSup.logs.String(), "cannot read the switch")
	})
	eSup.s.Close()

	// poll: rotating the token replaces the client in-place and re-runs getMe with the new token.
	const tok1 = "123456:FIRST-token-value-abcdef"
	const tok2 = "654321:SECOND-token-value-ghijkl"
	var seenTok1, seenTok2 atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/bot"+tok1+"/getMe":
			seenTok1.Add(1)
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":1,"username":"bot1"}}`))
		case r.URL.Path == "/bot"+tok2+"/getMe":
			seenTok2.Add(1)
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":2,"username":"bot2"}}`))
		default:
			time.Sleep(5 * time.Millisecond)
			_, _ = w.Write([]byte(`{"ok":true,"result":[]}`))
		}
	}))
	t.Cleanup(srv.Close)
	eRot := webEnv(t, func(o *Options) {
		o.APIBase = srv.URL
		o.Enabled = true
	})
	if err := eRot.s.SetToken(ctx, tok1, "root"); err != nil {
		t.Fatal(err)
	}
	pctx, pcancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		eRot.s.poll(pctx)
	}()
	waitFor(t, "poll uses tok1", func() bool { return seenTok1.Load() >= 1 })
	if err := eRot.s.SetToken(ctx, tok2, "root"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "poll rotates to tok2", func() bool { return seenTok2.Load() >= 1 })
	pcancel()
	<-done
}
