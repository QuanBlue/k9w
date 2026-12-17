package ai

import (
	"context"
	"errors"
	"slices"
	"testing"
)

const fileFieldsYAML = `
providers:
  - id: claude
    type: anthropic
    apiKeyEnv: CLAUDE_KEY
    models:
      - id: claude-sonnet
limits:
  requestsPerMinute: 5
`

func TestFileFieldsLists(t *testing.T) {
	c, err := ParseConfig([]byte(fileFieldsYAML), func(string) string { return "sk-test" }, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"providers", "limits.requestsPerMinute"}; !slices.Equal(c.FileFields, want) {
		t.Fatalf("FileFields %v, want %v", c.FileFields, want)
	}
	all := fileFields([]byte("providers: []\nallowedGroups: [k9w:editor]\nlimits: {tokensPerDay: 1, toolCallsPerTurn: 2, compactAt: 3, keepToolResults: 4}\nownKeyLimits: {requestsPerMinute: 1, tokensPerDay: 2}\ngroupLimits: {}\nuserLimits: {}\nguard: strict\nmetrics: {}\n"))
	want := []string{"providers", "allowedGroups", "limits.tokensPerDay", "limits.toolCallsPerTurn", "limits.compactAt", "limits.keepToolResults",
		"ownKeyLimits.requestsPerMinute", "ownKeyLimits.tokensPerDay", "groupLimits", "userLimits", "guard", "metrics"}
	if !slices.Equal(all, want) {
		t.Fatalf("fileFields %v, want %v", all, want)
	}
	if fileFields([]byte("not: [yaml")) != nil {
		t.Fatal("bad yaml lists fields")
	}
}

// A field the file sets is refused in the console; the others are stored as
// per-field overrides and the file's fields keep following it.
func TestPutConfigRefusesFileFields(t *testing.T) {
	file, err := ParseConfig([]byte(fileFieldsYAML), func(string) string { return "sk-test" }, nil)
	if err != nil {
		t.Fatal(err)
	}
	e := newAdminEnv(t, file)
	ctx := context.Background()
	v := e.adm.View(ctx)
	if !slices.Equal(v.FileFields, []string{"providers", "limits.requestsPerMinute"}) {
		t.Fatalf("view FileFields %v", v.FileFields)
	}

	d := v.Config
	d.Limits.TokensPerDay = 1234
	d.Guard = GuardStrict
	if _, _, err := e.adm.PutConfig(ctx, d); err != nil {
		t.Fatalf("unset fields refused: %v", err)
	}
	v = e.adm.View(ctx)
	if got := v.OverriddenFields; !slices.Equal(got, []string{"limits.tokensPerDay", "guard"}) {
		t.Fatalf("overridden %v", got)
	}

	d = v.Config
	d.Limits.RequestsPerMinute = 99
	if _, _, err := e.adm.PutConfig(ctx, d); !errors.Is(err, ErrFileField) {
		t.Fatalf("file-set limit changed: %v", err)
	}
	d = v.Config
	d.Providers[0].Label = "other"
	if _, _, err := e.adm.PutConfig(ctx, d); !errors.Is(err, ErrFileField) {
		t.Fatalf("file-set providers changed: %v", err)
	}
	if e.adm.View(ctx).Config.Limits.RequestsPerMinute != 5 {
		t.Fatal("a refused change was stored")
	}
}

// A console value stored on a file-set field before the rule (a legacy whole
// document) still applies; a save that keeps it unchanged passes, one that
// changes it is refused, and Reset brings the file back.
func TestPutConfigKeepsOlderOverrideOfFileField(t *testing.T) {
	file, err := ParseConfig([]byte(fileFieldsYAML), func(string) string { return "sk-test" }, nil)
	if err != nil {
		t.Fatal(err)
	}
	e := newAdminEnv(t, file)
	ctx := context.Background()
	file.FileFields = nil // as before the rule: the console could change everything
	d := e.adm.View(ctx).Config
	d.Limits.RequestsPerMinute = 50
	if _, _, err := e.adm.PutConfig(ctx, d); err != nil {
		t.Fatal(err)
	}
	file.FileFields = []string{"providers", "limits.requestsPerMinute"}

	v := e.adm.View(ctx)
	if v.Config.Limits.RequestsPerMinute != 50 {
		t.Fatalf("older override not applied: %d", v.Config.Limits.RequestsPerMinute)
	}
	d = v.Config
	d.Limits.TokensPerDay = 77
	if _, _, err := e.adm.PutConfig(ctx, d); err != nil {
		t.Fatalf("save keeping the older override: %v", err)
	}
	d = e.adm.View(ctx).Config
	d.Limits.RequestsPerMinute = 51
	if _, _, err := e.adm.PutConfig(ctx, d); !errors.Is(err, ErrFileField) {
		t.Fatalf("changed older override: %v", err)
	}
	// Going back to the file's value is allowed.
	d.Limits.RequestsPerMinute = 5
	if _, _, err := e.adm.PutConfig(ctx, d); err != nil {
		t.Fatalf("back to the file value: %v", err)
	}
	if _, err := e.adm.ResetConfig(ctx); err != nil {
		t.Fatal(err)
	}
}
