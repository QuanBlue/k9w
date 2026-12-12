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

func TestProtectReleaseNamespace(t *testing.T) {
	old := serviceAccountNamespaceFile
	serviceAccountNamespaceFile = "/nonexistent/namespace"
	t.Cleanup(func() { serviceAccountNamespaceFile = old })
	base := []string{"--external-url", "https://k9w.example.com", "--listen", "0.0.0.0:8080"}
	cluster := func(extra map[string]string) func(string) string {
		m := map[string]string{"KUBERNETES_SERVICE_HOST": "10.0.0.1", "KUBERNETES_SERVICE_PORT": "443", "POD_NAMESPACE": "monitoring"}
		for k, v := range extra {
			m[k] = v
		}
		return env(m)
	}
	objects := map[string]string{"K9W_PROTECT_RELEASE_NAMESPACE": "objects", "K9W_RELEASE_NAME": "k9w", "K9W_FULLNAME": "k9w"}
	with := func(extra map[string]string) map[string]string {
		m := map[string]string{}
		for k, v := range objects {
			m[k] = v
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}

	for _, tt := range []struct {
		name    string
		args    []string
		env     func(string) string
		objects bool
		want    []string
		bad     bool
	}{
		{"default: the whole namespace", base, cluster(nil), false, []string{"monitoring"}, false},
		{"namespace spelled out", base, cluster(map[string]string{"K9W_PROTECT_RELEASE_NAMESPACE": "namespace"}), false, []string{"monitoring"}, false},
		{"objects: the namespace is not protected whole", base, cluster(objects), true, nil, false},
		{"objects: others stay protected whole", append([]string{"--protected-namespaces", "vault"}, base...), cluster(objects), true, []string{"vault"}, false},
		{"objects: a namespace listed by name is protected whole", append([]string{"--protected-namespaces", "monitoring,vault"}, base...), cluster(objects), true, []string{"monitoring", "vault"}, false},
		{"objects by flag", append([]string{"--protect-release-namespace=objects", "--release-name=k9w", "--release-fullname=k9w"}, base...), cluster(nil), true, nil, false},
		{"invalid value", base, cluster(map[string]string{"K9W_PROTECT_RELEASE_NAMESPACE": "auto"}), false, nil, true},
		{"invalid value, other", base, cluster(map[string]string{"K9W_PROTECT_RELEASE_NAMESPACE": "Objects"}), false, nil, true},
		{"objects without the release name", base, cluster(map[string]string{"K9W_PROTECT_RELEASE_NAMESPACE": "objects", "K9W_FULLNAME": "k9w"}), false, nil, true},
		{"objects without the fullname", base, cluster(map[string]string{"K9W_PROTECT_RELEASE_NAMESPACE": "objects", "K9W_RELEASE_NAME": "k9w"}), false, nil, true},
		{"objects outside a cluster", []string{"--kubeconfig=/kc", "--users-file=/u", "--external-url", "http://127.0.0.1:8080"}, env(objects), false, nil, true},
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
			if c.ReleaseObjects != tt.objects || !slices.Equal(c.ProtectedNamespaces, tt.want) {
				t.Fatalf("objects=%v protected=%v, want %v %v", c.ReleaseObjects, c.ProtectedNamespaces, tt.objects, tt.want)
			}
			if tt.objects && (c.ReleaseNamespace != "monitoring" || c.ReleaseName != "k9w" || c.ReleaseFullname != "k9w") {
				t.Fatalf("%q %q %q", c.ReleaseNamespace, c.ReleaseName, c.ReleaseFullname)
			}
		})
	}

	c, err := Load(base, cluster(with(map[string]string{"K9W_RELEASE_OBJECT_NAMES": "my-sa, my-claim,"})), io.Discard)
	if err != nil || !slices.Equal(c.ReleaseObjectNames, []string{"my-sa", "my-claim"}) {
		t.Fatalf("%v %v", c, err)
	}
	if c.Sources["release-fullname"] != "env" {
		t.Fatalf("Sources[release-fullname] = %q, want env", c.Sources["release-fullname"])
	}
}
