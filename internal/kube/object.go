package kube

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"sigs.k8s.io/yaml"
)

// maxObjectBytes bounds one object read. etcd refuses objects above ~1.5 MiB,
// so this only stops a misbehaving server.
const maxObjectBytes = 8 << 20

// MaskedValue replaces every Secret value.
const MaskedValue = "********"

const lastApplied = "kubectl.kubernetes.io/last-applied-configuration"

// Object is a full object as generic JSON. Numbers are json.Number so they
// survive a round trip unchanged.
type Object = map[string]any

// GetObject fetches one object. ns is "" for cluster-scoped objects. The
// object is returned to the caller and not retained.
func (c *Client) GetObject(ctx context.Context, gvr GVR, ns, name string) (Object, error) {
	ctx, cancel := withDefaultTimeout(ctx, DefaultReadTimeout)
	defer cancel()
	resp, err := c.get(ctx, append(gvr.path(ns), name), nil, "application/json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	obj, err := decodeObject(resp.Body)
	if err != nil {
		return nil, err
	}
	// Callers decide masking from the requested resource, so anything but the
	// requested object (a watch event, a list, a proxied body) is refused.
	meta, _ := obj["metadata"].(map[string]any)
	gotName, _ := meta["name"].(string)
	gotNS, _ := meta["namespace"].(string)
	if gotName != name || (gotNS != "" && gotNS != ns) {
		return nil, &StatusError{Code: http.StatusBadGateway, Reason: "UnexpectedObject", Message: "the API server did not return the requested object"}
	}
	return obj, nil
}

// EachObject lists gvr in ns ("" = all namespaces) with the selectors and
// calls fn for each object, one page at a time so a long list is never held
// whole. It stops after max objects.
func (c *Client) EachObject(ctx context.Context, gvr GVR, ns string, sel Selectors, max int, fn func(Object)) error {
	cont := ""
	seen := 0
	for {
		q := url.Values{"limit": {strconv.Itoa(listPageSize)}}
		sel.apply(q)
		if cont != "" {
			q.Set("continue", cont)
		}
		pctx, cancel := withDefaultTimeout(ctx, DefaultReadTimeout)
		resp, err := c.get(pctx, gvr.path(ns), q, "application/json")
		if err != nil {
			cancel()
			return err
		}
		var page struct {
			Metadata struct {
				Continue string `json:"continue"`
			} `json:"metadata"`
			Items []Object `json:"items"`
		}
		dec := json.NewDecoder(io.LimitReader(resp.Body, maxObjectBytes*4))
		dec.UseNumber()
		err = dec.Decode(&page)
		resp.Body.Close()
		cancel()
		if err != nil {
			return fmt.Errorf("decode %s list: %w", gvr, err)
		}
		for _, it := range page.Items {
			if seen >= max {
				return nil
			}
			seen++
			fn(it)
		}
		cont = page.Metadata.Continue
		if cont == "" {
			return nil
		}
	}
}

func decodeObject(r io.Reader) (Object, error) {
	lr := &io.LimitedReader{R: r, N: maxObjectBytes + 1}
	dec := json.NewDecoder(lr)
	dec.UseNumber()
	var obj Object
	if err := dec.Decode(&obj); err != nil {
		if lr.N <= 0 {
			return nil, &StatusError{Code: http.StatusBadGateway, Reason: "TooLarge", Message: "object too large"}
		}
		return nil, fmt.Errorf("decode object: %w", err)
	}
	if obj == nil {
		return nil, fmt.Errorf("decode object: not a JSON object")
	}
	return obj, nil
}

// IsSecret reports whether gvr or the object is a core v1 Secret.
func IsSecret(gvr GVR, obj Object) bool {
	if gvr.Group == "" && gvr.Resource == "secrets" {
		return true
	}
	kind, _ := obj["kind"].(string)
	av, _ := obj["apiVersion"].(string)
	return kind == "Secret" && av == "v1"
}

// Sanitize removes metadata.managedFields and, for Secrets, masks every
// value in data and stringData and drops the last-applied annotation
// (which holds the values in clear). It reports whether anything was hidden.
func Sanitize(gvr GVR, obj Object) (masked bool) {
	meta, _ := obj["metadata"].(map[string]any)
	if meta != nil {
		delete(meta, "managedFields")
	}
	if !IsSecret(gvr, obj) {
		return false
	}
	for _, field := range []string{"data", "stringData"} {
		switch m := obj[field].(type) {
		case map[string]any:
			for k := range m {
				m[k] = MaskedValue
				masked = true
			}
		case nil:
		default:
			// Not a map: drop it rather than risk showing it.
			delete(obj, field)
			masked = true
		}
	}
	if meta != nil {
		if ann, ok := meta["annotations"].(map[string]any); ok {
			if _, ok := ann[lastApplied]; ok {
				delete(ann, lastApplied)
				masked = true
			}
		}
	}
	return masked
}

// ToYAML renders obj as YAML (keys sorted).
func ToYAML(obj Object) (string, error) {
	j, err := jsonMarshal(obj)
	if err != nil {
		return "", err
	}
	y, err := yaml.JSONToYAML(j)
	if err != nil {
		return "", err
	}
	return string(bytes.TrimRight(y, "\n")) + "\n", nil
}
