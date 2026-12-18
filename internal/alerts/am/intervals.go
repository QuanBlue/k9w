package am

import (
	"github.com/prometheus/alertmanager/config"
	"github.com/prometheus/alertmanager/timeinterval"
)

// Intervener holds the time_intervals of a configuration (and the older
// mute_time_intervals), as upstream's coordinator builds it.
func Intervener(cfg *config.Config) *timeinterval.Intervener {
	ti := map[string][]timeinterval.TimeInterval{}
	for _, m := range cfg.MuteTimeIntervals {
		ti[m.Name] = m.TimeIntervals
	}
	for _, t := range cfg.TimeIntervals {
		ti[t.Name] = t.TimeIntervals
	}
	return timeinterval.NewIntervener(ti)
}
