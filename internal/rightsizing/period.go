package rightsizing

// The period the statistics are computed over, and which sources can answer
// it. Kept apart from the engine: the sources a period needs will grow
// (VictoriaMetrics, per cluster).

import (
	"fmt"
	"strings"
	"time"
)

// Period is a window of usage: "1d", "7d", "30d", "90d" or "180d".
type Period string

// Periods, shortest first. The first three can come from k9w's own samples
// (kept up to 30 days); the longer ones need a Prometheus.
const (
	Day           Period = "1d"
	Week          Period = "7d"
	Month         Period = "30d"
	Quarter       Period = "90d"
	HalfYear      Period = "180d"
	DefaultPeriod        = Week
)

var allPeriods = []Period{Day, Week, Month, Quarter, HalfYear}

// MaxOwnDays is the longest period k9w's own samples can answer.
const MaxOwnDays = 30

// ParsePeriod validates a period; "" is the default.
func ParsePeriod(s string) (Period, error) {
	if s == "" {
		return DefaultPeriod, nil
	}
	for _, p := range allPeriods {
		if string(p) == s {
			return p, nil
		}
	}
	return "", fmt.Errorf("period must be one of %s", joinPeriods(allPeriods))
}

// Window is the length of the period.
func (p Period) Window() time.Duration {
	var d int
	fmt.Sscanf(string(p), "%dd", &d)
	return time.Duration(d) * 24 * time.Hour
}

// Hours is the length of the period in hours.
func (p Period) Hours() int { return int(p.Window() / time.Hour) }

// NeedsPrometheus: only a Prometheus keeps data this long.
func (p Period) NeedsPrometheus() bool { return p.Window() > MaxOwnDays*24*time.Hour }

// PeriodsFor are the periods a source can answer.
func PeriodsFor(source string) []Period {
	if source == SourcePrometheus {
		return allPeriods
	}
	var out []Period
	for _, p := range allPeriods {
		if !p.NeedsPrometheus() {
			out = append(out, p)
		}
	}
	return out
}

// CheckPeriod refuses a period the source cannot answer.
func CheckPeriod(p Period, source string) error {
	if p.NeedsPrometheus() && source != SourcePrometheus {
		return fmt.Errorf("a period of %s needs a Prometheus: k9w's own samples cover %d days", p, MaxOwnDays)
	}
	return nil
}

func joinPeriods(ps []Period) string {
	s := make([]string, len(ps))
	for i, p := range ps {
		s[i] = string(p)
	}
	return strings.Join(s, ", ")
}
