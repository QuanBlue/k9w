package amingest

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

var errDown = errors.New("store down")

// faultBackend fails or conflicts on demand.
type faultBackend struct {
	store.Backend
	loadErr, saveErr error
	// conflicts is how many of the next saves answer ErrConflict.
	conflicts int
	saves     int
}

func newFaults() *faultBackend { return &faultBackend{Backend: store.NewMemoryBackend()} }

func (f *faultBackend) Load(ctx context.Context) (store.Snapshot, error) {
	if f.loadErr != nil {
		return store.Snapshot{}, f.loadErr
	}
	return f.Backend.Load(ctx)
}

func (f *faultBackend) Save(ctx context.Context, b store.Snapshot, d map[string][]byte) error {
	f.saves++
	if f.saveErr != nil {
		return f.saveErr
	}
	if f.conflicts > 0 {
		f.conflicts--
		return store.ErrConflict
	}
	return f.Backend.Save(ctx, b, d)
}

// put writes one value of the store directly.
func put(t *testing.T, b store.Backend, key string, val []byte) {
	t.Helper()
	snap, err := b.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	data := cloneData(snap.Data)
	if val == nil {
		delete(data, key)
	} else {
		data[key] = val
	}
	if err := b.Save(context.Background(), snap, data); err != nil {
		t.Fatal(err)
	}
}

func stored(t *testing.T, b store.Backend) map[string]*entry {
	t.Helper()
	snap, err := b.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	m, err := decodeAlerts(snap.Data[extKey("default")])
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*entry{}
	for _, e := range m {
		out[e.Labels["alertname"]] = e
	}
	return out
}

func alertRaw(name string) raw { return raw{Labels: map[string]string{"alertname": name}} }

func resolvedRaw(name string) raw {
	r := alertRaw(name)
	r.Status = "resolved"
	return r
}

func annotated(name, note string) raw {
	r := alertRaw(name)
	r.Annotations = map[string]string{"summary": note}
	return r
}

func syncOK(t *testing.T, s *Service) {
	t.Helper()
	if err := s.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func drain(ch <-chan string) (n int) {
	for {
		select {
		case <-ch:
			n++
		default:
			return n
		}
	}
}

func TestExportedReceiverPieces(t *testing.T) {
	s := newSvc(t, nil, newClock(), nil)
	tok := mkToken(t, s, "default", KindIngest)
	got, ok := s.Authenticate(context.Background(), "default", tok)
	if !ok || got.Kind != KindIngest {
		t.Fatalf("authenticate: %+v %v", got, ok)
	}
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r.SetBasicAuth("anyone", tok)
	if Bearer(r) != tok {
		t.Error("basic auth password is not the token")
	}
	if !ValidCluster("default") || ValidCluster("Not Valid") {
		t.Error("cluster ids")
	}
	mux := http.NewServeMux()
	mux.Handle("POST /v2/{cluster}", s.ReceiveV2())
	mux.Handle("POST /hook/{cluster}", s.ReceiveWebhook())
	if rec := post(t, mux, "/v2/default", tok, `[`+alertJSON("A")+`]`); rec.Code != 200 {
		t.Errorf("v2: %d %s", rec.Code, rec.Body)
	}
	if rec := post(t, mux, "/hook/default", tok, `{"version":"4","alerts":[`+alertJSON("B")+`]}`); rec.Code != 200 {
		t.Errorf("webhook: %d %s", rec.Code, rec.Body)
	}
	if rec := post(t, mux, "/hook/default", tok, `{`); rec.Code != 400 {
		t.Errorf("bad webhook body: %d", rec.Code)
	}
	if st, err := s.Status(context.Background(), "default", true); err != nil || st.Active != 2 {
		t.Errorf("status: %+v %v", st, err)
	}
	if s.Backend() == nil {
		t.Error("no backend")
	}
}

type badReader struct{}

func (badReader) Read([]byte) (int, error) { return 0, errors.New("connection reset") }

func TestUnreadableBodyIsCounted(t *testing.T) {
	s := newSvc(t, nil, newClock(), nil)
	tok := mkToken(t, s, "default", KindIngest)
	req := httptest.NewRequest(http.MethodPost, v2Path, io.NopCloser(badReader{}))
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "cannot read the body") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if st, _ := s.Status(context.Background(), "default", true); st.DroppedTotal[ReasonBadJSON] != 1 {
		t.Errorf("%+v", st)
	}
	// Nothing to count, nothing changes.
	s.Count("default", ReasonInvalid, 0, "ignored")
	if st, _ := s.Status(context.Background(), "default", true); st.LastError == "ignored" {
		t.Error("a count of zero was recorded")
	}
}

func TestAbortHandlerPanicIsNotSwallowed(t *testing.T) {
	s := newSvc(t, nil, newClock(), nil)
	h := s.recoverPanics(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	defer func() {
		if v := recover(); v != http.ErrAbortHandler {
			t.Fatalf("recovered %v", v)
		}
	}()
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
}

// logged is a logger that reports each message on a channel.
type logged struct {
	slog.Handler
	ch chan string
}

func newLogged() *logged { return &logged{Handler: slog.DiscardHandler, ch: make(chan string, 16)} }

func (l *logged) Enabled(context.Context, slog.Level) bool { return true }

func (l *logged) Handle(_ context.Context, r slog.Record) error {
	select {
	case l.ch <- r.Message:
	default:
	}
	return nil
}

func (l *logged) wait(t *testing.T, part string) {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case m := <-l.ch:
			if strings.Contains(m, part) {
				return
			}
		case <-timeout:
			t.Fatalf("%q was not logged", part)
		}
	}
}

func TestServeStopsWhileWaitingForTheAddress(t *testing.T) {
	hold, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Close()
	log := newLogged()
	s := newSvc(t, nil, newClock(), func(o *Options) { o.Logger = slog.New(log) })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); s.Serve(ctx, hold.Addr().String()) }()
	log.wait(t, "cannot listen yet")
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return")
	}
}

func TestBackgroundLoopReportsAFailingStore(t *testing.T) {
	b := newFaults()
	log := newLogged()
	s := newSvc(t, b, newClock(), func(o *Options) { o.Logger, o.SyncEvery = slog.New(log), time.Millisecond })
	b.loadErr = errDown
	s.Start(context.Background())
	log.wait(t, "sync failed")
	s.Close()
	log.wait(t, "final write failed")
}

func TestNewDefaultsTheClock(t *testing.T) {
	if s := New(Options{}); time.Since(s.now()) > time.Minute || s.Backend() == nil {
		t.Fatal("no clock or backend")
	}
	for key, want := range map[string]string{"cluster.prod.extalerts": "prod", "cluster..extalerts": "", "cluster.prod.amtokens": "", "other": ""} {
		if id, ok := clusterOfKey(key); ok != (want != "") || (ok && id != want) {
			t.Errorf("clusterOfKey(%q) = %q %v", key, id, ok)
		}
	}
}

func TestIngestCaps(t *testing.T) {
	s := newSvc(t, nil, newClock(), func(o *Options) { o.MaxActive = 1 })
	res := s.Ingest("default", []raw{alertRaw("A"), resolvedRaw("B"), resolvedRaw("C")})
	if res.Accepted != 2 || res.Dropped[ReasonCap] != 1 || !strings.Contains(res.Errors[0], "too many resolved") {
		t.Fatalf("resolved cap: %+v", res)
	}
	// A resolved alert that fires again counts against the active cap.
	res = s.Ingest("default", []raw{alertRaw("B")})
	if res.Accepted != 0 || res.Dropped[ReasonCap] != 1 || !strings.Contains(res.Errors[0], "1 active external alerts") {
		t.Fatalf("reactivation: %+v", res)
	}
	// Once A resolves, B may fire.
	if res = s.Ingest("default", []raw{resolvedRaw("A"), alertRaw("B")}); res.Accepted != 2 {
		t.Fatalf("after resolve: %+v", res)
	}
}

func TestIngestRefusesNewAlertsOverTheByteCap(t *testing.T) {
	s := newSvc(t, nil, newClock(), nil)
	var rs []raw
	for i := range 90 {
		r := alertRaw(fmt.Sprint("A", i))
		big := strings.Repeat("x", MaxAnnotationValue)
		r.Annotations = map[string]string{"a": big, "b": big, "c": big}
		rs = append(rs, r)
	}
	res := s.Ingest("default", rs)
	if res.Dropped[ReasonSize] == 0 || res.Accepted+res.Dropped[ReasonSize] != 90 || len(res.Errors) != min(5, res.Dropped[ReasonSize]) {
		t.Fatalf("%+v", res)
	}
	// One alert over the size of an alert is refused with its size.
	huge := rs[0]
	huge.Labels = map[string]string{"alertname": "H"}
	huge.Annotations = map[string]string{"a": rs[0].Annotations["a"], "b": rs[0].Annotations["a"], "c": rs[0].Annotations["a"], "d": rs[0].Annotations["a"]}
	if res = s.Ingest("default", []raw{huge}); res.Dropped[ReasonSize] != 1 || !strings.Contains(res.Errors[0], "alert is") {
		t.Fatalf("huge: %+v", res)
	}
}

func TestResendKeepsTheFirstStartAndRefreshesWhatIsPending(t *testing.T) {
	clk, b := newClock(), newFaults()
	s := newSvc(t, b, clk, nil)
	first := alertRaw("A")
	first.StartsAt, first.EndsAt = clk.now().Add(-time.Hour), clk.now().Add(time.Hour)
	s.Ingest("default", []raw{first})
	syncOK(t, s)

	changed := annotated("A", "new")
	changed.StartsAt, changed.EndsAt = clk.now(), first.EndsAt
	s.Ingest("default", []raw{changed})
	clk.add(time.Second)
	s.Ingest("default", []raw{changed}) // nothing new, but the pending write takes it
	syncOK(t, s)
	got := stored(t, b)["A"]
	if !got.StartsAt.Equal(first.StartsAt) || got.Annotations["summary"] != "new" || !got.UpdatedAt.Equal(clk.now()) {
		t.Fatalf("%+v", got)
	}
}

func TestEndedAlertsArePruned(t *testing.T) {
	clk := newClock()
	s := newSvc(t, nil, clk, nil)
	s.Ingest("default", []raw{resolvedRaw("A")})
	clk.add(ResolvedKeep + time.Minute)
	s.Ingest("default", []raw{alertRaw("B")})
	if c := s.clusters["default"]; len(c.view) != 1 || len(c.pending) != 1 {
		t.Fatalf("view %d pending %d", len(c.view), len(c.pending))
	}
}

func TestReplicasKeepTheNewestOfEachAlert(t *testing.T) {
	ctx := context.Background()
	clk, b := newClock(), newFaults()
	one, two := newSvc(t, b, clk, nil), newSvc(t, b, clk, nil)
	note := func(s *Service) string {
		t.Helper()
		as, err := s.Snapshot(ctx, "") // "" is the default cluster
		if err != nil || len(as) != 1 {
			t.Fatal(as, err)
		}
		return string(as[0].Annotations["summary"])
	}
	one.Ingest("default", []raw{annotated("A", "1")})
	// Not written yet, and newer than nothing in the store.
	two.Ingest("default", []raw{annotated("A", "0")})
	syncOK(t, two)
	clk.add(time.Second)
	one.Ingest("default", []raw{annotated("A", "2")})
	if got := note(one); got != "2" {
		t.Fatalf("pending newer than the store: %q", got)
	}
	// The other replica writes something newer: the pending one is dropped.
	clk.add(time.Second)
	two.Ingest("default", []raw{annotated("A", "3")})
	syncOK(t, two)
	if got := note(one); got != "3" || len(one.clusters["default"].pending) != 0 {
		t.Fatalf("store newer than pending: %q", got)
	}
	// A resend with nothing new is not written, but this replica holds it as newer.
	clk.add(time.Second)
	one.Ingest("default", []raw{annotated("A", "3")})
	note(one)
	if got := one.clusters["default"].view; len(got) != 1 {
		t.Fatal(got)
	}
	for _, e := range one.clusters["default"].view {
		if !e.UpdatedAt.Equal(clk.now()) || e.persistedEnd.IsZero() {
			t.Fatalf("local copy lost: %+v", e)
		}
	}
	// An alert stored long ago and ended is not taken back.
	clk.add(time.Hour)
	if as, err := one.Snapshot(ctx, "default"); err != nil || len(as) != 0 {
		t.Fatal(as, err)
	}
}

func TestSnapshotErrors(t *testing.T) {
	b := newFaults()
	s := newSvc(t, b, newClock(), nil)
	put(t, b, extKey("default"), []byte("not gzip"))
	if _, err := s.Snapshot(context.Background(), "default"); err == nil {
		t.Error("garbage was read")
	}
	b.loadErr = errDown
	if _, err := s.Snapshot(context.Background(), "default"); !errors.Is(err, errDown) {
		t.Errorf("load: %v", err)
	}
}

func TestDecodeAlertsSkipsWhatIsNotAnAlert(t *testing.T) {
	e := &entry{Labels: map[string]string{"alertname": "A"}}
	val, err := encodeAlerts(nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := decodeAlerts(val); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	gz := func(s string) []byte { return gzipBytes(t, s) }
	got, err := decodeAlerts(gz(`{"v":1,"alerts":[null,{"l":{}},{"l":{"alertname":"A"}}]}`))
	if err != nil || len(got) != 1 || got[e.fingerprint()] == nil {
		t.Fatal(got, err)
	}
	if _, err := decodeAlerts(gz(`nope`)); err == nil {
		t.Error("bad json accepted")
	}
}

func TestSyncReplacesAnUnreadableValueAndDropsOldAlerts(t *testing.T) {
	clk, b := newClock(), newFaults()
	s := newSvc(t, b, clk, nil)
	put(t, b, extKey("default"), []byte("not gzip"))
	s.Ingest("default", []raw{alertRaw("A")})
	syncOK(t, s)
	if got := stored(t, b); len(got) != 1 || got["A"] == nil {
		t.Fatal(got)
	}
	// A was stored; a day later only the new alert is kept.
	clk.add(24 * time.Hour)
	s.Ingest("default", []raw{alertRaw("B")})
	syncOK(t, s)
	if got := stored(t, b); len(got) != 1 || got["B"] == nil {
		t.Fatal(got)
	}
	// Nothing pending: nothing is written.
	saves := b.saves
	if err := s.flushCluster(context.Background(), "default"); err != nil || b.saves != saves {
		t.Fatal(err, b.saves-saves)
	}
}

func TestSyncWriteFailures(t *testing.T) {
	ctx := context.Background()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	cases := []struct {
		name string
		set  func(*faultBackend)
		ctx  context.Context
		want error
	}{
		{"save fails", func(f *faultBackend) { f.saveErr = errDown }, ctx, errDown},
		{"load fails", func(f *faultBackend) { f.loadErr = errDown }, ctx, errDown},
		{"always conflicting", func(f *faultBackend) { f.conflicts = 100 }, ctx, store.ErrConflict},
		{"cancelled while retrying", func(f *faultBackend) { f.conflicts = 100 }, cancelled, context.Canceled},
	}
	for _, c := range cases {
		b := newFaults()
		s := newSvc(t, b, newClock(), nil)
		s.Ingest("default", []raw{alertRaw("A")})
		c.set(b)
		if err := s.flushCluster(c.ctx, "default"); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
		if len(s.clusters["default"].pending) != 1 {
			t.Errorf("%s: the pending alert was lost", c.name)
		}
	}
}

func TestSyncReportsATimeItCannotStore(t *testing.T) {
	s := newSvc(t, nil, newClock(), nil)
	r := alertRaw("A")
	r.EndsAt = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	s.Ingest("default", []raw{r})
	if err := s.Sync(context.Background()); err == nil {
		t.Fatal("no error")
	}
	if st, _ := s.Status(context.Background(), "default", true); !strings.Contains(st.LastError, "cannot write the external alerts") {
		t.Errorf("%q", st.LastError)
	}
}

// noisyAlerts is a stored value of alerts that does not compress below the cap.
func noisyAlerts(t *testing.T, ends time.Time) []byte {
	t.Helper()
	val := storedAlerts{V: 1}
	for i := range 250 {
		buf := make([]byte, 3000)
		if _, err := rand.Read(buf); err != nil {
			t.Fatal(err)
		}
		val.Alerts = append(val.Alerts, &entry{
			Labels:      map[string]string{"alertname": fmt.Sprint("N", i)},
			Annotations: map[string]string{"a": base64.StdEncoding.EncodeToString(buf)},
			StartsAt:    ends.Add(-time.Hour), EndsAt: ends, UpdatedAt: ends.Add(-time.Hour),
		})
	}
	out, err := json.Marshal(val)
	if err != nil {
		t.Fatal(err)
	}
	return gzipBytes(t, string(out))
}

func TestSyncOverTheStoredSize(t *testing.T) {
	clk := newClock()
	for _, c := range []struct {
		name string
		ends time.Duration
		ok   bool
	}{
		{"resolved ones make room", -time.Minute, true},
		{"active ones do not fit", time.Hour, false},
	} {
		b := newFaults()
		s := newSvc(t, b, clk, nil)
		val := noisyAlerts(t, clk.now().Add(c.ends))
		if len(val) <= maxStoredBytes {
			t.Fatalf("the fixture is only %d bytes", len(val))
		}
		put(t, b, extKey("default"), val)
		s.Ingest("default", []raw{alertRaw("A")})
		err := s.Sync(context.Background())
		switch {
		case c.ok && (err != nil || len(stored(t, b)) != 1):
			t.Errorf("%s: %v, %d stored", c.name, err, len(stored(t, b)))
		case !c.ok && (err == nil || !strings.Contains(err.Error(), "bytes compressed")):
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestPollNoticesARemovedValueAndAFailingStore(t *testing.T) {
	b := newFaults()
	s := newSvc(t, b, newClock(), nil)
	s.Ingest("default", []raw{alertRaw("A")})
	syncOK(t, s)
	drain(s.Changed())
	put(t, b, extKey("default"), nil)
	syncOK(t, s)
	if n := drain(s.Changed()); n != 1 || len(s.clusters["default"].view) != 0 {
		t.Fatalf("changes %d, view %v", n, s.clusters["default"].view)
	}
	b.loadErr = errDown
	if err := s.Sync(context.Background()); !errors.Is(err, errDown) {
		t.Fatal(err)
	}
}

func TestIdleBucketsAreDropped(t *testing.T) {
	clk := newClock()
	s := newSvc(t, nil, clk, nil)
	s.Allow("t")
	syncOK(t, s)
	if len(s.buckets) != 1 {
		t.Fatal("dropped a fresh bucket")
	}
	clk.add(11 * time.Minute)
	syncOK(t, s)
	if len(s.buckets) != 0 {
		t.Fatal("kept an idle bucket")
	}
}

func TestTokenStoreFailures(t *testing.T) {
	ctx := context.Background()
	b := newFaults()
	clk := newClock()
	s := newSvc(t, b, clk, nil)
	tok := mkToken(t, s, "default", KindIngest)
	if _, ok := s.authenticate(ctx, "default", tok); !ok {
		t.Fatal("token refused")
	}

	// One conflict is retried.
	b.conflicts = 1
	if _, _, err := s.CreateToken(ctx, "default", KindRead, "two", "admin"); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		conflicts int
		saveErr   error
		want      error
	}{"conflicts": {100, nil, store.ErrConflict}, "save": {0, errDown, errDown}} {
		b.conflicts, b.saveErr = c.conflicts, c.saveErr
		if _, _, err := s.CreateToken(ctx, "default", KindRead, "x", "admin"); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	b.conflicts, b.saveErr = 100, nil
	if err := s.RevokeToken(cancelled, "default", "none"); !errors.Is(err, ErrTokenUnknown) {
		t.Errorf("unknown: %v", err)
	}
	if _, _, err := s.CreateToken(cancelled, "default", KindRead, "x", "admin"); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	b.conflicts = 0

	// A failed write of the last use is tried again.
	b.saveErr = errDown
	if err := s.Sync(ctx); !errors.Is(err, errDown) || !s.usedDirty {
		t.Fatalf("last use: %v, dirty %v", err, s.usedDirty)
	}
	b.saveErr = nil
	syncOK(t, s)
	if list, _ := s.Tokens(ctx, "default"); list[0].LastUsed.IsZero() {
		t.Error("last use not written")
	}

	// While the store is down, the tokens read before keep working.
	clk.add(DefaultTokenTTL + time.Second)
	b.loadErr = errDown
	if _, ok := s.authenticate(ctx, "default", tok); !ok {
		t.Error("cached token refused")
	}
	if _, err := s.Tokens(ctx, "default"); !errors.Is(err, errDown) {
		t.Errorf("tokens: %v", err)
	}
	if _, err := s.Status(ctx, "default", true); !errors.Is(err, errDown) {
		t.Errorf("status: %v", err)
	}
	if err := s.RevokeToken(ctx, "default", "none"); !errors.Is(err, errDown) {
		t.Errorf("revoke: %v", err)
	}
	b.loadErr = nil

	// An unreadable list of tokens is no tokens.
	put(t, b, tokenKey("default"), []byte("nope"))
	if list, err := s.Tokens(ctx, "default"); err != nil || len(list) != 0 {
		t.Errorf("%v %v", list, err)
	}
}

func TestCreateTokenReportsATimeItCannotStore(t *testing.T) {
	s := New(Options{Now: func() time.Time { return time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC) }})
	if _, secret, err := s.CreateToken(context.Background(), "default", KindIngest, "x", "admin"); err == nil || secret != "" {
		t.Fatalf("%q %v", secret, err)
	}
}

func gzipBytes(t *testing.T, s string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	if _, err := w.Write([]byte(s)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestClipKeepsWholeCharacters(t *testing.T) {
	for _, c := range []struct {
		in   string
		n    int
		want string
	}{{"aé", 2, "a"}, {"é", 1, ""}, {"ab", 5, "ab"}} {
		if got := clip(c.in, c.n); got != c.want {
			t.Errorf("clip(%q, %d) = %q", c.in, c.n, got)
		}
	}
}

func TestStatusCountsResolvedApart(t *testing.T) {
	s := newSvc(t, nil, newClock(), nil)
	s.Ingest("default", []raw{alertRaw("A"), resolvedRaw("B")})
	st, err := s.Status(context.Background(), "default", false)
	if err != nil || st.Active != 1 || st.Resolved != 1 || st.ReceivedPerMinute != 2 || st.Tokens == nil || st.Enabled {
		t.Fatalf("%+v %v", st, err)
	}
}
