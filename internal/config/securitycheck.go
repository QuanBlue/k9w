package config

import (
	"cmp"
	"flag"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
	"k8s.io/apimachinery/pkg/util/validation"
)

// DefaultSecuritySchedule runs a scan at 02:00 UTC each day.
const DefaultSecuritySchedule = "0 2 * * *"

// SecurityCheck configures the scan of clusters with Features.Security enabled.
type SecurityCheck struct {
	Schedule       cron.Schedule
	SkipNamespaces []string
	Probe          bool

	scheduleRaw string
	skipRaw     string
}

func securityFlags(fs *flag.FlagSet, getenv func(string) string, on *bool) (*SecurityCheck, error) {
	v := &SecurityCheck{Probe: true}
	for _, b := range []struct {
		flag, env, help string
		value           *bool
	}{
		{"security", "K9W_SECURITY", "enable the security check by default", on},
		{"security-probe", "K9W_SECURITY_PROBE", "check endpoints from within the cluster", &v.Probe},
	} {
		if raw := getenv(b.env); raw != "" {
			parsed, err := strconv.ParseBool(raw)
			if err != nil {
				return nil, fmt.Errorf("%s: %q is not true or false", b.env, raw)
			}
			*b.value = parsed
		}
		fs.BoolVar(b.value, b.flag, *b.value, b.help+" (env "+b.env+")")
	}
	fs.StringVar(&v.scheduleRaw, "security-schedule", cmp.Or(getenv("K9W_SECURITY_SCHEDULE"), DefaultSecuritySchedule), "five-field cron schedule for the security check, or off (env K9W_SECURITY_SCHEDULE)")
	fs.StringVar(&v.skipRaw, "security-skip-namespaces", getenv("K9W_SECURITY_SKIP_NAMESPACES"), "comma-separated namespaces whose endpoints are skipped (env K9W_SECURITY_SKIP_NAMESPACES)")
	return v, nil
}

func (v *SecurityCheck) validate() error {
	if err := v.SetSchedule(v.scheduleRaw); err != nil {
		return err
	}
	v.SkipNamespaces = nil
	for ns := range strings.SplitSeq(v.skipRaw, ",") {
		ns = strings.TrimSpace(ns)
		if ns == "" {
			continue
		}
		if len(validation.IsDNS1123Label(ns)) > 0 {
			return fmt.Errorf("--security-skip-namespaces: %q is not a namespace name", ns)
		}
		v.SkipNamespaces = append(v.SkipNamespaces, ns)
	}
	slices.Sort(v.SkipNamespaces)
	v.SkipNamespaces = slices.Compact(v.SkipNamespaces)
	return nil
}

// ScheduleValue returns the schedule as it appears in settings and audit logs.
func (v SecurityCheck) ScheduleValue() string {
	return cmp.Or(v.scheduleRaw, DefaultSecuritySchedule)
}

// SetSchedule shares validation between startup and live settings. Unqualified
// cron runs in UTC on every replica while keeping its implicit zone in settings.
func (v *SecurityCheck) SetSchedule(raw string) error {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		fields = strings.Fields(DefaultSecuritySchedule)
	}
	if len(fields) == 1 && fields[0] == "off" {
		v.scheduleRaw, v.Schedule = "off", nil
		return nil
	}
	zone := ""
	if prefix, tz, ok := strings.Cut(fields[0], "="); ok && (prefix == "CRON_TZ" || prefix == "TZ") {
		if tz == "" || len(fields) != 6 {
			return fmt.Errorf("--security-schedule: need a timezone followed by five cron fields")
		}
		// The scanner passed UTC to cron.Next even with the Local prefix.
		zone = tz
		if zone == "Local" {
			zone = "UTC"
		}
		fields = fields[1:]
	}
	expr := strings.Join(fields, " ")
	cronValue := "CRON_TZ=" + cmp.Or(zone, "UTC") + " " + expr
	// Interval descriptors have different start times on different replicas.
	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
	parsed, err := parser.Parse(cronValue)
	if err != nil {
		return fmt.Errorf("--security-schedule: %w", err)
	}
	if parsed.Next(time.Now().UTC()).IsZero() {
		return fmt.Errorf("--security-schedule: the schedule has no upcoming run")
	}
	v.scheduleRaw, v.Schedule = expr, parsed
	if zone != "" {
		v.scheduleRaw = cronValue
	}
	return nil
}
