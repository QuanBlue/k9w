package config

import (
	"flag"
	"io"
	"testing"
	"time"
)

func TestRightSizingFlags(t *testing.T) {
	parse := func(env map[string]string, args ...string) (bool, *RightSizing, error) {
		fs := flag.NewFlagSet("k9w", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		on := true
		v, err := rightSizingFlags(fs, func(k string) string { return env[k] }, &on)
		if err != nil {
			return false, nil, err
		}
		if err := fs.Parse(args); err != nil {
			return false, nil, err
		}
		return on, v, v.validate(on)
	}
	on, v, err := parse(nil)
	if err != nil || !on || *v != (RightSizing{time.Minute, 30}) {
		t.Fatal(on, v, err)
	}
	_, v, err = parse(map[string]string{"K9W_RIGHTSIZING_SAMPLE_INTERVAL": "2m", "K9W_RIGHTSIZING_RETENTION_DAYS": "14"})
	if err != nil || *v != (RightSizing{2 * time.Minute, 14}) {
		t.Fatal(v, err)
	}
	if on, _, err = parse(map[string]string{"K9W_RIGHTSIZING": "false"}); err != nil || on {
		t.Fatal(on, err)
	}
	for _, env := range []string{"K9W_RIGHTSIZING", "K9W_RIGHTSIZING_SAMPLE_INTERVAL", "K9W_RIGHTSIZING_RETENTION_DAYS"} {
		if _, _, err := parse(map[string]string{env: "x"}); err == nil {
			t.Error(env, "accepted")
		}
	}
	for _, args := range [][]string{{"--rightsizing-sample-interval=1s"}, {"--rightsizing-retention-days=0"}, {"--rightsizing-retention-days=31"}} {
		if _, _, err := parse(nil, args...); err == nil {
			t.Error(args, "accepted")
		}
	}
	// While the feature is off they are brought into the bounds: the console can turn it on.
	if _, v, err := parse(nil, "--rightsizing=false", "--rightsizing-retention-days=90", "--rightsizing-sample-interval=1s"); err != nil || *v != (RightSizing{30 * time.Second, 30}) {
		t.Error(v, err)
	}
}
