package am

import (
	"slices"
	"time"

	"github.com/prometheus/alertmanager/alert"
	amcommoncfg "github.com/prometheus/alertmanager/config/common"
	"github.com/prometheus/alertmanager/inhibit"
	"github.com/prometheus/common/model"
)

// Inhibition answers which alerts the inhibit_rules mute, from a set of
// alerts at a time given by the caller. The rules are upstream's
// (inhibit.NewInhibitRule); only the evaluation is k9w's, because upstream's
// Inhibitor reads the wall clock and a background cache, while k9w evaluates
// at the time of its own clock and on any replica from the stored alerts.
// The semantics are those of inhibit.Inhibitor.Mutes (Apache-2.0, Prometheus
// Authors): a target is muted by a firing source alert that matches the
// source matchers and has the same values of the equal labels; an alert that
// matches both sides does not mute alerts that also match both sides.
type Inhibition struct {
	rules   []*inhibit.InhibitRule
	sources [][]*alert.Alert
	now     time.Time
}

// NewInhibition prepares rules over alerts at now.
func NewInhibition(rules []amcommoncfg.InhibitRule, alerts []*alert.Alert, now time.Time) *Inhibition {
	in := &Inhibition{now: now}
	for _, cr := range rules {
		r := inhibit.NewInhibitRule(cr)
		var src []*alert.Alert
		for _, a := range alerts {
			if !a.ResolvedAt(now) && r.SourceMatchers.Matches(a.Labels) {
				src = append(src, a)
			}
		}
		in.rules = append(in.rules, r)
		in.sources = append(in.sources, src)
	}
	return in
}

// By returns the fingerprints of the alerts that inhibit ls, sorted; none
// when it is not inhibited.
func (in *Inhibition) By(ls model.LabelSet) []string {
	if in == nil {
		return nil
	}
	fp := ls.Fingerprint()
	var out []string
	for i, r := range in.rules {
		if !r.TargetMatchers.Matches(ls) {
			continue
		}
		twoSided := r.SourceMatchers.Matches(ls)
		for _, a := range in.sources[i] {
			if a.Fingerprint() == fp {
				continue
			}
			if twoSided && r.TargetMatchers.Matches(a.Labels) {
				continue
			}
			if !equalOn(r.Equal, a.Labels, ls) {
				continue
			}
			if s := a.Fingerprint().String(); !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
	}
	slices.Sort(out)
	return out
}

// Mutes says whether ls is inhibited.
func (in *Inhibition) Mutes(ls model.LabelSet) bool { return len(in.By(ls)) > 0 }

func equalOn(names map[model.LabelName]struct{}, a, b model.LabelSet) bool {
	for n := range names {
		if a[n] != b[n] {
			return false
		}
	}
	return true
}
