package main

import (
	"errors"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/config"
)

const liveGroups = "k9w:super-admin,k9w:editor,k9w:viewer,team-a"

// The groups API saves the allowlist while the app runs. A restart that fails
// and falls back to the start-time settings must keep it.
func TestFallbackKeepsGroupsCreatedSinceStart(t *testing.T) {
	h := startSup(t, nil)
	h.apps.setFail(func(c *config.Config) error {
		if !c.Features.ReadOnly {
			return errors.New("boom")
		}
		return nil
	})
	setValues(t, h.st, map[string]string{"groups": liveGroups, "read-only": "false"}, nil)
	h.sup.Restart("test")
	h.waitFor(h.addr, "gen=2 idle=30m0s") // read-only back to its default, in a new generation
	f, _ := h.st.Load()
	if f.Values["groups"] != liveGroups {
		t.Fatalf("the fallback dropped the live allowlist: %+v", f.Values)
	}
	if _, ok := f.Values["read-only"]; ok {
		t.Fatalf("the failing change stayed: %+v", f.Values)
	}
	if got := rollbacks(h); len(got) != 1 || got[0] != "read-only" {
		t.Fatalf("rollback audit %v (groups did not change, so only read-only is rolled back)", got)
	}
}

// When nothing can start, the file is made to match the running app, except for
// the allowlist, which is live and not the start-time one.
func TestFailedRestartKeepsLiveGroups(t *testing.T) {
	h := startSup(t, nil, "--session-idle-timeout=40m")
	setValues(t, h.st, map[string]string{"groups": liveGroups, "session-idle-timeout": "45m"}, nil)
	h.apps.setFail(func(*config.Config) error { return errors.New("boom") })
	h.sup.Restart("test")
	time.Sleep(200 * time.Millisecond)
	if got := get(h.addr); got != "gen=1 idle=40m0s" {
		t.Fatalf("the running server changed: %q", got)
	}
	f, _ := h.st.Load()
	if f.Values["groups"] != liveGroups || len(f.Values) != 1 {
		t.Fatalf("file %+v", f.Values)
	}
}

func TestKeepLiveGroups(t *testing.T) {
	got := keepLiveGroups(map[string]string{"groups": "old", "a": "1"}, map[string]string{"groups": "new", "b": "2"})
	if got["groups"] != "new" || got["a"] != "1" || len(got) != 2 {
		t.Fatalf("%v", got)
	}
	got = keepLiveGroups(map[string]string{"groups": "old"}, map[string]string{})
	if _, ok := got["groups"]; ok {
		t.Fatalf("%v", got)
	}
	if got = keepLiveGroups(nil, nil); got == nil {
		t.Fatal("nil map")
	}
}
