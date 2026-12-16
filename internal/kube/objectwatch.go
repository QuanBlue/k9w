package kube

// List and watch of whole objects with k9w's own credentials, for the object
// change history (internal/history). Everything else reads Tables.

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

// OwnClient returns a read-only client with k9w's own credentials (the
// kubeconfig, or the ServiceAccount in a cluster), not an impersonated one.
func (f *Factory) OwnClient() (*Client, error) {
	c, err := newClient(f.base)
	if err != nil {
		return nil, err
	}
	return c.ReadOnly(), nil
}

// ObjectPage reads one page of gvr in all namespaces and calls each for every
// object, decoding one at a time. It returns the list's resourceVersion and the
// token of the next page ("" at the end).
func (c *Client) ObjectPage(ctx context.Context, gvr GVR, limit int, cont string, each func(Object)) (rv, next string, err error) {
	ctx, cancel := withDefaultTimeout(ctx, DefaultReadTimeout)
	defer cancel()
	q := url.Values{"limit": {strconv.Itoa(limit)}}
	if cont != "" {
		q.Set("continue", cont)
	}
	resp, err := c.get(ctx, gvr.path(""), q, "application/json")
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	dec := json.NewDecoder(resp.Body)
	dec.UseNumber()
	if err := expectDelim(dec, '{'); err != nil {
		return "", "", fmt.Errorf("decode %s list: %w", gvr, err)
	}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return "", "", err
		}
		switch key, _ := t.(string); key {
		case "metadata":
			var m struct {
				ResourceVersion string `json:"resourceVersion"`
				Continue        string `json:"continue"`
			}
			if err := dec.Decode(&m); err != nil {
				return "", "", err
			}
			rv, next = m.ResourceVersion, m.Continue
		case "items":
			t, err := dec.Token()
			if err != nil {
				return "", "", err
			}
			if t == nil {
				continue
			}
			for dec.More() {
				var o Object
				if err := dec.Decode(&o); err != nil {
					return "", "", err
				}
				each(o)
			}
			if _, err := dec.Token(); err != nil {
				return "", "", err
			}
		default:
			var skip json.RawMessage
			if err := dec.Decode(&skip); err != nil {
				return "", "", err
			}
		}
	}
	return rv, next, nil
}

// ObjectWatcher reads the watch events of whole objects.
type ObjectWatcher struct {
	body io.ReadCloser
	dec  *json.Decoder
}

// WatchObjects watches gvr in all namespaces from resourceVersion rv.
func (c *Client) WatchObjects(ctx context.Context, gvr GVR, rv string) (*ObjectWatcher, error) {
	q := url.Values{"watch": {"1"}, "resourceVersion": {rv}, "allowWatchBookmarks": {"true"},
		"timeoutSeconds": {strconv.Itoa(300 + rand.IntN(300))}}
	resp, err := c.getStream(ctx, gvr.path(""), q, "application/json")
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(resp.Body)
	dec.UseNumber()
	return &ObjectWatcher{body: resp.Body, dec: dec}, nil
}

// Next returns the next event; a BOOKMARK carries only the resourceVersion
// reached. io.EOF: the server ended the watch; an ERROR event is a
// *StatusError (410 Gone: list again).
func (w *ObjectWatcher) Next() (EventType, Object, error) {
	var ev struct {
		Type   string `json:"type"`
		Object Object `json:"object"`
	}
	if err := w.dec.Decode(&ev); err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return "", nil, fmt.Errorf("watch stream cut: %w", err)
		}
		return "", nil, err
	}
	if ev.Type == "ERROR" {
		code := http.StatusInternalServerError
		if n, ok := ev.Object["code"].(json.Number); ok {
			if v, err := n.Int64(); err == nil {
				code = int(v)
			}
		}
		reason, _ := ev.Object["reason"].(string)
		msg, _ := ev.Object["message"].(string)
		return "", nil, &StatusError{Code: code, Reason: reason, Message: msg}
	}
	return EventType(ev.Type), ev.Object, nil
}

// Close stops the watch.
func (w *ObjectWatcher) Close() error { return w.body.Close() }
