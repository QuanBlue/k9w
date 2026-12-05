package app

// Scheduled backups to object storage (docs/decisions/0017): the scheduler of
// this generation, and the admin API of the bucket (docs/api.md, "Backups in
// object storage"): status, run now, list, restore from the bucket with a
// preview. The UI of the admin console uses it (after P4's Backup section).

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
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
	"github.com/QuanBlue/k9w/internal/netguard"
	"github.com/QuanBlue/k9w/internal/objbackup"
	"github.com/QuanBlue/k9w/internal/objstore"
	"github.com/QuanBlue/k9w/internal/store"
	"k8s.io/client-go/rest"
)

// Bounds of the bucket API.
const (
	// A backup read from the bucket by the server is bounded like an
	// uploaded one (maxBackupUpload; the CLI reads up to 128 MiB). It streams
	// from the storage into the decryption, so the server holds the
	// decrypted copy only, never the ciphertext next to it; see ADR 0017,
	// "Memory".
	//
	// maxIdentityBody bounds the body of a preview or a restore: the key,
	// an age identity file (a few keys with their comments) and the hash.
	maxIdentityBody = 16 << 10
	// bucketPreviewsPerMinute bounds what one admin makes the server
	// download, decrypt and test.
	bucketPreviewsPerMinute = 5
	// bucketFetchTimeout bounds the download and decryption of a backup.
	bucketFetchTimeout = 2 * time.Minute
	// bucketStepTime is the room for the steps after it: the preview's
	// comparison with the clusters' connection test, or a restore's export
	// of the current state and its writes. The write deadline of a request
	// is the sum of its bounded steps, so the browser gets the result.
	bucketStepTime = 2 * time.Minute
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
// otherwise). A bad schedule, recipient or endpoint stops the start. slot
// is the process's one backup slot: a scheduled export waits for it, so it
// never runs next to an export, check or restore of the admin console.
//
// creds is the access key stored from the admin console (local mode; nil in a
// cluster): when one is stored it wins over --backup-s3-credentials-dir and
// --backup-s3-role-arn. np, if set, is the address policy of the endpoint
// (local mode, where the endpoint can be typed in the admin console).
func newObjBackup(cfg *config.Config, d Deps, activity store.Backend, al audit.Auditor, paused func() bool, slot chan struct{}, log *slog.Logger, now func() time.Time, creds *credsStore, np *netguard.Policy) (*objBackup, error) {
	oc := cfg.ObjectBackup
	if !oc.Enabled() {
		return nil, nil
	}
	provider, err := objProvider(oc, creds, log)
	if err != nil {
		return nil, err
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
		c, err := newObjectClientWith(oc, "k9w/"+d.Version, provider, np, log)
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
		Recipients: recipients, Conversations: oc.IncludeConversations, Env: ob.env, State: state,
		Audit: al, Log: log, Now: now, Version: d.Version, Replica: cfg.ReplicaName, Paused: paused,
		Tick: d.ObjectBackupTick,
		Slot: func(ctx context.Context) (func(), error) {
			select {
			case slot <- struct{}{}:
				return func() { <-slot }, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	})
	if err != nil {
		return nil, err
	}
	if oc.IgnoredAWSRole {
		log.Warn("scheduled backups: AWS_ROLE_ARN is set (IRSA) but the credentials Secret is used; the role is ignored")
	}
	log.Info("scheduled backups to object storage", "endpoint", ob.endpoint, "bucket", oc.Bucket, "prefix", oc.Prefix,
		"schedule", oc.Schedule+" UTC", "keep", oc.Keep, "recipients", len(recipients), "credentials", ob.creds)
	return ob, nil
}

// errNoBackupCreds: scheduled backups are on, without an access key.
var errNoBackupCreds = errors.New("scheduled backups need credentials: an access key set in Admin > Backup (local mode), --backup-s3-credentials-dir (a Secret with the access key) or --backup-s3-role-arn with a web identity token (IRSA)")

// objProvider picks the credentials of the scheduled backups: the access key
// stored from the admin console, else the flags'. A stored key that does not
// open is not a reason to refuse the start: every run then fails with the
// reason (the header warning says it) until an administrator sets it again.
func objProvider(oc config.ObjectBackup, creds *credsStore, log *slog.Logger) (objstore.Provider, error) {
	if creds != nil {
		wc, err := creds.load()
		switch {
		case err != nil:
			log.Error("scheduled backups: the stored access key cannot be used", "err", err)
			return objstore.Static{Err: errCredsUnreadable}, nil
		case wc != nil:
			return objstore.Static{Creds: objstore.Credentials{AccessKeyID: wc.AccessKeyID, SecretAccessKey: wc.Secret}}, nil
		}
	}
	switch {
	case oc.WebIdentity():
		return &objstore.WebIdentity{RoleARN: oc.RoleARN, TokenFile: oc.WebIdentityTokenFile, STSEndpoint: oc.STSEndpoint, Region: oc.Region, APIAudiences: oc.APIAudienceList()}, nil
	case oc.CredentialsDir != "":
		return objstore.Files{Dir: oc.CredentialsDir}, nil
	}
	return nil, errNoBackupCreds
}

// newObjectClientWith is the S3 client of oc with the credentials of creds;
// np, if set, checks every address it connects to (and its proxy's).
func newObjectClientWith(oc config.ObjectBackup, ua string, creds objstore.Provider, np *netguard.Policy, log *slog.Logger) (*objstore.Client, error) {
	ocfg := objstore.Config{
		Endpoint: oc.Endpoint, Bucket: oc.Bucket, Region: oc.Region, PathStyle: oc.PathStyle,
		CAFile: oc.CAFile, STSCAFile: oc.STSCAFile, AllowHTTP: oc.AllowHTTP, Creds: creds, UserAgent: ua, Log: log,
	}
	if np != nil {
		ocfg.Dial, ocfg.Proxy = np.DialContext, np.GuardProxy(http.ProxyFromEnvironment)
	}
	c, err := objstore.New(ocfg)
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
	// busy is the process's one backup slot, shared with the Backup section
	// (backupAPI) and the scheduler: one export, check or restore at a time.
	busy chan struct{}
	// reserve makes room for a decrypted backup next to the checked backups
	// the Backup section holds (backupAPI.reserve; nil: none).
	reserve func(auth.Session) error
	// maxObject bounds a backup read from the bucket (maxBackupUpload).
	maxObject int64

	mu sync.Mutex
	// previews are the checked bucket backups waiting for their restore, by
	// token: bound to the login that checked them, used once, dropped after
	// backupPreviewTTL. Only the key and hash are kept: the restore reads
	// the object again with the identity.
	previews map[string]*bucketPreview
}

// bucketPreview is a bucket backup a login has checked.
type bucketPreview struct {
	user, login, key, sha string
	created, expires      time.Time
}

func (b *objBackupAPI) mount(adm *http.ServeMux) {
	if b.busy == nil {
		b.busy = make(chan struct{}, 1)
	}
	if b.maxObject == 0 {
		b.maxObject = maxBackupUpload
	}
	if b.limit == nil {
		b.limit = newNetLimiter(bucketPreviewsPerMinute, time.Minute)
	}
	b.previews = map[string]*bucketPreview{}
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
		return &auth.Error{Status: http.StatusTooManyRequests, Code: "backup_running", RetryAfter: 30 * time.Second,
			Message: "a backup to object storage is running (or a restore is); try again when it ends"}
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
	// Token (restore) is the preview's: this login, once, 10 minutes.
	Token string `json:"token,omitempty"`
	// Confirm (restore) is the namespace, or "restore" in local mode.
	Confirm string `json:"confirm,omitempty"`
}

func storageErr(err error) *auth.Error {
	if objstore.IsNotFound(err) {
		return bucketErr(http.StatusNotFound, "not_found", strings.TrimPrefix(err.Error(), "object storage: "))
	}
	return bucketErr(http.StatusBadGateway, "storage_error", err.Error())
}

// enter takes the process's backup slot and makes room for one decrypted
// backup: 429 backup_busy while an export, a check or a restore (of the
// Backup section, from the bucket, or a scheduled upload) runs, or while
// another administrator's checked upload waits for its confirmation. The
// administrator's own checked upload is dropped.
func (b *objBackupAPI) enter(sess auth.Session) (func(), error) {
	select {
	case b.busy <- struct{}{}:
	default:
		return nil, &auth.Error{Status: http.StatusTooManyRequests, Code: "backup_busy", RetryAfter: 5 * time.Second,
			Message: "another backup is being exported, uploaded, checked or restored on this server; try again in a few seconds"}
	}
	release := func() { <-b.busy }
	if b.reserve != nil {
		if err := b.reserve(sess); err != nil {
			release()
			return nil, err
		}
	}
	return release, nil
}

func (b *objBackupAPI) rate(sess auth.Session) error {
	wait, ok := b.limit.allow(sess.Username, b.now())
	if ok {
		return nil
	}
	return &auth.Error{Status: http.StatusTooManyRequests, Code: "rate_limited", RetryAfter: wait,
		Message: "too many restores checked or started (" + strconv.Itoa(bucketPreviewsPerMinute) + " a minute per administrator); try again in " + strconv.Itoa(int((wait+time.Second-1)/time.Second)) + " s"}
}

// keepPreview records a checked backup for its restore and returns the
// token. A new preview of the same login replaces its previous one.
func (b *objBackupAPI) keepPreview(sess auth.Session, key, sha string) (string, time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	login := sess.LoginID()
	for tok, p := range b.previews {
		if p.login == login || !now.Before(p.expires) {
			delete(b.previews, tok)
		}
	}
	tok := rand.Text()
	p := &bucketPreview{user: sess.Username, login: login, key: key, sha: sha, created: now, expires: now.Add(backupPreviewTTL)}
	b.previews[tok] = p
	return tok, p.expires
}

// errBucketPreviewGone: unknown, expired, used or another login's, alike.
var errBucketPreviewGone = bucketErr(http.StatusNotFound, "preview_gone", "this restore preview is gone (used, expired after 10 minutes, or made in another session): check the backup again")

// lookupPreview finds the preview of tok for sess.
func (b *objBackupAPI) lookupPreview(tok string, sess auth.Session) (*bucketPreview, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	p, ok := b.previews[tok]
	if ok && !b.now().Before(p.expires) {
		delete(b.previews, tok)
		ok = false
	}
	if !ok || p.login != sess.LoginID() || p.user != sess.Username {
		return nil, errBucketPreviewGone
	}
	return p, nil
}

// usePreview spends the preview: false when it was used meanwhile.
func (b *objBackupAPI) usePreview(tok string, p *bucketPreview) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.previews[tok] != p {
		return false
	}
	delete(b.previews, tok)
	return true
}

// open reads the identity of a request, then streams the backup from the
// bucket into its decryption. It returns the identity that opened it.
func (b *objBackupAPI) open(r *http.Request, sess auth.Session, body *bucketRestoreBody, act audit.Action) (*backup.Bundle, *backup.X25519Identity, error) {
	fail := func(e *auth.Error) (*backup.Bundle, *backup.X25519Identity, error) {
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
	tracked := backup.Track(ids)
	ctx, cancel := context.WithTimeout(r.Context(), bucketFetchTimeout)
	defer cancel()
	bundle, err := objbackup.OpenObject(ctx, b.ob.bucket, body.Key, b.maxObject, func(rd io.Reader) (*backup.Bundle, error) {
		return backup.Open(rd, tracked)
	})
	var se *objbackup.StorageError
	switch {
	case errors.Is(err, objbackup.ErrTooLarge):
		return fail(bucketErr(http.StatusRequestEntityTooLarge, "backup_too_large",
			fmt.Sprintf("the backup is larger than %d MiB, what the server restores; restore it with the CLI (k9w restore --from s3://%s/%s)", b.maxObject>>20, b.ob.cfg.Bucket, body.Key)))
	case errors.As(err, &se):
		if !objstore.IsNotFound(err) {
			b.log.Error("backup: cannot read the backup from the bucket", "key", body.Key, "err", err)
		}
		return fail(storageErr(se.Err))
	case errors.Is(err, backup.ErrNoMatch):
		return fail(bucketErr(http.StatusBadRequest, "wrong_identity", "the backup is not encrypted to this key"))
	case err != nil:
		return fail(bucketErr(http.StatusBadRequest, "bad_backup", strings.TrimPrefix(err.Error(), "backup: ")))
	case tracked.Used() == nil:
		// Not an X25519 file that opened with these keys: refused.
		return fail(bucketErr(http.StatusBadRequest, "wrong_identity", "the backup is not encrypted to this key"))
	}
	return bundle, tracked.Used(), nil
}

// safetyRecipients are the keys the safety backup of a restore from the
// bucket is encrypted to: the one that opened the backup, then the
// scheduled backups' recipients, without duplicates. A file takes at most
// backup.MaxRecipients: past that the last configured ones are left out,
// and the note says so.
func (b *objBackupAPI) safetyRecipients(used *backup.X25519Identity) (backup.MultiRecipient, string) {
	rs := dedupRecipients(append([]backup.Recipient{used.Recipient()}, b.ob.recipients...))
	if len(rs) <= backup.MaxRecipients {
		return rs, ""
	}
	n := len(rs)
	rs = rs[:backup.MaxRecipients]
	note := fmt.Sprintf("the safety backup is encrypted to the key that opened this backup and the first %d of the %d configured recipients (a file takes at most %d keys)",
		backup.MaxRecipients-1, n-1, backup.MaxRecipients)
	b.log.Warn("backup: "+note, "left out", n-backup.MaxRecipients)
	return rs, note
}

func (b *objBackupAPI) record(r *http.Request, sess auth.Session, act audit.Action, out audit.Outcome, key, detail string) {
	b.audit.Record(audit.Event{Action: act, User: sess.Username, SourceIP: b.svc.ClientIP(r), Resource: "backup", Name: objbackup.AuditName(key), Outcome: out, Detail: detail})
}

// clusterAdmin is backupAPI.clusterAdmin for the routes on the bucket.
func (b *objBackupAPI) clusterAdmin(r *http.Request, sess auth.Session, act audit.Action) error {
	if auth.IsSuperAdmin(sess) {
		return nil
	}
	b.record(r, sess, act, audit.Denied, "", "reason="+errBackupClusterAdmin.Code)
	return errBackupClusterAdmin
}

func (b *objBackupAPI) preview(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	if err := b.clusterAdmin(r, sess, audit.BackupBucketPreview); err != nil {
		return err
	}
	if b.ob == nil {
		return errBucketOff
	}
	var body bucketRestoreBody
	if err := decodeBody(r, &body); err != nil {
		return err
	}
	release, err := b.enter(sess)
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
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(bucketFetchTimeout + bucketStepTime))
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
	tok, exp := b.keepPreview(sess, body.Key, bundle.FileSHA256)
	writeSettingsJSON(w, http.StatusOK, map[string]any{
		"key": body.Key, "sha256": bundle.FileSHA256, "preview": pv,
		// For the restore: this login only, once, 10 minutes.
		"token": tok, "expiresAt": exp,
		// Where the safety backup goes: the bucket.
		"safetyPrefix": b.ob.cfg.Prefix + objbackup.SafetyDir,
	})
	return nil
}

func (b *objBackupAPI) restore(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	if err := b.clusterAdmin(r, sess, audit.BackupRestore); err != nil {
		return err
	}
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
	// The preview of this login, for this object and file, and a step-up
	// made after it: the confirmation is its own decision.
	p, err := b.lookupPreview(body.Token, sess)
	if err != nil {
		return err
	}
	if p.key != body.Key || p.sha != strings.ToLower(body.SHA256) {
		return bucketErr(http.StatusConflict, "preview_mismatch", "the restore names another backup than its preview: check the backup again")
	}
	if !sess.StepUpAt().After(p.created) {
		return auth.ErrStepUpRequired
	}
	release, err := b.enter(sess)
	if err != nil {
		return err
	}
	defer release()
	if err := b.rate(sess); err != nil {
		return err
	}
	settle := b.settle
	if settle <= 0 {
		settle = backup.DefaultSettle
	}
	// Download and decryption, the settle after the lock, the safety
	// backup's export and upload, the writes.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(bucketFetchTimeout + settle + objbackup.SafetyPutTimeout + bucketStepTime))
	bundle, used, err := b.open(r, sess, &body, audit.BackupRestore)
	if err != nil {
		return err
	}
	if bundle.FileSHA256 != strings.ToLower(body.SHA256) {
		return bucketErr(http.StatusConflict, "backup_changed", "the object is not the file the preview showed (it changed in the bucket): preview it again")
	}
	// Used once, from here on whatever happens (the slot refuses a second
	// request of the same preview while this one runs).
	if !b.usePreview(body.Token, p) {
		return errBucketPreviewGone
	}
	// The safety backup is encrypted to the key that opened this backup and
	// to the scheduled backups' recipients, and goes to the bucket.
	safetyTo, note := b.safetyRecipients(used)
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
		if note != "" {
			out["safetyNote"] = note
		}
		writeSettingsJSON(w, http.StatusInternalServerError, out)
		return nil
	}
	skipped := res.Skipped
	if skipped == nil {
		skipped = []string{}
	}
	out := map[string]any{
		"written": res.Written, "skipped": skipped, "lockReleased": res.LockReleased,
		"safety": res.Safety, "safetySHA256": res.SafetySHA256,
	}
	if note != "" {
		out["safetyNote"] = note
	}
	writeSettingsJSON(w, http.StatusOK, out)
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
