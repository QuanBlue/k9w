package ws

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/volstats"
)

// fakeVolumes is a VolumeStats whose figures the test sets.
type fakeVolumes struct {
	mu       sync.Mutex
	snap     map[string]volstats.Usage
	changed  chan struct{}
	acquired int
	released int
}

func newFakeVolumes() *fakeVolumes { return &fakeVolumes{changed: make(chan struct{})} }

func (f *fakeVolumes) Acquire() func() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.acquired++
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.released++
	}
}

func (f *fakeVolumes) Snapshot() (map[string]volstats.Usage, <-chan struct{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snap, f.changed
}

func (f *fakeVolumes) set(m map[string]volstats.Usage) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snap = m
	close(f.changed)
	f.changed = make(chan struct{})
}

func (f *fakeVolumes) counts() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.acquired, f.released
}

var (
	pvcGVR = kube.GVR{Version: "v1", Resource: "persistentvolumeclaims"}
	pvGVR  = kube.GVR{Version: "v1", Resource: "persistentvolumes"}

	pvcTableCols = []kube.Column{
		{Name: "Name", Type: "string"}, {Name: "Status", Type: "string"}, {Name: "Volume", Type: "string"},
		{Name: "Capacity", Type: "string"}, {Name: "Access Modes", Type: "string"}, {Name: "StorageClass", Type: "string"},
		{Name: "Age", Type: "string"},
	}
	pvTableCols = []kube.Column{
		{Name: "Name", Type: "string"}, {Name: "Capacity", Type: "string"}, {Name: "Access Modes", Type: "string"},
		{Name: "Reclaim Policy", Type: "string"}, {Name: "Status", Type: "string"}, {Name: "Claim", Type: "string"},
		{Name: "StorageClass", Type: "string"}, {Name: "Age", Type: "string"},
	}
)

func cellRow(uid, ns, name string, cells ...string) kube.Row {
	var r kube.Row
	for _, c := range cells {
		b, _ := json.Marshal(c)
		r.Cells = append(r.Cells, b)
	}
	r.Object.Metadata = kube.ObjectMeta{UID: uid, Name: name, Namespace: ns, ResourceVersion: "1"}
	return r
}

func pvcRow(uid, ns, name string) kube.Row {
	return cellRow(uid, ns, name, name, "Bound", "pv-"+name, "1Gi", "RWO", "std", "5m")
}

func pvRow(uid, name, claim string) kube.Row {
	return cellRow(uid, "", name, name, "1Gi", "RWO", "Delete", "Bound", claim, "std", "5m")
}

func volumeHub(src Source, vs VolumeStats) *Hub {
	return NewHub(func(kube.Identity) (Source, error) { return src, nil }, HubOptions{
		Linger: 150 * time.Millisecond, Tick: 20 * time.Millisecond, RetryBase: 10 * time.Millisecond, MaxRetries: 2,
		Volumes: vs,
	})
}

func TestVolumeLayoutPlacesUsedAfterCapacity(t *testing.T) {
	if got := colNames(newLayout(extPVCs, pvcTableCols)); got != "Name Status Volume Capacity USED %USED Access Modes StorageClass Age" {
		t.Errorf("pvc columns: %s", got)
	}
	l := newLayout(extPVs, pvTableCols)
	if got := colNames(l); got != "Name Capacity USED %USED Access Modes Reclaim Policy Status Claim StorageClass Age" {
		t.Errorf("pv columns: %s", got)
	}
	for _, c := range l.cols {
		if c.Name == "USED" && c.Type != "bytes" || c.Name == "%USED" && c.Type != "integer" {
			t.Errorf("column %+v", c)
		}
	}
	// Without a Capacity column the two go last.
	if got := colNames(newLayout(extPVCs, []kube.Column{{Name: "Name"}})); got != "Name USED %USED" {
		t.Errorf("no capacity: %s", got)
	}
}

func TestVolumeRowsPVCAndPV(t *testing.T) {
	// The PVC and PV share one hub and one source each.
	pvcSrc := newFakeSource([]kube.Row{pvcRow("c1", "app", "data"), pvcRow("c2", "app", "scratch")})
	pvcSrc.cols = pvcTableCols
	vs := newFakeVolumes()
	h := volumeHub(pvcSrc, vs)
	defer h.Close()
	s, r := newSub(t, "1")
	if err := h.Subscribe(kube.DevIdentity(), pvcGVR, "", s); err != nil {
		t.Fatal(err)
	}
	if f := r.next(t); f.T != "cols" || len(f.Cols) != 9 || !strings.Contains(string(f.Cols[4]), `"name":"USED","priority":0,"type":"bytes"`) {
		t.Fatalf("cols %+v", f)
	}
	f := r.next(t)
	if f.T != "rows" || len(f.Rows) != 2 || cellAt(t, f.Rows[0], 4) != `"n/a"` || cellAt(t, f.Rows[0], 5) != `"n/a"` {
		t.Fatalf("rows %+v", f)
	}
	vs.set(map[string]volstats.Usage{"app/data": {Used: 300 << 20, Capacity: 1 << 30}, "other/scratch": {Used: 1, Capacity: 2}})
	f = r.next(t)
	if f.T != "diff" || len(f.Upd) != 1 || f.Upd[0].Name != "data" {
		t.Fatalf("diff %+v", f)
	}
	if cellAt(t, f.Upd[0], 4) != "314572800" || cellAt(t, f.Upd[0], 5) != "29" {
		t.Fatalf("cells %s %s", f.Upd[0].Cells[4], f.Upd[0].Cells[5])
	}
	// Unchanged figures send nothing; a failed poll (nil) turns the cells back to n/a.
	r.none(t, 150*time.Millisecond)
	vs.set(nil)
	f = r.next(t)
	if f.T != "diff" || len(f.Upd) != 1 || cellAt(t, f.Upd[0], 4) != `"n/a"` {
		t.Fatalf("diff %+v", f)
	}

	// Persistent volumes: figures come from the claim in the Claim column.
	pvSrc := newFakeSource([]kube.Row{pvRow("v1", "pv-data", "app/data"), pvRow("v2", "pv-free", ""), pvRow("v3", "pv-team", "team/db")})
	pvSrc.cols = pvTableCols
	h2 := volumeHub(pvSrc, vs)
	defer h2.Close()
	s2, r2 := newSub(t, "2")
	if err := h2.Subscribe(kube.DevIdentity(), pvGVR, "", s2); err != nil {
		t.Fatal(err)
	}
	r2.next(t)
	r2.next(t)
	vs.set(map[string]volstats.Usage{"app/data": {Used: 1 << 29, Capacity: 1 << 30}, "team/db": {Used: 10, Capacity: 100}})
	f = r2.next(t)
	if f.T != "diff" || len(f.Upd) != 2 {
		t.Fatalf("diff %+v", f)
	}
	got := map[string]string{}
	for _, u := range f.Upd {
		got[u.Name] = cellAt(t, u, 2) + " " + cellAt(t, u, 3)
	}
	if got["pv-data"] != "536870912 50" || got["pv-team"] != "10 10" {
		t.Fatalf("%v", got)
	}
}

// USED on the persistentvolumes table comes from the operator's token and is the
// claim's figure, which the viewer may not be allowed to read: only k9w:super-admin gets
// it. Everyone else gets the server's plain table and starts no poll.
func TestVolumeUsedOnPVsIsForAdmins(t *testing.T) {
	src := newFakeSource([]kube.Row{pvRow("v1", "pv-a", "app/data")})
	src.cols = pvTableCols
	vs := newFakeVolumes()
	vs.snap = map[string]volstats.Usage{"app/data": {Used: 5, Capacity: 10}}
	h := volumeHub(src, vs)
	defer h.Close()
	s, r := newSub(t, "1")
	if err := h.Subscribe(kube.Identity{Username: "eve", Groups: []string{"k9w:editor"}}, pvGVR, "", s); err != nil {
		t.Fatal(err)
	}
	if f := r.next(t); f.T != "cols" || len(f.Cols) != 8 || strings.Contains(string(f.Cols[2]), "USED") {
		t.Fatalf("a non-admin got the extended table: %+v", f)
	}
	r.next(t)
	r.none(t, 200*time.Millisecond)
	if a, _ := vs.counts(); a != 0 {
		t.Fatal("a non-admin's table started the poll")
	}
	// The claims table is the viewer's own list, so it keeps USED.
	pvcSrc := newFakeSource([]kube.Row{pvcRow("c1", "app", "data")})
	pvcSrc.cols = pvcTableCols
	h2 := volumeHub(pvcSrc, vs)
	defer h2.Close()
	s2, r2 := newSub(t, "2")
	if err := h2.Subscribe(kube.Identity{Username: "eve", Groups: []string{"k9w:editor"}}, pvcGVR, "", s2); err != nil {
		t.Fatal(err)
	}
	if f := r2.next(t); f.T != "cols" || len(f.Cols) != 9 {
		t.Fatalf("pvc cols %+v", f)
	}
	// An admin gets the figures.
	s3, r3 := newSub(t, "3")
	if err := h.Subscribe(kube.Identity{Username: "root", Groups: []string{"k9w:super-admin"}}, pvGVR, "", s3); err != nil {
		t.Fatal(err)
	}
	if f := r3.next(t); f.T != "cols" || len(f.Cols) != 10 {
		t.Fatalf("admin cols %+v", f)
	}
}

// A volume whose claim is in a namespace the identity must not see shows n/a: the
// figures would tell it how full a protected namespace's volume is.
func TestVolumeHiddenClaimShowsNA(t *testing.T) {
	src := newFakeSource([]kube.Row{pvRow("v1", "pv-a", "app/data"), pvRow("v2", "pv-k", "k9w/users")})
	src.cols = pvTableCols
	vs := newFakeVolumes()
	vs.snap = map[string]volstats.Usage{"app/data": {Used: 5, Capacity: 10}, "k9w/users": {Used: 7, Capacity: 10}}
	h := volumeHub(src, vs)
	h.SetHidden(func(id kube.Identity, _ kube.GVR) func(ns, name string) bool {
		if id.Username == "root" {
			return nil
		}
		return func(ns, _ string) bool { return ns == "k9w" }
	})
	defer h.Close()
	s, r := newSub(t, "1")
	// Only admins get the figures at all; the hidden claim is a second line of defence.
	if err := h.Subscribe(kube.Identity{Username: "eve", Groups: []string{"k9w:super-admin"}}, pvGVR, "", s); err != nil {
		t.Fatal(err)
	}
	r.next(t)
	r.next(t)
	f := r.next(t)
	if f.T != "diff" || len(f.Upd) != 1 || f.Upd[0].Name != "pv-a" {
		t.Fatalf("diff %+v", f)
	}
	r.none(t, 150*time.Millisecond) // pv-k never gets figures

	// An admin sees both.
	s2, r2 := newSub(t, "2")
	if err := h.Subscribe(kube.Identity{Username: "root", Groups: []string{"k9w:super-admin"}}, pvGVR, "", s2); err != nil {
		t.Fatal(err)
	}
	r2.next(t)
	r2.next(t)
	f = r2.next(t)
	if f.T != "diff" || len(f.Upd) != 2 {
		t.Fatalf("admin diff %+v", f)
	}
}

func TestVolumePollFollowsSubscribers(t *testing.T) {
	src := newFakeSource([]kube.Row{pvcRow("c1", "app", "data")})
	src.cols = pvcTableCols
	vs := newFakeVolumes()
	h := volumeHub(src, vs)
	defer h.Close()
	s, r := newSub(t, "1")
	if err := h.Subscribe(kube.DevIdentity(), pvcGVR, "", s); err != nil {
		t.Fatal(err)
	}
	r.next(t)
	r.next(t)
	deadline := time.Now().Add(3 * time.Second)
	for {
		if a, _ := vs.counts(); a == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the poll was never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.Unsubscribe(s)
	for {
		if a, rel := vs.counts(); a == 1 && rel == 1 {
			return
		}
		if time.Now().After(deadline.Add(3 * time.Second)) {
			a, rel := vs.counts()
			t.Fatalf("acquired %d released %d: the poll kept running without subscribers", a, rel)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Another cluster than the primary one has no kubelet figures; the columns stay.
func TestVolumeRemoteClusterShowsNA(t *testing.T) {
	src := newFakeSource([]kube.Row{pvcRow("c1", "app", "data")})
	src.cols = pvcTableCols
	vs := newFakeVolumes()
	vs.snap = map[string]volstats.Usage{"app/data": {Used: 1, Capacity: 2}}
	h := volumeHub(src, vs)
	defer h.Close()
	s, r := newSub(t, "1")
	if err := h.Subscribe(kube.Identity{Username: "u", Cluster: "prod"}, pvcGVR, "", s); err != nil {
		t.Fatal(err)
	}
	if f := r.next(t); f.T != "cols" || len(f.Cols) != 9 {
		t.Fatalf("cols %+v", f)
	}
	if f := r.next(t); cellAt(t, f.Rows[0], 4) != `"n/a"` {
		t.Fatalf("rows %+v", f)
	}
	r.none(t, 300*time.Millisecond)
	if a, _ := vs.counts(); a != 0 {
		t.Fatalf("a remote cluster's table started the poll")
	}
}

// With the feature off the tables are the server's, untouched.
func TestVolumeDisabledLeavesTablesAlone(t *testing.T) {
	src := newFakeSource([]kube.Row{pvcRow("c1", "app", "data")})
	src.cols = pvcTableCols
	h := volumeHub(src, nil)
	defer h.Close()
	s, r := newSub(t, "1")
	if err := h.Subscribe(kube.DevIdentity(), pvcGVR, "", s); err != nil {
		t.Fatal(err)
	}
	f := r.next(t)
	if f.T != "cols" || len(f.Cols) != 7 || strings.Contains(string(f.Cols[3]), "USED") {
		t.Fatalf("cols %+v", f)
	}
	if h.extKind(pvGVR, src, kube.DevIdentity()) != extNone || h.extKind(pvcGVR, src, kube.DevIdentity()) != extNone {
		t.Fatal("volume tables are extended while the feature is off")
	}
}
