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

// ObjectMeta is the part of object metadata w9s keeps.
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

func tableQuery() url.Values {
	return url.Values{"includeObject": {"Metadata"}}
}

// ListTable fetches one page of gvr in ns ("" = all namespaces) as a Table.
// cont is the continue token of the previous page, "" for the first.
func (c *Client) ListTable(ctx context.Context, gvr GVR, ns string, sel Selectors, cont string) (*Table, error) {
	q := tableQuery()
	sel.apply(q)
	q.Set("limit", strconv.Itoa(PageSize))
	if cont != "" {
		q.Set("continue", cont)
	}
	var t Table
	// The API server labels Table responses plain application/json, so the
	// kind is what tells them apart.
	if err := getJSON(ctx, c, gvr.path(ns), q, acceptTable, &t); err != nil {
		return nil, err
	}
	// Without Table support the server falls back to plain JSON objects;
	// refuse rather than work with full objects.
	if t.Kind != "Table" {
		return nil, errNoTable
	}
	return &t, nil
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
}

// WatchTable starts a Table watch of gvr in ns from resourceVersion rv.
func (c *Client) WatchTable(ctx context.Context, gvr GVR, ns string, sel Selectors, rv string) (*Watcher, error) {
	q := tableQuery()
	sel.apply(q)
	q.Set("watch", "1")
	q.Set("resourceVersion", rv)
	// Let the server end the watch now and then, like client-go does.
	q.Set("timeoutSeconds", strconv.Itoa(300+rand.IntN(300)))
	resp, err := c.get(ctx, gvr.path(ns), q, acceptTable)
	if err != nil {
		return nil, err
	}
	return &Watcher{body: resp.Body, dec: json.NewDecoder(resp.Body)}, nil
}

type watchEvent struct {
	Type   string `json:"type"`
	Object struct {
		Kind string `json:"kind"`
		Rows []Row  `json:"rows"`
		// Set when Type is ERROR (a metav1.Status).
		Code    int    `json:"code"`
		Reason  string `json:"reason"`
		Message string `json:"message"`
	} `json:"object"`
}

// Next returns the next event. It returns io.EOF when the server ends the
// watch cleanly and a *StatusError for ERROR events (for example 410 Gone).
func (w *Watcher) Next() (Event, error) {
	for {
		var ev watchEvent
		if err := w.dec.Decode(&ev); err != nil {
			if errors.Is(err, io.ErrUnexpectedEOF) {
				return Event{}, fmt.Errorf("watch stream cut: %w", err)
			}
			return Event{}, err
		}
		switch EventType(ev.Type) {
		case Added, Modified, Deleted:
			if ev.Object.Kind != "Table" {
				return Event{}, errNoTable
			}
			return Event{Type: EventType(ev.Type), Rows: ev.Object.Rows}, nil
		case "ERROR":
			code := ev.Object.Code
			if code == 0 {
				code = http.StatusInternalServerError
			}
			return Event{}, &StatusError{Code: code, Reason: ev.Object.Reason, Message: ev.Object.Message}
		default:
			// BOOKMARK and unknown types carry no rows.
			continue
		}
	}
}

// Close stops the watch.
func (w *Watcher) Close() error { return w.body.Close() }
