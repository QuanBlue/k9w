package kube

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"sync/atomic"
	"time"
)

// FieldManager is the server-side apply field manager of every k9w write.
const FieldManager = "k9w"

// RestartedAt is the pod template annotation a rollout restart sets.
const RestartedAt = "kubectl.kubernetes.io/restartedAt"

// ErrOutcomeUnknown marks a write that was sent to the API server and whose
// result is not known: it may or may not have been applied.
var ErrOutcomeUnknown = errors.New("kubernetes: the outcome of the write is unknown")

func unknownOutcome(err error) error { return fmt.Errorf("%w: %w", ErrOutcomeUnknown, err) }

// send issues a request with a body and returns the response when the
// status is 2xx. Other statuses are converted to *StatusError. An error after
// the request was sent, or a gateway error status, wraps ErrOutcomeUnknown.
func (c *Client) send(ctx context.Context, method string, path []string, q url.Values, contentType string, body []byte) (*http.Response, error) {
	u := c.base.JoinPath(path...)
	u.RawQuery = q.Encode()
	ctx, cancel := withDefaultTimeout(ctx, DefaultReadTimeout)
	defer cancel()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	var sent atomic.Bool
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
		WroteHeaders: func() { sent.Store(true) },
	}))
	resp, err := c.hc.Do(req)
	if err != nil {
		if sent.Load() {
			err = unknownOutcome(err)
		}
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		err := statusFromBody(resp)
		if resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusGatewayTimeout {
			err = unknownOutcome(err)
		}
		return nil, err
	}
	return resp, nil
}

func (c *Client) sendObject(ctx context.Context, method string, path []string, q url.Values, contentType string, body []byte) (Object, error) {
	resp, err := c.send(ctx, method, path, q, contentType, body)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	obj, err := decodeObject(resp.Body)
	if err != nil {
		return nil, unknownOutcome(err)
	}
	return obj, nil
}

// Apply server-side applies obj (JSON) to gvr/ns/name with field manager
// k9w. force takes ownership of conflicting fields.
func (c *Client) Apply(ctx context.Context, gvr GVR, ns, name string, obj []byte, force bool) (Object, error) {
	q := url.Values{"fieldManager": {FieldManager}}
	if force {
		q.Set("force", "true")
	}
	return c.sendObject(ctx, http.MethodPatch, append(gvr.path(ns), name), q, "application/apply-patch+yaml", obj)
}

// Update replaces gvr/ns/name with obj (JSON), a PUT as kubectl replace sends
// it: a field that obj leaves out is removed, and obj's
// metadata.resourceVersion makes the API server refuse the write (409) when the
// object changed since it was read. Unknown and duplicate fields are refused
// rather than dropped without a word.
func (c *Client) Update(ctx context.Context, gvr GVR, ns, name string, obj []byte) (Object, error) {
	q := url.Values{"fieldManager": {FieldManager}, "fieldValidation": {"Strict"}}
	return c.sendObject(ctx, http.MethodPut, append(gvr.path(ns), name), q, "application/json", obj)
}

// KeepLastApplied copies the last-applied-configuration annotation of live into
// obj when obj has none. The reveal view hides that annotation of a Secret, so
// an update built from the view must not remove it.
func KeepLastApplied(obj, live Object) {
	lm, _ := live["metadata"].(map[string]any)
	la, _ := lm["annotations"].(map[string]any)
	v, ok := la[lastApplied]
	meta, _ := obj["metadata"].(map[string]any)
	if !ok || meta == nil {
		return
	}
	ann, _ := meta["annotations"].(map[string]any)
	if ann == nil {
		if meta["annotations"] != nil {
			return // not a mapping: leave the error to the API server
		}
		ann = map[string]any{}
		meta["annotations"] = ann
	}
	if _, has := ann[lastApplied]; !has {
		ann[lastApplied] = v
	}
}

// The propagation policies of a delete: what happens to the objects the
// deleted one owns.
const (
	// PropagateBackground deletes the object at once and its dependents after.
	PropagateBackground = "Background"
	// PropagateForeground deletes the dependents first.
	PropagateForeground = "Foreground"
	// PropagateOrphan leaves the dependents running without an owner.
	PropagateOrphan = "Orphan"
)

// Delete deletes gvr/ns/name. grace is nil for the object's default grace
// period; propagation is one of the Propagate constants, "" for Background.
func (c *Client) Delete(ctx context.Context, gvr GVR, ns, name string, grace *int64, propagation string) error {
	if propagation == "" {
		propagation = PropagateBackground
	}
	opts := map[string]any{"kind": "DeleteOptions", "apiVersion": "v1", "propagationPolicy": propagation}
	if grace != nil {
		opts["gracePeriodSeconds"] = *grace
	}
	body, err := jsonMarshal(opts)
	if err != nil {
		return err
	}
	resp, err := c.send(ctx, http.MethodDelete, append(gvr.path(ns), name), nil, "application/json", body)
	if err != nil {
		return err
	}
	// The 2xx status is the answer; trouble with the rest of the body is not.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxObjectBytes))
	_ = resp.Body.Close()
	return nil
}

// Scale sets spec.replicas through the scale subresource and returns the
// replica count the server stored.
func (c *Client) Scale(ctx context.Context, gvr GVR, ns, name string, replicas int32) (int64, error) {
	body := fmt.Appendf(nil, `{"spec":{"replicas":%d}}`, replicas)
	q := url.Values{"fieldManager": {FieldManager}}
	obj, err := c.sendObject(ctx, http.MethodPatch, append(gvr.path(ns), name, "scale"), q, "application/merge-patch+json", body)
	if err != nil {
		return 0, err
	}
	spec, _ := obj["spec"].(map[string]any)
	n, _ := spec["replicas"].(json.Number)
	if v, perr := n.Int64(); perr == nil {
		return v, nil
	}
	return int64(replicas), nil // the write succeeded; echo the request
}

// Restart patches the pod template's restartedAt annotation, as
// kubectl rollout restart does.
func (c *Client) Restart(ctx context.Context, gvr GVR, ns, name string, at time.Time) error {
	patch := map[string]any{"spec": map[string]any{"template": map[string]any{"metadata": map[string]any{
		"annotations": map[string]string{RestartedAt: at.UTC().Format(time.RFC3339)},
	}}}}
	body, err := jsonMarshal(patch)
	if err != nil {
		return err
	}
	q := url.Values{"fieldManager": {FieldManager}}
	resp, err := c.send(ctx, http.MethodPatch, append(gvr.path(ns), name), q, "application/strategic-merge-patch+json", body)
	if err != nil {
		return err
	}
	// The 2xx status is the answer; trouble with the rest of the body is not.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxObjectBytes))
	_ = resp.Body.Close()
	return nil
}

// Restartable reports whether gvr supports rollout restart.
func Restartable(gvr GVR) bool {
	if gvr.Group != "apps" {
		return false
	}
	switch gvr.Resource {
	case "deployments", "statefulsets", "daemonsets":
		return true
	}
	return false
}

// RevealSecret prepares a Secret for the reveal view: managedFields and the
// last-applied annotation go, the values stay.
func RevealSecret(obj Object) {
	meta, _ := obj["metadata"].(map[string]any)
	if meta == nil {
		return
	}
	delete(meta, "managedFields")
	if ann, ok := meta["annotations"].(map[string]any); ok {
		delete(ann, lastApplied)
		if len(ann) == 0 {
			delete(meta, "annotations")
		}
	}
}

// HasMaskedValue reports whether any string in v equals MaskedValue.
func HasMaskedValue(v any) bool {
	switch x := v.(type) {
	case string:
		return x == MaskedValue
	case map[string]any:
		for _, e := range x {
			if HasMaskedValue(e) {
				return true
			}
		}
	case []any:
		for _, e := range x {
			if HasMaskedValue(e) {
				return true
			}
		}
	}
	return false
}

// IsFieldConflict reports whether err is a server-side apply field
// ownership conflict (and not, say, a stale resourceVersion).
func IsFieldConflict(err error) bool {
	se, ok := AsStatus(err)
	if !ok || se.Code != http.StatusConflict {
		return false
	}
	for _, c := range se.Causes {
		if c.Type == "FieldManagerConflict" {
			return true
		}
	}
	return false
}
