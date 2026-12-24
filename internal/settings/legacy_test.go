package settings

import (
	"testing"

	"github.com/QuanBlue/k9w/internal/config"
)

func TestDebugNodeRoleDefaults(t *testing.T) {
	cfg := &config.Config{}
	if got := Value(cfg, "debug-node-role"); got != config.DefaultDebugNodeRole {
		t.Error(got)
	}
}

func TestDebugImagesThatNeedNoRewrite(t *testing.T) {
	// Already a list, or not readable: config.Load is the one to report it.
	for _, v := range []string{`["a/b"]`, "not an image!"} {
		f := &File{Values: map[string]string{"debug-images": v}}
		migrateDebugImages(f)
		if got := f.Values["debug-images"]; got != v {
			t.Errorf("%q became %q", v, got)
		}
	}
}

func TestLegacyDebugWithoutAStoreOrFile(t *testing.T) {
	var none *Store
	if got := none.LegacyDebug(); got != (LegacyDebug{}) {
		t.Error(got)
	}
	s := NewStore("unused")
	s.captureLegacyDebug(nil)
	if s.LegacyDebug().HasNodeSettings() {
		t.Error("captured from nothing")
	}
}
