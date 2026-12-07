package config

import (
	"io"
	"strings"
	"testing"
)

// A bad value of one feature's environment is an error that names it, whatever
// the settings read after it.
func TestBadFeatureEnv(t *testing.T) {
	for _, name := range []string{"K9W_RIGHTSIZING", "K9W_RIGHTSIZING_SAMPLE_INTERVAL", "K9W_ALERTS"} {
		env := func(k string) string {
			if k == name {
				return "nonsense"
			}
			return ""
		}
		if _, err := Load([]string{"--dev-kubeconfig=/unused"}, env, io.Discard); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
