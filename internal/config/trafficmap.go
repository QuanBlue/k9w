package config

import (
	"flag"
	"fmt"
	"strconv"
	"strings"
)

// TrafficMap configures the service-to-service traffic map; whether the feature
// is on by default is Features.TrafficMap.
type TrafficMap struct {
	// Source selects which metric source k9w reads: auto, otel, or obi
	// (--traffic-map-source).
	Source string
}

// Traffic map source values and default.
const (
	TrafficMapSourceAuto    = "auto"
	TrafficMapSourceOTel    = "otel"
	TrafficMapSourceOBI     = "obi"
	DefaultTrafficMapSource = "auto"
)

// ValidTrafficMapSource reports whether s is one of auto, otel, or obi.
func ValidTrafficMapSource(s string) bool {
	switch s {
	case TrafficMapSourceAuto, TrafficMapSourceOTel, TrafficMapSourceOBI:
		return true
	}
	return false
}

// trafficMapFlags registers --traffic-map and --traffic-map-source; on is the feature.
func trafficMapFlags(fs *flag.FlagSet, getenv func(string) string, on *bool) (*TrafficMap, error) {
	v := &TrafficMap{Source: DefaultTrafficMapSource}
	var err error
	if s := getenv("K9W_TRAFFIC_MAP"); s != "" {
		if *on, err = strconv.ParseBool(s); err != nil {
			return nil, fmt.Errorf("K9W_TRAFFIC_MAP: %q is not true or false", s)
		}
	}
	if s := getenv("K9W_TRAFFIC_MAP_SOURCE"); s != "" {
		v.Source = strings.TrimSpace(s)
	}
	fs.BoolVar(on, "traffic-map", *on, "show which workloads call which from existing Prometheus metrics; off by default, and a super-admin can switch it per cluster in Admin > Clusters (env K9W_TRAFFIC_MAP)")
	fs.StringVar(&v.Source, "traffic-map-source", v.Source, "metrics source for the traffic map: auto, otel, or obi (env K9W_TRAFFIC_MAP_SOURCE)")
	return v, nil
}

// validate checks the traffic map source. Even while the feature is off, an
// invalid source is refused so a mistyped flag or env var is caught at startup.
func (v *TrafficMap) validate() error {
	v.Source = strings.TrimSpace(v.Source)
	if v.Source == "" {
		v.Source = DefaultTrafficMapSource
	}
	if !ValidTrafficMapSource(v.Source) {
		return fmt.Errorf("--traffic-map-source: %q must be auto, otel or obi", v.Source)
	}
	return nil
}
