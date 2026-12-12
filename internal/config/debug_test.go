package config

import (
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestNormalizeAndAllowDebugImage(t *testing.T) {
	// Equivalent Docker Hub shorthands normalize identically.
	wantBusybox := "docker.io/library/busybox:1.36"
	for _, ref := range []string{
		"busybox:1.36",
		"library/busybox:1.36",
		"docker.io/busybox:1.36",
		"docker.io/library/busybox:1.36",
		"index.docker.io/library/busybox:1.36",
		"registry-1.docker.io/library/busybox:1.36",
		"DOCKER.IO/library/busybox:1.36",
	} {
		if got := NormalizeImageRef(ref); got != wantBusybox {
			t.Errorf("NormalizeImageRef(%q) = %q, want %q", ref, got, wantBusybox)
		}
	}

	// Implicit :latest when tag and digest are absent.
	if got := NormalizeImageRef("busybox"); got != "docker.io/library/busybox:latest" {
		t.Errorf("NormalizeImageRef(busybox) = %q", got)
	}
	if got := NormalizeImageRef("nicolaka/netshoot:v0.13"); got != "docker.io/nicolaka/netshoot:v0.13" {
		t.Errorf("NormalizeImageRef(nicolaka/netshoot:v0.13) = %q", got)
	}

	// Valid custom registries, ports, IPv6 host, digests.
	digest := "sha256:" + strings.Repeat("a", 64)
	for _, valid := range []string{
		"ghcr.io/org/tools:v1.2.3",
		"localhost:5000/debug/net:latest",
		"[::1]:5000/tools:1",
		"busybox@" + digest,
		"gcr.io/my-proj/dbg:1@" + digest,
	} {
		if !ValidImageRef(valid) || NormalizeImageRef(valid) == "" {
			t.Errorf("expected valid image ref %q", valid)
		}
	}

	// Invalid refs.
	for _, bad := range []string{
		"",
		strings.Repeat("a", MaxDebugImageLen+1),
		"busy box:1",
		"busybox:1,alpine:3",
		"busybox:1\n",
		"Busybox:1",
		"/busybox:1",
		"busybox/:1",
		"docker.io//busybox:1",
		"localhost:99999/tools:1",
		"localhost:0/tools:1",
		"busybox@sha256:short",
		"busybox@" + digest + "@" + digest,
		"busybox:",
	} {
		if ValidImageRef(bad) || NormalizeImageRef(bad) != "" {
			t.Errorf("expected invalid image ref %q", bad)
		}
	}

	allow := []string{"busybox:1.36", "nicolaka/netshoot:v0.13"}
	if !DebugImageAllowed("docker.io/library/busybox:1.36", allow, false) {
		t.Error("normalized busybox should be allowed")
	}
	if !DebugImageAllowed("docker.io/nicolaka/netshoot:v0.13", allow, false) {
		t.Error("normalized netshoot should be allowed")
	}
	if DebugImageAllowed("alpine:3.21", allow, false) {
		t.Error("alpine should not be allowed when customImages is false")
	}
	if !DebugImageAllowed("alpine:3.21", allow, true) {
		t.Error("alpine should be allowed when customImages is true")
	}
	if DebugImageAllowed("bad image", allow, true) {
		t.Error("invalid image ref must be refused even when customImages is true")
	}
}

func TestDebugConfigLoadAndValidation(t *testing.T) {
	baseArgs := []string{"--dev-kubeconfig=/tmp/kc"}
	noEnv := func(string) string { return "" }

	// Defaults.
	cfg, err := Load(baseArgs, noEnv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Features.Debug || cfg.Debug.CustomImages || cfg.Debug.SysadminProfile || cfg.Debug.NodeEnabled || cfg.Debug.Sweeper {
		t.Fatalf("debug flags should default off: features=%+v debug=%+v", cfg.Features, cfg.Debug)
	}
	if !slices.Equal(cfg.Debug.Images, DefaultDebugImages) || cfg.Debug.NodeNamespace != DefaultDebugNodeNamespace || cfg.Debug.PodTTL != DefaultDebugPodTTL {
		t.Fatalf("unexpected defaults: %+v", cfg.Debug)
	}

	// Flags + Risky().
	cfg, err = Load(append(baseArgs,
		"--feature-debug=true",
		"--debug-images=busybox:1.36, docker.io/library/busybox:1.36, alpine:3.21",
		"--debug-custom-images=true",
		"--debug-sysadmin-profile=true",
		"--debug-node-enabled=true",
		"--debug-node-namespace=ops",
		"--debug-pod-ttl=30m",
		"--debug-sweeper=true",
	), noEnv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Features.Debug || !cfg.Debug.CustomImages || !cfg.Debug.SysadminProfile || !cfg.Debug.NodeEnabled || !cfg.Debug.Sweeper {
		t.Fatalf("flags not applied: %+v %+v", cfg.Features, cfg.Debug)
	}
	if !slices.Equal(cfg.Debug.Images, []string{"busybox:1.36", "alpine:3.21"}) {
		t.Fatalf("deduplicated images = %v", cfg.Debug.Images)
	}
	if cfg.Debug.NodeNamespace != "ops" || cfg.Debug.PodTTL != 30*time.Minute {
		t.Fatalf("ns=%q ttl=%s", cfg.Debug.NodeNamespace, cfg.Debug.PodTTL)
	}
	if !slices.Contains(cfg.Features.Risky(), "debug containers (--feature-debug)") {
		t.Fatalf("Risky() = %v, want debug containers", cfg.Features.Risky())
	}

	// Env vars.
	env := map[string]string{
		"K9W_FEATURE_DEBUG":          "true",
		"K9W_DEBUG_IMAGES":           "alpine:3.21",
		"K9W_DEBUG_CUSTOM_IMAGES":    "true",
		"K9W_DEBUG_SYSADMIN_PROFILE": "true",
		"K9W_DEBUG_NODE_ENABLED":     "true",
		"K9W_DEBUG_NODE_NAMESPACE":   "dbg-ns",
		"K9W_DEBUG_POD_TTL":          "2h",
		"K9W_DEBUG_SWEEPER":          "true",
	}
	cfg, err = Load(baseArgs, func(k string) string { return env[k] }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Features.Debug || !cfg.Debug.NodeEnabled || cfg.Debug.NodeNamespace != "dbg-ns" || cfg.Debug.PodTTL != 2*time.Hour || !cfg.Debug.Sweeper {
		t.Fatalf("env not applied: %+v %+v", cfg.Features, cfg.Debug)
	}

	// Validation bounds: 5m and 24h are accepted; 4m59s and 24h1s are refused.
	for _, okTTL := range []string{"5m", "1h", "24h"} {
		if _, err := Load(append(slices.Clone(baseArgs), "--debug-pod-ttl="+okTTL), noEnv, io.Discard); err != nil {
			t.Errorf("ttl %s: unexpected error: %v", okTTL, err)
		}
	}
	for name, args := range map[string][]string{
		"ttl too small":   append(slices.Clone(baseArgs), "--debug-pod-ttl=4m59s"),
		"ttl too large":   append(slices.Clone(baseArgs), "--debug-pod-ttl=24h1s"),
		"bad namespace":   append(slices.Clone(baseArgs), "--debug-node-namespace=Bad_NS"),
		"empty namespace": append(slices.Clone(baseArgs), "--debug-node-namespace="),
		"bad image":       append(slices.Clone(baseArgs), "--debug-images=NOT_VALID"),
	} {
		if _, err := Load(args, noEnv, io.Discard); err == nil {
			t.Errorf("%s: expected validation error", name)
		}
	}
}
