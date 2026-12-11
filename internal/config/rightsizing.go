package config

import (
	"errors"
	"flag"
	"fmt"
	"strconv"
	"time"
)

// RightSizing configures the sampling behind the right-sizing view; whether
// the feature is on is Features.RightSizing.
type RightSizing struct {
	// SampleInterval is how often metrics-server is read when no Prometheus
	// is configured (--rightsizing-sample-interval).
	SampleInterval time.Duration
	// RetentionDays is how many days of usage are kept (30 is what the longest
	// period of k9w's own samples needs)
	// (--rightsizing-retention-days).
	RetentionDays int
}

// Defaults and bounds of RightSizing.
const (
	DefaultRightSizingInterval  = time.Minute
	DefaultRightSizingRetention = 30

	minRightSizingInterval  = 30 * time.Second
	maxRightSizingInterval  = 10 * time.Minute
	maxRightSizingRetention = 30
)

// rightSizingFlags registers the --rightsizing* flags; on is the feature.
func rightSizingFlags(fs *flag.FlagSet, getenv func(string) string, on *bool) (*RightSizing, error) {
	v := &RightSizing{SampleInterval: DefaultRightSizingInterval, RetentionDays: DefaultRightSizingRetention}
	var err error
	if s := getenv("K9W_RIGHTSIZING"); s != "" {
		if *on, err = strconv.ParseBool(s); err != nil {
			return nil, fmt.Errorf("K9W_RIGHTSIZING: %q is not true or false", s)
		}
	}
	if s := getenv("K9W_RIGHTSIZING_SAMPLE_INTERVAL"); s != "" {
		if v.SampleInterval, err = time.ParseDuration(s); err != nil {
			return nil, fmt.Errorf("K9W_RIGHTSIZING_SAMPLE_INTERVAL: %q is not a duration", s)
		}
	}
	if s := getenv("K9W_RIGHTSIZING_RETENTION_DAYS"); s != "" {
		if v.RetentionDays, err = strconv.Atoi(s); err != nil {
			return nil, fmt.Errorf("K9W_RIGHTSIZING_RETENTION_DAYS: %q is not a number", s)
		}
	}
	fs.BoolVar(on, "rightsizing", *on, "compare the CPU and memory requests of workloads with their use and suggest better values; off by default, and a super-admin can switch it in Admin > Clusters (env K9W_RIGHTSIZING)")
	fs.DurationVar(&v.SampleInterval, "rightsizing-sample-interval", v.SampleInterval, "how often metrics-server is sampled for right-sizing when no Prometheus is configured; 30s to 10m (env K9W_RIGHTSIZING_SAMPLE_INTERVAL)")
	fs.IntVar(&v.RetentionDays, "rightsizing-retention-days", v.RetentionDays, "days of usage kept and read for right-sizing; 1 to 30 (env K9W_RIGHTSIZING_RETENTION_DAYS)")
	return v, nil
}

// validate checks the values. While the feature is off a value out of bounds
// does not keep k9w from starting; it is brought into them, because a
// super-admin can turn the feature on in the console and then it applies.
func (v *RightSizing) validate(on bool) error {
	if !on {
		v.SampleInterval = min(max(v.SampleInterval, minRightSizingInterval), maxRightSizingInterval)
		v.RetentionDays = min(max(v.RetentionDays, 1), maxRightSizingRetention)
		return nil
	}
	if v.SampleInterval < minRightSizingInterval || v.SampleInterval > maxRightSizingInterval {
		return errors.New("--rightsizing-sample-interval must be between 30s and 10m")
	}
	if v.RetentionDays < 1 || v.RetentionDays > maxRightSizingRetention {
		return errors.New("--rightsizing-retention-days must be between 1 and 30")
	}
	return nil
}
