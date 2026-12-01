package config

import (
	"io"
	"strings"
	"testing"
)

func TestReplicaFlags(t *testing.T) {
	pod := map[string]string{"KUBERNETES_SERVICE_HOST": "10.96.0.1", "KUBERNETES_SERVICE_PORT": "443", "POD_NAME": "k9w-7d9-abcde"}
	inCluster := func(args []string, extra map[string]string) (*Config, error) {
		m := map[string]string{}
		for k, v := range pod {
			m[k] = v
		}
		for k, v := range extra {
			m[k] = v
		}
		return Load(append([]string{"--external-url", "https://k9w.example.com", "--listen", "0.0.0.0:8080"}, args...), env(m), io.Discard)
	}
	c, err := inCluster(nil, nil)
	if err != nil || c.Replicas != 1 || c.Shared() || c.ReplicaName != "k9w-7d9-abcde" || c.AuditFile != "" || c.AuditWebhook.URL != "" {
		t.Fatalf("defaults: %v %+v", err, c)
	}
	c, err = inCluster([]string{"--replicas=3", "--audit-webhook-url=https://logs.example.com:8443/in",
		"--audit-webhook-token-file=/t", "--audit-webhook-ca-file=/ca"}, nil)
	if err != nil || !c.Shared() || c.Replicas != 3 || c.AuditWebhook.TokenFile != "/t" || c.AuditWebhook.CAFile != "/ca" {
		t.Fatalf("flags: %v %+v", err, c)
	}
	c, err = inCluster([]string{"--audit-file=/var/lib/k9w-audit/audit.jsonl"}, nil)
	if err != nil || c.AuditFile != "/var/lib/k9w-audit/audit.jsonl" {
		t.Fatalf("one replica: %v %+v", err, c)
	}
	c, err = inCluster(nil, map[string]string{"K9W_REPLICAS": "2"})
	if err != nil || c.Replicas != 2 {
		t.Fatalf("env: %v %+v", err, c)
	}
	// Several replicas keep no audit file, however it is asked for.
	if _, err := inCluster([]string{"--replicas=2"}, map[string]string{"K9W_AUDIT_FILE": "/a/audit.jsonl"}); err == nil || !strings.Contains(err.Error(), "one replica") {
		t.Fatalf("audit file with two replicas: %v", err)
	}
	for name, args := range map[string][]string{
		"no replicas":              {"--replicas=0"},
		"negative":                 {"--replicas=-1"},
		"too many":                 {"--replicas=11"},
		"not a number":             {"--replicas=two"},
		"relative audit file":      {"--audit-file=audit.jsonl"},
		"unclean audit file":       {"--audit-file=/a/../etc/passwd"},
		"root as audit file":       {"--audit-file=/"},
		"token without URL":        {"--audit-webhook-token-file=/t"},
		"CA without URL":           {"--audit-webhook-ca-file=/ca"},
		"http to another host":     {"--audit-webhook-url=http://logs.example.com/in"},
		"credentials in the URL":   {"--audit-webhook-url=https://user:hunter2@logs.example.com/in"},
		"secret in the query":      {"--audit-webhook-url=https://logs.example.com/in?token=hunter2"},
		"fragment":                 {"--audit-webhook-url=https://logs.example.com/in#x"},
		"not http":                 {"--audit-webhook-url=ftp://logs.example.com/in"},
		"no host":                  {"--audit-webhook-url=https:///in"},
		"bad port":                 {"--audit-webhook-url=https://logs.example.com:99999/in"},
		"loopback name look-alike": {"--audit-webhook-url=http://localhost.example.com/in"},
	} {
		_, err := inCluster(args, nil)
		if err == nil {
			t.Errorf("%s: accepted", name)
		} else if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: the error repeats the secret: %v", name, err)
		}
	}
	for _, ok := range []string{"http://127.0.0.1:9000/in", "http://localhost/in", "http://[::1]:9000", "https://10.0.0.5"} {
		if _, err := inCluster([]string{"--audit-webhook-url=" + ok}, nil); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	// One process only outside a cluster; the webhook works there too.
	local := func(args ...string) (*Config, error) {
		return Load(append([]string{"--kubeconfig=/k", "--users-file=/tmp/u.json", "--external-url", "http://localhost:8080"}, args...), env(nil), io.Discard)
	}
	for name, args := range map[string]string{"replicas": "--replicas=2", "audit file": "--audit-file=/a/audit.jsonl"} {
		if _, err := local(args); err == nil {
			t.Errorf("local mode, %s: accepted", name)
		}
		if _, err := Load([]string{"--dev-kubeconfig", args}, env(nil), io.Discard); err == nil {
			t.Errorf("dev mode, %s: accepted", name)
		}
	}
	if c, err := local("--replicas=1", "--audit-webhook-url=https://logs.example.com"); err != nil || c.Shared() {
		t.Errorf("local mode with a webhook: %v", err)
	}
}

func TestReplicaName(t *testing.T) {
	for in, want := range map[string]string{
		"k9w-7d9-abcde":                "k9w-7d9-abcde",
		"Host_Name":                    "host-name",
		"../../etc/passwd":             "etc-passwd",
		"a/b\\c d":                     "a-b-c-d",
		strings.Repeat("a", 80) + "-z": strings.Repeat("a", 61) + "-z",
	} {
		if got := ReplicaName(env(map[string]string{"POD_NAME": in})); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	if ReplicaName(env(nil)) == "" {
		t.Log("this host has no usable name")
	}
}
