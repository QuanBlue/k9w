// Package settings is the web-editable overlay of the serve flags: a small
// JSON file (settings.json) next to the users file. At start its values are
// appended to the serve arguments as --key=value; flags later on the command
// line win in Go's flag package, so the web value overrides the command line
// and the environment. config.Load does all the validation.
package settings

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/filelock"
	"github.com/QuanBlue/k9w/internal/integrity"
)

// Version is the file format version.
const Version = 1

// FileName is the name of the settings file, next to the users file.
const FileName = "settings.json"

// ConfirmWindow is how long an admin has to confirm a change to a network key
// before the previous values come back.
const ConfirmWindow = 60 * time.Second

// ErrNothingPending is returned by Confirm when no change awaits confirmation.
var ErrNothingPending = errors.New("settings: nothing pending")

// ErrExpired is returned by Confirm when the deadline of the pending change has
// passed: the supervisor rolls it back, and a late confirmation must not keep it.
var ErrExpired = errors.New("settings: the confirmation window has passed")

// Kinds of value.
const (
	KindBool     = "bool"
	KindDuration = "duration"
	KindString   = "string"
	KindList     = "list"
	KindJSONList = "json-list"
	KindCron     = "cron"
)

// Groups of keys.
const (
	GroupFeatures = "features"
	GroupDebug    = "debug"
	GroupState    = "state"
	GroupSessions = "sessions"
	GroupAccess   = "access"
	GroupSecurity = "security"
	GroupNetwork  = "network"
	// GroupBackup are the scheduled backups to object storage. They are
	// edited in Admin > Backup (their own API, for super-admins only), not
	// with the other settings.
	GroupBackup = "backup"
)

// Key is one editable setting; its Name is the serve flag.
type Key struct {
	Name  string
	Group string
	Kind  string
	// Default is the value with no flag, environment variable or web value.
	Default string
	// Confirm: a change needs a confirmation within ConfirmWindow, or it is
	// rolled back (a wrong value may cut the admin off).
	Confirm bool
	// Options are the only values a setting accepts, when they are a fixed set:
	// the settings API shows them and the console offers a dropdown. nil: free
	// text (or a bool, which is a switch).
	Options []string
}

// LogLevels are the values of log-level (slog's names, lower case).
var LogLevels = []string{"debug", "info", "warn", "error"}

// Keys are the only keys the file and the API accept, in display order.
var Keys = []Key{
	{"read-only", GroupFeatures, KindBool, "true", false, nil},
	{"feature-exec", GroupFeatures, KindBool, "false", false, nil},
	// Whole numbers: KindString, checked by config (as backup-keep).
	{"terminal-max-sessions", GroupFeatures, KindString, strconv.Itoa(config.DefaultTerminalMaxSessions), false, nil},
	{"terminal-file-max-bytes", GroupFeatures, KindString, strconv.FormatInt(config.DefaultTerminalFileMaxBytes, 10), false, nil},
	{"feature-secret-reveal", GroupFeatures, KindBool, "false", false, nil},
	{"feature-port-forward", GroupFeatures, KindBool, "false", false, nil},
	{"feature-ai", GroupFeatures, KindBool, "false", false, nil},
	{"feature-debug", GroupDebug, KindBool, "false", false, nil},
	{"debug-images", GroupDebug, KindJSONList, config.MarshalDebugImages(config.DefaultDebugImages), false, nil},
	{"debug-sysadmin-profile", GroupDebug, KindBool, "false", false, nil},
	{"debug-node-role", GroupDebug, KindString, config.DefaultDebugNodeRole, false, config.DebugNodeRoles},
	{"debug-pod-ttl", GroupDebug, KindDuration, config.DefaultDebugPodTTL.String(), false, nil},
	{"session-idle-timeout", GroupSessions, KindDuration, config.DefaultSessionIdle.String(), false, nil},
	{"session-absolute-timeout", GroupSessions, KindDuration, config.DefaultSessionAbsolute.String(), false, nil},
	{"exec-idle-timeout", GroupSessions, KindDuration, config.DefaultExecIdle.String(), false, nil},
	{"state-read-timeout", GroupState, KindDuration, config.DefaultStateReadTimeout.String(), false, nil},
	{"state-unreadable-after", GroupState, KindDuration, config.DefaultStateUnreadableAfter.String(), false, nil},
	{"groups", GroupAccess, KindList, strings.Join(config.DefaultGroups, ","), false, nil},
	{"security-schedule", GroupSecurity, KindCron, config.DefaultSecuritySchedule, false, nil},
	{"listen", GroupNetwork, KindString, config.DefaultListen, true, nil},
	{"external-url", GroupNetwork, KindString, "", true, nil},
	{"trusted-proxies", GroupNetwork, KindList, "", true, nil},
	{"kubeconfig", GroupNetwork, KindString, "", true, nil},
	{"context", GroupNetwork, KindString, "", true, nil},
	{"log-level", GroupNetwork, KindString, "info", false, LogLevels},
	{"timezone", GroupNetwork, KindString, "", false, nil},
	{"backup-enabled", GroupBackup, KindBool, "true", false, nil},
	{"backup-s3-endpoint", GroupBackup, KindString, "", false, nil},
	{"backup-s3-bucket", GroupBackup, KindString, "", false, nil},
	{"backup-s3-region", GroupBackup, KindString, config.DefaultBackupRegion, false, nil},
	{"backup-s3-prefix", GroupBackup, KindString, config.DefaultBackupPrefix, false, nil},
	{"backup-s3-path-style", GroupBackup, KindBool, "false", false, nil},
	{"backup-s3-allow-http", GroupBackup, KindBool, "false", false, nil},
	{"backup-schedule", GroupBackup, KindString, config.DefaultBackupSchedule, false, nil},
	{"backup-keep", GroupBackup, KindString, strconv.Itoa(config.DefaultBackupKeep), false, nil},
	{"backup-catchup", GroupBackup, KindDuration, config.DefaultBackupCatchup.String(), false, nil},
	{"backup-recipients", GroupBackup, KindList, "", false, nil},
	{"backup-include-conversations", GroupBackup, KindBool, "false", false, nil},
}

// InGroup lists the keys of group, in display order.
func InGroup(group string) []Key {
	var out []Key
	for _, k := range Keys {
		if k.Group == group {
			out = append(out, k)
		}
	}
	return out
}

// Retired are keys an older version accepted. A stored file may still hold
// them: they are ignored, dropped when the file is read, and logged. They
// never reach the serve arguments.
var Retired = []string{"require-2fa", "debug-custom-images", "debug-node-enabled", "debug-node-namespace"}

func isRetired(name string) bool { return slices.Contains(Retired, name) }

// tooLong reports a stored session timeout above the cap an older version did
// not have: it is dropped like a retired key (the default applies) instead of
// refusing the whole file at start.
func tooLong(name, v string) bool {
	if name != "session-absolute-timeout" && name != "session-idle-timeout" {
		return false
	}
	d, err := time.ParseDuration(v)
	return err == nil && d > config.MaxSessionAbsolute
}

// dropRetired removes retired keys, and session timeouts above the cap, from f
// and returns them, sorted.
func dropRetired(f *File) []string {
	var gone []string
	for k, v := range f.Values {
		if isRetired(k) || tooLong(k, v) {
			gone = append(gone, k)
			delete(f.Values, k)
		}
	}
	if p := f.Pending; p != nil {
		for k, v := range p.Previous {
			if isRetired(k) || tooLong(k, v) {
				gone = append(gone, k)
				delete(p.Previous, k)
			}
		}
		p.Keys = slices.DeleteFunc(p.Keys, func(k string) bool { return isRetired(k) || slices.Contains(gone, k) })
	}
	slices.Sort(gone)
	return slices.Compact(gone)
}

func warnRetired(path string, gone []string) {
	if len(gone) > 0 {
		slog.Warn("settings: dropped keys that are no longer supported (a second factor is always required; a session lasts at most "+config.MaxSessionAbsolute.String()+"; debug images come from debug-images; node debug settings moved to per-cluster Debug settings); their defaults apply", "file", path, "keys", gone)
	}
}

// Lookup returns the key with the given name.
func Lookup(name string) (Key, bool) {
	for _, k := range Keys {
		if k.Name == name {
			return k, true
		}
	}
	return Key{}, false
}

// Value returns the effective value of key in cfg, as a string: durations in
// Go format, lists comma-joined.
func Value(cfg *config.Config, key string) string {
	switch key {
	case "read-only":
		return strconv.FormatBool(cfg.Features.ReadOnly)
	case "feature-exec":
		return strconv.FormatBool(cfg.Features.Exec)
	case "feature-secret-reveal":
		return strconv.FormatBool(cfg.Features.SecretReveal)
	case "feature-port-forward":
		return strconv.FormatBool(cfg.Features.PortForward)
	case "feature-ai":
		return strconv.FormatBool(cfg.Features.AI)
	case "terminal-max-sessions":
		return strconv.Itoa(cfg.TerminalSessions())
	case "terminal-file-max-bytes":
		return strconv.FormatInt(cfg.TerminalFileMax(), 10)
	case "feature-debug":
		return strconv.FormatBool(cfg.Features.Debug)
	case "debug-images":
		return config.MarshalDebugImages(cfg.Debug.Images)
	case "debug-sysadmin-profile":
		return strconv.FormatBool(cfg.Debug.SysadminProfile)
	case "debug-node-role":
		if cfg.Debug.NodeRole == "" {
			return config.DefaultDebugNodeRole
		}
		return cfg.Debug.NodeRole
	case "debug-pod-ttl":
		return cfg.Debug.PodTTL.String()
	case "session-idle-timeout":
		return cfg.SessionIdle.String()
	case "session-absolute-timeout":
		return cfg.SessionMax.String()
	case "exec-idle-timeout":
		return cfg.ExecIdleTimeout.String()
	case "state-read-timeout":
		return cfg.StateReadTimeout.String()
	case "state-unreadable-after":
		return cfg.StateUnreadableAfter.String()
	case "groups":
		return strings.Join(cfg.Groups, ",")
	case "listen":
		return cfg.Listen
	case "external-url":
		if cfg.ExternalURL == nil {
			return ""
		}
		return cfg.ExternalURL.String()
	case "trusted-proxies":
		p := make([]string, len(cfg.TrustedProxies))
		for i, x := range cfg.TrustedProxies {
			p[i] = x.String()
		}
		return strings.Join(p, ",")
	case "kubeconfig":
		return cfg.Kubeconfig
	case "context":
		return cfg.Context
	case "log-level":
		return strings.ToLower(cfg.LogLevel.String())
	case "timezone":
		return cfg.Timezone
	case "security-schedule":
		return cfg.SecurityCheck.ScheduleValue()
	}
	o := cfg.ObjectBackup
	switch key {
	case "backup-enabled":
		return strconv.FormatBool(!o.Disabled)
	case "backup-s3-endpoint":
		return o.Endpoint
	case "backup-s3-bucket":
		return o.Bucket
	case "backup-s3-region":
		return o.Region
	case "backup-s3-prefix":
		return o.Prefix
	case "backup-s3-path-style":
		return strconv.FormatBool(o.PathStyle)
	case "backup-s3-allow-http":
		return strconv.FormatBool(o.AllowHTTP)
	case "backup-schedule":
		return o.Schedule
	case "backup-keep":
		return strconv.Itoa(o.Keep)
	case "backup-catchup":
		return o.Catchup.String()
	case "backup-recipients":
		return strings.Join(config.SplitAudiences(o.Recipients), ",")
	case "backup-include-conversations":
		return strconv.FormatBool(o.IncludeConversations)
	}
	return ""
}

// Pending is a change awaiting confirmation. If Deadline passes first, the
// supervisor restores Previous.
type Pending struct {
	Previous map[string]string `json:"previous"`
	Deadline time.Time         `json:"deadline"`
	Keys     []string          `json:"keys"`
}

// File is the content of settings.json.
type File struct {
	Version int               `json:"version"`
	Values  map[string]string `json:"values"`
	Pending *Pending          `json:"pending,omitempty"`
	// MAC is the HMAC of the rest of the file (see Store.SetIntegrity). It is
	// written by a Store with integrity on and cleared when it reads.
	MAC string `json:"mac,omitempty"`
}

// Path returns where the settings file lives for a users file.
func Path(usersFile string) string {
	return filepath.Join(filepath.Dir(usersFile), FileName)
}

// lockFile is filelock.Lock; tests replace it to act like a platform without
// file locks.
var lockFile = filelock.Lock

// tempFile is the part of *os.File that save writes through.
type tempFile interface {
	Name() string
	Chmod(os.FileMode) error
	Write([]byte) (int, error)
	Sync() error
	Close() error
}

// createTemp is os.CreateTemp; tests replace it to make the file fail.
var createTemp = func(dir, pattern string) (tempFile, error) {
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return nil, err
	}
	return f, nil
}

// LockPath is the lock file of the settings file at path. Every writer that
// checks the file before it replaces it (the Store's writes, a restore) holds
// it from the check to the rename, so no other write lands in between.
func LockPath(path string) string { return path + ".lock" }

// lock takes the lock of the settings file at path. Off Unix there is no file
// lock; the writes of one process are still serialized by the Store's mutex.
func lock(path string) (func(), error) {
	unlock, err := lockFile(LockPath(path))
	if errors.Is(err, filelock.ErrUnsupported) {
		return func() {}, nil
	}
	return unlock, err
}

// Clone returns a deep copy.
func (f *File) Clone() *File {
	c := &File{Version: Version, Values: map[string]string{}}
	for k, v := range f.Values {
		c.Values[k] = v
	}
	if p := f.Pending; p != nil {
		c.Pending = &Pending{Previous: map[string]string{}, Deadline: p.Deadline, Keys: slices.Clone(p.Keys)}
		for k, v := range p.Previous {
			c.Pending.Previous[k] = v
		}
	}
	return c
}

// keyName is the shape of a setting name: a serve flag.
var keyName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// Unknown lists, sorted, the keys of f this k9w does not know: written by a
// newer version before a downgrade. They are kept in the file (so that the
// upgrade finds them again) and never applied: only the keys in Keys reach the
// serve arguments.
func (f *File) Unknown() []string {
	var out []string
	add := func(m map[string]string) {
		for k := range m {
			if _, ok := Lookup(k); !ok && !isRetired(k) {
				out = append(out, k)
			}
		}
	}
	add(f.Values)
	if f.Pending != nil {
		add(f.Pending.Previous)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// warned remembers the files whose unknown keys were already logged: the
// store reads its file often.
var warned sync.Map

func warnUnknown(path string, f *File) {
	keys := f.Unknown()
	if len(keys) == 0 {
		return
	}
	if _, seen := warned.LoadOrStore(path+"|"+strings.Join(keys, ","), true); !seen {
		slog.Warn("settings: keys this version does not know (written by a newer k9w?) are kept in the file but not applied", "file", path, "keys", keys)
	}
}

// Validate checks the file's shape: the version, and the names and values.
// A key this version does not know is accepted (see Unknown), so that a
// downgrade keeps the other settings. Values are validated by config.Load.
func (f *File) Validate() error {
	if f.Version != Version {
		return fmt.Errorf("unsupported version %d (want %d)", f.Version, Version)
	}
	check := func(where string, m map[string]string) error {
		for k, v := range m {
			if isRetired(k) {
				continue
			}
			if !keyName.MatchString(k) {
				return fmt.Errorf("%s: %q is not a setting name", where, k)
			}
			if !ValidValueFor(k, v) {
				return fmt.Errorf("%s: invalid value for %q", where, k)
			}
		}
		return nil
	}
	if err := check("values", f.Values); err != nil {
		return err
	}
	if f.Pending != nil {
		if err := check("pending.previous", f.Pending.Previous); err != nil {
			return err
		}
		if f.Pending.Deadline.IsZero() {
			return errors.New("pending: no deadline")
		}
	}
	return nil
}

// MaxValueLen is the longest accepted scalar value.
const MaxValueLen = 1024

// MaxJSONListLen is the longest accepted structured JSON-list setting value
// (e.g. up to 32 debug image entries with 255-char refs and 80-char UTF-8
// descriptions).
const MaxJSONListLen = 32 * 1024

// ValidValue reports whether v is a plausible scalar value: short, no control
// characters.
func ValidValue(v string) bool { return validValueLen(v, MaxValueLen) }

// ValidValueFor reports whether v is a plausible value for setting key.
// Structured list settings (KindJSONList) and unknown keys written by a newer
// version accept up to MaxJSONListLen bytes; scalar keys stay capped at
// MaxValueLen.
func ValidValueFor(key, v string) bool {
	limit := MaxValueLen
	if k, ok := Lookup(key); !ok || k.Kind == KindJSONList {
		limit = MaxJSONListLen
	}
	return validValueLen(v, limit)
}

func validValueLen(v string, maxLen int) bool {
	if len(v) > maxLen {
		return false
	}
	for _, r := range v {
		if r < ' ' || r == 0x7f {
			return false
		}
	}
	return true
}

// migrateDebugImages upgrades a legacy comma-separated debug-images value in f
// (and any pending rollback snapshot) to the canonical JSON-list encoding on
// read. Unparseable values are left untouched so config.Load reports them.
func migrateDebugImages(f *File) {
	migrate := func(m map[string]string) {
		v, ok := m["debug-images"]
		if !ok {
			return
		}
		trimmed := strings.TrimSpace(v)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			return
		}
		imgs, err := config.ParseDebugImages(v)
		if err != nil {
			return
		}
		m["debug-images"] = config.MarshalDebugImages(imgs)
	}
	migrate(f.Values)
	if f.Pending != nil {
		migrate(f.Pending.Previous)
	}
}

// Overlay returns the values as serve arguments (--key=value), in key order.
func (f *File) Overlay() []string { return OverlayOf(f.Values) }

// OverlayOf returns values as serve arguments (--key=value), in key order.
func OverlayOf(values map[string]string) []string {
	var out []string
	for _, k := range Keys {
		if v, ok := values[k.Name]; ok {
			out = append(out, "--"+k.Name+"="+v)
		}
	}
	return out
}

// Load reads and checks the file at path. A missing file is an empty file.
func Load(path string) (*File, error) {
	f, _, err := loadFile(path)
	if f != nil {
		f.MAC = ""
		warnRetired(path, dropRetired(f))
		migrateDebugImages(f)
		warnUnknown(path, f)
	}
	return f, err
}

// loadFile is Load that also says whether the file exists; the MAC is kept.
func loadFile(path string) (*File, bool, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return &File{Version: Version, Values: map[string]string{}}, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var f File
	if err := dec.Decode(&f); err != nil {
		return nil, true, fmt.Errorf("%s: %w", path, err)
	}
	if dec.More() {
		return nil, true, fmt.Errorf("%s: trailing data", path)
	}
	if f.Values == nil {
		f.Values = map[string]string{}
	}
	if f.Pending != nil && f.Pending.Previous == nil {
		f.Pending.Previous = map[string]string{}
	}
	if err := f.Validate(); err != nil {
		return nil, true, fmt.Errorf("%s: %w", path, err)
	}
	return &f, true, nil
}

// Save writes the file atomically with mode 0600: a temporary file in the same
// directory, synced, then renamed. A file with no values and no pending change
// is removed instead.
func Save(path string, f *File) error {
	unlock, err := lock(path)
	if err != nil {
		return err
	}
	defer unlock()
	return save(path, f, nil)
}

// settingsDomain binds the MAC to this kind of record.
const settingsDomain = "settings"

// save is Save; with a key it also signs the file.
func save(path string, f *File, key []byte) error {
	if len(f.Values) == 0 && f.Pending == nil {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	c := f.Clone()
	if err := c.Validate(); err != nil {
		return err
	}
	if key != nil {
		mac, err := integrity.Sign(key, settingsDomain, c)
		if err != nil {
			return err
		}
		c.MAC = mac
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp, err := createTemp(filepath.Dir(path), ".settings-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(name)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	ok = true
	return nil
}

// LegacyDebug holds retired global node-debug values captured from a verified
// settings file before dropRetired removes them, so first-start migration can
// seed existing clusters' per-cluster debug settings once.
type LegacyDebug struct {
	FeatureDebug  *bool
	NodeEnabled   *bool
	NodeNamespace string
}

// HasNodeSettings reports whether the file carried either of the retired global
// node-debug keys.
func (l LegacyDebug) HasNodeSettings() bool {
	return l.NodeEnabled != nil || l.NodeNamespace != ""
}

// ExtractLegacyDebug reads any retired global node-debug settings (and the
// accompanying feature-debug value) from a map of setting values.
func ExtractLegacyDebug(values map[string]string) LegacyDebug {
	var out LegacyDebug
	if v, ok := values["feature-debug"]; ok {
		if b, err := strconv.ParseBool(strings.TrimSpace(v)); err == nil {
			out.FeatureDebug = &b
		}
	}
	if v, ok := values["debug-node-enabled"]; ok {
		if b, err := strconv.ParseBool(strings.TrimSpace(v)); err == nil {
			out.NodeEnabled = &b
		}
	}
	if v, ok := values["debug-node-namespace"]; ok {
		if ns, err := config.ValidateDebugNamespace(v); err == nil {
			out.NodeNamespace = ns
		}
	}
	return out
}

// Store serializes read-modify-write cycles on one settings file, for the
// supervisor and the API handlers of one process.
type Store struct {
	path string
	mu   sync.Mutex

	// Integrity (SetIntegrity): key signs what Save writes and verifies what
	// Load reads; migrating accepts one unsigned file, the first one read.
	key       []byte
	migrating bool
	// OnIntegrity, if set, is told about a file that failed the check
	// (migrated false) or was signed for the first time (migrated true).
	// It must not block.
	OnIntegrity func(migrated bool)

	// legacyDebug captures retired debug-node-* keys before dropRetired deletes
	// them on first load so the app can seed per-cluster debug settings.
	legacyDebug LegacyDebug
}

// LegacyDebug returns any retired global debug values captured from this file
// before they were dropped.
func (s *Store) LegacyDebug() LegacyDebug {
	if s == nil {
		return LegacyDebug{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.legacyDebug
}

func (s *Store) captureLegacyDebug(f *File) {
	if f == nil || s.legacyDebug.HasNodeSettings() {
		return
	}
	leg := ExtractLegacyDebug(f.Values)
	if leg.HasNodeSettings() {
		s.legacyDebug = leg
	}
}

// ErrIntegrity is returned by Load when the file's MAC is missing or wrong:
// the file was changed outside k9w.
var ErrIntegrity = errors.New("settings: integrity check failed")

// NewStore returns a Store for the file at path.
func NewStore(path string) *Store { return &Store{path: path} }

// SetIntegrity makes the store sign the file with key (HMAC-SHA256) and refuse
// a file whose MAC is missing or wrong. With migrating set, the first file
// read without a MAC is accepted and signed (the upgrade from a version that
// did not sign). Call it before the store is used.
func (s *Store) SetIntegrity(key []byte, migrating bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.key, s.migrating = key, migrating
}

// Path returns the file path.
func (s *Store) Path() string { return s.path }

// Load reads the file.
func (s *Store) Load() (*File, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if f != nil {
		warnUnknown(s.path, f)
	}
	return f, err
}

// load reads and verifies the file; s.mu is held.
func (s *Store) load() (*File, error) {
	f, existed, err := loadFile(s.path)
	if err != nil || s.key == nil {
		if f != nil {
			f.MAC = ""
			s.captureLegacyDebug(f)
			s.dropRetired(f)
			migrateDebugImages(f)
		}
		return f, err
	}
	migrating := s.migrating
	s.migrating = false // only the first read may accept an unsigned file
	if !existed {
		return f, nil
	}
	sig := f.MAC
	f.MAC = ""
	err = integrity.Verify(s.key, settingsDomain, f.Clone(), sig)
	switch {
	case err == nil:
		s.captureLegacyDebug(f)
		s.dropRetired(f)
		migrateDebugImages(f)
		return f, nil
	case errors.Is(err, integrity.ErrMissing) && migrating:
		s.captureLegacyDebug(f)
		gone := dropRetired(f)
		warnRetired(s.path, gone)
		migrateDebugImages(f)
		if err := save(s.path, f, s.key); err != nil {
			return nil, err
		}
		if s.OnIntegrity != nil {
			s.OnIntegrity(true)
		}
		return f, nil
	}
	if s.OnIntegrity != nil {
		s.OnIntegrity(false)
	}
	return nil, fmt.Errorf("%s: %w", s.path, ErrIntegrity)
}

// dropRetired removes retired keys from a verified file and, if there were
// any, rewrites it so the warning appears once. s.mu is held.
func (s *Store) dropRetired(f *File) {
	gone := dropRetired(f)
	if len(gone) == 0 {
		return
	}
	warnRetired(s.path, gone)
	if err := save(s.path, f, s.key); err != nil {
		slog.Warn("settings: cannot rewrite the file without the dropped keys", "file", s.path, "err", err)
	}
}

// Update loads the file, calls fn, and saves the result unless fn returns an
// error.
func (s *Store) Update(fn func(*File) error) (*File, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := lock(s.path)
	if err != nil {
		return nil, err
	}
	defer unlock()
	f, err := s.load()
	if err != nil {
		return nil, err
	}
	if err := fn(f); err != nil {
		return nil, err
	}
	if err := save(s.path, f, s.key); err != nil {
		return nil, err
	}
	return f, nil
}

// ErrChanged is returned by UpdateIf and QuarantineIf when the file is no
// longer the one the caller read: someone else wrote it in between.
var ErrChanged = errors.New("settings: the file changed since it was read")

// token names the exact bytes of the file (a hash); s.mu is held. A missing
// file has its own token.
func (s *Store) token() string {
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return "absent"
	}
	if err != nil {
		return "unreadable"
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Snapshot is Load that also returns a token for the file it read (also when
// the file is unusable). A writer that must not overwrite what it did not see,
// such as a restore that lands while a restart is built, passes the token to
// UpdateIf or QuarantineIf.
func (s *Store) Snapshot() (*File, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if f != nil {
		warnUnknown(s.path, f)
	}
	return f, s.token(), err
}

// UpdateIf is Update that applies only if the file still is the one the token
// names; otherwise it returns ErrChanged and writes nothing. The file lock
// (LockPath) is held from the check to the rename, so a restore, which takes
// it too, cannot land in between.
func (s *Store) UpdateIf(token string, fn func(*File) error) (*File, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := lock(s.path)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if s.token() != token {
		return nil, ErrChanged
	}
	f, err := s.load()
	if err != nil {
		return nil, err
	}
	if err := fn(f); err != nil {
		return nil, err
	}
	if err := save(s.path, f, s.key); err != nil {
		return nil, err
	}
	return f, nil
}

// FailedPath is where Quarantine puts an unusable file.
func FailedPath(path string) string { return path + ".failed" }

// Quarantine moves an unusable file aside, to <path>.failed, keeping it for
// inspection.
func (s *Store) Quarantine() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := lock(s.path)
	if err != nil {
		return err
	}
	defer unlock()
	return s.quarantine()
}

// QuarantineIf is Quarantine that applies only if the file still is the one the
// token names; otherwise it returns ErrChanged.
func (s *Store) QuarantineIf(token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := lock(s.path)
	if err != nil {
		return err
	}
	defer unlock()
	if s.token() != token {
		return ErrChanged
	}
	return s.quarantine()
}

func (s *Store) quarantine() error {
	err := os.Rename(s.path, FailedPath(s.path))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Confirm clears the pending change and returns its keys, or ErrNothingPending.
// A change whose deadline has passed at now is not confirmed (ErrExpired): the
// supervisor, which may be busy with another restart, still has to roll it back.
func (s *Store) Confirm(now time.Time) ([]string, error) {
	var keys []string
	_, err := s.Update(func(f *File) error {
		if f.Pending == nil {
			return ErrNothingPending
		}
		if f.Pending.Expired(now) {
			return ErrExpired
		}
		keys = f.Pending.Keys
		f.Pending = nil
		return nil
	})
	return keys, err
}

// Expired reports whether the pending change's deadline has passed.
func (p *Pending) Expired(now time.Time) bool { return p != nil && !now.Before(p.Deadline) }
