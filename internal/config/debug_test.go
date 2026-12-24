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

	allow := []DebugImage{
		{Image: "busybox:1.36", Description: "basic shell tools"},
		{Image: "nicolaka/netshoot:v0.13", Description: "network troubleshooting"},
	}
	if !DebugImageAllowed("docker.io/library/busybox:1.36", allow) {
		t.Error("normalized busybox should be allowed")
	}
	if !DebugImageAllowed("docker.io/nicolaka/netshoot:v0.13", allow) {
		t.Error("normalized netshoot should be allowed")
	}
	if DebugImageAllowed("alpine:3.21", allow) {
		t.Error("unlisted alpine should not be allowed")
	}
	if DebugImageAllowed("busybox:1.36", nil) {
		t.Error("no image should be allowed when allowlist is empty")
	}
	if DebugImageAllowed("bad image", allow) {
		t.Error("invalid image ref must be refused")
	}
}

func TestParseDebugImagesStructuredAndLegacy(t *testing.T) {
	// Empty inputs yield empty non-nil slices.
	for _, raw := range []string{"", "   ", "[]", " [ ] "} {
		got, err := ParseDebugImages(raw)
		if err != nil || got == nil || len(got) != 0 {
			t.Fatalf("ParseDebugImages(%q) = (%#v, %v), want empty non-nil slice", raw, got, err)
		}
	}

	// Structured JSON list round-trips through MarshalDebugImages.
	in := []DebugImage{
		{Image: "busybox:1.36", Description: "basic shell & utils"},
		{Image: "nicolaka/netshoot:v0.13", Description: "network troubleshooting"},
		{Image: "ghcr.io/org/dbg:1", Description: ""},
	}
	marshaled := MarshalDebugImages(in)
	if strings.Contains(marshaled, `\u0026`) {
		t.Fatalf("MarshalDebugImages unexpectedly HTML-escaped &: %s", marshaled)
	}
	got, err := ParseDebugImages(marshaled)
	if err != nil || !slices.Equal(got, in) {
		t.Fatalf("round trip = (%+v, %v), want %+v", got, err, in)
	}

	// Mixed JSON array (objects + plain strings) and trimmed whitespace.
	got, err = ParseDebugImages(`["busybox:1.36", {"image":" alpine:3.21 ","description":"  apk tools  "}]`)
	if err != nil || !slices.Equal(got, []DebugImage{
		{Image: "busybox:1.36", Description: ""},
		{Image: "alpine:3.21", Description: "apk tools"},
	}) {
		t.Fatalf("mixed JSON = (%+v, %v)", got, err)
	}

	// Legacy comma-separated list (including IPv6 registry host starting with '[').
	got, err = ParseDebugImages("[::1]:5000/tools:1, busybox:1.36, ")
	if err != nil || !slices.Equal(got, []DebugImage{
		{Image: "[::1]:5000/tools:1", Description: ""},
		{Image: "busybox:1.36", Description: ""},
	}) {
		t.Fatalf("legacy CSV with IPv6 = (%+v, %v)", got, err)
	}

	// Exact limits: 32 rows and 80-rune UTF-8 description are accepted.
	var max32 []DebugImage
	desc80 := strings.Repeat("é", MaxDebugImageDescLen)
	for i := range MaxDebugImages {
		max32 = append(max32, DebugImage{
			Image:       "registry.internal/tools:v" + string(rune('a'+i/26)) + string(rune('a'+i%26)),
			Description: desc80,
		})
	}
	if got, err := ParseDebugImages(MarshalDebugImages(max32)); err != nil || len(got) != MaxDebugImages {
		t.Fatalf("32 images with 80-rune desc failed: len=%d err=%v", len(got), err)
	}

	// 33 rows refused (JSON and CSV).
	over33 := append(slices.Clone(max32), DebugImage{Image: "registry.internal/extra:v1"})
	if _, err := ParseDebugImages(MarshalDebugImages(over33)); err == nil || !strings.Contains(err.Error(), "at most 32") {
		t.Fatalf("33 JSON images: err = %v", err)
	}
	if _, err := ParseDebugImages(strings.Join(DebugImageNames(over33), ",")); err == nil || !strings.Contains(err.Error(), "at most 32") {
		t.Fatalf("33 CSV images: err = %v", err)
	}

	// Refusal cases: duplicates (normalised), bad descriptions, unknown fields, malformed JSON.
	for name, raw := range map[string]string{
		"csv duplicate normalised":  "busybox:1.36, docker.io/library/busybox:1.36",
		"json duplicate normalised": `[{"image":"busybox:1.36","description":"a"},{"image":"index.docker.io/library/busybox:1.36","description":"b"}]`,
		"json duplicate latest":     `[{"image":"busybox"},{"image":"docker.io/library/busybox:latest"}]`,
		"json missing image":        `[{"image":"","description":"tools"}]`,
		"json unknown field":        `[{"image":"busybox:1.36","imagePullSecret":"regcred"}]`,
		"json bad type":             `[123]`,
		"json malformed":            `[{"image":"busybox:1.36"`,
		"json trailing data":        `[{"image":"busybox:1.36"}] {}`,
		"description too long":      `[{"image":"busybox:1.36","description":"` + strings.Repeat("a", MaxDebugImageDescLen+1) + `"}]`,
		"description newline":       `[{"image":"busybox:1.36","description":"line1\nline2"}]`,
		"description tab":           `[{"image":"busybox:1.36","description":"col1\tcol2"}]`,
		"description bidi control":  `[{"image":"busybox:1.36","description":"ok\u202eevil"}]`,
	} {
		if _, err := ParseDebugImages(raw); err == nil {
			t.Errorf("%s: expected error for %q", name, raw)
		}
	}

	// Direct Debug.validate() enforces limits, duplicates, and descriptions.
	d := DefaultDebug()
	d.loaded = true
	d.Images = []DebugImage{{Image: "busybox:1.36"}, {Image: "docker.io/library/busybox:1.36"}}
	if err := d.validate(); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("validate duplicate: %v", err)
	}
	d.Images = []DebugImage{{Image: "busybox:1.36", Description: strings.Repeat("x", MaxDebugImageDescLen+1)}}
	if err := d.validate(); err == nil || !strings.Contains(err.Error(), "at most 80") {
		t.Fatalf("validate long description: %v", err)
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
	if cfg.Features.Debug || cfg.Debug.SysadminProfile || cfg.Debug.NodeEnabled || cfg.Debug.Sweeper {
		t.Fatalf("debug flags should default off: features=%+v debug=%+v", cfg.Features, cfg.Debug)
	}
	if !slices.Equal(cfg.Debug.Images, DefaultDebugImages) || cfg.Debug.NodeNamespace != DefaultDebugNodeNamespace || cfg.Debug.PodTTL != DefaultDebugPodTTL {
		t.Fatalf("unexpected defaults: %+v", cfg.Debug)
	}

	// Flags (legacy CSV) + Risky().
	cfg, err = Load(append(baseArgs,
		"--feature-debug=true",
		"--debug-images=busybox:1.36, alpine:3.21",
		"--debug-sysadmin-profile=true",
		"--debug-node-enabled=true",
		"--debug-node-namespace=ops",
		"--debug-pod-ttl=30m",
		"--debug-sweeper=true",
	), noEnv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Features.Debug || !cfg.Debug.SysadminProfile || !cfg.Debug.NodeEnabled || !cfg.Debug.Sweeper {
		t.Fatalf("flags not applied: %+v %+v", cfg.Features, cfg.Debug)
	}
	if !slices.Equal(cfg.Debug.Images, []DebugImage{
		{Image: "busybox:1.36", Description: ""},
		{Image: "alpine:3.21", Description: ""},
	}) {
		t.Fatalf("csv images = %+v", cfg.Debug.Images)
	}
	if cfg.Debug.NodeNamespace != "ops" || cfg.Debug.PodTTL != 30*time.Minute {
		t.Fatalf("ns=%q ttl=%s", cfg.Debug.NodeNamespace, cfg.Debug.PodTTL)
	}
	if !slices.Contains(cfg.Features.Risky(), "debug containers (--feature-debug)") {
		t.Fatalf("Risky() = %v, want debug containers", cfg.Features.Risky())
	}

	// Env vars (JSON list with descriptions).
	env := map[string]string{
		"K9W_FEATURE_DEBUG":          "true",
		"K9W_DEBUG_IMAGES":           `[{"image":"alpine:3.21","description":"apk tools"}]`,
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
	if !slices.Equal(cfg.Debug.Images, []DebugImage{{Image: "alpine:3.21", Description: "apk tools"}}) {
		t.Fatalf("env images = %+v", cfg.Debug.Images)
	}

	// Validation bounds: 5m and 24h are accepted; 4m59s and 24h1s are refused.
	for _, okTTL := range []string{"5m", "1h", "24h"} {
		if _, err := Load(append(slices.Clone(baseArgs), "--debug-pod-ttl="+okTTL), noEnv, io.Discard); err != nil {
			t.Errorf("ttl %s: unexpected error: %v", okTTL, err)
		}
	}
	for name, args := range map[string][]string{
		"ttl too small":       append(slices.Clone(baseArgs), "--debug-pod-ttl=4m59s"),
		"ttl too large":       append(slices.Clone(baseArgs), "--debug-pod-ttl=24h1s"),
		"bad namespace":       append(slices.Clone(baseArgs), "--debug-node-namespace=Bad_NS"),
		"empty namespace":     append(slices.Clone(baseArgs), "--debug-node-namespace="),
		"bad image":           append(slices.Clone(baseArgs), "--debug-images=NOT_VALID"),
		"duplicate image":     append(slices.Clone(baseArgs), "--debug-images=busybox:1.36,docker.io/library/busybox:1.36"),
		"removed flag":        append(slices.Clone(baseArgs), "--debug-custom-images=true"),
		"bad clusters json":   append(slices.Clone(baseArgs), "--debug-clusters={not json"),
		"bad cluster id":      append(slices.Clone(baseArgs), `--debug-clusters={"Bad_ID":{"enabled":true}}`),
		"bad cluster ns":      append(slices.Clone(baseArgs), `--debug-clusters={"prod":{"node":{"namespace":"Bad_NS"}}}`),
		"unknown cluster key": append(slices.Clone(baseArgs), `--debug-clusters={"prod":{"extra":true}}`),
		"trailing clusters":   append(slices.Clone(baseArgs), `--debug-clusters={"prod":{"enabled":true}}{}`),
	} {
		if _, err := Load(args, noEnv, io.Discard); err == nil {
			t.Errorf("%s: expected validation error", name)
		}
	}

	// --debug-clusters / K9W_DEBUG_CLUSTERS parsing and ClusterDefaults precedence.
	cfg, err = Load(append(slices.Clone(baseArgs),
		"--debug-node-enabled=true",
		"--debug-node-namespace=ops",
		`--debug-clusters={"prod":{"enabled":true,"node":{"enabled":true,"namespace":"dbg-prod"}},"staging":{"enabled":true}}`,
	), noEnv, io.Discard)
	if err != nil {
		t.Fatalf("--debug-clusters: %v", err)
	}
	defPrimary, fromDep := cfg.Debug.ClusterDefaults("default", false)
	if !fromDep || !defPrimary.Enabled || !defPrimary.NodeEnabled || defPrimary.NodeNamespace != "ops" {
		t.Fatalf("primary non-dev defaults = %+v fromDep=%v", defPrimary, fromDep)
	}
	defPrimaryDev, _ := cfg.Debug.ClusterDefaults("default", true)
	if !defPrimaryDev.Enabled || !defPrimaryDev.NodeEnabled || defPrimaryDev.NodeNamespace != "ops" {
		t.Fatalf("primary dev defaults = %+v", defPrimaryDev)
	}
	defProd, fromDep := cfg.Debug.ClusterDefaults("prod", false)
	if !fromDep || !defProd.Enabled || !defProd.NodeEnabled || defProd.NodeNamespace != "dbg-prod" {
		t.Fatalf("prod defaults = %+v fromDep=%v", defProd, fromDep)
	}
	defStaging, fromDep := cfg.Debug.ClusterDefaults("staging", false)
	if !fromDep || !defStaging.Enabled || defStaging.NodeEnabled || defStaging.NodeNamespace != DefaultDebugNodeNamespace {
		t.Fatalf("staging defaults = %+v fromDep=%v", defStaging, fromDep)
	}
	defNew, fromDep := cfg.Debug.ClusterDefaults("brand-new", false)
	if fromDep || defNew.Enabled || defNew.NodeEnabled || defNew.NodeNamespace != DefaultDebugNodeNamespace {
		t.Fatalf("brand-new defaults = %+v fromDep=%v", defNew, fromDep)
	}
}

func TestDebugClusterHelmFields(t *testing.T) {
	yes := true
	d := Debug{
		NodeEnabled: true, NodeNamespace: "ops",
		Clusters: map[string]ClusterDebugDefaults{
			"prod":    {Enabled: &yes, Node: &ClusterDebugNodeDefaults{Enabled: &yes, Namespace: "dbg"}},
			"staging": {Node: &ClusterDebugNodeDefaults{}},
		},
	}
	for id, want := range map[string][]string{
		"":        {DebugFieldNodeEnabled, DebugFieldNodeNamespace},
		"prod":    {DebugFieldEnabled, DebugFieldNodeEnabled, DebugFieldNodeNamespace},
		"staging": nil,
		"other":   nil,
	} {
		if got := d.ClusterHelmFields(id); !slices.Equal(got, want) {
			t.Errorf("%q: %v, want %v", id, got, want)
		}
	}
	// The defaults the chart ships set nothing.
	if got := (Debug{NodeNamespace: DefaultDebugNodeNamespace}).ClusterHelmFields("default"); got != nil {
		t.Errorf("defaults: %v", got)
	}
	// "" is the primary cluster for the defaults too.
	if s, from := d.ClusterDefaults("", false); !from || !s.NodeEnabled || s.NodeNamespace != "ops" {
		t.Errorf("%+v %v", s, from)
	}
}

func TestImageDomains(t *testing.T) {
	for d, want := range map[string]bool{
		"registry.example.com":           true,
		"[::1]":                          true,
		"":                               false,
		strings.Repeat("a.", 127) + "a":  false,
		"[]":                             false,
		"[::1":                           false,
		"[::1]5000":                      false,
		"[::1]:x":                        false,
		"[::g]":                          false,
		"[1.2]":                          false,
		":5000":                          false,
		".example.com":                   false,
		"example.com.":                   false,
		"a..b":                           false,
		strings.Repeat("a", 64) + ".com": false,
		"-a.com":                         false,
		"host:123456":                    false,
	} {
		if got := validImageDomain(d); got != want {
			t.Errorf("validImageDomain(%q) = %v", d, got)
		}
	}
}

func TestDebugImageRowsThatAreRefused(t *testing.T) {
	if _, err := ValidateDebugImageDescription("\xff"); err == nil || !strings.Contains(err.Error(), "UTF-8") {
		t.Errorf("not UTF-8: %v", err)
	}
	if got := MarshalDebugImages(nil); got != "[]" {
		t.Errorf("no images: %q", got)
	}
	for in, want := range map[string]string{
		`[{}`:            "invalid debug images JSON list",
		`[] {}`:          "trailing data",
		`["nope image"]`: `row 1: invalid image reference "nope image"`,
		`[{"image":1}]`:  "row 1",
		`[true]`:         "row 1: expected",
	} {
		if _, err := ParseDebugImages(in); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", in, err, want)
		}
	}
	if m, err := ParseDebugClusters("  "); err != nil || m != nil {
		t.Errorf("no clusters: %v %v", m, err)
	}
	if m, err := ParseDebugClusters("{}"); err != nil || m != nil {
		t.Errorf("empty clusters: %v %v", m, err)
	}
}

func TestDebugValidateHandBuilt(t *testing.T) {
	// A config with only a role left out gets the default role.
	d := DefaultDebug()
	d.NodeRole = ""
	if err := d.validate(); err != nil || d.NodeRole != DefaultDebugNodeRole {
		t.Fatalf("%q %v", d.NodeRole, err)
	}
	many := make([]DebugImage, MaxDebugImages+1)
	for _, c := range []struct {
		name, want string
		change     func(*Debug)
	}{
		{"role", "--debug-node-role", func(d *Debug) { d.NodeRole = "viewer" }},
		{"too many images", "at most 32", func(d *Debug) { d.Images = many }},
		{"bad image", "invalid image reference", func(d *Debug) { d.Images = []DebugImage{{Image: "Bad"}} }},
		{"cluster id", "invalid cluster id", func(d *Debug) { d.Clusters = map[string]ClusterDebugDefaults{"Bad_ID": {}} }},
		{"cluster namespace", "node.namespace", func(d *Debug) {
			d.Clusters = map[string]ClusterDebugDefaults{"prod": {Node: &ClusterDebugNodeDefaults{Namespace: "Bad_NS"}}}
		}},
	} {
		d := DefaultDebug()
		c.change(&d)
		if err := d.validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	// Namespaces of clusters are trimmed.
	d = DefaultDebug()
	d.Clusters = map[string]ClusterDebugDefaults{"prod": {Node: &ClusterDebugNodeDefaults{Namespace: " dbg "}}}
	if err := d.validate(); err != nil || d.Clusters["prod"].Node.Namespace != "dbg" {
		t.Fatalf("%+v %v", d.Clusters["prod"].Node, err)
	}
}
