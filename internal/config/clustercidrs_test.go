package config

import (
	"io"
	"strings"
	"testing"
)

func TestClusterCIDRFlagsAndEnvironment(t *testing.T) {
	base := []string{"--kubeconfig=/k", "--users-file=/u", "--external-url", "http://127.0.0.1:8080"}
	load := func(env map[string]string, args ...string) (*Config, error) {
		return Load(append(append([]string{}, base...), args...), func(k string) string { return env[k] }, io.Discard)
	}
	c, err := load(nil)
	if err != nil || len(c.ClusterAllowCIDRs) != 0 || len(c.ClusterDenyCIDRs) != 0 {
		t.Fatalf("defaults: %+v %v", c, err)
	}
	c, err = load(nil, "--cluster-allow-cidrs=10.0.0.0/8,192.168.1.5", "--cluster-deny-cidrs", "10.9.0.0/16")
	if err != nil || len(c.ClusterAllowCIDRs) != 2 || c.ClusterAllowCIDRs[1].String() != "192.168.1.5/32" || c.ClusterDenyCIDRs[0].String() != "10.9.0.0/16" {
		t.Fatalf("flags: %+v %v", c, err)
	}
	c, err = load(map[string]string{"K9W_CLUSTER_ALLOW_CIDRS": "172.16.0.0/12", "K9W_CLUSTER_DENY_CIDRS": "172.16.5.0/24"})
	if err != nil || len(c.ClusterAllowCIDRs) != 1 || len(c.ClusterDenyCIDRs) != 1 {
		t.Fatalf("env: %+v %v", c, err)
	}
	// A flag beats the variable.
	c, err = load(map[string]string{"K9W_CLUSTER_ALLOW_CIDRS": "172.16.0.0/12"}, "--cluster-allow-cidrs=10.0.0.0/8")
	if err != nil || len(c.ClusterAllowCIDRs) != 1 || c.ClusterAllowCIDRs[0].String() != "10.0.0.0/8" {
		t.Fatalf("flag over env: %+v %v", c, err)
	}
	for _, bad := range []string{"--cluster-allow-cidrs=nope", "--cluster-deny-cidrs=10.0.0.0/33"} {
		if _, err := load(nil, bad); err == nil || !strings.Contains(err.Error(), strings.SplitN(bad, "=", 2)[0]) {
			t.Errorf("%s: %v", bad, err)
		}
	}
}
