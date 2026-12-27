// Package app assembles k9w: Kubernetes client factory, user store and keys,
// authentication, audit log, WebSocket hub and HTTP server, for the mode in
// the configuration. It is the only package that knows both internal/auth
// and internal/server.
package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/alerts"
	"github.com/QuanBlue/k9w/internal/alerts/am"
	"github.com/QuanBlue/k9w/internal/alerts/amingest"
	"github.com/QuanBlue/k9w/internal/alerts/ampull"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/backup"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/diag"
	"github.com/QuanBlue/k9w/internal/events"
	"github.com/QuanBlue/k9w/internal/history"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/metricsrc"
	"github.com/QuanBlue/k9w/internal/netguard"
	"github.com/QuanBlue/k9w/internal/objbackup"
	"github.com/QuanBlue/k9w/internal/portforward"
	"github.com/QuanBlue/k9w/internal/prefs"
	"github.com/QuanBlue/k9w/internal/protect"
	"github.com/QuanBlue/k9w/internal/pulses"
	"github.com/QuanBlue/k9w/internal/rightsizing"
	"github.com/QuanBlue/k9w/internal/secscan"
	"github.com/QuanBlue/k9w/internal/server"
	"github.com/QuanBlue/k9w/internal/settings"
	"github.com/QuanBlue/k9w/internal/stats"
	"github.com/QuanBlue/k9w/internal/store"
	"github.com/QuanBlue/k9w/internal/ws"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// Deps are the optional inputs of New. Zero values select production
// behaviour for the configured mode.
type Deps struct {
	reads *audit.Reads // set by New: what records the reads of cluster data

	Logger  *slog.Logger
	Static  fs.FS
	Built   bool
	Version string
	// Audit receives the audit log (JSON lines). Default os.Stdout.
	Audit io.Writer
	// Events takes what k9w refused, and the questions behind it: every source
	// (the assistant, the API, the bot, the audit log) gets this one sink. Nil
	// is the event log of the App; tests give their own.
	Events events.Sink

	// For tests: a ready factory and store backends instead of the ones the
	// mode implies, a clock, cheap password hashing and a short WebSocket
	// re-check interval.
	Factory         *kube.Factory
	UsersBackend    store.Backend
	KeysBackend     store.Backend
	Now             func() time.Time
	PasswordParams  auth.PasswordParams
	RecheckInterval time.Duration

	// For tests of the assistant: a configuration instead of the file named
	// by Config.AIConfig, and a model provider instead of the real adapters.
	AIConfig   *ai.Config
	AIProvider func(*ai.ProviderConfig) (ai.Provider, error)
	// AIBackend replaces the assistant settings store (ai.json, Secret
	// k9w-ai). With UsersBackend set and AIBackend nil, an in-memory one.
	AIBackend store.Backend
	// ClustersBackend replaces the store of remote clusters (clusters.json,
	// Secret k9w-clusters). With UsersBackend set and ClustersBackend nil, an
	// in-memory one.
	ClustersBackend store.Backend
	// The central state of a cluster (Secrets k9w-logins, k9w-activity,
	// k9w-stats, k9w-ai-usage, k9w-portforwards and k9w-challenges). With
	// UsersBackend set, each that is nil is in memory.
	LoginsBackend   store.Backend
	ActivityBackend store.Backend
	// RightSizingBackend replaces the store of the right-sizing samples.
	RightSizingBackend   store.Backend
	SecurityCheckBackend store.Backend
	SecurityCheckEngine  *SecurityCheckEngine
	// AlertmanagerBackend replaces the store of the alerts receiver (Secret
	// k9w-alertmanager, alertmanager.json).
	AlertmanagerBackend store.Backend
	// AlertsQuerier replaces what API v2 (/alertmanager/<cluster>/api/v2/) reads:
	// by default the alerts service, when it implements am.Querier.
	AlertsQuerier am.Querier
	StatsBackend  store.Backend
	// UserStatsBackend and EventsBackends replace the stores of the statistics
	// per user (Secret k9w-user-stats) and of the event log (Secrets
	// k9w-events-*). With UsersBackend set, each that is nil is in memory.
	UserStatsBackend  store.Backend
	EventsBackends    []store.Backend
	AIUsageBackend    store.Backend
	ForwardsBackend   store.Backend
	ChallengesBackend store.Backend
	// PrefsBackend replaces the store of the accounts' UI preferences (Secret
	// k9w-prefs, prefs.json). With UsersBackend set and PrefsBackend nil, an
	// in-memory one.
	PrefsBackend store.Backend
	// ConvBackends replaces the store.ConvShards stores of the assistant's
	// conversations (Secrets k9w-conv-*, the conversations directory). With
	// UsersBackend set and ConvBackends nil, in-memory ones.
	ConvBackends []store.Backend
	// ReplicaPoll replaces how often a replica reads the cluster and assistant
	// stores again.
	ReplicaPoll time.Duration
	// ClusterTest replaces the connection test of the clusters API, for tests.
	ClusterTest func(context.Context, clusters.Credentials) clusters.TestResult
	// ClusterRateLimit is how many calls a minute one admin may make that
	// connect to a cluster (test, add, update); 0 is 10.
	ClusterRateLimit int

	// Scheduled backups to object storage (--backup-s3-*), for tests: the
	// installation, the bucket and the store of the schedule state instead
	// of the real ones, the scheduler's tick, and how long a restore from
	// the bucket waits for the replicas.
	ObjectBackupEnv    func() (*backup.Env, error)
	ObjectBackupBucket objbackup.Bucket
	ObjectBackupState  store.Backend
	ObjectBackupTick   time.Duration
	ObjectBackupSettle time.Duration
	// ObjectBackupTestHTTP replaces the HTTP client of the storage test of
	// Admin > Backup (no address policy; tests).
	ObjectBackupTestHTTP *http.Client

	// Supervisor runs the app and restarts it with new settings (local mode).
	// Nil: the settings routes answer 501.
	Supervisor Supervisor
	// ClusterCheck replaces the kubeconfig reachability check of the settings
	// API, for tests.
	ClusterCheck func(context.Context, *config.Config) error
	// KubeconfigPolicy replaces the check that refuses a web-set kubeconfig
	// with an exec plugin or auth provider, for tests (nil: the real one).
	KubeconfigPolicy func(path, context string) error
	// RBAC replaces the client with k9w's own identity that manages the
	// bindings of groups, for tests.
	RBAC kubernetes.Interface
	// AdminRBAC replaces the client that acts as the admin who changes a group
	// (the impersonated one, used for the "bind" permission check), for tests.
	AdminRBAC func(kube.Identity) (kubernetes.Interface, error)

	// VolumeStats replaces the kubelet poller of --volume-stats, for tests.
	VolumeStats ws.VolumeStats

	// Reload asks the process to build the app again (the supervisor); a
	// restore of the state needs it. Nil: the server logs that it must be
	// restarted.
	Reload func(reason string)
	// RestorePoll replaces how often the keys are read for a restore.
	RestorePoll time.Duration
	// BackupEnv replaces the installation the Backup section exports and
	// restores (tests); nil: the data directory or the release's Secrets.
	BackupEnv func() (*backup.Env, error)
	// BackupSettle replaces how long a restore waits for the replicas
	// (tests).
	BackupSettle time.Duration
	// BackupSafetyDir replaces where a local installation keeps the safety
	// backup of a restore besides the download (tests).
	BackupSafetyDir string
	// BackupMaxUpload replaces the size limit of an uploaded backup (tests).
	BackupMaxUpload int64

	// HistoryBackends replaces the store.HistoryShards stores of the object
	// history (Secrets k9w-history-*, the history directory). With
	// UsersBackend set and HistoryBackends nil, in-memory ones.
	HistoryBackends []store.Backend
	// AlertsBackend replaces the store of the alerts (alerts.json, Secret
	// k9w-alerts), TelegramAPI the address of the Bot API and AlertsTick how
	// often the alerts look at what is due, for tests.
	AlertsBackend store.Backend
	TelegramAPI   string
	AlertsTick    time.Duration
	// SettingsBackend replaces the live runtime settings store (Secret
	// k9w-settings in a cluster); nil uses the default cluster Secret or
	// memory when UsersBackend is set.
	SettingsBackend store.Backend
	// LogLevel, when set, lets in-cluster live settings update the active slog
	// level without restarting the process.
	LogLevel *slog.LevelVar
	// LegacyDebug optionally supplies retired global debug values for
	// first-start per-cluster migration (tests; production reads settings.Store
	// or runtimeSettings).
	LegacyDebug *settings.LegacyDebug

	// guard fences the stores a restore replaces; New sets it on its copy so
	// that every store factory wraps what it returns.
	guard *restoreGuard
}

// App is an assembled server.
type App struct {
	Server  *server.Server
	Factory *kube.Factory
	// Clusters holds the primary cluster (Factory) and the remote ones.
	Clusters *clusters.Registry
	// Auth is nil in dev mode.
	Auth *auth.Service
	// UsersFile and KeysFile are set in local mode.
	UsersFile, KeysFile string
	// NoUsers reports that the user store was empty at start.
	NoUsers bool
	// Audit records audit events to the same sinks as the app itself.
	Audit audit.Auditor

	users     *store.UserStore
	keys      *store.Keys
	hub       *ws.Hub
	monCancel context.CancelFunc
	ai        *ai.Service // nil unless the assistant is on
	aiAdmin   *ai.Admin   // nil in dev mode
	tgAPI     *telegramAPI
	// convShards finds the shards of the stored conversations, also with the
	// assistant off (an account change deletes them without the key); nil in
	// dev mode.
	convShards func() ([]store.Backend, error)
	// convRetry tries again the deletions of conversations that failed.
	convRetry convRetry
	sinks     *auditSinks
	stats     *stats.Collector
	// events is the log of what was refused and the questions behind it. It is
	// built before the assistant and the server, which add to it (events.Sink);
	// it is never nil after New, and drops everything without a store.
	events *events.Log
	// history records object changes; nil when off.
	history *history.Recorder
	// debugSweeper deletes finished/expired k9w.io/debug pods when enabled.
	debugSweeper   *kube.DebugSweeper
	sweeperInitErr string
	// pulses keeps in-memory health count and cluster usage history for :pulses.
	pulses *pulses.Store
	// rightSizing samples the usage of containers; nil when off.
	rightSizing     *rightsizing.Engine
	stopRightSizing func()
	securityCheck   *secscan.Service
	// ingest holds the external alerts and the tokens of the alerts receiver.
	ingest       *amingest.Service
	ingestListen string
	stopIngest   func()
	// pull reads the alerts of the clusters whose Prometheus cannot push.
	pull     *ampull.Puller
	stopPull func()
	// sources are the metrics sources of the clusters (Admin > Clusters).
	sources *metricsrc.Sources
	// alerts sends to the Telegram group; nil without accounts (dev mode). It
	// runs while the switch of Admin > Alerts is on.
	alerts *alerts.Service
	// prefs holds the accounts' UI preferences; nil in dev mode.
	prefs *prefs.Store
	// runtime holds live-editable in-cluster Admin overrides; nil outside a
	// cluster or when Secret k9w-settings is unavailable.
	runtime *runtimeSettings
	// stopSync ends the polling of the shared stores; nil with one replica.
	stopSync func()
	// keysBackend is the keys blob (k9w-keys, users.keys.json); restore
	// follows a restore through it. Both nil in dev mode.
	keysBackend store.Backend
	// restoreID is the restore ID of the keys this generation was built from.
	restoreID string
	restore   *restoreWatch
	// objBackup runs the scheduled backups to object storage; nil when off.
	objBackup *objBackup
	log       *slog.Logger // nil: discard
	// closeOnce runs the steps of Close once: a Close after a CloseWithin
	// that gave up waits for the one still running.
	closeOnce sync.Once
}

// Flush writes what this process has counted to the central stores now. A
// shutdown calls it before it waits for running requests, so that a process
// killed at the end of its grace period loses little.
func (a *App) Flush() {
	if a.ai != nil {
		a.ai.FlushUsage()
		a.ai.FlushConversations()
	}
	_ = a.stats.Flush()
	if err := a.events.Flush(context.Background()); err != nil {
		a.logger().Warn("events: cannot write the event log", "err", err)
	}
	if a.rightSizing != nil {
		if err := a.rightSizing.Flush(context.Background()); err != nil {
			a.logger().Warn("rightsizing: cannot write the samples", "err", err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	a.history.Flush(ctx)
}

// pauseForRestore returns what a server does when a restore takes the lock:
// it ends the WebSocket streams (shells, logs, watches) and the port forwards
// here, cancels the assistant's turns and forgets its unsaved conversations,
// which were made with the keys being replaced (the stores refuse their
// writes anyway). The new requests get 503 meanwhile (server.Options.PauseReason).
func (a *App) pauseForRestore(log *slog.Logger) func() {
	return func() {
		if a.Server != nil {
			a.Server.PauseForRestore()
		}
		if a.ai != nil {
			if n := a.ai.DropUnsaved(); n > 0 {
				log.Warn("restore: assistant conversations with unsaved changes were dropped", "conversations", n)
			}
		}
	}
}

// Close stops the port forwards, the assistant's turns and the watches, writes
// what is pending and closes the audit sinks.
func (a *App) Close() { a.close(func(string) {}) }

// CloseWithin runs Close but returns after d at most, and reports whether
// Close finished. A step that does not end (a store that does not answer, a
// lock held by a stuck write) must not keep the process past the pod's
// terminationGracePeriodSeconds, when it is killed with nothing logged: the
// step given up on is logged instead. The steps after it are skipped, which
// at exit loses at most what they would have written.
func (a *App) CloseWithin(d time.Duration) bool {
	var step atomic.Pointer[string]
	step.Store(new(string))
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.close(func(s string) { step.Store(&s) })
	}()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-done:
		return true
	case <-t.C:
		a.logger().Warn("shutdown: a step did not finish in time; it is given up on", "step", *step.Load(), "timeout", d)
		return false
	}
}

func (a *App) logger() *slog.Logger {
	if a.log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return a.log
}

// slowCloseStep is how long a step of close may take before it is logged.
var slowCloseStep = 2 * time.Second

// close runs the steps of Close in order, once, naming each to at before it
// runs.
func (a *App) close(at func(step string)) {
	a.closeOnce.Do(func() { a.closeSteps(at) })
}

func (a *App) closeSteps(at func(step string)) {
	run := func(name string, f func()) {
		at(name)
		start := time.Now()
		f()
		if d := time.Since(start); d > slowCloseStep {
			a.logger().Warn("shutdown: a step was slow", "step", name, "took", d.Round(time.Millisecond))
		}
	}
	// Before the audit sinks: a forward's end is audited.
	if a.Server != nil {
		run("port forwards", a.Server.Close)
	}
	if a.monCancel != nil {
		a.monCancel()
	}
	if a.stopSync != nil {
		run("store sync", a.stopSync)
	}
	run("restore watch", a.restore.stop)
	// Before the audit sinks: a run cut short is audited.
	run("object backups", a.objBackup.stop)
	if a.securityCheck != nil {
		run("security check", a.securityCheck.Close)
	}
	// Before the assistant: an answer of the group runs in it.
	if a.alerts != nil {
		run("alerts", a.alerts.Close)
	}
	// Before the assistant: a retry deletes through it.
	run("conversation deletions", a.convRetry.stop)
	if a.ai != nil {
		run("assistant", a.ai.Close)
	}
	if a.hub != nil {
		run("watch hub", a.hub.Close)
	}
	if a.Auth != nil {
		run("auth", a.Auth.Close)
	}
	run("object history", a.history.Close)
	if a.stopRightSizing != nil {
		run("rightsizing watch", a.stopRightSizing)
	}
	run("rightsizing", a.rightSizing.Close)
	if a.stopIngest != nil {
		run("alerts receiver", a.stopIngest)
	}
	if a.stopPull != nil {
		run("alerts pull", a.stopPull)
	}
	run("stats", func() { _ = a.stats.Close() })
	run("event log", a.events.Close)
	// Last: everything above may still write an audit line.
	run("audit sinks", a.sinks.close)
}

// startupTimeout bounds reading the stores at start.
const startupTimeout = 30 * time.Second

// New builds the application for cfg. Outside dev mode it always wires real
// authentication; there is no configuration that serves cluster data
// without either dev mode or a login.
func New(ctx context.Context, cfg *config.Config, d Deps) (*App, error) {
	if cfg == nil {
		return nil, errors.New("app: nil config")
	}
	log := d.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if d.Audit == nil {
		d.Audit = os.Stdout
	}
	d.guard = &restoreGuard{}
	now := d.Now
	if now == nil {
		now = time.Now
	}
	factory := d.Factory
	if factory == nil {
		var err error
		if factory, err = newFactory(cfg, d.Version); err != nil {
			return nil, err
		}
		if !factory.Dev() {
			if err := factory.SetInstall(cfg.InstallName); err != nil {
				return nil, err
			}
		}
	}
	// One writer for every audit line: auth events and WebSocket events.
	cnp := clusterNetPolicy(cfg, factory, os.Getenv)
	if cfg.Mode == config.ModeInCluster && d.Factory == nil {
		// More addresses of k9w's own cluster: its service name and the control
		// plane endpoints behind it.
		cnp.Own = append(cnp.Own, ownClusterAddrs(ctx, factory, net.DefaultResolver)...)
	}
	anp := aiNetPolicy(cfg, cnp.Own)
	maxStale := time.Duration(0)
	if cfg.Shared() {
		maxStale = clustersMaxStale
	}
	reg := clusters.New(factory, nil, clusters.Options{UserAgent: "k9w/" + d.Version, Logger: log, Now: now, Test: d.ClusterTest, Net: cnp, MaxStale: maxStale, Install: cfg.InstallName, MonitorInterval: clusterMonitorInterval})
	reg.SetDebugDefaults(cfg.Debug, cfg.Dev)
	a := &App{Factory: factory, Clusters: reg, log: log}
	central, err := centralState(ctx, cfg, d)
	if err != nil {
		return nil, err
	}
	// dataDir holds audit.jsonl and stats.json: next to the users file in local
	// mode, --data-dir (a volume) in a cluster; empty keeps both in memory.
	dataDir := ""
	switch {
	case cfg.UsersFile != "":
		// Local mode: keep the log next to the users file as well, for the
		// admin console. A missing directory is reported by the stores below.
		if dir := filepath.Dir(cfg.UsersFile); isDir(dir) {
			dataDir = dir
		}
	case cfg.DataDir != "":
		if !isDir(cfg.DataDir) {
			return nil, fmt.Errorf("--data-dir %s: not a directory", cfg.DataDir)
		}
		dataDir = cfg.DataDir
	}
	sinks, err := newAuditSinks(cfg, d.Audit, dataDir, cnp.Own, log, now)
	if err != nil {
		return nil, err
	}
	a.sinks = sinks
	// The statistics of the admin console: every audit event is counted too.
	statDir := dataDir
	if cfg.Dev {
		statDir = ""
	}
	coll, serr := newStats(ctx, central.stats, statDir, now, log)
	if serr != nil {
		log.Warn(serr.Error())
	}
	coll.WrapBackend(d.guard.wrap)
	a.stats = coll
	trackUsers(ctx, coll, cfg, d, statDir, log)
	a.events = events.New(events.Options{Redact: ai.Redact, Now: now, Logger: log})
	if d.Events == nil {
		d.Events = a.events
	}
	rawLog := audit.NewSplit(sinks.out, sinks.reads)
	// Past the tee below: a read is no action to count, nor a refused one an attack.
	reads := audit.NewReads(rawLog, cfg.AuditReads, now)
	d.reads = reads
	tee := &alertTee{next: events.Audited(coll.Tee(rawLog), d.Events)}
	var auditLog audit.Auditor = tee
	// A security threshold crossed is one audit line, which the alerts follow.
	coll.SetAlert(func(al stats.Alert) { timedAuditor{auditLog, now}.Record(suspectedAttack(al)) })
	// A security event without an audit line of its own gets one, so that the
	// audit log opened from Statistics shows what the statistics count. The
	// collector counts it itself: the line goes past the tee.
	coll.SetSecurityLog(timedAuditor{rawLog, now})
	fail := func(err error) (*App, error) {
		a.Close()
		return nil, err
	}
	opts := server.Options{
		Config: cfg, Kube: factory, Clusters: reg, Static: d.Static, Built: d.Built, Logger: log, Version: d.Version,
		Auditor:           WSAuditor{Auditor: auditLog, Now: now, Reads: reads},
		Audit:             timedAuditor{auditLog, now},
		WSRecheckInterval: d.RecheckInterval,
		Security:          coll.Security,
		SecurityAt:        coll.SecurityAt,
		Reads:             reads,
		Events:            d.Events,
	}
	if cfg.Shared() {
		opts.WSRecheckFresh = sharedRecheckFresh
	}
	if cfg.Mode == config.ModeInCluster && central.settings != nil {
		pfReady := !cfg.Shared() || central.forwards != nil
		if a.runtime, err = newRuntimeSettings(ctx, d.guard.wrap(central.settings), cfg, d.LogLevel, cfg.Features.AI, pfReady, log); err != nil {
			return fail(err)
		}
		opts.FeaturesFn = a.runtime.Features
		opts.DebugFn = a.runtime.Debug
		opts.ExecIdleFn = a.runtime.ExecIdle
		opts.TerminalMaxSessionsFn = a.runtime.TerminalMaxSessions
		opts.TerminalFileMaxBytesFn = a.runtime.TerminalFileMaxBytes
		opts.TimezoneFn = a.runtime.Timezone
	}
	a.rightSizing = newRightSizing(ctx, cfg, d, factory, dataDir, now, log)
	a.ingest = newIngest(ctx, cfg, d, dataDir, now, log)
	a.ingestListen = cfg.AlertsListen
	opts.RightSizing = a.rightSizing
	opts.RightSizingClusterOn = func(c string) bool { return a.rightSizingOnCluster(cfg, c) }
	opts.TrafficOn = func(c string) bool { return a.trafficMapOnCluster(cfg, c) }
	opts.TrafficSource = func(c string) string { return a.trafficMapSource(cfg, c) }
	aiFile, err := loadAIFile(cfg, d, log)
	if err != nil {
		return fail(err)
	}
	var metricsDeploy *metricsrc.Deployment
	if cfg.MetricsConfig != "" {
		var merr error
		metricsDeploy, merr = metricsrc.LoadFile(cfg.MetricsConfig)
		if merr != nil {
			return fail(merr)
		}
	}
	// The metrics sources of the clusters: the Prometheus or VictoriaMetrics
	// that right-sizing and the assistant ask. The store and the key come once
	// the clusters store is set up (Configure). Default/DefaultInfo keep a
	// v0.1.5 Prometheus saved in Admin > AI (or --ai-config) working on the
	// primary cluster until replaced in Admin > Clusters or --metrics-config.
	a.sources = metricsrc.New(metricsrc.Options{
		Net:        anp,
		Log:        log,
		Now:        now,
		Proxy:      reg.ServiceProxyClient,
		Deployment: metricsDeploy,
		Default: func() *ai.PromEndpoint {
			if a.ai == nil {
				return nil
			}
			return a.ai.PromEndpoint()
		},
		DefaultInfo: func() *metricsrc.DefaultInfo {
			if a.ai == nil {
				return nil
			}
			if u, auth, ok := a.ai.PromDefaultInfo(); ok {
				return &metricsrc.DefaultInfo{Kind: metricsrc.KindPrometheus, URL: u, AuthType: auth}
			}
			return nil
		},
	})
	opts.Sizing = a.sources
	a.pull = a.newPull(reg, now, log)
	if a.rightSizing != nil {
		a.rightSizing.SetSource(func() (rightsizing.Query, string) { return a.sources.Query(clusters.DefaultID) })
	}
	if cfg.Features.AI {
		svc := newAssistant(cfg, d, central.aiUsage, reg, opts.Audit, log, now, aiFile, anp, a.stats, nil, nil, a.runtime)
		a.ai = svc
		opts.AI = svc
		svc.SetPromSourceStatus(a.sources.AssistantEndpointStatus)
		svc.SetPromRawAllowed(a.sources.AllowRawPromQL)
		svc.SetRightSizingFor(a.rightSizingForCluster(cfg))
		svc.SetClusterPolicy(func(c string) (string, []string) {
			p := a.sources.ClusterAI(c)
			return p.Mode, p.Models
		})
	}
	vs, err := newVolumeStats(cfg, d, factory, log)
	if err != nil {
		return fail(err)
	}
	if cfg.Dev {
		opts.Auth, _ = server.NewDevAuth()
		a.events.Disable() // no accounts, and nobody to read it
	} else {
		a.convShards = func() ([]store.Backend, error) {
			s, err := conversationShards(cfg, d, central.conv)
			return d.guard.wrapAll(s), err
		}
		a.prefs = newPrefs(ctx, cfg, d, log, now)
		if a.prefs != nil {
			opts.Prefs = a.prefs
		}
		svc, err := a.newAuthService(ctx, cfg, d, central.auth(cfg), auditLog, log, now)
		if err != nil {
			return fail(err)
		}
		if a.runtime != nil {
			a.runtime.SetAuth(svc)
		}
		if a.ai != nil {
			if a.prefs != nil {
				ps := a.prefs
				a.ai.SetUserLanguage(func(ctx context.Context, user string) string {
					pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
					defer cancel()
					p, _, err := ps.Get(pctx, user)
					if err != nil {
						log.Warn("ai: cannot read user language preference", "user", user, "err", err)
						return ""
					}
					return p[prefs.KeyAILanguage]
				})
			}
			if err := a.storeConversations(cfg, d, central.conv, log, now); err != nil {
				return fail(err)
			}
		}
		ad := NewAuth(svc, factory, log)
		a.Auth = svc
		a.openEvents(ctx, cfg, d, log)
		svc.WarnOrphanedPasskeys(ctx)
		// A restore pauses this server, cuts what runs, fences its writes, then
		// makes it reload (ADR 0016).
		a.restore = newRestoreWatch(ctx, a.keysBackend, a.restoreID, d.Reload, a.pauseForRestore(log), log, now, stateTimeouts{cfg, a.runtime})
		d.guard.arm(a.restore)
		opts.PauseReason = a.restore.pauseReason
		// The group allowlist is live: the groups API changes it without a restart.
		factory.UseAllowlist(svc.GroupPolicy())
		opts.Auth = ad
		opts.Accounts = func(ctx context.Context, name string) (server.Account, error) {
			u, err := a.users.Get(ctx, name)
			switch {
			case errors.Is(err, store.ErrNotFound):
				return server.Account{}, server.ErrNoAccount
			case err != nil:
				return server.Account{}, err
			}
			out := server.Account{Groups: u.Groups}
			// As a sign-in would answer.
			switch {
			case u.Disabled:
				out.Refused = "the account is disabled"
			case factory.CheckIdentity(kube.Identity{Username: u.Username, Groups: u.Groups}) != nil:
				out.Refused = "the account has groups that are not allowed"
			}
			return out, nil
		}
		if central.forwards != nil {
			// Any replica serves a port forward (ADR 0015).
			opts.PortForwards = portforward.NewRecords(central.forwards, log)
		}
		opts.AuthHandler = mountActivityAuth(svc.Handler(), svc, cfg, sinks, now)
		adm := http.NewServeMux()
		adm.Handle("/api/admin/", svc.AdminHandler())
		if list := auditRoute(cfg, sinks); list != nil {
			// A cluster admin reads the events of its clusters (auditHandler).
			adm.Handle("GET /api/admin/audit", svc.Scoped(false, list))
			adm.Handle("GET /api/admin/audit/actions", svc.Scoped(false, auditActions))
		}
		sweeperStatus := func() kube.DebugSweeperStatus {
			if a.debugSweeper != nil {
				return a.debugSweeper.Status()
			}
			return kube.DebugSweeperStatus{Enabled: false, LastError: a.sweeperInitErr}
		}
		securityScheduleVisible := func(ctx context.Context) bool { return a.securityScheduleVisible(ctx, cfg) }
		if cfg.Mode == config.ModeInCluster {
			// Runtime overrides persist in Secret k9w-settings when available;
			// deployment settings and groups still come from Helm chart values.
			(&settingsAPI{
				cfg: cfg, svc: svc, audit: opts.Audit, now: now, policy: svc.GroupPolicy(),
				managed: a.runtime == nil, runtime: a.runtime, started: now(), sweeperStatus: sweeperStatus,
				securityScheduleVisible: securityScheduleVisible,
			}).mount(adm)
			mountManagedGroups(adm, svc)
		}
		if cfg.UsersFile != "" {
			(&settingsAPI{
				sup: d.Supervisor, cfg: cfg, users: a.users, svc: svc, audit: opts.Audit, now: now, restore: a.restore,
				version: d.Version, checkCluster: d.ClusterCheck, policy: svc.GroupPolicy(), log: log,
				refuseKubeconfig: d.KubeconfigPolicy, sweeperStatus: sweeperStatus, securityScheduleVisible: securityScheduleVisible,
			}).mount(adm)
			rbac := d.RBAC
			var rbacOnce sync.Once
			var rbacErr error
			asUser := d.AdminRBAC
			if asUser == nil {
				asUser = factory.ClientsetFor
			}
			(&groupsAPI{
				svc: svc, users: a.users, policy: svc.GroupPolicy(), asUser: asUser, log: log, restore: a.restore,
				resolve: func(id kube.Identity) (kube.Identity, error) {
					res, err := reg.Resolve(id)
					return res.Identity, err
				},
				grant: reg.GrantGroup, forget: reg.ForgetGroup, primaryGroups: reg.PrimaryGroups,
				store: func() *settings.Store {
					if d.Supervisor == nil {
						return nil
					}
					return d.Supervisor.Store()
				},
				rbac: func() (kubernetes.Interface, error) {
					rbacOnce.Do(func() {
						if rbac == nil {
							rbac, rbacErr = factory.OwnClientset()
						}
					})
					return rbac, rbacErr
				},
			}).mount(adm)
		}
		clustersProblem, err := a.setupClusters(ctx, cfg, d, reg, svc.GroupPolicy(), log)
		if err != nil {
			return fail(err)
		}
		if reg.Writable() {
			mctx, mcancel := context.WithTimeout(ctx, startupTimeout)
			_, merr := reg.MigrateDebug(mctx, a.debugMigrationSeed(cfg, d))
			mcancel()
			if merr != nil {
				log.Warn("clusters: cannot migrate legacy debug settings", "err", merr)
			} else if a.runtime != nil {
				dctx, dcancel := context.WithTimeout(ctx, startupTimeout)
				a.runtime.DropRetired(dctx)
				dcancel()
			}
		}
		// Who administers which cluster, and who may change which account: the
		// access tables say.
		reg.SetProtected(cfg.ProtectedNamespaces)
		if cfg.Mode == config.ModeInCluster {
			reg.SetAccessNamespaces(cfg.AccessNamespaces)
		}
		svc.SetRights(reg.Rights)
		ca := &clustersAPI{
			reg: reg, svc: svc, sources: a.sources, audit: opts.Audit, now: now, log: log,
			limit:   newNetLimiter(cmp.Or(d.ClusterRateLimit, netLimitPerMinute), time.Minute),
			problem: clustersProblem,
			userExists: func(ctx context.Context, name string) (bool, error) {
				_, err := a.users.Get(ctx, name)
				if errors.Is(err, store.ErrNotFound) {
					return false, nil
				}
				return err == nil, err
			},
			administrator: func(ctx context.Context, name string) (bool, error) {
				u, err := a.users.Get(ctx, name)
				switch {
				case errors.Is(err, store.ErrNotFound):
					return false, nil // namesExist refuses it
				case err != nil:
					return false, err
				}
				if kube.IsSuperAdmin(u.Groups) {
					return true, nil
				}
				// Rights not known count as an administrator: fail closed.
				rights := reg.Rights(ctx)(u.Username, u.Groups)
				return rights.Unknown || len(rights.Admin) > 0, nil
			},
		}
		svc.SetAssign(ca.assign)
		ca.mount(adm)
		liveFeatures := func() config.Features {
			if a.runtime != nil {
				return a.runtime.Features()
			}
			return cfg.Features
		}
		(&debugAPI{
			reg:         reg,
			svc:         svc,
			audit:       opts.Audit,
			now:         now,
			log:         log,
			protect:     protect.ForConfig(cfg).WithMaybeHome(reg.MaybeHome),
			features:    liveFeatures,
			inCluster:   cfg.Mode == config.ModeInCluster,
			deployDebug: cfg.Features.Debug,
			limit:       newNetLimiter(cmp.Or(d.ClusterRateLimit, netLimitPerMinute), time.Minute),
		}).mount(adm)
		if mb, problem := clusterBackend(cfg, d); mb != nil {
			a.sources.Configure(d.guard.wrap(mb), a.keys.AI)
		} else {
			log.Info("metrics sources cannot be saved", "reason", problem)
		}
		aiOn := func() bool {
			if a.runtime != nil {
				return a.runtime.Features().AI
			}
			return cfg.Features.AI
		}
		(&metricsAPI{
			src: a.sources, reg: reg, svc: svc, audit: opts.Audit, now: now, log: log,
			limit:                  newNetLimiter(cmp.Or(d.ClusterRateLimit, netLimitPerMinute), time.Minute),
			detectLimit:            newNetLimiter(cmp.Or(d.ClusterRateLimit, netLimitPerMinute), time.Minute),
			deployOn:               cfg.Features.RightSizing,
			deploySecurityOn:       cfg.Features.Security,
			deployTrafficOn:        cfg.Features.TrafficMap,
			deployTrafficSource:    cfg.TrafficMap.Source,
			deployTrafficSourceSet: trafficSourceHelmSet(cfg),
			detectTraffic:          a.detectTraffic,
			inCluster:              cfg.Mode == config.ModeInCluster,
			ai:                     a.ai,
			aiOn:                   aiOn,
			pull:                   a.pull,
		}).mount(adm)
		// Scheduled backups to object storage and restores from the bucket
		// (ADR 0017); the routes answer "not configured" without a bucket.
		// One backup slot per process: an export, check or restore of the
		// Backup section, a check or restore from the bucket and a scheduled
		// upload never run at the same time (memory, and no export of a
		// state being replaced).
		backupSlot := make(chan struct{}, 1)
		// In local mode the storage can be set in Admin > Backup: its access
		// key is stored sealed next to the users file, and every address the
		// client connects to passes the clusters' address policy.
		var bcreds *credsStore
		var bnp *netguard.Policy
		if cfg.Mode != config.ModeInCluster && cfg.UsersFile != "" {
			bcreds, bnp = newCredsStore(cfg.UsersFile, a.keys.AI), cnp
		}
		ob, err := newObjBackup(cfg, d, central.activity, opts.Audit, a.restore.Paused, backupSlot, log, now, bcreds, bnp)
		if err != nil {
			return fail(err)
		}
		a.objBackup = ob
		opts.AdminWarnings = func() []diag.Finding {
			out := append(ob.warnings(), capacityWarnings(store.Usage())...)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			for _, w := range svc.SignInWarnings(ctx) {
				out = append(out, diag.Finding{Severity: diag.SevWarn, Kind: w.Kind, Message: w.Message})
			}
			return out
		}
		auditRead, _ := auditReader(cfg, sinks)
		sa := &statsAPI{
			c: a.stats, sessions: svc.ActiveSessions, ai: a.ai != nil, read: auditRead, now: now,
			events: a.events, level: a.questionLevel, accounts: a.users.List, audit: opts.Audit, svc: svc, log: log,
			role: func(u store.User) string {
				if kube.IsSuperAdmin(u.Groups) {
					return "super-admin"
				}
				return reg.TopRole(u.Username, u.Groups)
			},
		}
		if a.ai != nil {
			sa.prices = a.ai.ModelPrice
		}
		sa.mount(adm, svc)
		// a.history is built further down: the routes read it per request.
		(&historyAPI{rec: func() *history.Recorder { return a.history }, svc: svc, audit: opts.Audit, now: now, log: log}).mount(adm)
		a.stats.Start(svc.ActiveSessions)
		a.events.Start()
		if a.aiAdmin, err = a.newAIAdmin(ctx, cfg, d, svc.GroupPolicy().Allowed, aiFile, log, now, anp); err != nil {
			return fail(err)
		}
		(&aiAdminAPI{
			admin: a.aiAdmin, assistant: a.ai, svc: svc, audit: opts.Audit, now: now, log: log,
			limit: newNetLimiter(aiProbeLimitPerMinute, time.Minute),
		}).mount(adm)
		if a.ai != nil {
			opts.AIKeys = a.aiAdmin
		}
		var tgAPI *telegramAPI
		// The alerts are always built: --alerts sets the primary cluster's
		// default switch; per-cluster switches turn them on and off at runtime.
		if a.alerts, err = a.newAlerts(ctx, cfg, d, central.alerts, reg, vs, opts.Audit, log, now, alertsNetPolicy(cfg, cnp.Own)); err != nil {
			return fail(err)
		}
		tee.to.Store(a.alerts)
		(&alertsAPI{
			alerts: a.alerts, reg: reg, svc: svc, audit: opts.Audit, now: now, log: log,
			inCluster: cfg.Mode == config.ModeInCluster,
			limit:     newNetLimiter(alertTestsPerMinute, time.Minute),
		}).mount(adm)
		(&alertmanagerAPI{
			svc: a.ingest, reg: reg, auth: svc, audit: opts.Audit, now: now, log: log,
			enabled: cfg.AlertsListen != "",
		}).mount(adm)
		amq := func() am.Querier {
			if d.AlertsQuerier != nil {
				return d.AlertsQuerier
			}
			// The alerts service answers API v2 (nil when alerts are off).
			if a.alerts == nil {
				return nil
			}
			return a.alerts
		}
		opts.Alertmanager = (&amAPI{
			svc: a.ingest, reg: reg, prot: protect.ForConfig(cfg).WithMaybeHome(reg.MaybeHome),
			identify: ad.Identify, csrf: ad.CheckCSRF, querier: amq, audit: opts.Audit,
			ip: svc.ClientIP, now: now, log: log, origin: cfg.Origin(), ingest: cfg.AlertsIngestOnMain,
			limit: newNetLimiter(amAPIPerMinute, time.Minute),
		}).Handler()
		tgAPI = &telegramAPI{
			alerts: a.alerts, svc: svc, audit: opts.Audit, now: now, log: log,
			redeemLimit:       newNetLimiter(telegramRedeemPerMinute, time.Minute),
			noticeTestLimit:   newNetLimiter(telegramNoticeTestsPerMinute, time.Minute),
			noticeSwitchLimit: newNetLimiter(telegramNoticeSwitchesPerMinute, time.Minute),
		}
		opts.AuthHandler = tgAPI.mountAuth(opts.AuthHandler)
		tgAPI.mountAdmin(adm)
		benv := d.BackupEnv
		if benv == nil {
			benv = func() (*backup.Env, error) { return installationEnv(cfg) }
		}
		safetyDir := d.BackupSafetyDir
		if safetyDir == "" && d.BackupEnv == nil && cfg.UsersFile != "" && isDir(filepath.Dir(cfg.UsersFile)) {
			safetyDir = filepath.Dir(cfg.UsersFile)
		}
		ba := newBackupAPI(&backupAPI{
			svc: svc, audit: opts.Audit, now: now, log: log, version: d.Version, np: cnp,
			envFn: benv, hold: a.restore.hold, settle: d.BackupSettle, safetyDir: safetyDir, maxUpload: d.BackupMaxUpload,
			busy: backupSlot,
		})
		ba.mount(adm)
		(&backupSettingsAPI{
			sup: d.Supervisor, cfg: cfg, svc: svc, audit: opts.Audit, now: now, log: log, version: d.Version,
			managed: cfg.Mode == config.ModeInCluster, started: now(), creds: bcreds, np: cnp, restore: a.restore,
			http: d.ObjectBackupTestHTTP, limit: newNetLimiter(backupTestsPerMinute, time.Minute),
		}).mount(adm)
		(&objBackupAPI{
			ob: ob, svc: svc, audit: opts.Audit, now: now, log: log, version: d.Version, np: cnp,
			hold: a.restore.hold, settle: d.ObjectBackupSettle,
			busy: backupSlot, reserve: ba.reserve, maxObject: d.BackupMaxUpload,
		}).mount(adm)
		opts.AdminHandler = adm
		opts.AuthMiddleware = ad.Middleware
		opts.WSRecheck = ad.Recheck
		opts.WSRecheckOpen = ad.RecheckOpen
		a.tgAPI = tgAPI
	}
	a.securityCheck = a.newSecurityCheck(ctx, cfg, d, dataDir, cnp.Own, now, log, opts.Audit)
	if a.runtime != nil {
		a.runtime.SetOnSecuritySchedule(a.securityCheck.SetSchedule)
	}
	opts.SecurityCheck = a.securityCheck
	opts.SecurityCheckOn = func(ctx context.Context, cluster string, fresh bool) bool {
		return a.securityOn(ctx, cfg, cluster, fresh)
	}
	a.history = newHistory(ctx, cfg, d, factory, a.keys, log, now)
	opts.History = a.history
	a.pulses = pulses.New(now)
	opts.Pulses = a.pulses
	a.hub = ws.NewHub(ws.ClusterSource(reg.FactoryFor), ws.HubOptions{
		Logger:  log,
		Volumes: vs,
		OnUsage: func(cluster string, cpu, mem int64) {
			a.pulses.RecordUsage(cluster, int(cpu), int(mem))
		},
	})
	opts.Hub = a.hub
	srv, err := server.New(opts)
	if err != nil {
		a.Close()
		return nil, err
	}
	a.Server = srv
	if a.tgAPI != nil {
		a.tgAPI.srv = srv
		a.tgAPI.alerts.SetReveal(a.tgAPI.revealForChat)
	}
	if a.runtime != nil {
		// A feature switched off ends what is open of it, as a restart would.
		a.runtime.SetOnFeatures(func(old, now config.Features) {
			srv.FeaturesChanged(old, now)
			if a.ai != nil && old.AI && !now.AI {
				a.ai.StopTurns()
			}
		})
		a.runtime.SetOnDebug(func(old, now config.Debug) {
			srv.DebugChanged(old, now)
		})
	}
	if cfg.Debug.Sweeper {
		if cs, err := factory.OwnClientset(); err != nil {
			a.sweeperInitErr = "cannot build cluster client: " + err.Error()
			log.Warn("debug sweeper: cannot build cluster client; sweeper disabled", "err", err)
		} else {
			ttlFn := func() time.Duration {
				if a.runtime != nil {
					return a.runtime.Debug().PodTTL
				}
				return cfg.Debug.PodTTL
			}
			a.debugSweeper = &kube.DebugSweeper{Clientset: cs, TTLFn: ttlFn, Now: now, Logger: log}
		}
	}
	a.watchRightSizing(ctx, cfg)
	a.Audit = opts.Audit
	// A removed cluster, or one whose credentials changed, ends what is open on it.
	reg.OnGone(func(id string) {
		srv.CloseCluster(id)
		a.pulses.Forget(id)
		if a.sources != nil {
			a.sources.Forget(id)
		}
		if a.alerts != nil {
			a.alerts.Kick()
		}
	})
	reg.OnAccessChange(srv.RecheckCluster)
	reg.OnDebugChange(srv.ClusterDebugChanged)
	// The figures of the header graph, also while nobody has k9w open.
	reg.OnUsageRead(func(id string, cpu, mem int) {
		if id == clusters.DefaultID {
			id = ""
		}
		a.hub.RecordUsage(id, int64(cpu), int64(mem))
		a.pulses.RecordUsage(id, cpu, mem)
	})
	reg.OnStateChange(func(id string, up bool) {
		act, out := audit.ClusterDown, audit.Failure
		if up {
			act, out = audit.ClusterUp, audit.Success
		}
		opts.Audit.Record(audit.Event{Action: act, Resource: "clusters", Name: id, Outcome: out})
	})
	// After the callbacks above: a change another replica made closes what is
	// open here, and the alerts supervisor reads clusters safely.
	if a.alerts != nil {
		a.alerts.Start()
	}
	switch {
	case cfg.Shared() && !cfg.Dev:
		a.stopSync = syncReplica(cmp.Or(d.ReplicaPoll, replicaPoll), log, a.Clusters, a.aiAdmin, a.runtime, staticReload(cfg, a.Clusters))
		log.Info("running as one of several replicas: sessions, lockouts, clusters and assistant settings are shared through Secrets",
			"replicas", cfg.Replicas, "replica", cfg.ReplicaName)
	case !cfg.Dev && (a.Clusters.Writable() || a.runtime != nil || cfg.ClustersConfig != ""):
		// One server, but the CLI (k9w user delete, k9w cluster) writes the
		// clusters store while it runs: what it changed applies here within
		// seconds (authz-5 of assessment 1). A read whose version did not move
		// costs one read of the store.
		a.stopSync = syncReplica(cmp.Or(d.ReplicaPoll, replicaPoll), log, a.Clusters, nil, a.runtime, staticReload(cfg, a.Clusters))
	}
	// Last: the pause it may cause uses the server and the assistant.
	a.restore.start(cmp.Or(d.RestorePoll, restorePoll))
	a.objBackup.start()
	if a.restore.pauseReason() == server.RestoreInProgress {
		a.pauseForRestore(log)()
	}
	return a, nil
}

// StartMonitor reads the mode of every stored cluster, then starts the
// polling of every cluster (internal/clusters monitor) until ctx ends or the
// app is closed. New does not start it: a test app has no cluster to poll.
func (a *App) StartMonitor(ctx context.Context) {
	// Before the server listens: the mode of every stored cluster, so that a
	// restart does not serve a shared-identity cluster by impersonation (each
	// cluster is waited for at most clusters.StartupModeTimeout, in parallel).
	a.Clusters.ReadModes(ctx, 0)
	ctx, a.monCancel = context.WithCancel(ctx)
	a.Clusters.StartMonitor(ctx)
	a.pulses.Start(ctx, a.pulseTargets, pulses.SamplerOptions{Logger: a.logger()})
	a.history.Start(ctx)
	a.debugSweeper.Start(ctx)
	a.startIngest(ctx)
	a.startPull(ctx)
}

func (a *App) pulseTargets() []pulses.ClusterTarget {
	all := a.Clusters.Known()
	out := make([]pulses.ClusterTarget, 0, len(all))
	for _, c := range all {
		id := c.ID
		out = append(out, pulses.ClusterTarget{
			ID: id,
			Client: func() (pulses.TableLister, error) {
				f, err := a.Clusters.FactoryByID(id)
				if err != nil {
					return nil, err
				}
				return f.Own()
			},
		})
	}
	return out
}

// clusterNetPolicy is the network policy of remote clusters (SSRF protection,
// docs/security.md): link-local and unspecified addresses are always refused;
// loopback is allowed outside a cluster (a kind cluster listens there); in a
// cluster, loopback and k9w's own API server are refused. The flags add allowed
// and denied ranges.
func clusterNetPolicy(cfg *config.Config, primary *kube.Factory, getenv func(string) string) *clusters.NetPolicy {
	p := &clusters.NetPolicy{
		Allow: cfg.ClusterAllowCIDRs, Deny: cfg.ClusterDenyCIDRs,
		AllowLoopback: cfg.Mode != config.ModeInCluster,
	}
	if cfg.Mode == config.ModeInCluster {
		add := func(host string) {
			if ip, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
				p.Own = append(p.Own, ip)
			}
		}
		add(getenv("KUBERNETES_SERVICE_HOST"))
		if u, err := url.Parse(primary.Host()); err == nil {
			add(u.Hostname())
		}
	}
	return p
}

// aiNetPolicy is the address policy of the model providers (docs/security.md):
// the same rules as the remote clusters' (link-local and cloud metadata always
// refused, k9w's own cluster refused unless allowed), but private ranges are
// open, and loopback is too outside a cluster, because the common provider that
// is not a SaaS is a model server on localhost or the LAN. The --ai-deny-cidrs
// close what an operator does not want reached (the pod and service networks).
// The proxy of the environment is still honoured; its address and the
// destination are both checked.
func aiNetPolicy(cfg *config.Config, own []netip.Addr) *netguard.Policy {
	return &netguard.Policy{
		Allow: cfg.AIAllowCIDRs, Deny: cfg.AIDenyCIDRs,
		AllowLoopback: cfg.Mode != config.ModeInCluster,
		Own:           slices.Clone(own),
		AllowFlag:     "--ai-allow-cidrs", DenyFlag: "--ai-deny-cidrs",
	}
}

// ownClusterAddrs are addresses of the cluster k9w runs in, besides the one
// of its service (KUBERNETES_SERVICE_HOST): what kubernetes.default.svc
// resolves to and the control plane addresses of its EndpointSlice. They are
// refused as a remote cluster and as a model provider. Best effort: without the
// permission to read the EndpointSlice (k9w's own account may only impersonate)
// only the service name is added.
func ownClusterAddrs(ctx context.Context, f *kube.Factory, res netguard.Resolver) []netip.Addr {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var out []netip.Addr
	if ips, err := res.LookupNetIP(ctx, "ip", "kubernetes.default.svc"); err == nil {
		for _, ip := range ips {
			out = append(out, ip.WithZone("").Unmap())
		}
	}
	if cs, err := f.OwnClientset(); err == nil {
		out = append(out, endpointAddrs(ctx, cs)...)
	}
	return out
}

// endpointAddrs reads the addresses of the "kubernetes" service of the default
// namespace.
func endpointAddrs(ctx context.Context, cs kubernetes.Interface) []netip.Addr {
	list, err := cs.DiscoveryV1().EndpointSlices("default").List(ctx, metav1.ListOptions{LabelSelector: "kubernetes.io/service-name=kubernetes"})
	if err != nil {
		return nil
	}
	var out []netip.Addr
	for _, sl := range list.Items {
		for _, ep := range sl.Endpoints {
			for _, a := range ep.Addresses {
				if ip, err := netip.ParseAddr(a); err == nil {
					out = append(out, ip.Unmap())
				}
			}
		}
	}
	return out
}

// loadAIFile reads the --ai-config file, nil when there is none. With the
// assistant on, an error stops the start (it names the file, never a key);
// with it off the file only feeds the admin console, so an error is logged.
func loadAIFile(cfg *config.Config, d Deps, log *slog.Logger) (*ai.Config, error) {
	if d.AIConfig != nil {
		return d.AIConfig, nil
	}
	if cfg.AIConfig == "" || (!cfg.Features.AI && cfg.Dev) {
		return nil, nil
	}
	ac, err := ai.LoadConfig(cfg.AIConfig, os.Getenv)
	if err != nil {
		err = fmt.Errorf("assistant configuration %s: %w", cfg.AIConfig, err)
		if !cfg.Features.AI {
			log.Warn("the assistant is off and its configuration file is unusable", "err", err)
			return nil, nil
		}
		return nil, err
	}
	return ac, nil
}

// newAssistant builds the assistant from its file configuration (nil: none,
// the admin console may add one). The assistant reads the cluster only
// through the read-only view of the user's own client.
func newAssistant(cfg *config.Config, d Deps, usage store.Backend, reg *clusters.Registry, al audit.Auditor, log *slog.Logger, now func() time.Time, file *ai.Config, anp *netguard.Policy, sc *stats.Collector, rs ai.RightSizingFunc, rsOn func() bool, rt *runtimeSettings) *ai.Service {
	ac := file
	if ac == nil {
		ac = ai.EmptyConfig()
	}
	ub, kind := aiUsageBackend(cfg, d, usage)
	ub = d.guard.wrap(ub)
	var enabledFn, readOnlyFn, execEnabledFn, secretRevealFn func() bool
	if rt != nil {
		enabledFn = func() bool { return rt.Features().AI }
		readOnlyFn = func() bool { return rt.Features().ReadOnly }
		execEnabledFn = func() bool { return rt.Features().Exec }
		secretRevealFn = func() bool { return rt.Features().SecretReveal }
	}
	svc, _ := ai.NewService(ai.Options{
		Config: ac,
		Reader: func(id kube.Identity) (ai.Reader, error) {
			// The cluster the user is on (id.Cluster) is the one it reads.
			f, err := reg.FactoryFor(id)
			if err != nil {
				return nil, err
			}
			c, err := f.For(id)
			if err != nil {
				return nil, err
			}
			// Namespace protection holds for the assistant too.
			return protect.ForConfig(cfg).WithMaybeHome(reg.MaybeHome).GuardReader(id, c.ReadOnly()), nil
		},
		// A proposal card says up front what the person's own rights refuse.
		Can: func(ctx context.Context, id kube.Identity, a kube.Access) (bool, error) {
			f, err := reg.FactoryFor(id)
			if err != nil {
				return false, err
			}
			c, err := f.For(id)
			if err != nil {
				return false, err
			}
			return c.Can(ctx, a)
		},
		RightSizing:    rs,
		RightSizingOn:  rsOn,
		ReadOnly:       cfg.Features.ReadOnly,
		ReadOnlyFn:     readOnlyFn,
		ExecEnabled:    cfg.Features.Exec,
		ExecEnabledFn:  execEnabledFn,
		EnabledFn:      enabledFn,
		SecretReveal:   cfg.Features.SecretReveal,
		SecretRevealFn: secretRevealFn,
		// A proposal card says up front what the write gate will refuse.
		Protect: func(id kube.Identity, gvr kube.GVR, ns, name string) string {
			return protect.ForConfig(cfg).WithMaybeHome(reg.MaybeHome).Target(id, gvr, ns, name, true)
		},
		Audit:       al,
		Reads:       d.reads,
		Stats:       sc,
		Events:      d.Events,
		Logger:      log,
		Now:         now,
		NewProvider: d.AIProvider,
		Net:         anp,
		Usage:       ub,
		UsageKind:   kind,
		Replicas:    cfg.Replicas,
	})
	ids, models := make([]string, 0, len(ac.Providers)), 0
	for _, p := range ac.Providers {
		ids = append(ids, p.ID)
		models += len(p.Models)
	}
	if file == nil {
		log.Info("assistant enabled without a configuration file: an admin can add model providers in the admin console")
	} else {
		log.Info("assistant enabled: cluster data the user can read goes to these model providers", "providers", ids, "models", models)
	}
	return svc
}

var newInClusterFactory = kube.NewInClusterFactory

func newFactory(cfg *config.Config, version string) (*kube.Factory, error) {
	ua := "k9w/" + version
	switch cfg.Mode {
	case config.ModeDev:
		return kube.NewDevFactory(cfg.Kubeconfig, cfg.Context, ua)
	case config.ModeLocal:
		return kube.NewKubeconfigFactory(cfg.Kubeconfig, cfg.Context, ua, cfg.Groups)
	case config.ModeInCluster:
		return newInClusterFactory(ua, cfg.Groups)
	}
	return nil, config.ErrNoMode
}

// backends returns the user and key stores for the mode.
func (a *App) backends(cfg *config.Config, d Deps) (users, keys store.Backend, err error) {
	if d.UsersBackend != nil || d.KeysBackend != nil {
		if d.UsersBackend == nil || d.KeysBackend == nil {
			return nil, nil, errors.New("app: both store backends must be given")
		}
		return d.UsersBackend, d.KeysBackend, nil
	}
	switch cfg.Mode {
	case config.ModeLocal:
		dir := filepath.Dir(cfg.UsersFile)
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			return nil, nil, fmt.Errorf("users file %s: directory %s does not exist", cfg.UsersFile, dir)
		}
		a.UsersFile, a.KeysFile = cfg.UsersFile, store.DefaultKeysFile(cfg.UsersFile)
		return store.NewFileBackend(a.UsersFile), store.NewFileBackend(a.KeysFile), nil
	case config.ModeInCluster:
		ub, kb, err := inClusterBackends("")
		if err != nil {
			return nil, nil, fmt.Errorf("in-cluster user store: %w", err)
		}
		return ub, kb, nil
	}
	return nil, nil, config.ErrNoMode
}

func (a *App) newAuthService(ctx context.Context, cfg *config.Config, d Deps, shared *auth.Shared, al audit.Auditor, log *slog.Logger, now func() time.Time) (*auth.Service, error) {
	ub, kb, err := a.backends(cfg, d)
	if err != nil {
		return nil, err
	}
	ub, kb = d.guard.wrap(ub), d.guard.wrap(kb)
	// Allow for the two initial keys reads as well as the users and migrations.
	read, _ := (stateTimeouts{cfg, a.runtime}).current()
	ctx, cancel := context.WithTimeout(ctx, startupTimeout+2*read)
	defer cancel()
	// Read the users once now, so a missing Secret, a bad file mode or a
	// corrupt record stops the start instead of failing every login.
	if _, err := ub.Load(ctx); err != nil {
		return nil, fmt.Errorf("reading users: %w", err)
	}
	// The restore this generation starts after: a later one makes it reload.
	// Read before the keys: a restore in between then makes it reload (with
	// the old ID and the new keys), never the reverse.
	startupKeys := timedKeys{kb, read}
	ks, err := startupKeys.Load(ctx)
	if err != nil {
		return nil, fmt.Errorf("loading keys: %w", err)
	}
	a.restoreID = string(ks.Data[store.KeyRestoreID])
	keys, err := store.LoadOrCreateKeys(ctx, startupKeys)
	if err != nil {
		return nil, fmt.Errorf("loading keys: %w", err)
	}
	// Records carry an HMAC under keys.Integrity. A record that fails the
	// check cannot log in; it is audited once and the server keeps running.
	users, _ := store.NewUserStoreWithKeys(ub, keys, func(name string) {
		log.Error("integrity violation: a stored user record was changed outside k9w; the account is disabled (written by a newer k9w? upgrade again; else delete and recreate it)", "user", name)
		al.Record(audit.Event{Action: audit.IntegrityViolation, Resource: "users", Name: name, Outcome: audit.Denied})
	})
	// k9w:admin is k9w:super-admin now, and k9w:app-admin is gone: store the
	// new names, and say who lost the old global role.
	if mig, err := users.MigrateGroupNames(ctx); err != nil {
		log.Warn("group names of an older release could not be migrated in the users store; they are migrated when read", "err", err)
	} else {
		if len(mig.SuperAdmins) > 0 {
			log.Info("upgrade: members of k9w:admin are now members of k9w:super-admin", "users", strings.Join(mig.SuperAdmins, ","))
		}
		if len(mig.AppAdmins) > 0 {
			log.Warn("upgrade: k9w:app-admin no longer exists; these accounts lost it and keep only their access rows. A super-admin can make them the cluster admin of a cluster (role cluster-admin in its access table)", "users", strings.Join(mig.AppAdmins, ","))
			al.Record(audit.Event{Action: audit.UserGroups, Resource: "users", Outcome: audit.Success, Detail: fmt.Sprintf("reason=upgrade lost=k9w:app-admin users=%d", len(mig.AppAdmins))})
		}
	}
	if keys.IntegrityPending {
		// First start with an integrity key: sign what exists, once.
		n, err := users.MigrateIntegrity(ctx)
		if err != nil {
			return nil, fmt.Errorf("signing the user records: %w", err)
		}
		if err := users.FinishIntegrityMigration(ctx, startupKeys); err != nil {
			return nil, fmt.Errorf("recording the end of the integrity migration: %w", err)
		}
		// A new install has nothing to sign and nothing to report.
		if n > 0 {
			log.Warn("integrity migration: stored user records were signed for the first time; from now on a record changed outside k9w is refused", "records", n)
			al.Record(audit.Event{Action: audit.IntegrityMigrated, Resource: "users", Outcome: audit.Success, Detail: fmt.Sprintf("records=%d", n)})
		}
	}
	list, err := users.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading users: %w", err)
	}
	a.NoUsers = len(list) == 0
	a.users = users
	a.keys = keys
	a.keysBackend = kb
	return auth.New(auth.Options{
		Users: aiUsers{
			Users: users, admin: func() *ai.Admin { return a.aiAdmin },
			ended: a.deleteConversations(log, now), clusters: a.Clusters, prefs: a.prefs,
			unpair: func(ctx context.Context, name string) {
				if a.alerts != nil {
					_, _, _ = a.alerts.Unpair(ctx, name)
				}
			},
			log: log,
		},
		Keys: keys, ExternalOrigin: cfg.Origin(), BasePath: cfg.BasePath,
		IdleTimeout: cfg.SessionIdle, AbsoluteTimeout: cfg.SessionMax,
		Issuer:         cfg.TOTPIssuer,
		Revocations:    store.NewRevocations(kb),
		Logins:         localLogins(cfg, d),
		Shared:         shared,
		AllowedGroups:  cfg.Groups,
		TrustedProxies: cfg.TrustedProxies,
		Auditor:        al,
		Logger:         log,
		Now:            now,
		PasswordParams: d.PasswordParams,
		AccountEnded:   a.deleteConversations(log, now),
		Activity:       func(user string) { a.stats.Active(user) },
		BadSession: func(user string, ip netip.Addr) {
			addr := ""
			if ip.IsValid() {
				addr = ip.String()
			}
			a.stats.Security(stats.SecSession, user, addr)
			if d.Events != nil {
				ev := events.Event{
					Time: now(), User: user, IP: addr, Channel: events.ChannelWeb,
					Type: events.TypeAbnormal, Reason: stats.SecSession, Outcome: "denied",
				}
				if user == "" {
					ev.User = events.UnknownUser
				}
				d.Events.Add(ev)
			}
		},
	})
}

func (a *App) debugMigrationSeed(cfg *config.Config, d Deps) clusters.DebugSeed {
	var leg settings.LegacyDebug
	switch {
	case d.LegacyDebug != nil:
		leg = *d.LegacyDebug
	case a.runtime != nil:
		leg = a.runtime.LegacyDebug()
	case d.Supervisor != nil && d.Supervisor.Store() != nil:
		leg = d.Supervisor.Store().LegacyDebug()
	}
	featureDebug := cfg.Features.Debug
	if a.runtime != nil {
		featureDebug = a.runtime.Features().Debug
	}
	if leg.FeatureDebug != nil {
		featureDebug = *leg.FeatureDebug
	}
	nodeEnabled := cfg.Debug.NodeEnabled
	if leg.NodeEnabled != nil {
		nodeEnabled = *leg.NodeEnabled
	}
	nodeNS := cfg.Debug.NodeNamespace
	if leg.NodeNamespace != "" {
		nodeNS = leg.NodeNamespace
	}
	return clusters.DebugSeed{
		HasLegacyKeys: leg.HasNodeSettings(),
		FeatureDebug:  featureDebug,
		NodeEnabled:   nodeEnabled,
		NodeNamespace: nodeNS,
	}
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// localLogins is where local mode keeps the sign-in limits: logins.json next
// to the users file, so that they survive a restart and `k9w user unlock`
// reaches them. Tests with their own user store, and a cluster (its Secret is
// in auth.Shared), keep them elsewhere.
func localLogins(cfg *config.Config, d Deps) store.Backend {
	if cfg.Mode != config.ModeLocal || d.UsersBackend != nil {
		return nil
	}
	return store.NewFileBackend(store.DefaultLoginsFile(cfg.UsersFile))
}
