package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/settings"
	"github.com/QuanBlue/k9w/internal/store"
	"github.com/robfig/cron/v3"
)

const settingsSecretDataKey = "settings.json"

type runtimeSettingsDoc struct {
	Version int               `json:"version"`
	Values  map[string]string `json:"values"`
}

// runtimeSettings stores live-editable runtime Admin settings overrides in
// k9w-settings (in-cluster mode) and keeps an in-memory effective Config that
// active handlers and other replicas follow without restarting pods.
type runtimeSettings struct {
	mu        sync.RWMutex
	backend   store.Backend
	base      config.Config
	overrides map[string]string
	effective config.Config
	warnings  []string
	aiReady   bool
	pfReady   bool
	logLevel  *slog.LevelVar
	auth      *auth.Service
	log       *slog.Logger
	// onFeatures is called after the features changed, with the old and the new ones.
	onFeatures func(old, now config.Features)
	// onDebug is called after the debug settings changed.
	onDebug func(old, now config.Debug)
	// onSecuritySchedule is called after the scan schedule changed.
	onSecuritySchedule func(cron.Schedule)

	// legacyDebug captures retired debug-node-* keys read from k9w-settings so
	// first-start migration can seed per-cluster debug settings before they are dropped.
	legacyDebug settings.LegacyDebug
	hasRetired  bool

	// op orders Reload and Update: a reload that read the store before a save
	// must not put the old values back.
	op sync.Mutex
}

// newRuntimeSettings reads the saved settings. It fails when they cannot be
// read: they may hold back what the deployment allows (read-only, no shells),
// so the server must not start without them.
func newRuntimeSettings(ctx context.Context, backend store.Backend, base *config.Config, logLevel *slog.LevelVar, aiReady, pfReady bool, log *slog.Logger) (*runtimeSettings, error) {
	var baseCopy config.Config
	if base != nil {
		baseCopy = *base
	}
	rs := &runtimeSettings{
		backend:   backend,
		base:      baseCopy,
		overrides: map[string]string{},
		effective: baseCopy,
		aiReady:   aiReady,
		pfReady:   pfReady,
		logLevel:  logLevel,
		log:       log,
	}
	if err := rs.Reload(ctx); err != nil {
		return nil, fmt.Errorf("runtime settings: cannot read the Secret %s: %w", store.SettingsSecretName, err)
	}
	return rs, nil
}

// SetOnFeatures sets the function called after the features changed.
func (s *runtimeSettings) SetOnFeatures(f func(old, now config.Features)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onFeatures = f
}

// SetOnDebug sets the function called after the debug settings changed.
func (s *runtimeSettings) SetOnDebug(f func(old, now config.Debug)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onDebug = f
}

func (s *runtimeSettings) SetOnSecuritySchedule(f func(cron.Schedule)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onSecuritySchedule = f
}

// SetAuth binds the auth service so timeout updates apply live.
func (s *runtimeSettings) SetAuth(svc *auth.Service) {
	if s == nil || svc == nil {
		return
	}
	s.mu.Lock()
	s.auth = svc
	eff := s.effective
	s.mu.Unlock()
	if err := svc.SetTimeouts(eff.SessionIdle, eff.SessionMax); err != nil && s.log != nil {
		s.log.Warn("settings: cannot apply initial runtime session timeouts", "err", err)
	}
}

func (s *runtimeSettings) Features() config.Features {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.effective.Features
}

func (s *runtimeSettings) Debug() config.Debug {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d := s.effective.Debug
	d.Images = slices.Clone(d.Images)
	return d
}

func (s *runtimeSettings) ExecIdle() time.Duration {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.effective.ExecIdleTimeout
}

// TerminalMaxSessions is the live per-user terminal cap.
func (s *runtimeSettings) TerminalMaxSessions() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.effective.TerminalSessions()
}

// TerminalFileMaxBytes is the live cap of one terminal file transfer.
func (s *runtimeSettings) TerminalFileMaxBytes() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.effective.TerminalFileMax()
}

func (s *runtimeSettings) StateTimeouts() (read, unreadableAfter time.Duration) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.effective.StateReadTimeout, s.effective.StateUnreadableAfter
}

func (s *runtimeSettings) Effective() config.Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.effective
}

func (s *runtimeSettings) Timezone() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.effective.Timezone
}

func (s *runtimeSettings) Overrides() map[string]string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]string, len(s.overrides))
	for k, v := range s.overrides {
		out[k] = v
	}
	return out
}

// Warnings returns diagnostic warnings from the latest k9w-settings evaluation
// (for example, stored overrides inactive due to Helm conflicts or non-live keys).
func (s *runtimeSettings) Warnings() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.warnings)
}

// LegacyDebug returns any retired global debug-node-* settings found in
// k9w-settings before they were dropped.
func (s *runtimeSettings) LegacyDebug() settings.LegacyDebug {
	if s == nil {
		return settings.LegacyDebug{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.legacyDebug
}

// DropRetired removes retired setting keys (such as debug-node-enabled and
// debug-node-namespace) from Secret k9w-settings after migration finishes.
func (s *runtimeSettings) DropRetired(ctx context.Context) {
	if s == nil || s.backend == nil {
		return
	}
	s.mu.RLock()
	need := s.hasRetired
	s.mu.RUnlock()
	if !need {
		return
	}
	s.op.Lock()
	defer s.op.Unlock()
	const maxAttempts = 5
	for range maxAttempts {
		snap, err := s.backend.Load(ctx)
		if err != nil {
			return
		}
		vals, err := decodeRuntimeDoc(snap.Data[settingsSecretDataKey])
		if err != nil {
			return
		}
		var dropped []string
		for _, k := range settings.Retired {
			if _, ok := vals[k]; ok {
				delete(vals, k)
				dropped = append(dropped, k)
			}
		}
		if len(dropped) == 0 {
			s.mu.Lock()
			s.hasRetired = false
			s.mu.Unlock()
			return
		}
		b, _ := json.Marshal(runtimeSettingsDoc{Version: settings.Version, Values: vals})
		data := maps.Clone(snap.Data)
		if data == nil {
			data = map[string][]byte{}
		}
		data[settingsSecretDataKey] = b
		err = s.backend.Save(ctx, snap, data)
		if err == nil {
			s.mu.Lock()
			s.hasRetired = false
			s.mu.Unlock()
			if s.log != nil {
				s.log.Info("settings: dropped retired keys from k9w-settings after migration", "keys", dropped)
			}
			return
		}
		if !errors.Is(err, store.ErrConflict) {
			if s.log != nil {
				s.log.Warn("settings: cannot clean retired keys from k9w-settings", "err", err)
			}
			return
		}
	}
}

func (s *runtimeSettings) canEditLive(key string) (bool, string) {
	switch key {
	case "read-only", "feature-exec", "feature-secret-reveal", "feature-debug",
		"debug-images", "debug-sysadmin-profile", "debug-node-role", "debug-pod-ttl",
		"state-read-timeout", "state-unreadable-after",
		"session-idle-timeout", "session-absolute-timeout", "exec-idle-timeout", "timezone",
		"terminal-max-sessions", "terminal-file-max-bytes", "security-schedule":
		return true, ""
	case "log-level":
		if s.logLevel == nil {
			return false, "changed with helm upgrade --set logLevel and pod restart"
		}
		return true, ""
	case "feature-port-forward":
		if !s.pfReady {
			return false, "enable features.portForward or run helm upgrade so the k9w-portforwards Secret exists"
		}
		return true, ""
	case "feature-ai":
		if !s.aiReady {
			return false, "enable ai.enabled in Helm values and run helm upgrade to initialize the assistant"
		}
		return true, ""
	default:
		return false, "managed by Helm chart values; change with helm upgrade --set"
	}
}

// deploymentSet says the Helm values set key: its value in the deployment is
// not k9w's default. The chart passes its defaults, which are k9w's, so a value
// equal to the default is nothing the deployment chose and stays editable.
func (s *runtimeSettings) deploymentSet(key string) bool {
	k, ok := settings.Lookup(key)
	if !ok {
		return false
	}
	value := settings.Value(&s.base, key)
	if key == "security-schedule" {
		// An explicit UTC prefix on the chart default also leaves it editable.
		value = strings.TrimPrefix(value, "CRON_TZ=UTC ")
	}
	return value != k.Default
}

func decodeRuntimeDoc(raw []byte) (map[string]string, error) {
	if len(raw) == 0 {
		return map[string]string{}, nil
	}
	var doc runtimeSettingsDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	if doc.Values == nil {
		doc.Values = map[string]string{}
	}
	return doc.Values, nil
}

func (s *runtimeSettings) applyOverrides(base config.Config, values map[string]string, strict bool) (config.Config, map[string]string, error) {
	cfg, clean, _, err := s.applyOverridesWarn(base, values, strict)
	return cfg, clean, err
}

func (s *runtimeSettings) applyOverridesWarn(base config.Config, values map[string]string, strict bool) (config.Config, map[string]string, []string, error) {
	cfg := base
	cfg.Debug.Images = slices.Clone(base.Debug.Images)
	clean := make(map[string]string, len(values))
	var warns []string
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	dropOrFail := func(key, code, msg string) error {
		if strict {
			return settingsErr(http.StatusBadRequest, code, msg)
		}
		warns = append(warns, msg)
		if s.log != nil {
			s.log.Warn("settings: ignoring stored live setting", "key", key, "reason", msg)
		}
		return nil
	}

	for _, k := range keys {
		v := values[k]
		if !strict && slices.Contains(settings.Retired, k) {
			if s.log != nil {
				s.log.Warn("settings: ignoring retired setting in k9w-settings (moved to per-cluster Debug settings)", "key", k)
			}
			continue
		}
		if ok, reason := s.canEditLive(k); !ok {
			if strict {
				return cfg, nil, nil, settingsErr(http.StatusConflict, "settings_managed", fmt.Sprintf("--%s: %s", k, reason))
			}
			warns = append(warns, fmt.Sprintf("--%s is stored in k9w-settings but currently inactive: %s", k, reason))
			if s.log != nil {
				s.log.Warn("settings: ignoring stored non-live setting", "key", k, "reason", reason)
			}
			continue
		}
		switch k {
		case "read-only", "feature-exec", "feature-secret-reveal", "feature-port-forward", "feature-ai",
			"feature-debug", "debug-sysadmin-profile":
			b, err := strconv.ParseBool(strings.TrimSpace(v))
			if err != nil {
				if e := dropOrFail(k, "invalid_setting", fmt.Sprintf("--%s: invalid boolean %q", k, v)); e != nil {
					return cfg, nil, nil, e
				}
				continue
			}
			clean[k] = strconv.FormatBool(b)
			switch k {
			case "read-only":
				cfg.Features.ReadOnly = b
			case "feature-exec":
				cfg.Features.Exec = b
			case "feature-secret-reveal":
				cfg.Features.SecretReveal = b
			case "feature-port-forward":
				cfg.Features.PortForward = b
			case "feature-ai":
				cfg.Features.AI = b
			case "feature-debug":
				cfg.Features.Debug = b
			case "debug-sysadmin-profile":
				cfg.Debug.SysadminProfile = b
			}
		case "debug-images":
			imgs, err := config.ParseDebugImages(v)
			if err != nil {
				if e := dropOrFail(k, "invalid_setting", fmt.Sprintf("--debug-images: %v", err)); e != nil {
					return cfg, nil, nil, e
				}
				continue
			}
			cfg.Debug.Images = imgs
			clean[k] = config.MarshalDebugImages(imgs)
		case "debug-node-role":
			r := strings.TrimSpace(v)
			if err := config.ValidateDebugNodeRole(r); err != nil {
				if e := dropOrFail(k, "invalid_setting", err.Error()); e != nil {
					return cfg, nil, nil, e
				}
				continue
			}
			cfg.Debug.NodeRole = r
			clean[k] = r
		case "debug-pod-ttl":
			d, err := time.ParseDuration(strings.TrimSpace(v))
			if err != nil || config.ValidateDebugPodTTL(d) != nil {
				if e := dropOrFail(k, "invalid_setting", fmt.Sprintf("--debug-pod-ttl must be between %s and %s", config.MinDebugPodTTL, config.MaxDebugPodTTL)); e != nil {
					return cfg, nil, nil, e
				}
				continue
			}
			cfg.Debug.PodTTL = d
			clean[k] = d.String()
		case "state-read-timeout", "state-unreadable-after", "session-idle-timeout", "session-absolute-timeout":
			d, err := time.ParseDuration(strings.TrimSpace(v))
			if err != nil {
				if e := dropOrFail(k, "invalid_setting", fmt.Sprintf("--%s: %v", k, err)); e != nil {
					return cfg, nil, nil, e
				}
				continue
			}
			switch k {
			case "state-read-timeout":
				cfg.StateReadTimeout = d
			case "state-unreadable-after":
				cfg.StateUnreadableAfter = d
			case "session-idle-timeout":
				cfg.SessionIdle = d
			case "session-absolute-timeout":
				cfg.SessionMax = d
			}
			clean[k] = d.String()
		case "exec-idle-timeout":
			d, err := time.ParseDuration(strings.TrimSpace(v))
			if err != nil || d < time.Second || d > 24*time.Hour {
				if e := dropOrFail(k, "invalid_setting", "--exec-idle-timeout must be between 1s and 24h"); e != nil {
					return cfg, nil, nil, e
				}
				continue
			}
			cfg.ExecIdleTimeout = d
			clean[k] = d.String()
		case "terminal-max-sessions":
			n, err := config.ParseTerminalMaxSessions(v)
			if err != nil {
				if e := dropOrFail(k, "invalid_setting", err.Error()); e != nil {
					return cfg, nil, nil, e
				}
				continue
			}
			cfg.TerminalMaxSessions = n
			clean[k] = strconv.Itoa(n)
		case "terminal-file-max-bytes":
			n, err := config.ParseTerminalFileMaxBytes(v)
			if err != nil {
				if e := dropOrFail(k, "invalid_setting", err.Error()); e != nil {
					return cfg, nil, nil, e
				}
				continue
			}
			cfg.TerminalFileMaxBytes = n
			clean[k] = strconv.FormatInt(n, 10)
		case "log-level":
			lv := strings.ToLower(strings.TrimSpace(v))
			if !slices.Contains(settings.LogLevels, lv) {
				if e := dropOrFail(k, "invalid_setting", fmt.Sprintf("--log-level: must be one of %s", strings.Join(settings.LogLevels, ", "))); e != nil {
					return cfg, nil, nil, e
				}
				continue
			}
			var l slog.Level
			_ = l.UnmarshalText([]byte(lv))
			cfg.LogLevel = l
			clean[k] = lv
		case "timezone":
			tz, err := config.ValidateTimezone(v)
			if err != nil {
				if e := dropOrFail(k, "invalid_setting", fmt.Sprintf("--timezone: %v", err)); e != nil {
					return cfg, nil, nil, e
				}
				continue
			}
			cfg.Timezone = tz
			clean[k] = tz
		case "security-schedule":
			if err := cfg.SecurityCheck.SetSchedule(v); err != nil {
				if e := dropOrFail(k, "invalid_setting", err.Error()); e != nil {
					return cfg, nil, nil, e
				}
				continue
			}
			clean[k] = cfg.SecurityCheck.ScheduleValue()
		}
	}

	if clean["state-read-timeout"] != "" || clean["state-unreadable-after"] != "" {
		if err := cfg.ValidateStateTimeouts(); err != nil {
			if strict {
				return cfg, nil, nil, settingsErr(http.StatusBadRequest, "invalid_setting", err.Error())
			}
			warns = append(warns, fmt.Sprintf("stored state timeout overrides conflict with deployment defaults (%v); using deployment values until adjusted", err))
			if s.log != nil {
				s.log.Warn("settings: ignoring invalid stored state timeouts", "reason", err)
			}
			delete(clean, "state-read-timeout")
			delete(clean, "state-unreadable-after")
			cfg.StateReadTimeout, cfg.StateUnreadableAfter = base.StateReadTimeout, base.StateUnreadableAfter
		}
	}
	if cfg.SessionIdle < auth.MinIdleTimeout || cfg.SessionMax < auth.MinIdleTimeout || cfg.SessionIdle > cfg.SessionMax {
		msg := fmt.Sprintf("session timeouts: need %s <= --session-idle-timeout <= --session-absolute-timeout", auth.MinIdleTimeout)
		if strict {
			return cfg, nil, nil, settingsErr(http.StatusBadRequest, "invalid_setting", msg)
		}
		warns = append(warns, fmt.Sprintf("stored session timeout overrides conflict with deployment defaults (%s); using deployment values until adjusted", msg))
		if s.log != nil {
			s.log.Warn("settings: ignoring invalid stored session timeouts", "reason", msg)
		}
		delete(clean, "session-idle-timeout")
		delete(clean, "session-absolute-timeout")
		cfg.SessionIdle = base.SessionIdle
		cfg.SessionMax = base.SessionMax
	}
	if cfg.SessionMax > config.MaxSessionAbsolute {
		msg := fmt.Sprintf("--session-absolute-timeout %s is too long: a login lasts at most %s", cfg.SessionMax, config.MaxSessionAbsolute)
		if strict {
			return cfg, nil, nil, settingsErr(http.StatusBadRequest, "invalid_setting", msg)
		}
		warns = append(warns, msg)
		if s.log != nil {
			s.log.Warn("settings: ignoring stored session-absolute-timeout above max", "reason", msg)
		}
		delete(clean, "session-absolute-timeout")
		cfg.SessionMax = base.SessionMax
		if cfg.SessionIdle > cfg.SessionMax {
			delete(clean, "session-idle-timeout")
			cfg.SessionIdle = base.SessionIdle
		}
	}
	return cfg, clean, warns, nil
}

func (s *runtimeSettings) applyLiveSideEffects(cfg config.Config, vals map[string]string, warns []string) {
	s.mu.Lock()
	old := s.effective.Features
	oldDbg := s.effective.Debug
	oldSchedule := s.effective.SecurityCheck.ScheduleValue()
	s.effective = cfg
	s.overrides = vals
	s.warnings = warns
	authSvc, onFeatures, onDebug, onSecuritySchedule := s.auth, s.onFeatures, s.onDebug, s.onSecuritySchedule
	s.mu.Unlock()

	if s.logLevel != nil {
		s.logLevel.Set(cfg.LogLevel)
	}
	if authSvc != nil {
		if err := authSvc.SetTimeouts(cfg.SessionIdle, cfg.SessionMax); err != nil && s.log != nil {
			s.log.Warn("settings: cannot update runtime session timeouts", "err", err)
		}
	}
	if onFeatures != nil && old != cfg.Features {
		onFeatures(old, cfg.Features)
	}
	if onDebug != nil && oldDbg.NodeEnabled != cfg.Debug.NodeEnabled {
		onDebug(oldDbg, cfg.Debug)
	}
	if onSecuritySchedule != nil && oldSchedule != cfg.SecurityCheck.ScheduleValue() {
		onSecuritySchedule(cfg.SecurityCheck.Schedule)
	}
}

// Reload reads k9w-settings again so changes saved on another replica apply here.
func (s *runtimeSettings) Reload(ctx context.Context) error {
	if s == nil || s.backend == nil {
		return nil
	}
	s.op.Lock()
	defer s.op.Unlock()
	snap, err := s.backend.Load(ctx)
	if err != nil {
		return err
	}
	vals, err := decodeRuntimeDoc(snap.Data[settingsSecretDataKey])
	if err != nil {
		return err
	}
	leg := settings.ExtractLegacyDebug(vals)
	retiredFound := false
	for _, rk := range settings.Retired {
		if _, ok := vals[rk]; ok {
			retiredFound = true
			break
		}
	}
	if leg.HasNodeSettings() || retiredFound {
		s.mu.Lock()
		if leg.HasNodeSettings() && !s.legacyDebug.HasNodeSettings() {
			s.legacyDebug = leg
		}
		if retiredFound {
			s.hasRetired = true
		}
		s.mu.Unlock()
	}
	ncfg, clean, warns, _ := s.applyOverridesWarn(s.base, vals, false)
	s.applyLiveSideEffects(ncfg, clean, warns)
	return nil
}

// Update validates and persists diff into k9w-settings, updates this replica
// immediately, and returns the effective changes for audit logging.
func (s *runtimeSettings) Update(ctx context.Context, diff map[string]*string) ([]settings.Change, error) {
	for _, k := range sortedKeys(diff) {
		if _, ok := settings.Lookup(k); !ok {
			return nil, settingsErr(http.StatusBadRequest, "unknown_setting", fmt.Sprintf("%q is not an editable setting", k))
		}
		if k, _ := settings.Lookup(k); k.Group == settings.GroupBackup {
			return nil, settingsErr(http.StatusBadRequest, "unknown_setting", fmt.Sprintf("%q is changed in Admin > Backup (PUT /api/admin/backup/settings)", k.Name))
		}
		if ok, reason := s.canEditLive(k); !ok {
			return nil, settingsErr(http.StatusConflict, "settings_managed", fmt.Sprintf("--%s: %s", k, reason))
		}
		if v := diff[k]; v != nil && !settings.ValidValueFor(k, *v) {
			return nil, settingsErr(http.StatusBadRequest, "invalid_setting", fmt.Sprintf("--%s: the value is too long or has control characters", k))
		}
	}

	s.op.Lock()
	defer s.op.Unlock()
	var appliedCfg config.Config
	var appliedVals map[string]string
	var appliedWarns []string
	var changes []settings.Change
	var err error

	const maxAttempts = 5
	for range maxAttempts {
		var snap store.Snapshot
		snap, err = s.backend.Load(ctx)
		if err != nil {
			break
		}
		curVals, derr := decodeRuntimeDoc(snap.Data[settingsSecretDataKey])
		if derr != nil {
			if s.log != nil {
				s.log.Error("settings: cannot decode k9w-settings; refusing to overwrite", "err", derr)
			}
			return nil, settingsErr(http.StatusInternalServerError, "settings_corrupt", "stored runtime settings in k9w-settings could not be decoded; refusing to overwrite")
		}
		curCfg, cleanCur, _, _ := s.applyOverridesWarn(s.base, curVals, false)
		next := make(map[string]string, len(cleanCur)+len(diff))
		for k, v := range cleanCur {
			next[k] = v
		}
		resetOverrides := false
		for name, v := range diff {
			if v == nil {
				if _, had := curVals[name]; had {
					resetOverrides = true
				}
				delete(next, name)
			} else {
				next[name] = strings.TrimSpace(*v)
			}
		}
		var ncfg config.Config
		var cleanNext map[string]string
		ncfg, cleanNext, err = s.applyOverrides(s.base, next, true)
		if err != nil {
			return nil, err
		}
		// A value Helm sets is not changed in the console: keeping it, going
		// back to Helm's value or removing an older console value is.
		for _, name := range sortedKeys(diff) {
			if diff[name] == nil || !s.deploymentSet(name) {
				continue
			}
			if nv := settings.Value(&ncfg, name); nv != settings.Value(&curCfg, name) && nv != settings.Value(&s.base, name) {
				return nil, errDeploymentSet(name, howHelm)
			}
		}
		// The deployment's own value is no override: the setting then follows the
		// Helm values again instead of hiding a later change of them.
		for name := range diff {
			if _, set := cleanNext[name]; set && settings.Value(&ncfg, name) == settings.Value(&s.base, name) {
				delete(cleanNext, name)
				if _, had := curVals[name]; had {
					resetOverrides = true
				}
			}
		}
		// Preserve untouched stored overrides (non-live keys, unknown keys from newer
		// releases, or timeout overrides currently conflicting with Helm) so an
		// unrelated console save never silently drops them from k9w-settings.
		toSave := maps.Clone(cleanNext)
		for k, v := range curVals {
			if _, touched := diff[k]; touched {
				continue
			}
			if _, already := toSave[k]; already {
				continue
			}
			toSave[k] = v
		}
		diffs := make([]settings.Change, 0, len(diff))
		for _, k := range settings.Keys {
			oldVal, newVal := settings.Value(&curCfg, k.Name), settings.Value(&ncfg, k.Name)
			if oldVal != newVal {
				diffs = append(diffs, settings.Change{Key: k.Name, Old: oldVal, New: newVal})
			}
		}
		if len(diffs) == 0 && !resetOverrides {
			return nil, errNothingToChange
		}
		b, _ := json.Marshal(runtimeSettingsDoc{Version: settings.Version, Values: toSave})
		data := maps.Clone(snap.Data)
		if data == nil {
			data = map[string][]byte{}
		}
		data[settingsSecretDataKey] = b
		err = s.backend.Save(ctx, snap, data)
		if err == nil {
			_, _, warns, _ := s.applyOverridesWarn(s.base, toSave, false)
			appliedCfg = ncfg
			appliedVals = cleanNext
			appliedWarns = warns
			changes = diffs
			break
		}
		if !errors.Is(err, store.ErrConflict) {
			break
		}
	}
	if err != nil {
		var ae *auth.Error
		if errors.As(err, &ae) {
			return nil, ae
		}
		return nil, settingsErr(http.StatusInternalServerError, "settings_unwritable", "cannot write the runtime settings Secret")
	}

	s.applyLiveSideEffects(appliedCfg, appliedVals, appliedWarns)
	return changes, nil
}
