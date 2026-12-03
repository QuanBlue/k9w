package config

import (
	"io"
	"os"
	"slices"
	"testing"
)

func TestProtectedNamespaces(t *testing.T) {
	inCluster := map[string]string{"KUBERNETES_SERVICE_HOST": "10.0.0.1", "KUBERNETES_SERVICE_PORT": "443"}
	with := func(extra map[string]string) func(string) string {
		m := map[string]string{}
		for k, v := range inCluster {
			m[k] = v
		}
		for k, v := range extra {
			m[k] = v
		}
		return env(m)
	}
	old := serviceAccountNamespaceFile
	serviceAccountNamespaceFile = "/nonexistent/namespace"
	t.Cleanup(func() { serviceAccountNamespaceFile = old })
	base := []string{"--external-url", "https://k9w.example.com", "--listen", "0.0.0.0:8080"}

	for _, tt := range []struct {
		name string
		args []string
		env  func(string) string
		want []string
		bad  bool
	}{
		{"in-cluster defaults to its own namespace", base, with(map[string]string{"POD_NAMESPACE": "k9w"}), []string{"k9w"}, false},
		{"no namespace known", base, with(nil), nil, false},
		{"flag adds to its own namespace", append([]string{"--protected-namespaces", "a, b,a"}, base...), with(map[string]string{"POD_NAMESPACE": "k9w"}), []string{"k9w", "a", "b"}, false},
		{"env adds to its own namespace (authz-9)", base, with(map[string]string{"POD_NAMESPACE": "k9w", "K9W_PROTECTED_NAMESPACES": "kube-system"}), []string{"k9w", "kube-system"}, false},
		{"own namespace listed again", append([]string{"--protected-namespaces", "k9w,x"}, base...), with(map[string]string{"POD_NAMESPACE": "k9w"}), []string{"k9w", "x"}, false},
		{"list without a known own namespace", append([]string{"--protected-namespaces", "x"}, base...), with(nil), []string{"x"}, false},
		{"dash turns the default off", append([]string{"--protected-namespaces=-"}, base...), with(map[string]string{"POD_NAMESPACE": "k9w"}), nil, false},
		{"invalid", append([]string{"--protected-namespaces=Bad_NS"}, base...), with(nil), nil, true},
		{"local mode: none by default", []string{"--kubeconfig=/kc", "--users-file=/u", "--external-url", "http://127.0.0.1:8080"}, env(map[string]string{"POD_NAMESPACE": "k9w"}), nil, false},
		{"local mode: explicit", []string{"--kubeconfig=/kc", "--users-file=/u", "--external-url", "http://127.0.0.1:8080", "--protected-namespaces=k9w"}, env(nil), []string{"k9w"}, false},
		{"dev mode: none", []string{"--dev-kubeconfig"}, env(nil), nil, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, err := Load(tt.args, tt.env, io.Discard)
			if tt.bad {
				if err == nil {
					t.Fatal("accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(c.ProtectedNamespaces, tt.want) {
				t.Fatalf("got %v, want %v", c.ProtectedNamespaces, tt.want)
			}
		})
	}
}

func TestOwnNamespaceFromServiceAccountFile(t *testing.T) {
	old := serviceAccountNamespaceFile
	t.Cleanup(func() { serviceAccountNamespaceFile = old })
	f := t.TempDir() + "/namespace"
	if err := os.WriteFile(f, []byte("from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	serviceAccountNamespaceFile = f
	if got := OwnNamespace(env(nil)); got != "from-file" {
		t.Fatal(got)
	}
	if got := OwnNamespace(env(map[string]string{"POD_NAMESPACE": "from-env"})); got != "from-env" {
		t.Fatal(got)
	}
}
