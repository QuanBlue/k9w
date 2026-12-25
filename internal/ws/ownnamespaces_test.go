package ws

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

// nsSource refuses the list of namespaces and answers single ones from a map
// of name to resourceVersion; names in deny are refused.
type nsSource struct {
	*fakeSource
	nmu  sync.Mutex
	have map[string]string
	deny map[string]bool
	fail error
}

func (s *nsSource) NamespaceTable(_ context.Context, name string) (*kube.Table, error) {
	s.nmu.Lock()
	defer s.nmu.Unlock()
	if s.fail != nil {
		return nil, s.fail
	}
	if s.deny[name] {
		return nil, &kube.StatusError{Code: http.StatusForbidden, Message: "no " + name}
	}
	rv, ok := s.have[name]
	if !ok {
		return nil, &kube.StatusError{Code: http.StatusNotFound}
	}
	r := kube.Row{Cells: []json.RawMessage{json.RawMessage(`"` + name + `"`)}}
	r.Object.Metadata = kube.ObjectMeta{UID: "u-" + name, Name: name, ResourceVersion: rv}
	return &kube.Table{Kind: "Table", Columns: []kube.Column{{Name: "Name"}}, Rows: []kube.Row{r}}, nil
}

func (s *nsSource) set(f func()) {
	s.nmu.Lock()
	defer s.nmu.Unlock()
	f()
}

var errListRefused = &kube.StatusError{Code: http.StatusForbidden, Message: "list refused"}

func newNSSource(names ...string) *nsSource {
	f := newFakeSource()
	f.listErr = errListRefused
	s := &nsSource{fakeSource: f, have: map[string]string{}, deny: map[string]bool{}}
	for _, n := range names {
		s.have[n] = "1"
	}
	return s
}

func nsViewer(names ...string) kube.Identity {
	id := kube.Identity{Username: "ann"}
	for _, n := range names {
		id.Groups = append(id.Groups, kube.NSGroup(n, "viewer"))
	}
	return id
}

func rowNames(rows []kube.Row) []string {
	var out []string
	for _, r := range rows {
		out = append(out, r.Meta().Name)
	}
	slices.Sort(out)
	return out
}

func wrapNS(t *testing.T, s Source, id kube.Identity) *ownNamespaces {
	t.Helper()
	o, ok := withOwnNamespaces(s, id, kube.NamespacesGVR, kube.Selectors{}).(*ownNamespaces)
	if !ok {
		t.Fatal("the source is not wrapped")
	}
	o.every = time.Millisecond
	return o
}

func TestOwnNamespacesListsOnlyTheGrantedOnes(t *testing.T) {
	s := newNSSource("team-a", "team-b", "secret")
	o := wrapNS(t, s, nsViewer("team-b", "team-a", "team-a", "gone"))
	tb, err := o.ListTable(t.Context(), kube.NamespacesGVR, "", kube.Selectors{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := rowNames(tb.Rows); !slices.Equal(got, []string{"team-a", "team-b"}) {
		t.Errorf("rows %v", got)
	}
	// A namespace the cluster refuses is left out.
	s.set(func() { s.deny["team-a"] = true })
	if tb, err = o.ListTable(t.Context(), kube.NamespacesGVR, "", kube.Selectors{}, ""); err != nil || !slices.Equal(rowNames(tb.Rows), []string{"team-b"}) {
		t.Errorf("rows %v, err %v", tb, err)
	}
	// All refused: the refusal of the list.
	s.set(func() { s.deny["team-b"] = true })
	if _, err = o.ListTable(t.Context(), kube.NamespacesGVR, "", kube.Selectors{}, ""); !errors.Is(err, errListRefused) {
		t.Errorf("err %v, want the refusal of the list", err)
	}
	// All gone: an empty table.
	s.set(func() { s.deny, s.have = nil, nil })
	if tb, err = o.ListTable(t.Context(), kube.NamespacesGVR, "", kube.Selectors{}, ""); err != nil || len(tb.Rows) != 0 || len(tb.Columns) == 0 {
		t.Errorf("table %+v, err %v", tb, err)
	}
	// Anything else is an outage, not an empty table.
	down := errors.New("down")
	s.set(func() { s.fail = down })
	if _, err = o.ListTable(t.Context(), kube.NamespacesGVR, "", kube.Selectors{}, ""); !errors.Is(err, down) {
		t.Errorf("err %v, want down", err)
	}
}

func TestOwnNamespacesUsesTheClusterListWhenAllowed(t *testing.T) {
	s := newNSSource("team-a")
	s.listErr = nil
	o := wrapNS(t, s, nsViewer("team-a"))
	if _, err := o.ListTable(t.Context(), kube.NamespacesGVR, "", kube.Selectors{}, ""); err != nil {
		t.Fatal(err)
	}
	st, err := o.WatchTable(t.Context(), kube.NamespacesGVR, "", kube.Selectors{}, "1")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := st.(*fakeStream); !ok || o.own.Load() {
		t.Errorf("stream %T, own %v; want the cluster's watch", st, o.own.Load())
	}
}

func TestOwnNamespacesWrapsNothingElse(t *testing.T) {
	s := newNSSource("team-a")
	id := nsViewer("team-a")
	for name, got := range map[string]Source{
		"other resource":    withOwnNamespaces(s, id, kube.GVR{Version: "v1", Resource: "pods"}, kube.Selectors{}),
		"selector":          withOwnNamespaces(s, id, kube.NamespacesGVR, kube.Selectors{Label: "a=b"}),
		"no namespace role": withOwnNamespaces(s, kube.Identity{Username: "bob", Groups: []string{"k9w:viewer"}}, kube.NamespacesGVR, kube.Selectors{}),
		"no single read":    withOwnNamespaces(s.fakeSource, id, kube.NamespacesGVR, kube.Selectors{}),
	} {
		if _, ok := got.(*ownNamespaces); ok {
			t.Errorf("%s: wrapped", name)
		}
	}
}

func TestOwnNamespacesStreamGivesChanges(t *testing.T) {
	s := newNSSource("team-a", "team-b")
	o := wrapNS(t, s, nsViewer("team-a", "team-b", "team-c"))
	if _, err := o.ListTable(t.Context(), kube.NamespacesGVR, "", kube.Selectors{}, ""); err != nil {
		t.Fatal(err)
	}
	st, err := o.WatchTable(t.Context(), kube.NamespacesGVR, "", kube.Selectors{}, "")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s.set(func() { delete(s.have, "team-a"); s.have["team-b"] = "2"; s.have["team-c"] = "1" })
	for _, want := range []struct {
		typ  kube.EventType
		name string
	}{{kube.Deleted, "team-a"}, {kube.Added, "team-c"}, {kube.Modified, "team-b"}} {
		ev, err := st.Next()
		if err != nil {
			t.Fatal(err)
		}
		if ev.Type != want.typ || !slices.Equal(rowNames(ev.Rows), []string{want.name}) {
			t.Errorf("event %s %v, want %v", ev.Type, rowNames(ev.Rows), want)
		}
	}
	down := errors.New("down")
	s.set(func() { s.fail = down })
	if _, err := st.Next(); !errors.Is(err, down) || !retryable(err) {
		t.Errorf("err %v, want a retryable outage", err)
	}
	s.set(func() { s.fail = errListRefused })
	if _, err := st.Next(); !errors.Is(err, errListRefused) || retryable(err) {
		t.Errorf("err %v, want the refusal", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	st, _ = o.WatchTable(ctx, kube.NamespacesGVR, "", kube.Selectors{}, "")
	if _, err := st.Next(); !errors.Is(err, context.Canceled) {
		t.Errorf("err %v, want canceled", err)
	}
}

// The periodic access re-check asks for a read of the namespaces, not for the
// list the cluster refuses: the table would close after a minute otherwise.
func TestOwnNamespacesAccessNeed(t *testing.T) {
	s := newNSSource("team-a", "team-b")
	h := NewHub(func(kube.Identity) (Source, error) { return s, nil }, HubOptions{Tick: time.Millisecond})
	defer h.Close()
	listed := make(chan error, 1)
	sub := &Sub{ID: "1", Send: func([]byte) {}, Listed: func(_ string, err error) { listed <- err }}
	if err := h.Subscribe(nsViewer("team-a", "team-b"), kube.NamespacesGVR, "", sub); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-listed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no list")
	}
	_, n, ok := h.watchOf(sub)
	if !ok || !n.anyOf || len(n.of) != 2 || n.of[0] != (kube.Access{Verb: "get", Version: "v1", Resource: "namespaces", Namespace: "team-a", Name: "team-a"}) {
		t.Errorf("need %+v, ok %v", n, ok)
	}
}
