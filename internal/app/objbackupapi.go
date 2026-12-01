package app

// Scheduled backups to object storage (docs/decisions/0017): the scheduler of
// this generation, and the admin API of the bucket (docs/api.md, "Backups in
// object storage"): status, run now, list, restore from the bucket with a
// preview. The UI of the admin console uses it (after P4's Backup section).

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/backup"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/diag"
	"github.com/QuanBlue/k9w/internal/objbackup"
	"github.com/QuanBlue/k9w/internal/objstore"
	"github.com/QuanBlue/k9w/internal/store"
	"k8s.io/client-go/rest"
)

// Bounds of the bucket API.
const (
	// maxBucketRestore bounds a backup read from the bucket by the server
	// (the same bound as an uploaded one: the decrypted copy must fit in the
	// pod's memory; the CLI reads up to 128 MiB).
	maxBucketRestore = 64 << 20
	// maxIdentityBody bounds the body of a preview or a restore: the key,
	// an age identity file (a few keys with their comments) and the hash.
	maxIdentityBody = 16 << 10
	// bucketPreviewsPerMinute bounds what one admin makes the server
	// download, decrypt and test.
	bucketPreviewsPerMinute = 5
	// bucketIODeadline is the write deadline of a preview or a restore
	// (a download, the clusters' connection test, the restore's 15 s).
	bucketIODeadline = 5 * time.Minute
	// scheduleFile is the scheduler's entry in local mode, next to the users
	// file (in a cluster: the data key backup-schedule of k9w-activity).
	scheduleFile = "backup-schedule.json"
)

// objBackup is the scheduled backups of a generation.
type objBackup struct {
	cfg        config.ObjectBackup
	sched      *objbackup.Scheduler
	bucket     objbackup.Bucket
	endpoint   string
	creds      string
	recipients []backup.Recipient
	env        func() (*backup.Env, error)
}

// newObjBackup builds the scheduler when --backup-s3-bucket is set (nil, nil
// otherwise). A bad schedule, recipient or endpoint stops the start.
func newObjBackup(cfg *config.Config, d Deps, activity store.Backend, al audit.Auditor, paused func() bool, log *slog.Logger, now func() time.Time) (*objBackup, error) {
	oc := cfg.ObjectBackup
	if !oc.Enabled() {
		return nil, nil
	}
	cr, err := objbackup.ParseCron(oc.Schedule)
	if err != nil {
		return nil, fmt.Errorf("--backup-schedule: %w", err)
	}
	rs, err := backup.ParseRecipients(oc.Recipients)
	if err != nil {
		return nil, fmt.Errorf("--backup-recipients: %w", err)
	}
	if len(rs) == 0 {
		return nil, errors.New("--backup-recipients: no age public key (age1...)")
	}
	recipients := make([]backup.Recipient, len(rs))
	for i, r := range rs {
		recipients[i] = r
	}
	ob := &objBackup{cfg: oc, recipients: recipients}
	ob.bucket = d.ObjectBackupBucket
	if ob.bucket == nil {
		c, err := newObjectClient(oc, "k9w/"+d.Version)
		if err != nil {
			return nil, err
		}
		ob.bucket, ob.endpoint, ob.creds = c, c.Endpoint(), c.CredentialsKind()
	} else {
		ob.endpoint, ob.creds = oc.Endpoint, "test"
	}
	ob.env = d.ObjectBackupEnv
	if ob.env == nil {
		var once sync.Once
		var env *backup.Env
		var envErr error
		ob.env = func() (*backup.Env, error) {
			once.Do(func() { env, envErr = objInstallationEnv(cfg) })
			return env, envErr
		}
	}
	state := d.ObjectBackupState
	switch {
	case state != nil:
	case activity != nil:
		state = activity
	case cfg.UsersFile != "":
		state = store.NewFileBackend(filepath.Join(filepath.Dir(cfg.UsersFile), scheduleFile))
	default:
		return nil, errors.New("scheduled backups: no store for the schedule state")
	}
	ob.sched, err = objbackup.New(objbackup.Options{
		Bucket: ob.bucket, Prefix: oc.Prefix, Cron: cr, Keep: oc.Keep, Catchup: oc.Catchup,
		Recipients: recipients, NoConversations: oc.NoConversations, Env: ob.env, State: state,
		Audit: al, Log: log, Now: now, Version: d.Version, Replica: cfg.ReplicaName, Paused: paused,
		Tick: d.ObjectBackupTick,
	})
	if err != nil {
		return nil, err
	}
	log.Info("scheduled backups to object storage", "endpoint", ob.endpoint, "bucket", oc.Bucket, "prefix", oc.Prefix,
		"schedule", oc.Schedule+" UTC", "keep", oc.Keep, "recipients", len(recipients), "credentials", ob.creds)
	return ob, nil
}

// newObjectClient is the S3 client of the configuration (also used by the CLI).
func newObjectClient(oc config.ObjectBackup, ua string) (*objstore.Client, error) {
	var creds objstore.Provider
	if oc.WebIdentity() {
		creds = &objstore.WebIdentity{RoleARN: oc.RoleARN, TokenFile: oc.WebIdentityTokenFile, STSEndpoint: oc.STSEndpoint, Region: oc.Region}
	} else {
		creds = objstore.Files{Dir: oc.CredentialsDir}
	}
	c, err := objstore.New(objstore.Config{
		Endpoint: oc.Endpoint, Bucket: oc.Bucket, Region: oc.Region, PathStyle: oc.PathStyle,
		CAFile: oc.CAFile, AllowHTTP: oc.AllowHTTP, Creds: creds, UserAgent: ua,
	})
	if err != nil {
		return nil, fmt.Errorf("scheduled backups: %w", err)
	}
	return c, nil
}

// objInstallationEnv is the installation the scheduled backups read and a
// restore from the bucket writes: the data directory, or the Secrets of the
// release namespace, with the raw stores (no restore fence: a restore writes
// past it, an export only reads).
func objInstallationEnv(cfg *config.Config) (*backup.Env, error) {
	var env *backup.Env
	var err error
	switch {
	case cfg.UsersFile != "":
		env, err = backup.LocalEnv(cfg.UsersFile)
	case cfg.Mode == config.ModeInCluster:
		rc, rerr := rest.InClusterConfig()
		if rerr != nil {
			return nil, rerr
		}
		ns, nerr := store.InClusterNamespace()
		if nerr != nil {
			return nil, nerr
		}
		env, err = backup.ClusterEnv(rc, ns)
	default:
		return nil, errors.New("backup: no state to back up in this mode")
	}
	if err != nil {
		return nil, err
	}
	env.ExternalURL = cfg.AppURL()
	env.Values, _ = backup.ReferenceValues(cfg)
	return env, nil
}

func (ob *objBackup) start() {
	if ob != nil {
		ob.sched.Start()
	}
}

func (ob *objBackup) stop() {
	if ob != nil {
		ob.sched.Stop()
	}
}

// warnings are the findings of the header diagnostic for administrators.
func (ob *objBackup) warnings() []diag.Finding {
	if ob == nil {
		return nil
	}
	if w := ob.sched.Warning(); w != "" {
		return []diag.Finding{{Severity: diag.SevWarn, Kind: "BackupFailed", Message: w}}
	}
	return nil
}

// objBackupAPI serves /api/admin/backup/bucket.
type objBackupAPI struct {
	ob      *objBackup // nil: not configured
	svc     *auth.Service
	audit   audit.Auditor
	now     func() time.Time
	log     *slog.Logger
	version string
	np      *clusters.NetPolicy
	// hold keeps this server from reloading while its own restore answers.
	hold func() func()
	// settle replaces backup.DefaultSettle (tests).
	settle time.Duration
	limit  *netLimiter
	// busy admits one preview or restore at a time in this process.
	busy chan struct{}
}

func (b *objBackupAPI) mount(adm *http.ServeMux) {
	b.busy = make(chan struct{}, 1)
	if b.limit == nil {
		b.limit = newNetLimiter(bucketPreviewsPerMinute, time.Minute)
	}
	adm.Handle("GET /api/admin/backup/bucket", b.svc.AdminOnly(false, b.status))
	adm.Handle("GET /api/admin/backup/bucket/objects", b.svc.AdminOnly(false, b.objects))
	adm.Handle("POST /api/admin/backup/bucket/run", b.svc.AdminOnly(true, b.run))
	adm.Handle("POST /api/admin/backup/bucket/preview", b.svc.AdminOnlyBody(maxIdentityBody, b.preview))
	adm.Handle("POST /api/admin/backup/bucket/restore", b.svc.AdminOnlyBody(maxIdentityBody, b.restore))
}

func bucketErr(status int, code, msg string) *auth.Error {
	return &auth.Error{Status: status, Code: code, Message: msg}
}

var errBucketOff = bucketErr(http.StatusConflict, "backup_bucket_off", "scheduled backups to object storage are not configured (Helm values backup.objectStorage)")

func (b *objBackupAPI) status(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	if b.ob == nil {
		writeSettingsJSON(w, http.StatusOK, map[string]any{"enabled": false})
		return nil
	}
	st, err := b.ob.sched.Status(r.Context(), b.ob.endpoint, b.ob.creds)
	if err != nil {
		b.log.Error("backup: cannot read the schedule state", "err", err)
		return bucketErr(http.StatusServiceUnavailable, "backup_state_unavailable", "the state of the scheduled backups cannot be read; see the server log")
	}
	writeSettingsJSON(w, http.StatusOK, struct {
		Enabled bool `json:"enabled"`
		objbackup.Status
	}{true, st})
	return nil
}

func (b *objBackupAPI) objects(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	if b.ob == nil {
		return errBucketOff
	}
	list, err := b.ob.sched.List(r.Context())
	if err != nil {
		return storageErr(err)
	}
	writeSettingsJSON(w, http.StatusOK, map[string]any{"bucket": b.ob.cfg.Bucket, "prefix": b.ob.cfg.Prefix, "objects": list})
	return nil
}

func (b *objBackupAPI) run(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	if b.ob == nil {
		return errBucketOff
	}
	c, err := b.ob.sched.RunNow(r.Context(), sess.Username)
	if errors.Is(err, objbackup.ErrBusy) {
		return bucketErr(http.StatusConflict, "backup_running", "a backup to object storage is running (or a restore is); try again when it ends")
	}
	if err != nil {
		b.log.Error("backup: cannot start a run", "err", err)
		return bucketErr(http.StatusServiceUnavailable, "backup_state_unavailable", "the state of the scheduled backups cannot be written; see the server log")
	}
	writeSettingsJSON(w, http.StatusAccepted, map[string]any{"id": c.ID, "trigger": c.Trigger, "started": c.At})
	return nil
}

// bucketRestoreBody is the body of a preview and of a restore. Identity is
// an age identity file or key (AGE-SECRET-KEY-1...): used for this request,
// never stored nor logged.
type bucketRestoreBody struct {
	Key      string `json:"key"`
	Identity string `json:"identity"`
	// SHA256 (restore) is the file's hash the preview showed: the restore
	// refuses another file.
	SHA256 string `json:"sha256,omitempty"`
	// Confirm (restore) is the namespace, or "restore" in local mode.
	Confirm string `json:"confirm,omitempty"`
}

func storageErr(err error) *auth.Error {
	if objstore.IsNotFound(err) {
		return bucketErr(http.StatusNotFound, "not_found", strings.TrimPrefix(err.Error(), "object storage: "))
	}
	return bucketErr(http.StatusBadGateway, "storage_error", err.Error())
}

func (b *objBackupAPI) enter() (func(), error) {
	select {
	case b.busy <- struct{}{}:
		return func() { <-b.busy }, nil
	default:
		return nil, bucketErr(http.StatusConflict, "backup_busy", "another restore from the bucket is being checked or written on this server; try again")
	}
}

func (b *objBackupAPI) rate(sess auth.Session) error {
	wait, ok := b.limit.allow(sess.Username, b.now())
	if ok {
		return nil
	}
	return &auth.Error{Status: http.StatusTooManyRequests, Code: "rate_limited", RetryAfter: wait,
		Message: "too many restores checked (" + strconv.Itoa(bucketPreviewsPerMinute) + " a minute per administrator); try again in " + strconv.Itoa(int((wait+time.Second-1)/time.Second)) + " s"}
}

// open reads, fetches and opens the backup of a request.
func (b *objBackupAPI) open(r *http.Request, sess auth.Session, body *bucketRestoreBody, act audit.Action) (*backup.Bundle, backup.Identities, error) {
	fail := func(e *auth.Error) (*backup.Bundle, backup.Identities, error) {
		b.record(r, sess, act, audit.Failure, body.Key, "reason="+e.Code)
		return nil, nil, e
	}
	p := b.ob.cfg.Prefix
	if !objstore.ValidKey(body.Key) || !strings.HasPrefix(body.Key, p) || !strings.HasSuffix(body.Key, ".k9wb") {
		return fail(bucketErr(http.StatusBadRequest, "bad_key", "the key must name a .k9wb backup under "+p))
	}
	ids, err := backup.ParseIdentities(strings.NewReader(body.Identity))
	body.Identity = ""
	if err != nil {
		return fail(bucketErr(http.StatusBadRequest, "bad_identity", "the identity is not an age X25519 secret key (AGE-SECRET-KEY-1...)"))
	}
	data, err := objbackup.Fetch(r.Context(), b.ob.bucket, body.Key, maxBucketRestore)
	if err != nil {
		e := storageErr(err)
		if !objstore.IsNotFound(err) && !strings.Contains(err.Error(), "more than") {
			b.log.Error("backup: cannot read the backup from the bucket", "key", body.Key, "err", err)
		}
		return fail(e)
	}
	bundle, err := backup.Open(bytes.NewReader(data), ids)
	switch {
	case errors.Is(err, backup.ErrNoMatch):
		return fail(bucketErr(http.StatusBadRequest, "wrong_identity", "the backup is not encrypted to this key"))
	case err != nil:
		return fail(bucketErr(http.StatusBadRequest, "bad_backup", strings.TrimPrefix(err.Error(), "backup: ")))
	}
	return bundle, ids, nil
}

func (b *objBackupAPI) record(r *http.Request, sess auth.Session, act audit.Action, out audit.Outcome, key, detail string) {
	b.audit.Record(audit.Event{Action: act, User: sess.Username, SourceIP: b.svc.ClientIP(r), Resource: "backup", Name: objbackup.AuditName(key), Outcome: out, Detail: detail})
}

func (b *objBackupAPI) preview(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	if b.ob == nil {
		return errBucketOff
	}
	var body bucketRestoreBody
	if err := decodeBody(r, &body); err != nil {
		return err
	}
	release, err := b.enter()
	if err != nil {
		return err
	}
	defer release()
	if err := b.rate(sess); err != nil {
		return err
	}
	env, err := b.ob.env()
	if err != nil {
		b.log.Error("backup: the installation cannot be opened", "err", err)
		return bucketErr(http.StatusServiceUnavailable, "backup_unavailable", "the state of this installation cannot be opened; see the server log")
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(bucketIODeadline))
	bundle, _, err := b.open(r, sess, &body, audit.BackupBucketPreview)
	if err != nil {
		return err
	}
	pv, err := backup.MakePreview(r.Context(), bundle, env, backup.PreviewOptions{CheckClusters: true, UserAgent: "k9w/" + b.version, NetPolicy: b.np, Version: b.version})
	if err != nil {
		b.log.Error("backup: preview failed", "err", err)
		b.record(r, sess, audit.BackupBucketPreview, audit.Failure, body.Key, "reason=backup_failed")
		return bucketErr(http.StatusInternalServerError, "backup_failed", "the current state cannot be read for the comparison: "+strings.TrimPrefix(err.Error(), "backup: "))
	}
	b.record(r, sess, audit.BackupBucketPreview, audit.Success, body.Key, "sha256="+bundle.FileSHA256)
	writeSettingsJSON(w, http.StatusOK, map[string]any{
		"key": body.Key, "sha256": bundle.FileSHA256, "preview": pv,
		// Where the safety backup goes: the bucket.
		"safetyPrefix": b.ob.cfg.Prefix + objbackup.SafetyDir,
	})
	return nil
}

func (b *objBackupAPI) restore(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	if b.ob == nil {
		return errBucketOff
	}
	var body bucketRestoreBody
	if err := decodeBody(r, &body); err != nil {
		return err
	}
	env, err := b.ob.env()
	if err != nil {
		b.log.Error("backup: the installation cannot be opened", "err", err)
		return bucketErr(http.StatusServiceUnavailable, "backup_unavailable", "the state of this installation cannot be opened; see the server log")
	}
	if body.Confirm != env.ConfirmWord() {
		return bucketErr(http.StatusBadRequest, "confirm_mismatch", fmt.Sprintf("type %q to confirm the restore", env.ConfirmWord()))
	}
	if len(body.SHA256) != 64 {
		return bucketErr(http.StatusBadRequest, "bad_request", "sha256: the hash of the file the preview showed")
	}
	release, err := b.enter()
	if err != nil {
		return err
	}
	defer release()
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(bucketIODeadline))
	bundle, ids, err := b.open(r, sess, &body, audit.BackupRestore)
	if err != nil {
		return err
	}
	if bundle.FileSHA256 != strings.ToLower(body.SHA256) {
		return bucketErr(http.StatusConflict, "backup_changed", "the object is not the file the preview showed (it changed in the bucket): preview it again")
	}
	// The safety backup is encrypted to the key that opened this backup and
	// to the scheduled backups' recipients, and goes to the bucket.
	safetyTo := backup.MultiRecipient(dedupRecipients(append(ids.Recipients(), b.ob.recipients...)))
	unhold := b.hold()
	defer unhold()
	// A browser that goes away must not leave a mixed state: once started,
	// the restore runs to its end.
	ctx := context.WithoutCancel(r.Context())
	res, err := backup.Restore(ctx, bundle, env, backup.RestoreOptions{
		Recipient: safetyTo, Safety: objbackup.SafetyWriter(ctx, b.ob.bucket, b.ob.cfg.Bucket, b.ob.cfg.Prefix, b.now),
		By: sess.Username, Version: b.version, Audit: auditWithIP{b.audit, b.svc.ClientIP(r)}, Now: b.now, Settle: b.settle, Source: "s3",
	})
	if err != nil {
		if errors.Is(err, backup.ErrLocked) {
			return bucketErr(http.StatusConflict, "restore_locked", strings.TrimPrefix(err.Error(), "backup: "))
		}
		b.log.Error("backup: restore from the bucket failed", "key", body.Key, "err", err)
		out := map[string]any{"error": "restore_failed", "message": err.Error(), "written": []string{}, "lockReleased": false}
		var pe *backup.PartialError
		if errors.As(err, &pe) {
			out["part"] = pe.Part
			if pe.Written != nil {
				out["written"] = pe.Written
			}
		}
		if res != nil {
			out["lockReleased"] = res.LockReleased
			out["safety"], out["safetySHA256"] = res.Safety, res.SafetySHA256
		}
		writeSettingsJSON(w, http.StatusInternalServerError, out)
		return nil
	}
	skipped := res.Skipped
	if skipped == nil {
		skipped = []string{}
	}
	writeSettingsJSON(w, http.StatusOK, map[string]any{
		"written": res.Written, "skipped": skipped, "lockReleased": res.LockReleased,
		"safety": res.Safety, "safetySHA256": res.SafetySHA256,
	})
	return nil
}

func dedupRecipients(rs []backup.Recipient) []backup.Recipient {
	seen := map[string]bool{}
	var out []backup.Recipient
	for _, r := range rs {
		if x, ok := r.(*backup.X25519Recipient); ok {
			if seen[x.String()] {
				continue
			}
			seen[x.String()] = true
		}
		out = append(out, r)
	}
	return out
}

// auditWithIP adds the source address of the request to the events of a
// restore.
type auditWithIP struct {
	a  audit.Auditor
	ip netip.Addr
}

func (a auditWithIP) Record(e audit.Event) {
	if !e.SourceIP.IsValid() {
		e.SourceIP = a.ip
	}
	a.a.Record(e)
}
