package config

import (
	"io"
	"strings"
	"testing"
)

func loadWith(env map[string]string, args ...string) (*Config, error) {
	return Load(append([]string{"--dev-kubeconfig=/tmp/kc"}, args...), func(k string) string { return env[k] }, io.Discard)
}

func TestTerminalValueParsers(t *testing.T) {
	for _, c := range []struct {
		in   string
		want int
		ok   bool
	}{{" 5 ", 5, true}, {"0", 0, false}, {"five", 0, false}, {"100000", 100000, false}} {
		got, err := ParseTerminalMaxSessions(c.in)
		if (err == nil) != c.ok || got != c.want {
			t.Errorf("sessions %q = %d %v", c.in, got, err)
		}
	}
	for _, c := range []struct {
		in   string
		want int64
		ok   bool
	}{{" 1048576 ", 1 << 20, true}, {"0", 0, false}, {"1MiB", 0, false}, {"1", 1, false}} {
		got, err := ParseTerminalFileMaxBytes(c.in)
		if (err == nil) != c.ok || got != c.want {
			t.Errorf("file max %q = %d %v", c.in, got, err)
		}
	}
}

func TestTerminalLimitsDefaultWhenUnset(t *testing.T) {
	var none *Config
	for _, c := range []*Config{none, {}} {
		if c.TerminalSessions() != DefaultTerminalMaxSessions || c.TerminalFileMax() != DefaultTerminalFileMaxBytes {
			t.Errorf("%+v: %d %d", c, c.TerminalSessions(), c.TerminalFileMax())
		}
	}
	c := &Config{TerminalMaxSessions: 3, TerminalFileMaxBytes: 2 << 20}
	if c.TerminalSessions() != 3 || c.TerminalFileMax() != 2<<20 {
		t.Errorf("%d %d", c.TerminalSessions(), c.TerminalFileMax())
	}
}

func TestTerminalSettingsAreChecked(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"sessions not a number": {"K9W_TERMINAL_MAX_SESSIONS": "many"},
		"sessions zero":         {"K9W_TERMINAL_MAX_SESSIONS": "0"},
		"file not a number":     {"K9W_TERMINAL_FILE_MAX_BYTES": "big"},
		"file zero":             {"K9W_TERMINAL_FILE_MAX_BYTES": "0"},
	} {
		if _, err := loadWith(env); err == nil || !strings.Contains(strings.ToLower(err.Error()), "terminal") {
			t.Errorf("%s: %v", name, err)
		}
	}
	c, err := loadWith(nil)
	if err != nil {
		t.Fatal(err)
	}
	c.TerminalMaxSessions = -1
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "--terminal-max-sessions") {
		t.Errorf("sessions: %v", err)
	}
	c.TerminalMaxSessions, c.TerminalFileMaxBytes = 0, -1
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "--terminal-file-max-bytes") {
		t.Errorf("file: %v", err)
	}
}

func TestLoadReportsBadEnvironmentValues(t *testing.T) {
	for key, val := range map[string]string{
		"K9W_PROTECT_SYSTEM_NAMESPACES": "nope",
		"K9W_FEATURE_DEBUG":             "nope",
		"K9W_DEBUG_SWEEPER":             "nope",
		"K9W_DEBUG_POD_TTL":             "soon",
	} {
		if _, err := loadWith(map[string]string{key: val}); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%s=%s: %v", key, val, err)
		}
	}
	c, err := loadWith(map[string]string{"K9W_DEBUG_NODE_ROLE": DebugNodeRoleSuperAdmin})
	if err != nil || c.Debug.NodeRole != DebugNodeRoleSuperAdmin {
		t.Fatalf("node role from the environment: %v", err)
	}
	if _, err := loadWith(nil, "--debug-node-role=viewer"); err == nil || !strings.Contains(err.Error(), "--debug-node-role") {
		t.Errorf("unknown node role: %v", err)
	}
}
