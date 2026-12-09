package protect

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
)

// rbac.editorSecrets=all binds a read of Secrets to the editor group in every
// namespace, k9w's own included: Kubernetes RBAC would answer every request
// below. The only thing between an editor and k9w's own Secrets is this policy,
// so these tests stand in for an API server that grants everything and check
// that none of k9w's Secrets is reachable in either protect mode: list across
// all namespaces (ns ""), get, describe, YAML, events, the watch rows, the
// volume claims and the assistant's reader.

// grantedReader is a cluster whose API server lets the editor read every Secret.
type grantedReader struct {
	stubReader
	secrets []string // "namespace/name" of every Secret in the cluster
}

func (g *grantedReader) ListTable(_ context.Context, _ kube.GVR, ns string, _ kube.Selectors, _ string) (*kube.Table, error) {
	g.calls = append(g.calls, "list "+ns)
	t := &kube.Table{}
	for _, s := range g.secrets {
		n, name, _ := strings.Cut(s, "/")
		if ns != "" && n != ns {
			continue
		}
		var r kube.Row
		r.Object.Metadata.Namespace, r.Object.Metadata.Name = n, name
		t.Rows = append(t.Rows, r)
	}
	return t, nil
}

func (g *grantedReader) GetObject(_ context.Context, gvr kube.GVR, ns, name string) (kube.Object, error) {
	g.calls = append(g.calls, "get "+ns+"/"+name)
	return kube.Object{"kind": "Secret", "apiVersion": "v1", "metadata": map[string]any{"namespace": ns, "name": name}, "data": map[string]any{"k": "dg=="}}, nil
}

func (g *grantedReader) Describe(_ context.Context, _ kube.GVR, ns, name string) (string, error) {
	g.calls = append(g.calls, "describe "+ns+"/"+name)
	return "Name: " + name, nil
}

// k9wSecrets are the Secrets of the release in "monitoring" (objects mode) or in
// "k9w" (namespace mode), plus ones that are not k9w's.
func editorSecretsCases() []struct {
	mode, ns string
	hidden   []string
	shown    []string
} {
	return []struct {
		mode, ns string
		hidden   []string
		shown    []string
	}{
		{
			"objects", "monitoring",
			[]string{"k9w-users", "k9w-keys", "k9w-ai", "k9w-clusters", "k9w-conv-7", "k9w-backup-s3", "sh.helm.release.v1.k9w.v3", "my-sa", "my-claim"},
			[]string{"grafana-admin", "sh.helm.release.v1.prometheus.v1"},
		},
		{
			"namespace", "monitoring",
			[]string{"k9w-users", "k9w-keys", "k9w-ai", "grafana-admin", "sh.helm.release.v1.prometheus.v1", "anything"},
			nil,
		},
	}
}

func TestEditorWithSecretGrantNeverReachesK9wSecrets(t *testing.T) {
	ctx := context.Background()
	for _, tt := range editorSecretsCases() {
		t.Run(tt.mode, func(t *testing.T) {
			p := policyFor(tt.mode)
			var all []string
			for _, n := range append(append([]string{}, tt.hidden...), tt.shown...) {
				all = append(all, tt.ns+"/"+n)
			}
			all = append(all, "default/db", "vault/token") // vault is protected whole in both modes
			st := &grantedReader{secrets: all}
			r := p.GuardReader(editor, st)

			// List across all namespaces: only what the editor may see is left.
			tbl, err := r.ListTable(ctx, secrets, "", kube.Selectors{}, "")
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]bool{}
			for _, row := range tbl.Rows {
				m := row.Meta()
				got[m.Namespace+"/"+m.Name] = true
			}
			if !got["default/db"] || got["vault/token"] {
				t.Fatalf("all-namespaces list: %v", got)
			}
			for _, n := range tt.hidden {
				if got[tt.ns+"/"+n] {
					t.Errorf("all-namespaces list shows %s", n)
				}
			}
			for _, n := range tt.shown {
				if !got[tt.ns+"/"+n] {
					t.Errorf("all-namespaces list hides %s", n)
				}
			}
			// The same list of the namespace itself.
			if tt.mode == "namespace" {
				if _, err := r.ListTable(ctx, secrets, tt.ns, kube.Selectors{}, ""); !isStatus(err, http.StatusForbidden) {
					t.Errorf("list in the hidden namespace: %v", err)
				}
			} else if tbl, err = r.ListTable(ctx, secrets, tt.ns, kube.Selectors{}, ""); err != nil || len(tbl.Rows) != len(tt.shown) {
				t.Errorf("list in the shared namespace: %v rows, %v", len(tbl.Rows), err)
			}

			for _, n := range tt.hidden {
				st.calls = nil
				wantNotFound := tt.mode == "objects"
				for what, call := range map[string]func() error{
					"get":      func() error { _, err := r.GetObject(ctx, secrets, tt.ns, n); return err },
					"describe": func() error { _, err := r.Describe(ctx, secrets, tt.ns, n); return err },
				} {
					err := call()
					if wantNotFound && !isStatus(err, http.StatusNotFound) || !wantNotFound && !isStatus(err, http.StatusForbidden) {
						t.Errorf("%s %s: %v", what, n, err)
					}
				}
				if len(st.calls) != 0 {
					t.Errorf("%s reached the cluster: %v", n, st.calls)
				}
				// The server's gate (YAML, describe, reveal, events) asks Refusal with a read.
				msg, notFound := p.Refusal(editor, secrets, tt.ns, n, false)
				if msg == "" || notFound != wantNotFound {
					t.Errorf("Refusal(%s) = %q, %v", n, msg, notFound)
				}
				if wantNotFound && (strings.Contains(msg, "protected") || strings.Contains(msg, "read-only")) {
					t.Errorf("the not found answer says why: %q", msg)
				}
				// Its events (named "<object>.<hex>") and watch rows.
				ev := n + ".17a8f3c2b1d4e5f6"
				if hide := p.Hidden(editor, eventsGVR); hide == nil || !hide(tt.ns, ev) {
					t.Errorf("the event of %s is listed", n)
				}
				if hide := p.Hidden(editor, secrets); hide == nil || !hide(tt.ns, n) {
					t.Errorf("the row of %s is watched", n)
				}
				if hide := p.HiddenIn(editor); hide == nil || !hide(tt.ns, n) {
					t.Errorf("%s is counted by an overview", n)
				}
				// A write is refused as well, the Secret being read-only here whatever the grant.
				if msg, _ := p.Refusal(editor, secrets, tt.ns, n, true); msg == "" {
					t.Errorf("write of %s allowed", n)
				}
			}
			for _, n := range tt.shown {
				if msg, _ := p.Refusal(editor, secrets, tt.ns, n, false); msg != "" {
					t.Errorf("read of %s refused: %q", n, msg)
				}
				if _, err := r.GetObject(ctx, secrets, tt.ns, n); err != nil {
					t.Errorf("get %s: %v", n, err)
				}
			}
			// The other namespaces are read as the grant says.
			if _, err := r.GetObject(ctx, secrets, "default", "db"); err != nil {
				t.Errorf("get default/db: %v", err)
			}
			if _, err := r.GetObject(ctx, secrets, "vault", "token"); !isStatus(err, http.StatusForbidden) {
				t.Errorf("get vault/token: %v", err)
			}
			// A super-admin is not held back by the policy.
			if msg, _ := p.Refusal(admin, secrets, tt.ns, "k9w-users", false); msg != "" {
				t.Errorf("super-admin refused: %q", msg)
			}
		})
	}
}

// Secrets of the release shared with software of the operator's: the chart names
// the ones k9w mounts, so an editor does not read them either (objects mode).
func TestEditorSecretsMountedByK9wAreHiddenWhenNamed(t *testing.T) {
	p := New(nil).WithRelease(Release{Namespace: "monitoring", Objects: true, Name: "prom", Fullname: "prom-k9w", Names: []string{"prom-k9w", "my-ai", "my-tls", "my-tg-tokens"}})
	for _, n := range []string{"my-ai", "my-tls", "my-tg-tokens", "prom-k9w-ai-apikeys", "prom-k9w-alerts-tokens", "k9w-keys"} {
		if msg, notFound := p.Refusal(editor, secrets, "monitoring", n, false); msg == "" || !notFound {
			t.Errorf("%s: %q %v", n, msg, notFound)
		}
	}
	if msg, _ := p.Refusal(editor, secrets, "monitoring", "grafana-admin", false); msg != "" {
		t.Errorf("another software's Secret refused: %q", msg)
	}
}
