package ai

import (
	"slices"
	"testing"
)

// The group names of older releases in the file and in the stored document:
// k9w:admin is k9w:super-admin, k9w:app-admin is gone, and a list emptied by
// the migration or by the allowlist is never read as the (wider) defaults.
func TestLegacyGroupNames(t *testing.T) {
	const prov = "providers:\n  - id: p1\n    type: anthropic\n    apiKeyFile: /k/ok\n    models: [{id: m1}]\n"
	files := cfgFiles(map[string]string{"/k/ok": cfgTestKey})
	c, err := ParseConfig([]byte(prov+"allowedGroups: [k9w:admin, k9w:app-admin, k9w:viewer]\ngroupLimits:\n  k9w:admin: {requestsPerMinute: 5}\n  k9w:app-admin: {requestsPerMinute: 6}\n"), cfgEnv(nil), files)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c.AllowedGroups, []string{"k9w:super-admin", "k9w:viewer"}) || c.GroupLimits["k9w:super-admin"].RequestsPerMinute != 5 || len(c.GroupLimits) != 1 {
		t.Fatalf("%v %v", c.AllowedGroups, c.GroupLimits)
	}
	c, err = ParseConfig([]byte(prov+"allowedGroups: [k9w:app-admin]\n"), cfgEnv(nil), files)
	if err != nil || !slices.Equal(c.AllowedGroups, []string{"k9w:super-admin"}) {
		t.Fatalf("app-admin only: %v %v", c, err)
	}

	d, err := DecodeDoc([]byte(`{"allowedGroups":["k9w:admin"],"groupLimits":{"k9w:admin":{"requestsPerMinute":5}}}`))
	if err != nil || !slices.Equal(d.AllowedGroups, []string{"k9w:super-admin"}) || d.GroupLimits["k9w:super-admin"].RequestsPerMinute != 5 {
		t.Fatalf("doc: %+v %v", d, err)
	}
	allowlist := []string{"k9w:viewer", "k9w:editor", "k9w:super-admin"}
	d = ConfigDoc{AllowedGroups: []string{"k9w:app-admin"}}
	if dropped := d.prune(allowlist); len(dropped) != 0 || !slices.Equal(d.AllowedGroups, []string{"k9w:super-admin"}) {
		t.Fatalf("stored app-admin only: %v %v", d.AllowedGroups, dropped)
	}
	d = ConfigDoc{AllowedGroups: []string{"gone"}}
	if dropped := d.prune(allowlist); !slices.Equal(dropped, []string{"gone"}) || !slices.Equal(d.AllowedGroups, []string{"k9w:super-admin"}) {
		t.Fatalf("a dropped group: %v %v", d.AllowedGroups, dropped)
	}
}
