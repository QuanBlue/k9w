package ai

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestPerFieldOverridesLetHelmUpgradesFlowThrough(t *testing.T) {
	ctx := context.Background()
	fileV1 := &Config{
		Providers: []ProviderConfig{{
			ID: "corp", Type: "openai", BaseURL: "https://llm.example.com/v1",
			AllowUserKeys: true, key: secretFile,
			Models: []ModelConfig{{ID: "m1"}},
		}},
		AllowedGroups: []string{"k9w:editor", "k9w:super-admin"},
		Limits: Limits{
			RequestsPerMinute: 20,
			TokensPerDay:      2_000_000,
			ToolCallsPerTurn:  25,
		},
		Guard: "standard",
	}
	e := newAdminEnv(t, fileV1)

	// Admin changes ONLY requestsPerMinute from 20 -> 50.
	doc := e.adm.View(ctx).Config
	doc.Limits.RequestsPerMinute = 50
	if _, _, err := e.adm.PutConfig(ctx, doc); err != nil {
		t.Fatal(err)
	}

	// Verify stored entry is partial and only overrides limits.requestsPerMinute.
	snap, err := e.b.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(snap.Data[entryConfig], &raw); err != nil {
		t.Fatal(err)
	}
	if raw["_partial"] != true {
		t.Fatalf("expected _partial:true, got %v", raw)
	}
	if _, has := raw["providers"]; has {
		t.Fatalf("unchanged providers should not be stored in override: %v", raw)
	}
	if _, has := raw["guard"]; has {
		t.Fatalf("unchanged guard should not be stored in override: %v", raw)
	}
	v := e.adm.View(ctx)
	if v.Source != SourceWeb || !slices.Equal(v.OverriddenFields, []string{"limits.requestsPerMinute"}) {
		t.Fatalf("view source=%s overriddenFields=%v", v.Source, v.OverriddenFields)
	}

	// Simulate helm upgrade changing providers, guard, and toolCallsPerTurn.
	fileV2 := &Config{
		Providers: []ProviderConfig{
			{
				ID: "corp", Type: "openai", BaseURL: "https://llm.example.com/v1",
				AllowUserKeys: true, key: secretFile,
				Models: []ModelConfig{{ID: "m1"}, {ID: "m2"}},
			},
			{
				ID: "extra", Type: "openai", BaseURL: "https://extra.example.com/v1",
				Models: []ModelConfig{{ID: "e1"}},
			},
		},
		AllowedGroups: []string{"k9w:editor", "k9w:super-admin"},
		Limits: Limits{
			RequestsPerMinute: 10, // overridden by console (50)
			TokensPerDay:      2_000_000,
			ToolCallsPerTurn:  40, // not overridden -> flows through
		},
		Guard: "strict", // not overridden -> flows through
	}
	upgraded := e.restart(fileV2)
	uv := upgraded.adm.View(ctx)
	if uv.Source != SourceWeb {
		t.Fatalf("expected SourceWeb, got %s", uv.Source)
	}
	if len(uv.Config.Providers) != 2 || len(uv.Config.Providers[0].Models) != 2 {
		t.Fatalf("helm upgrade providers did not flow through: %+v", uv.Config.Providers)
	}
	if uv.Config.Guard != "strict" {
		t.Fatalf("helm upgrade guard did not flow through: %q", uv.Config.Guard)
	}
	if uv.Config.Limits.ToolCallsPerTurn != 40 {
		t.Fatalf("helm upgrade toolCallsPerTurn did not flow through: %d", uv.Config.Limits.ToolCallsPerTurn)
	}
	if uv.Config.Limits.RequestsPerMinute != 50 {
		t.Fatalf("console override requestsPerMinute was lost: %d", uv.Config.Limits.RequestsPerMinute)
	}

	// Saving requestsPerMinute back to Helm's value (10) clears entryConfig completely.
	back := uv.Config
	back.Limits.RequestsPerMinute = 10
	if _, _, err := upgraded.adm.PutConfig(ctx, back); err != nil {
		t.Fatal(err)
	}
	if v2 := upgraded.adm.View(ctx); v2.Source != SourceFile || len(v2.OverriddenFields) != 0 {
		t.Fatalf("saving Helm values should clear override: source=%s overridden=%v", v2.Source, v2.OverriddenFields)
	}
}

func TestStaleGroupsReportedAndInvalidConfigFailsClosed(t *testing.T) {
	ctx := context.Background()
	file := &Config{
		Providers: []ProviderConfig{{
			ID: "file-prov", Type: "openai", BaseURL: "https://llm.example.com/v1",
			Models: []ModelConfig{{ID: "m1"}},
		}},
		AllowedGroups: []string{"k9w:editor", "k9w:super-admin"},
	}
	e := newAdminEnv(t, file)
	e.allow = append(e.allow, "team-ops")

	doc := e.adm.View(ctx).Config
	doc.AllowedGroups = []string{"team-ops"}
	doc.GroupLimits = map[string]RateLimits{"team-ops": {RequestsPerMinute: 5}}
	if _, _, err := e.adm.PutConfig(ctx, doc); err != nil {
		t.Fatal(err)
	}

	// Shrink auth.groups by removing team-ops.
	e.allow = slices.DeleteFunc(slices.Clone(e.allow), func(g string) bool { return g == "team-ops" })
	v := e.adm.View(ctx)
	if !slices.Contains(v.StaleGroups, "team-ops") {
		t.Fatalf("expected team-ops in StaleGroups, got %v", v.StaleGroups)
	}
	if e.svc.Allowed(kube.Identity{Username: "u", Groups: []string{"team-ops"}}) {
		t.Fatal("removed group must not be allowed")
	}

	// If allowlist no longer contains even k9w:super-admin so validation fails, fail closed (do NOT fall back to file).
	e.allow = []string{"other-group"}
	v2 := e.adm.View(ctx)
	if v2.ConfigWarning == "" {
		t.Fatalf("expected ConfigWarning when stored web config fails validation, got empty")
	}
	if len(v2.Config.Providers) != 0 {
		t.Fatalf("must fail closed with no providers rather than falling back to file config: %+v", v2.Config.Providers)
	}

	// Corrupt JSON in entryConfig also fails closed instead of falling back to file config.
	snap, err := e.b.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.b.Save(ctx, snap, map[string][]byte{entryConfig: []byte("{corrupt")}); err != nil {
		t.Fatal(err)
	}
	corrupted := e.restart(file)
	cv := corrupted.adm.View(ctx)
	if cv.ConfigWarning == "" || !strings.Contains(cv.ConfigWarning, "unreadable") {
		t.Fatalf("expected unreadable ConfigWarning, got %q", cv.ConfigWarning)
	}
	if len(cv.Config.Providers) != 0 || cv.Source != SourceWeb {
		t.Fatalf("corrupt config must fail closed: source=%s providers=%+v", cv.Source, cv.Config.Providers)
	}
	_ = store.ErrConflict
}
