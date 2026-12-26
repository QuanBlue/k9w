package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/alerts"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/events"
	"github.com/QuanBlue/k9w/internal/filelock"
	"github.com/QuanBlue/k9w/internal/history"
	"github.com/QuanBlue/k9w/internal/prefs"
	"github.com/QuanBlue/k9w/internal/rightsizing"
	"github.com/QuanBlue/k9w/internal/secscan"
	"github.com/QuanBlue/k9w/internal/settings"
	"github.com/QuanBlue/k9w/internal/stats"
	"github.com/QuanBlue/k9w/internal/store"
	"k8s.io/client-go/rest"
)

// Modes of an installation.
const (
	ModeLocal   = "local"
	ModeCluster = "in-cluster"
)

// Names of the parts of a backup.
const (
	PartKeys        = "keys"
	PartUsers       = "users"
	PartAI          = "ai"
	PartClusters    = "clusters"
	PartStats       = "stats"
	PartAIUsage     = "ai-usage"
	PartPrefs       = "prefs"
	PartAlerts      = "alerts"
	PartRightSizing = "rightsizing"
	PartSecurity    = "security"
	// PartAlertmanager is the alert engine's configuration and silences in
	// the alerts receiver's store (Secret k9w-alertmanager); only those keys.
	PartAlertmanager = "alertmanager"
	PartSettings     = "settings"
	// PartRuntime is the live Admin overrides of a cluster (Secret k9w-settings).
	PartRuntime = "runtime-settings"
	// convPrefix + 0..15 are the conversation shards.
	convPrefix = "conv-"
	// historyPrefix + 0..7 are the object change history shards (including
	// the Record Secret history switch in shard 0).
	historyPrefix = "history-"
)

// part describes one part: whether a backup must have it, the version of its
// format this build writes and reads, and where it lives.
type part struct {
	name     string
	required bool
	schema   int
	secret   string // Secret in a cluster ("" for settings: local mode only)
	// cluster: kept in a cluster only. A backup without it leaves what is there:
	// it was made by an older k9w, and clearing could undo a read-only switch.
	cluster bool
}

// parts lists every part, in the order a restore writes them. The keys come
// last: a replica reloads when it sees them change, and then everything else
// must already be in place.
func parts() []part {
	out := []part{
		{name: PartUsers, required: true, schema: store.UserSchemaLatest, secret: store.UsersSecretName},
		{name: PartAI, required: true, schema: ai.StoreSchema, secret: store.AISecretName},
		{name: PartClusters, required: true, schema: clusters.StoreSchema, secret: store.ClustersSecretName},
		{name: PartStats, schema: stats.Schema, secret: store.StatsSecretName},
		{name: PartUserStats, schema: stats.UserSchema, secret: store.UserStatsSecretName},
		{name: PartAIUsage, schema: ai.UsageSchema, secret: store.AIUsageSecretName},
		{name: PartPrefs, schema: prefs.Schema, secret: store.PrefsSecretName},
		{name: PartAlerts, schema: alerts.Schema, secret: store.AlertsSecretName},
		{name: PartRightSizing, schema: rightsizing.Schema, secret: store.RightSizingSecretName},
		{name: PartSecurity, schema: secscan.Schema, secret: securitySecretName},
		{name: PartAlertmanager, schema: alerts.AMBackupSchema, secret: store.AlertmanagerSecretName},
	}
	out = append(out, part{name: PartRuntime, schema: settings.Version, secret: store.SettingsSecretName, cluster: true})
	for i, n := range store.HistorySecretNames() {
		out = append(out, part{name: historyPrefix + strconv.Itoa(i), schema: history.Schema, secret: n})
	}
	for i, n := range store.EventsSecretNames() {
		out = append(out, part{name: eventsPrefix + strconv.Itoa(i), schema: events.Schema, secret: n})
	}
	for i, n := range store.ConvSecretNames() {
		out = append(out, part{name: convPrefix + strconv.Itoa(i), schema: ai.ConvSchema, secret: n})
	}
	out = append(out, part{name: PartSettings, schema: settings.Version}, part{name: PartKeys, required: true, schema: keysSchema, secret: store.KeysSecretName})
	return out
}

// keysSchema is the format of the keys part: the data keys of k9w-keys.
const keysSchema = 1

// TODO(merge): Use store.SecuritySecretName.
const securitySecretName = "k9w-security"

func partByName(name string) (part, bool) {
	for _, p := range parts() {
		if p.name == name {
			return p, true
		}
	}
	return part{}, false
}

func isConv(name string) bool {
	return len(name) > len(convPrefix) && name[:len(convPrefix)] == convPrefix
}

// Env is one k9w installation: where its state is kept, and what describes it
// in a backup's manifest.
type Env struct {
	Mode string
	// Namespace is the release namespace in a cluster ("" in local mode).
	Namespace string
	// ExternalURL is the URL browsers use, for the passkey warning.
	ExternalURL string
	// Dir is the data directory in local mode.
	Dir string
	// Backends holds a backend for every part the installation can keep;
	// settings only in local mode.
	Backends map[string]store.Backend
	// Values is the reference values of the running configuration (YAML,
	// without secrets), or nil.
	Values []byte
}

// Label names the installation for messages: the namespace, or the data
// directory.
func (e *Env) Label() string {
	if e.Mode == ModeCluster {
		return "namespace " + e.Namespace
	}
	return "data directory " + e.Dir
}

// ConfirmWord is what an operator types to confirm a restore into e: the
// namespace in a cluster, "restore" in local mode.
func (e *Env) ConfirmWord() string {
	if e.Mode == ModeCluster {
		return e.Namespace
	}
	return "restore"
}

// LocalEnv is the installation of a local-mode users file: everything next to
// it (users.keys.json, ai.json, clusters.json, ai-usage.json, prefs.json, alerts.json,
// stats.json, user-stats.json,
// settings.json, history/, events/, conversations/).
func LocalEnv(usersFile string) (*Env, error) {
	if usersFile == "" {
		return nil, errors.New("backup: no users file")
	}
	dir := filepath.Dir(usersFile)
	st, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("backup: %s does not exist (create it first, with mode 0700)", dir)
	}
	if err != nil || !st.IsDir() {
		return nil, fmt.Errorf("backup: %s is not a directory", dir)
	}
	keys := store.DefaultKeysFile(usersFile)
	b := map[string]store.Backend{
		PartUsers:        store.NewFileBackend(usersFile),
		PartKeys:         store.NewFileBackend(keys),
		PartAI:           store.NewFileBackend(store.DefaultAIFile(usersFile)),
		PartClusters:     store.NewFileBackend(store.DefaultClustersFile(usersFile)),
		PartAIUsage:      store.NewFileBackend(store.DefaultAIUsageFile(usersFile)),
		PartPrefs:        store.NewFileBackend(store.DefaultPrefsFile(usersFile)),
		PartAlerts:       store.NewFileBackend(store.DefaultAlertsFile(usersFile)),
		PartRightSizing:  store.NewFileBackend(filepath.Join(dir, "rightsizing.json")),
		PartSecurity:     store.NewFileBackend(filepath.Join(dir, secscan.FileName)),
		PartAlertmanager: store.NewFileBackend(filepath.Join(dir, "alertmanager.json")),
		PartStats:        &rawFile{path: filepath.Join(dir, stats.FileName), key: stats.DataKey},
		PartUserStats:    &rawFile{path: filepath.Join(dir, stats.UserFileName), key: stats.DataKey},
		PartSettings:     &rawFile{path: settings.Path(usersFile), key: settingsKey, lock: settings.LockPath(settings.Path(usersFile))},
	}
	histDir := filepath.Join(dir, "history")
	for i := range store.HistoryShards {
		b[historyPrefix+strconv.Itoa(i)] = &lazyDir{dir: histDir, b: store.NewFileBackend(filepath.Join(histDir, "history-"+strconv.Itoa(i)+".json"))}
	}
	evDir := filepath.Join(dir, eventsDir)
	for i := range store.EventsShards {
		b[eventsPrefix+strconv.Itoa(i)] = &lazyDir{dir: evDir, b: store.NewFileBackend(filepath.Join(evDir, "events-"+strconv.Itoa(i)+".json"))}
	}
	convDir := store.DefaultConvDir(usersFile)
	for i := range store.ConvShards {
		b[convPrefix+strconv.Itoa(i)] = &lazyDir{dir: convDir, b: store.NewFileBackend(filepath.Join(convDir, "conv-"+strconv.Itoa(i)+".json"))}
	}
	return &Env{Mode: ModeLocal, Dir: dir, Backends: b}, nil
}

// settingsKey is the data key of the settings part: the file's name.
const settingsKey = settings.FileName

// ClusterEnv is the installation in a namespace, reached with cfg (the pod's
// ServiceAccount, or an operator's kubeconfig).
func ClusterEnv(cfg *rest.Config, namespace string) (*Env, error) {
	b := map[string]store.Backend{}
	for _, p := range parts() {
		if p.secret == "" {
			continue
		}
		sb, err := store.NewSecretBackend(cfg, namespace, p.secret)
		if err != nil {
			return nil, err
		}
		b[p.name] = sb
	}
	return &Env{Mode: ModeCluster, Namespace: namespace, Backends: b}, nil
}

// MemoryEnv is an installation in memory, for tests.
func MemoryEnv(mode, namespace string) *Env {
	b := map[string]store.Backend{}
	for _, p := range parts() {
		if p.secret == "" && mode == ModeCluster || p.cluster && mode == ModeLocal {
			continue
		}
		b[p.name] = store.NewMemoryBackend()
	}
	return &Env{Mode: mode, Namespace: namespace, Backends: b}
}

// rawFile keeps one file as one data key (stats.json, settings.json). Its
// version is the hash of the content; an empty data map removes the file.
// lock, if set, is the file's lock file, held from the version check to the
// write: the settings file's, which k9w's own writers take too.
type rawFile struct {
	path string
	key  string
	lock string
}

func (f *rawFile) read() ([]byte, string, error) {
	st, err := os.Lstat(f.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	if !st.Mode().IsRegular() {
		return nil, "", fmt.Errorf("backup: %s is not a regular file", f.path)
	}
	if st.Size() > 64<<20 {
		return nil, "", fmt.Errorf("backup: %s is too large", f.path)
	}
	b, err := os.ReadFile(f.path)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(b)
	return b, hex.EncodeToString(sum[:]), nil
}

// Load implements store.Backend.
func (f *rawFile) Load(context.Context) (store.Snapshot, error) {
	b, v, err := f.read()
	if err != nil {
		return store.Snapshot{}, err
	}
	data := map[string][]byte{}
	if b != nil {
		data[f.key] = b
	}
	return store.Snapshot{Data: data, Version: v}, nil
}

// Save implements store.Backend.
func (f *rawFile) Save(_ context.Context, base store.Snapshot, data map[string][]byte) error {
	if f.lock != "" {
		unlock, err := filelock.Lock(f.lock)
		if err != nil && !errors.Is(err, filelock.ErrUnsupported) {
			return err
		}
		if err == nil {
			defer unlock()
		}
	}
	_, v, err := f.read()
	if err != nil {
		return err
	}
	if v != base.Version {
		return store.ErrConflict
	}
	b, ok := data[f.key]
	if !ok {
		if err := os.Remove(f.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	return writeFile0600(f.path, b)
}

// lazyDir is a conversation shard whose directory is made at the first write
// (and read as empty while it does not exist).
type lazyDir struct {
	dir string
	b   store.Backend
}

func (l *lazyDir) Load(ctx context.Context) (store.Snapshot, error) {
	if _, err := os.Stat(l.dir); errors.Is(err, fs.ErrNotExist) {
		return store.Snapshot{Data: map[string][]byte{}, Version: "0"}, nil
	}
	return l.b.Load(ctx)
}

func (l *lazyDir) Save(ctx context.Context, base store.Snapshot, data map[string][]byte) error {
	if _, err := os.Stat(l.dir); errors.Is(err, fs.ErrNotExist) {
		if len(data) == 0 {
			return nil
		}
		if err := os.MkdirAll(l.dir, 0o700); err != nil {
			return err
		}
	}
	return l.b.Save(ctx, base, data)
}

// writeFile0600 writes b to path through a temporary file and a rename.
func writeFile0600(path string, b []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if err = tmp.Chmod(0o600); err == nil {
		if _, err = tmp.Write(b); err == nil {
			err = tmp.Sync()
		}
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(name, path)
	}
	if err != nil {
		_ = os.Remove(name)
	}
	return err
}
