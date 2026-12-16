package kube

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// Access is one thing an identity may or may not do, the resource attributes of
// a SelfSubjectAccessReview. It is comparable.
type Access struct {
	Verb        string
	Group       string
	Version     string
	Resource    string
	Subresource string
	Namespace   string // "" for a cluster-scoped resource or all namespaces
	Name        string // "" for any object
}

// Can asks the API server, as this identity, whether it may do a (a
// SelfSubjectAccessReview). The error means the question got no answer, not that
// the answer was no.
func (c *Client) Can(ctx context.Context, a Access) (bool, error) {
	if c.readOnly {
		return false, ErrReadOnly
	}
	ctx, cancel := withDefaultTimeout(ctx, DefaultReadTimeout)
	defer cancel()
	attrs := map[string]string{"verb": a.Verb, "resource": a.Resource}
	for k, v := range map[string]string{"group": a.Group, "version": a.Version, "subresource": a.Subresource, "namespace": a.Namespace, "name": a.Name} {
		if v != "" {
			attrs[k] = v
		}
	}
	body, err := jsonMarshal(map[string]any{
		"apiVersion": "authorization.k8s.io/v1", "kind": "SelfSubjectAccessReview",
		"spec": map[string]any{"resourceAttributes": attrs},
	})
	if err != nil {
		return false, err
	}
	u := c.base.JoinPath("apis", "authorization.k8s.io", "v1", "selfsubjectaccessreviews")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(string(body)))
	if err != nil {
		return false, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.hc.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return false, statusFromBody(resp)
	}
	var review struct {
		Status struct {
			Allowed bool `json:"allowed"`
		} `json:"status"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxErrorBody)).Decode(&review); err != nil {
		return false, fmt.Errorf("decode access review: %w", err)
	}
	return review.Status.Allowed, nil
}
