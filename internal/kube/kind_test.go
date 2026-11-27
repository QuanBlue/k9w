//go:build kind

// Live impersonation checks against a kind cluster:
//
//	W9S_KIND_KUBECONFIG=/tmp/w9s-kind.kubeconfig go test -tags kind -run Kind -v ./internal/kube/
//
// Needs a ClusterRoleBinding of group w9s:viewer to the view ClusterRole and
// a pod "slow" in namespace w9s-test.
package kube

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

func kindClient(t *testing.T, id Identity) *Client {
	t.Helper()
	path := os.Getenv("W9S_KIND_KUBECONFIG")
	if path == "" {
		t.Skip("W9S_KIND_KUBECONFIG not set")
	}
	f, err := NewKubeconfigFactory(path, "", "w9s-kind-test", DefaultGroups)
	if err != nil {
		t.Fatal(err)
	}
	c, err := f.For(id)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func raw(t *testing.T, c *Client, method string, path []string, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, c.base.JoinPath(path...).String(), strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	return resp.StatusCode, string(b)
}

func TestKindImpersonation(t *testing.T) {
	ctx := context.Background()
	pods := GVR{Version: "v1", Resource: "pods"}
	for _, tt := range []struct {
		name string
		id   Identity
	}{
		{"viewer", Identity{Username: "alice", Groups: []string{"w9s:viewer"}}},
		{"no groups", Identity{Username: "alice"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := kindClient(t, tt.id)
			code, body := raw(t, c, "POST", []string{"apis", "authentication.k8s.io", "v1", "selfsubjectreviews"},
				`{"apiVersion":"authentication.k8s.io/v1","kind":"SelfSubjectReview"}`)
			t.Logf("SelfSubjectReview: %d %s", code, strings.TrimSpace(body))

			rs, err := c.Resources(ctx)
			t.Logf("discovery: %d resources, err=%v", len(rs), err)

			tbl, err := c.ListTable(ctx, pods, "w9s-test", Selectors{}, "")
			if err == nil {
				t.Logf("list pods: OK, %d rows", len(tbl.Rows))
			} else {
				t.Logf("list pods: %v", err)
			}
			code, body = raw(t, c, "DELETE", []string{"api", "v1", "namespaces", "w9s-test", "pods", "slow"}, "")
			t.Logf("delete pod: %d %.160s", code, strings.TrimSpace(body))
			if code != http.StatusForbidden {
				t.Errorf("delete returned %d, want 403", code)
			}
			_, err = c.GetObject(ctx, GVR{Version: "v1", Resource: "secrets"}, "w9s-test", "db")
			t.Logf("get secret: %v", err)
			_, err = c.Exec(ctx, "w9s-test", "slow", ExecOptions{Command: []string{"true"}, Stdin: strings.NewReader(""), Stdout: io.Discard})
			t.Logf("exec: %v", err)
		})
	}
}
