package kube

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// SelfRules is the answer of a SelfSubjectRulesReview: what an identity may do
// in one namespace, cluster-wide grants included.
type SelfRules struct {
	Resources    []ResourceRule    `json:"resourceRules"`
	NonResources []NonResourceRule `json:"nonResourceRules"`
	// Incomplete: the API server could not list every rule (a webhook or other
	// authorizer does not enumerate its rules).
	Incomplete bool   `json:"incomplete"`
	Error      string `json:"evaluationError,omitempty"`
}

// ResourceRule is a rule on resources.
type ResourceRule struct {
	Verbs         []string `json:"verbs"`
	APIGroups     []string `json:"apiGroups,omitempty"`
	Resources     []string `json:"resources,omitempty"`
	ResourceNames []string `json:"resourceNames,omitempty"`
}

// NonResourceRule is a rule on URLs.
type NonResourceRule struct {
	Verbs           []string `json:"verbs"`
	NonResourceURLs []string `json:"nonResourceURLs,omitempty"`
}

// maxRulesBody bounds the answer of a rules review.
const maxRulesBody = 4 << 20

// Rules asks the API server, as this identity, what it may do in namespace ns.
// It changes nothing: a SelfSubjectRulesReview is not stored.
func (c *Client) Rules(ctx context.Context, ns string) (*SelfRules, error) {
	if c.readOnly {
		return nil, ErrReadOnly
	}
	ctx, cancel := withDefaultTimeout(ctx, DefaultReadTimeout)
	defer cancel()
	body, err := jsonMarshal(map[string]any{
		"apiVersion": "authorization.k8s.io/v1", "kind": "SelfSubjectRulesReview",
		"spec": map[string]any{"namespace": ns},
	})
	if err != nil {
		return nil, err
	}
	u := c.base.JoinPath("apis", "authorization.k8s.io", "v1", "selfsubjectrulesreviews")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, statusFromBody(resp)
	}
	var review struct {
		Status SelfRules `json:"status"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxRulesBody)).Decode(&review); err != nil {
		return nil, fmt.Errorf("decode rules review: %w", err)
	}
	return &review.Status, nil
}
