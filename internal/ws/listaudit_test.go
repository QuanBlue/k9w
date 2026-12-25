package ws

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

type listEnd struct {
	ns  string
	err error
}

func listedSub(t *testing.T, id string) (*Sub, chan listEnd) {
	s, _ := newSub(t, id)
	ch := make(chan listEnd, 4)
	s.Listed = func(ns string, err error) { ch <- listEnd{ns, err} }
	return s, ch
}

func waitEnd(t *testing.T, ch chan listEnd) listEnd {
	t.Helper()
	select {
	case e := <-ch:
		return e
	case <-time.After(hangGuard):
		t.Fatal("Listed was not called")
		return listEnd{}
	}
}

// Each subscriber hears once how the list went: the first, one that joins the
// open watch, and one whose list the cluster refuses.
func TestSubListed(t *testing.T) {
	src := newFakeSource([]kube.Row{})
	h := testHub(src)
	defer h.Close()
	id := kube.Identity{Username: "ann"}
	a, first := listedSub(t, "1")
	if err := h.Subscribe(id, pods, "team-a", a); err != nil {
		t.Fatal(err)
	}
	if e := waitEnd(t, first); e.err != nil || e.ns != "team-a" {
		t.Fatalf("%+v", e)
	}
	b, second := listedSub(t, "2")
	if err := h.Subscribe(id, pods, "team-a", b); err != nil {
		t.Fatal(err)
	}
	if e := waitEnd(t, second); e.err != nil {
		t.Fatalf("%+v", e)
	}
	// A new snapshot is not a new read.
	stream(t, src).ev <- &kube.StatusError{Code: http.StatusGone, Reason: "Expired"}
	stream(t, src)
	time.Sleep(50 * time.Millisecond)
	if len(first)+len(second) != 0 {
		t.Fatal("told twice")
	}

	src2 := newFakeSource()
	src2.listErr = &kube.StatusError{Code: http.StatusForbidden, Reason: "Forbidden", Message: "no"}
	h2 := testHub(src2)
	defer h2.Close()
	c, refused := listedSub(t, "3")
	if err := h2.Subscribe(id, pods, "", c); err != nil {
		t.Fatal(err)
	}
	if e := waitEnd(t, refused); !forbidden(e.err) || e.ns != "" {
		t.Fatalf("%+v", e)
	}
}

func TestAuditList(t *testing.T) {
	aud := &recAuditor{}
	c := &conn{h: &Handler{Auditor: aud}, id: kube.Identity{Username: "ann", Cluster: "prod"}}
	c.auditList(pods, "team-a", nil)
	c.auditList(pods, "", &kube.StatusError{Code: http.StatusForbidden})
	c.auditList(pods, "", errors.New("down")) // neither read nor refused
	ev := aud.events()
	if len(ev) != 2 || ev[0].Outcome != "started" || ev[0].Namespace != "team-a" || ev[1].Outcome != "denied: rbac" ||
		ev[1].Action != "list" || ev[1].Resource != "v1/pods" || ev[1].Cluster != "prod" || ev[1].User != "ann" {
		t.Fatalf("%+v", ev)
	}
}
