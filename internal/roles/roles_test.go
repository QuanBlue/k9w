package roles

import (
	"slices"
	"testing"
)

func TestIsSuperAdmin(t *testing.T) {
	tests := []struct {
		name   string
		groups []string
		want   bool
	}{
		{name: "nil", groups: nil, want: false},
		{name: "empty", groups: []string{}, want: false},
		{name: "other groups", groups: []string{"devs", LegacyAdmin, ClusterAdmin}, want: false},
		{name: "super admin", groups: []string{"devs", SuperAdmin}, want: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsSuperAdmin(tc.groups); got != tc.want {
				t.Fatalf("IsSuperAdmin(%v) = %v, want %v", tc.groups, got, tc.want)
			}
		})
	}
}

func TestMigrateGroups(t *testing.T) {
	tests := []struct {
		name        string
		in          []string
		want        []string
		wantChanged bool
		wantNil     bool
	}{
		{
			name:        "nil stays nil",
			in:          nil,
			want:        nil,
			wantChanged: false,
			wantNil:     true,
		},
		{
			name:        "unchanged groups",
			in:          []string{"devs", SuperAdmin},
			want:        []string{"devs", SuperAdmin},
			wantChanged: false,
		},
		{
			name:        "legacy admin becomes super admin",
			in:          []string{"devs", LegacyAdmin, "ops"},
			want:        []string{"devs", SuperAdmin, "ops"},
			wantChanged: true,
		},
		{
			name:        "legacy app admin dropped",
			in:          []string{"devs", LegacyAppAdmin, "ops"},
			want:        []string{"devs", "ops"},
			wantChanged: true,
		},
		{
			name:        "deduplicates after migration preserving order",
			in:          []string{SuperAdmin, LegacyAdmin, "devs", LegacyAppAdmin, "devs"},
			want:        []string{SuperAdmin, "devs"},
			wantChanged: true,
		},
		{
			name:        "only legacy app admin becomes empty non-nil",
			in:          []string{LegacyAppAdmin},
			want:        []string{},
			wantChanged: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, changed := MigrateGroups(tc.in)
			if changed != tc.wantChanged {
				t.Fatalf("MigrateGroups(%v) changed = %v, want %v", tc.in, changed, tc.wantChanged)
			}
			if tc.wantNil && got != nil {
				t.Fatalf("MigrateGroups(nil) = %v, want nil", got)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("MigrateGroups(%v) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestLegacy(t *testing.T) {
	if !Legacy(LegacyAdmin) {
		t.Fatalf("Legacy(%q) = false, want true", LegacyAdmin)
	}
	if !Legacy(LegacyAppAdmin) {
		t.Fatalf("Legacy(%q) = false, want true", LegacyAppAdmin)
	}
	for _, g := range []string{"", SuperAdmin, ClusterAdmin, "devs"} {
		if Legacy(g) {
			t.Fatalf("Legacy(%q) = true, want false", g)
		}
	}
}
