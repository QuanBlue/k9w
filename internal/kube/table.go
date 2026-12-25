package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// PageSize is the list page size (limit) for Table lists.
const PageSize = 500

// Column is a Table API column definition.
type Column struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Format   string `json:"format"`
	Priority int32  `json:"priority"`
}

// ObjectMeta is the part of object metadata k9w keeps.
type ObjectMeta struct {
	UID             string `json:"uid"`
	Namespace       string `json:"namespace"`
	Name            string `json:"name"`
	ResourceVersion string `json:"resourceVersion"`
}

// Row is a Table API row. Cells are kept as raw JSON, unchanged. Only the
// identifying metadata of the embedded object is decoded; the rest of the
// object is discarded while parsing.
type Row struct {
	Cells  []json.RawMessage `json:"cells"`
	Object struct {
		Metadata ObjectMeta `json:"metadata"`
	} `json:"object"`
	// Set for pods and nodes (see WithObjects), nil otherwise.
	Pod  *PodInfo  `json:"-"`
	Node *NodeInfo `json:"-"`
	// ClaimNamespace is the namespace of the claim a PersistentVolume is bound
	// to ("" for other rows): the volume is hidden where that namespace is.
	ClaimNamespace string `json:"-"`
	// ClaimName is the name of that claim.
	ClaimName string `json:"-"`
	// Controller is the UID of the controlling owner, set for Jobs only (the
	// Jobs of a CronJob are a view of their own).
	Controller string `json:"-"`
}

// Meta returns the row's object metadata.
func (r *Row) Meta() ObjectMeta { return r.Object.Metadata }

// Table is one page of a Table API list.
type Table struct {
	Kind     string `json:"kind"`
	Metadata struct {
		ResourceVersion string `json:"resourceVersion"`
		Continue        string `json:"continue"`
	} `json:"metadata"`
	Columns []Column `json:"columnDefinitions"`
	Rows    []Row    `json:"rows"`
}

var errNoTable = &StatusError{Code: http.StatusNotAcceptable, Reason: "NotAcceptable", Message: "the API server did not return a Table for this resource"}

func tableQuery(gvr GVR) url.Values {
	if WithObjects(gvr) || gvr == PVsGVR {
		return url.Values{"includeObject": {"Object"}}
	}
	return url.Values{"includeObject": {"Metadata"}}
}

func pageSize(gvr GVR) int {
	switch gvr {
	case podsGVR:
		return podPageSize
	case nodesGVR:
		return nodePageSize
	}
	return PageSize
}

// decodeTable decodes one Table page, reducing embedded pod and node
// objects to Row.Pod / Row.Node.
func decodeTable(dec *json.Decoder, gvr GVR) (*Table, error) {
	switch gvr {
	case podsGVR:
		var t objTable[podObject]
		if err := dec.Decode(&t); err != nil {
			return nil, err
		}
		return toTable(&t), nil
	case nodesGVR:
		var t objTable[nodeObject]
		if err := dec.Decode(&t); err != nil {
			return nil, err
		}
		return toTable(&t), nil
	case PVsGVR:
		var t objTable[pvObject]
		if err := dec.Decode(&t); err != nil {
			return nil, err
		}
		return toTable(&t), nil
	case jobsGVR:
		var t objTable[jobObject]
		if err := dec.Decode(&t); err != nil {
			return nil, err
		}
		return toTable(&t), nil
	}
	var t Table
	if err := dec.Decode(&t); err != nil {
		return nil, err
	}
	return &t, nil
}

// ListTable fetches one page of gvr in ns ("" = all namespaces) as a Table.
// cont is the continue token of the previous page, "" for the first.
func (c *Client) ListTable(ctx context.Context, gvr GVR, ns string, sel Selectors, cont string) (*Table, error) {
	ctx, cancel := withDefaultTimeout(ctx, DefaultReadTimeout)
	defer cancel()
	q := tableQuery(gvr)
	sel.apply(q)
	q.Set("limit", strconv.Itoa(pageSize(gvr)))
	if cont != "" {
		q.Set("continue", cont)
	}
	resp, err := c.get(ctx, gvr.path(ns), q, acceptTable)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	t, err := decodeTable(json.NewDecoder(resp.Body), gvr)
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", gvr, err)
	}
	// The API server labels Table responses plain application/json, so the
	// kind is what tells them apart.
	// Without Table support the server falls back to plain JSON objects;
	// refuse rather than work with full objects.
	if t.Kind != "Table" {
		return nil, errNoTable
	}
	return t, nil
}

// NamespacesGVR is the namespaces resource.
var NamespacesGVR = GVR{Version: "v1", Resource: "namespaces"}

// NamespaceTable reads one namespace as a Table of one row. A role bound in a
// namespace allows this read of the namespace itself, but never a list.
func (c *Client) NamespaceTable(ctx context.Context, name string) (*Table, error) {
	ctx, cancel := withDefaultTimeout(ctx, DefaultReadTimeout)
	defer cancel()
	if name == "" || !ValidNamespace(name) {
		return nil, &StatusError{Code: http.StatusBadRequest, Reason: "BadRequest", Message: "invalid namespace"}
	}
	resp, err := c.get(ctx, append(NamespacesGVR.path(""), name), tableQuery(NamespacesGVR), acceptTable)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	t, err := decodeTable(json.NewDecoder(resp.Body), NamespacesGVR)
	if err != nil {
		return nil, fmt.Errorf("decode namespace: %w", err)
	}
	if t.Kind != "Table" {
		return nil, errNoTable
	}
	return t, nil
}

// EventType is a watch event type.
type EventType string

// Watch event types.
const (
	Added    EventType = "ADDED"
	Modified EventType = "MODIFIED"
	Deleted  EventType = "DELETED"
)

// Event is one decoded watch event.
type Event struct {
	Type EventType
	Rows []Row
}

// Watcher reads Table watch events from a stream.
type Watcher struct {
	body io.ReadCloser
	dec  *json.Decoder
	gvr  GVR
}

// WatchTable starts a Table watch of gvr in ns from resourceVersion rv.
func (c *Client) WatchTable(ctx context.Context, gvr GVR, ns string, sel Selectors, rv string) (*Watcher, error) {
	q := tableQuery(gvr)
	sel.apply(q)
	q.Set("watch", "1")
	q.Set("resourceVersion", rv)
	// Let the server end the watch now and then, like client-go does.
	q.Set("timeoutSeconds", strconv.Itoa(300+rand.IntN(300)))
	resp, err := c.getStream(ctx, gvr.path(ns), q, acceptTable)
	if err != nil {
		return nil, err
	}
	return &Watcher{body: resp.Body, dec: json.NewDecoder(resp.Body), gvr: gvr}, nil
}

type watchEvent[R any] struct {
	Type   string `json:"type"`
	Object struct {
		Kind string `json:"kind"`
		Rows []R    `json:"rows"`
		// Set when Type is ERROR (a metav1.Status).
		Code    int    `json:"code"`
		Reason  string `json:"reason"`
		Message string `json:"message"`
		Details struct {
			RetryAfterSeconds int32 `json:"retryAfterSeconds"`
		} `json:"details"`
	} `json:"object"`
}

// rawEvent is a decoded watch event before row reduction.
type rawEvent struct {
	typ, kind, reason, message string
	code                       int
	retryAfter                 time.Duration
	rows                       []Row
}

func decodeEvent[R any](dec *json.Decoder, rows func([]R) []Row) (rawEvent, error) {
	var ev watchEvent[R]
	if err := dec.Decode(&ev); err != nil {
		return rawEvent{}, err
	}
	o := ev.Object
	return rawEvent{typ: ev.Type, kind: o.Kind, code: o.Code, reason: o.Reason, message: o.Message, rows: rows(o.Rows),
		retryAfter: time.Duration(max(o.Details.RetryAfterSeconds, 0)) * time.Second}, nil
}

func (w *Watcher) decode() (rawEvent, error) {
	switch w.gvr {
	case podsGVR:
		return decodeEvent(w.dec, reduceRows[podObject])
	case nodesGVR:
		return decodeEvent(w.dec, reduceRows[nodeObject])
	case PVsGVR:
		return decodeEvent(w.dec, reduceRows[pvObject])
	case jobsGVR:
		return decodeEvent(w.dec, reduceRows[jobObject])
	}
	return decodeEvent(w.dec, func(r []Row) []Row { return r })
}

// Next returns the next event. It returns io.EOF when the server ends the
// watch cleanly and a *StatusError for ERROR events (for example 410 Gone).
func (w *Watcher) Next() (Event, error) {
	for {
		ev, err := w.decode()
		if err != nil {
			if errors.Is(err, io.ErrUnexpectedEOF) {
				return Event{}, fmt.Errorf("watch stream cut: %w", err)
			}
			return Event{}, err
		}
		switch EventType(ev.typ) {
		case Added, Modified, Deleted:
			if ev.kind != "Table" {
				return Event{}, errNoTable
			}
			return Event{Type: EventType(ev.typ), Rows: ev.rows}, nil
		case "ERROR":
			code := ev.code
			if code == 0 {
				code = http.StatusInternalServerError
			}
			return Event{}, &StatusError{Code: code, Reason: ev.reason, Message: ev.message, RetryAfter: ev.retryAfter}
		default:
			// BOOKMARK and unknown types carry no rows.
			continue
		}
	}
}

// Close stops the watch.
func (w *Watcher) Close() error { return w.body.Close() }
