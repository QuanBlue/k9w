package ws

// The Namespaces table of an account whose roles are all in namespaces. The
// cluster refuses it the list of namespaces, but lets it read each namespace it
// has a role in, so its table is those, read one by one as the user and read
// again every few seconds in place of a watch. Nothing is shown that the
// cluster does not answer for that user.

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

const (
	// ownNamespacesEvery is the time between two reads.
	ownNamespacesEvery = 10 * time.Second
	// ownNamespacesParallel is how many namespaces are read at a time.
	ownNamespacesParallel = 8
)

// NamespaceReader is implemented by sources that can read one namespace.
type NamespaceReader interface {
	NamespaceTable(ctx context.Context, name string) (*kube.Table, error)
}

func (s clientSource) NamespaceTable(ctx context.Context, name string) (*kube.Table, error) {
	return s.c.NamespaceTable(ctx, name)
}

// ownNamespaces is the Source of one Namespaces watch. It lists as usual and
// falls back to the account's own namespaces when the cluster refuses.
type ownNamespaces struct {
	Source
	one   NamespaceReader
	names []string
	every time.Duration
	// own: the rows are the account's own namespaces. Read by the access re-check.
	own atomic.Bool
	// last is what the table holds, by UID. Only the fetch goroutine uses it.
	last map[string]kube.Row
}

// withOwnNamespaces wraps src for the Namespaces table of id, or returns src
// when id has no role in a namespace. A selector is left to the cluster: single
// reads cannot apply it.
func withOwnNamespaces(src Source, id kube.Identity, gvr kube.GVR, sel kube.Selectors) Source {
	one, ok := src.(NamespaceReader)
	if !ok || gvr != kube.NamespacesGVR || sel != (kube.Selectors{}) {
		return src
	}
	names := roleNamespaces(id)
	if len(names) == 0 {
		return src
	}
	return &ownNamespaces{Source: src, one: one, names: names, every: ownNamespacesEvery}
}

// roleNamespaces returns the namespaces id has a role in, sorted.
func roleNamespaces(id kube.Identity) []string {
	var names []string
	for _, g := range id.Groups {
		if ns, _, ok := kube.ParseNSGroup(g); ok {
			names = append(names, ns)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

func (o *ownNamespaces) ListTable(ctx context.Context, gvr kube.GVR, ns string, sel kube.Selectors, cont string) (*kube.Table, error) {
	t, err := o.Source.ListTable(ctx, gvr, ns, sel, cont)
	if se, ok := kube.AsStatus(err); !ok || se.Code != http.StatusForbidden {
		if err == nil {
			o.own.Store(false)
		}
		return t, err
	}
	own, rerr := o.read(ctx)
	if rerr != nil {
		if se, ok := kube.AsStatus(rerr); ok && se.Code == http.StatusForbidden {
			return nil, err // no namespace may be read either: the refusal of the list says it
		}
		return nil, rerr
	}
	o.own.Store(true)
	o.last = byUID(own.Rows)
	return own, nil
}

func (o *ownNamespaces) WatchTable(ctx context.Context, gvr kube.GVR, ns string, sel kube.Selectors, rv string) (Stream, error) {
	if !o.own.Load() {
		return o.Source.WatchTable(ctx, gvr, ns, sel, rv)
	}
	return &ownNamespacesStream{ctx: ctx, o: o}, nil
}

// read reads the namespaces. One that is gone, or that the cluster refuses, is
// left out; when all that exist are refused the refusal is returned.
func (o *ownNamespaces) read(ctx context.Context) (*kube.Table, error) {
	tables := make([]*kube.Table, len(o.names))
	errs := make([]error, len(o.names))
	slots := make(chan struct{}, ownNamespacesParallel)
	var wg sync.WaitGroup
	for i, name := range o.names {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			tables[i], errs[i] = o.one.NamespaceTable(ctx, name)
		})
	}
	wg.Wait()
	var out *kube.Table
	var refused error
	for i, t := range tables {
		if err := errs[i]; err != nil {
			se, ok := kube.AsStatus(err)
			switch {
			case ok && se.Code == http.StatusForbidden:
				refused = err
			case ok && se.Code == http.StatusNotFound:
			default:
				return nil, err
			}
			continue
		}
		if out == nil {
			out = &kube.Table{Kind: t.Kind, Columns: t.Columns}
		}
		out.Rows = append(out.Rows, t.Rows...)
	}
	switch {
	case out != nil:
		return out, nil
	case refused != nil:
		return nil, refused
	}
	// Every namespace is gone: an empty table.
	return &kube.Table{Kind: "Table", Columns: []kube.Column{{Name: "Name", Type: "string", Format: "name"}, {Name: "Status", Type: "string"}, {Name: "Age", Type: "string"}}}, nil
}

// need is what the table needs the cluster to keep allowing: a read of one of
// the namespaces. Every read is authorized again, so one that is refused later
// leaves the table by itself.
func (o *ownNamespaces) need() need {
	n := need{anyOf: true}
	for _, ns := range o.names {
		n.of = append(n.of, kube.Access{Verb: "get", Version: "v1", Resource: "namespaces", Namespace: ns, Name: ns})
	}
	return n
}

func byUID(rows []kube.Row) map[string]kube.Row {
	m := make(map[string]kube.Row, len(rows))
	for _, r := range rows {
		m[r.Meta().UID] = r
	}
	return m
}

// ownNamespacesStream gives the changes between two reads as watch events.
type ownNamespacesStream struct {
	ctx     context.Context
	o       *ownNamespaces
	pending []kube.Event
}

func (s *ownNamespacesStream) Next() (kube.Event, error) {
	for len(s.pending) == 0 {
		if !sleep(s.ctx, s.o.every) {
			return kube.Event{}, s.ctx.Err()
		}
		ctx, cancel := context.WithTimeout(s.ctx, kube.DefaultReadTimeout)
		t, err := s.o.read(ctx)
		cancel()
		if err != nil {
			if se, ok := kube.AsStatus(err); ok && se.Code == http.StatusForbidden {
				return kube.Event{}, err
			}
			// Not a refusal: list again, which tells the viewers the data is old.
			return kube.Event{}, errors.Join(errOwnNamespaces, err)
		}
		s.pending = s.o.changes(t.Rows)
	}
	ev := s.pending[0]
	s.pending = s.pending[1:]
	return ev, nil
}

var errOwnNamespaces = errors.New("reading the namespaces again")

func (s *ownNamespacesStream) Close() error { return nil }

// changes compares rows with the last ones and keeps them.
func (o *ownNamespaces) changes(rows []kube.Row) []kube.Event {
	now := byUID(rows)
	var evs []kube.Event
	add := func(t kube.EventType, r []kube.Row) {
		if len(r) > 0 {
			evs = append(evs, kube.Event{Type: t, Rows: r})
		}
	}
	var gone, fresh, changed []kube.Row
	for uid, r := range o.last {
		if _, ok := now[uid]; !ok {
			gone = append(gone, r)
		}
	}
	for uid, r := range now {
		old, ok := o.last[uid]
		switch {
		case !ok:
			fresh = append(fresh, r)
		case old.Meta().ResourceVersion != r.Meta().ResourceVersion:
			changed = append(changed, r)
		}
	}
	add(kube.Deleted, gone)
	add(kube.Added, fresh)
	add(kube.Modified, changed)
	o.last = now
	return evs
}
