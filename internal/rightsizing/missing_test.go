package rightsizing

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestMissingUsageSaysWhy(t *testing.T) {
	const probe = "count(container_memory_working_set_bytes)"
	for name, c := range map[string]struct {
		probe []Sample
		err   error
		want  string
	}{
		"not scraped": {nil, nil, NoContainerMetrics},
		"no labels":   {[]Sample{{Value: 40}}, nil, NoContainerLabels},
		"no answer":   {nil, errors.New("down"), ""},
	} {
		t.Run(name, func(t *testing.T) {
			now := time.Unix(1_700_000_000, 0)
			calls := 0
			e := New(Options{Now: func() time.Time { return now }})
			q := func(_ context.Context, expr string) ([]Sample, error) {
				if expr == probe {
					calls++
					return c.probe, c.err
				}
				return nil, nil
			}
			u, err := e.UsageFrom(context.Background(), "s", q, Month)
			if err != nil || u.Missing != c.want {
				t.Fatalf("missing %q, %v", u.Missing, err)
			}
			if got := u.Describe(nil); strings.Contains(got, "Note: ") != (c.want != "") {
				t.Errorf("describe: %q", got)
			}
			// A source that was just repaired is asked again after 30 s, not after 10 minutes.
			now = now.Add(promFailed + time.Second)
			_, _ = e.UsageFrom(context.Background(), "s", q, Month)
			if want := map[bool]int{true: 2, false: 1}[c.want != ""]; calls != want {
				t.Errorf("asked %d times, want %d", calls, want)
			}
		})
	}
}

func TestNoVolumeMetricsAreNamed(t *testing.T) {
	q := func(context.Context, string) ([]Sample, error) { return nil, nil }
	infos := []PVCInfo{{Namespace: "shop", Name: "data"}}
	if sec, _ := BuildPVCs(context.Background(), &Collector{}, "s", q, infos, Week.Window(), Params{}); !sec.Available || sec.NoData != NoVolumeMetrics {
		t.Errorf("section: %+v", sec)
	}
	if sec, _ := BuildPVCs(context.Background(), &Collector{}, "s", q, nil, Week.Window(), Params{}); sec.NoData != "" {
		t.Errorf("no volumes, but: %q", sec.NoData)
	}
}
