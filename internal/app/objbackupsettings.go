package app

// Admin > Backup, the storage of the scheduled backups (docs/api.md, "Object
// storage settings"): where the scheduled backups go, editable from the web in
// local mode like the Security and Server sections, read-only in a cluster.
//
// The settings are serve flags (settings.GroupBackup) stored in settings.json
// like the others: a web value overrides the flag and the environment, and a
// save restarts the app in-process (the supervisor tries the previous settings
// if the new ones do not start). The access key is not a flag: it is stored
// sealed next to the users file (objbackupcreds.go) and never sent back.
// Only members of auth.AdminGroup (IsSuperAdmin) see or change any of it:
// the storage receives every secret of the installation, encrypted.

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/backup"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/netguard"
	"github.com/QuanBlue/k9w/internal/objbackup"
	"github.com/QuanBlue/k9w/internal/objstore"
	"github.com/QuanBlue/k9w/internal/settings"
)

// The access key, shown and set with the settings but stored apart.
const (
	keyAccessKeyID = "backup-s3-access-key-id"
	keySecretKey   = "backup-s3-secret-access-key"
	// kindSecret is a write-only value: the API says whether it is set.
	kindSecret = "secret"
)

const (
	// backupTestsPerMinute bounds the storage tests of one administrator.
	backupTestsPerMinute = 5
	// backupTestTimeout bounds one test (the three requests).
	backupTestTimeout = 20 * time.Second
	// backupProbeBody is the content of the test object.
	backupProbeBody = "k9w storage test: this object is deleted right after it is written\n"
)

// backupSettingsAPI serves /api/admin/backup/settings.
type backupSettingsAPI struct {
	restore *restoreWatch
	sup     Supervisor
	cfg     *config.Config
	svc     *auth.Service
	audit   audit.Auditor
	now     func() time.Time
	log     *slog.Logger
	version string
	// managed: in a cluster the values come from the Helm chart; GET shows
	// them with a values snippet, the rest answers 409.
	managed bool
	started time.Time
	// creds is the stored access key (local mode; nil in a cluster).
	creds *credsStore
	// np checks the endpoint's addresses (the clusters' policy).
	np *netguard.Policy
	// http replaces the client of the test (tests; no address policy then).
	http  *http.Client
	limit *netLimiter
}

func (b *backupSettingsAPI) mount(adm *http.ServeMux) {
	adm.Handle("GET /api/admin/backup/settings", b.svc.AdminOnly(false, b.get))
	adm.Handle("PUT /api/admin/backup/settings", b.svc.AdminOnly(true, b.put))
	adm.Handle("POST /api/admin/backup/settings/test", b.svc.AdminOnly(true, b.test))
}

var (
	errBackupSettingsAdmin = &auth.Error{Status: http.StatusForbidden, Code: auth.ErrClusterAdminRequired.Code,
		Message: "only members of " + auth.AdminGroup + " can see or change where the scheduled backups go: the bucket receives every secret of the installation (encrypted)"}
	errBackupManaged = settingsErr(http.StatusConflict, "settings_managed",
		"in a cluster the object storage settings come from the Helm chart values (backup.objectStorage): change them with helm upgrade")
	errBackupOffForTest = settingsErr(http.StatusBadRequest, "backup_off",
		"turn backup-enabled on and set at least the endpoint, the bucket, an access key and an age public key to test the storage")
)

// backupManagedHint says, in the console, why the section is read-only.
const backupManagedHint = "In a cluster these settings come from the Helm chart values (backup.objectStorage), so the app and Helm never disagree: change them with helm upgrade. The snippet below holds the values in use."

// backupRow is a setting of the section; Set says whether a write-only value
// (the secret access key) is stored, Note where the credentials come from.
type backupRow struct {
	settingRow
	Set  *bool  `json:"set,omitempty"`
	Note string `json:"note,omitempty"`
}

// superAdmin refuses a caller outside auth.AdminGroup; a refused change is
// audited.
func (b *backupSettingsAPI) superAdmin(r *http.Request, sess auth.Session, act *audit.Action) error {
	if auth.IsSuperAdmin(sess) {
		return nil
	}
	if act != nil {
		b.audit.Record(audit.Event{Time: b.now(), User: sess.Username, SourceIP: b.svc.ClientIP(r), Action: *act, Resource: "backup-settings", Outcome: audit.Denied, Detail: "reason=" + errBackupSettingsAdmin.Code})
	}
	return errBackupSettingsAdmin
}

// flagCredentials names the flag or environment setting that gives the storage
// its credentials (a role or a directory of key files), or "".
func (b *backupSettingsAPI) flagCredentials() string {
	if b.managed {
		return ""
	}
	base := baseConfigOf(b.sup)
	switch {
	case base == nil:
	case base.ObjectBackup.RoleARN != "" && deploymentSetLocal(base, "backup-s3-role-arn"):
		return "backup-s3-role-arn"
	case base.ObjectBackup.CredentialsDir != "" && deploymentSetLocal(base, "backup-s3-credentials-dir"):
		return "backup-s3-credentials-dir"
	}
	return ""
}

// source is where a flag's value comes from, as the section says it.
func (b *backupSettingsAPI) source(name string, web map[string]string) string {
	if _, ok := web[name]; ok {
		return "web"
	}
	src := b.cfg.Sources[name]
	switch {
	case src == "" || src == "default":
		return "default"
	case b.managed:
		return "helm"
	}
	return src
}

// rows lists the settings of the section with their effective values. wc is
// the stored access key (nil: none); stored says a file is there that does
// not open.
func (b *backupSettingsAPI) rows(web map[string]string, wc *webCreds, stored bool) []backupRow {
	var rows []backupRow
	// What the deployment sets (flags, environment) is not changed here.
	var base *config.Config
	if !b.managed {
		base = baseConfigOf(b.sup)
	}
	fromDeployment := func(name string) bool {
		if b.managed {
			src := b.cfg.Sources[name]
			return src != "" && src != "default"
		}
		return deploymentSetLocal(base, name)
	}
	for _, k := range settings.InGroup(settings.GroupBackup) {
		rows = append(rows, backupRow{settingRow: settingRow{
			Key: k.Name, Group: k.Group, Value: settings.Value(b.cfg, k.Name), Default: k.Default,
			Source: b.source(k.Name, web), Kind: k.Kind, Help: b.cfg.Usage[k.Name], Options: k.Options,
			DeploymentSet: fromDeployment(k.Name),
		}})
	}
	oc := b.cfg.ObjectBackup
	id := backupRow{settingRow: settingRow{Key: keyAccessKeyID, Group: settings.GroupBackup, Kind: settings.KindString,
		Help: "scheduled backups: the access key id of the storage (AWS IAM user, MinIO user, R2 token, GCS HMAC key). Set here, it replaces the credentials of the flags"}}
	secret := backupRow{settingRow: settingRow{Key: keySecretKey, Group: settings.GroupBackup, Kind: kindSecret,
		Help: "scheduled backups: the secret access key. It is stored encrypted on the server and never shown again"}}
	set := false
	if fc := b.flagCredentials(); fc != "" {
		id.DeploymentSet, secret.DeploymentSet = true, true
	}
	switch {
	case wc != nil:
		id.Value, id.Source, secret.Source, set = wc.AccessKeyID, "web", "web", true
		secret.Note = "stored encrypted next to the users file"
	case stored:
		id.Source, secret.Source = "web", "web"
		id.Note = errCredsUnreadable.Error()
		secret.Note = id.Note
	case oc.RoleARN != "":
		src := b.source("backup-s3-role-arn", nil)
		id.Source, secret.Source = src, src
		id.Note = "temporary credentials of the role " + oc.RoleARN + " (web identity)"
		secret.Note = id.Note
		set = true
	case oc.CredentialsDir != "":
		src := b.source("backup-s3-credentials-dir", nil)
		id.Source, secret.Source = src, src
		id.Note = "read from the files access-key-id and secret-access-key in " + oc.CredentialsDir
		if b.managed {
			id.Note = "from the Secret of backup.objectStorage.credentials.existingSecret"
		}
		secret.Note = id.Note
		set = true
	default:
		id.Source, secret.Source = "default", "default"
	}
	secret.Set = &set
	return append(rows, id, secret)
}

func (b *backupSettingsAPI) get(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	if err := b.superAdmin(r, sess, nil); err != nil {
		return err
	}
	if b.managed {
		writeSettingsJSON(w, http.StatusOK, map[string]any{
			"settings": b.rows(nil, nil, false), "pending": nil, "file": "",
			"restartedAt": b.started.UTC().Format(time.RFC3339Nano),
			"readOnly":    true, "hint": backupManagedHint, "helm": helmSnippet(b.cfg.ObjectBackup),
		})
		return nil
	}
	if b.sup == nil || b.creds == nil {
		return errSettingsUnavailable
	}
	f, err := b.sup.Store().Load()
	if err != nil {
		return settingsErr(http.StatusInternalServerError, "settings_unreadable", "cannot read the settings file")
	}
	wc, cerr := b.creds.load()
	if cerr != nil {
		wc = nil
	}
	path := absPath(b.sup.Store().Path())
	writeSettingsJSON(w, http.StatusOK, map[string]any{
		"settings": b.rows(f.Values, wc, cerr != nil), "pending": nil, "file": path,
		"credentialsFile": b.creds.path,
		"restartedAt":     b.sup.RestartedAt().UTC().Format(time.RFC3339Nano),
	})
	return nil
}

// backupCandidate is a set of edits applied to the settings on disk.
type backupCandidate struct {
	diff    map[string]*string // flag keys
	ncfg    *config.Config
	changes []settings.Change // flag keys whose value changes
	changed []string          // every key that changes
	// creds is the access key after the change (nil: none); credsOp is
	// "set", "remove" or "" (unchanged).
	creds   *webCreds
	credsOp string
}

// errOnlyOne: one of the two access key fields removed, the other set.
var errOnlyOne = settingsErr(http.StatusBadRequest, "invalid_setting", "the access key id and the secret access key are set together and removed together")

// candidate applies values to the settings on disk and loads the result as
// the restart would. It does not write anything.
func (b *backupSettingsAPI) candidate(values map[string]*string, sess auth.Session) (*backupCandidate, error) {
	st := b.sup.Store()
	f, err := st.Load()
	if err != nil {
		return nil, settingsErr(http.StatusInternalServerError, "settings_unreadable", "cannot read the settings file")
	}
	c := &backupCandidate{diff: map[string]*string{}}
	next := f.Clone().Values
	var removed []string
	for _, name := range sortedKeys(values) {
		if name == keyAccessKeyID || name == keySecretKey {
			continue
		}
		k, ok := settings.Lookup(name)
		if !ok || k.Group != settings.GroupBackup {
			return nil, settingsErr(http.StatusBadRequest, "unknown_setting", fmt.Sprintf("%q is not a setting of the object storage", name))
		}
		v := values[name]
		switch {
		case v == nil:
			if _, had := next[name]; had {
				removed = append(removed, name)
			}
			delete(next, name)
			c.diff[name] = nil
		case !settings.ValidValue(*v):
			return nil, settingsErr(http.StatusBadRequest, "invalid_setting", fmt.Sprintf("--%s: the value is too long or has control characters", name))
		default:
			tv := strings.TrimSpace(*v)
			next[name] = tv
			c.diff[name] = &tv
		}
	}
	args := append(slices.Clone(b.sup.Args()), settings.OverlayOf(next)...)
	ncfg, err := config.Load(args, b.sup.Getenv, io.Discard)
	if err != nil {
		return nil, settingsErr(http.StatusBadRequest, "invalid_setting", err.Error())
	}
	c.ncfg = ncfg
	cur := b.cfg
	if cc, err := config.Load(append(slices.Clone(b.sup.Args()), f.Overlay()...), b.sup.Getenv, io.Discard); err == nil {
		cur = cc
	}
	for _, k := range settings.InGroup(settings.GroupBackup) {
		if o, n := settings.Value(cur, k.Name), settings.Value(ncfg, k.Name); o != n || slices.Contains(removed, k.Name) {
			c.changed = append(c.changed, k.Name)
			c.changes = append(c.changes, settings.Change{Key: k.Name, Old: o, New: n})
		}
	}
	// A value a flag or the environment sets is not changed here: keeping it,
	// going back to the deployment's value or removing an older web value is.
	base := baseConfigOf(b.sup)
	for _, name := range sortedKeys(c.diff) {
		if c.diff[name] == nil || !deploymentSetLocal(base, name) {
			continue
		}
		if nv := settings.Value(ncfg, name); nv != settings.Value(cur, name) && nv != settings.Value(base, name) {
			return nil, errDeploymentSet(name, howLocal)
		}
	}
	if err := b.credsCandidate(c, values, sess); err != nil {
		return nil, err
	}
	return c, nil
}

// credsCandidate works out the access key after the change.
func (b *backupSettingsAPI) credsCandidate(c *backupCandidate, values map[string]*string, sess auth.Session) error {
	wc, err := b.creds.load()
	stored := b.creds.exists()
	if err != nil {
		wc = nil
	}
	c.creds = wc
	idv, hasID := values[keyAccessKeyID]
	sv, hasSecret := values[keySecretKey]
	if !hasID && !hasSecret {
		return nil
	}
	if (hasID && idv == nil) || (hasSecret && sv == nil) {
		if (hasID && idv != nil) || (hasSecret && sv != nil) {
			return errOnlyOne
		}
		if stored {
			c.creds, c.credsOp = nil, "remove"
			c.changed = append(c.changed, keyAccessKeyID, keySecretKey)
		}
		return nil
	}
	var id, secret string
	if wc != nil {
		id, secret = wc.AccessKeyID, wc.Secret
	}
	if hasID {
		id = strings.TrimSpace(*idv)
	}
	if hasSecret {
		secret = strings.TrimSpace(*sv)
	}
	switch {
	case !validAccessKeyID(id):
		return settingsErr(http.StatusBadRequest, "invalid_setting", fmt.Sprintf("%s: 3 to %d letters, digits and ._+=/-", keyAccessKeyID, maxAccessKeyID))
	case secret == "":
		return settingsErr(http.StatusBadRequest, "invalid_setting", keySecretKey+": set the secret access key with the access key id")
	case !validSecretKey(secret):
		return settingsErr(http.StatusBadRequest, "invalid_setting", fmt.Sprintf("%s: 8 to %d printable characters without spaces", keySecretKey, maxSecretKey))
	}
	if wc != nil && id == wc.AccessKeyID && secret == wc.Secret {
		return nil
	}
	// The flags give the storage its credentials (a role, a directory of key
	// files): an access key is not set over them here; one stored before can
	// still be removed.
	if name := b.flagCredentials(); name != "" {
		return errDeploymentSet(name, howLocal+" (an access key set here would replace these credentials)")
	}
	c.creds = &webCreds{AccessKeyID: id, Secret: secret, Updated: b.now(), By: sess.Username}
	c.credsOp = "set"
	if wc == nil || id != wc.AccessKeyID {
		c.changed = append(c.changed, keyAccessKeyID)
	}
	if wc == nil || secret != wc.Secret {
		c.changed = append(c.changed, keySecretKey)
	}
	return nil
}

// provider is the credentials of the candidate: its stored access key, else
// the flags'.
func (c *backupCandidate) provider() (objstore.Provider, error) {
	if c.creds != nil {
		return objstore.Static{Creds: objstore.Credentials{AccessKeyID: c.creds.AccessKeyID, SecretAccessKey: c.creds.Secret}}, nil
	}
	return objProvider(c.ncfg.ObjectBackup, nil, nil)
}

// check validates what the start would: the schedule, the keys, the
// credentials, the endpoint and its addresses. Nothing when the backups are
// off, unless forTest.
func (b *backupSettingsAPI) check(ctx context.Context, c *backupCandidate, forTest bool) (*objstore.Client, error) {
	oc := c.ncfg.ObjectBackup
	if !oc.Enabled() {
		if forTest {
			return nil, errBackupOffForTest
		}
		return nil, nil
	}
	if _, err := objbackup.ParseCron(oc.Schedule); err != nil {
		return nil, settingsErr(http.StatusBadRequest, "invalid_setting", "--backup-schedule: "+err.Error())
	}
	rs, err := backup.ParseRecipients(oc.Recipients)
	if err != nil {
		return nil, settingsErr(http.StatusBadRequest, "invalid_setting", "--backup-recipients: "+err.Error())
	}
	if len(rs) == 0 {
		return nil, settingsErr(http.StatusBadRequest, "invalid_setting", "--backup-recipients: no age public key (age1...)")
	}
	p, err := c.provider()
	if err != nil {
		return nil, settingsErr(http.StatusBadRequest, "backup_credentials", err.Error())
	}
	ocfg := objstore.Config{
		Endpoint: oc.Endpoint, Bucket: oc.Bucket, Region: oc.Region, PathStyle: oc.PathStyle,
		CAFile: oc.CAFile, STSCAFile: oc.STSCAFile, AllowHTTP: oc.AllowHTTP, Creds: p, UserAgent: "k9w/" + b.version, Log: b.log,
		HTTP: b.http,
	}
	if b.np != nil && b.http == nil {
		ocfg.Dial, ocfg.Proxy = b.np.DialContext, b.np.GuardProxy(http.ProxyFromEnvironment)
	}
	client, err := objstore.New(ocfg)
	if err != nil {
		return nil, settingsErr(http.StatusBadRequest, "invalid_setting", strings.TrimPrefix(err.Error(), "objstore: "))
	}
	// The endpoint was typed in the console: its addresses pass the
	// policy now, and every connection is checked again when it is made.
	if b.np != nil {
		if err := b.np.CheckServer(ctx, oc.Endpoint); err != nil {
			return nil, settingsErr(http.StatusBadRequest, "endpoint_refused", "--backup-s3-endpoint: "+err.Error())
		}
	}
	return client, nil
}

type backupValuesRequest struct {
	Values map[string]*string `json:"values"`
}

func decodeBackupValues(r *http.Request) (map[string]*string, error) {
	var req backupValuesRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || dec.More() {
		return nil, settingsErr(http.StatusBadRequest, "bad_request", `body must be {"values":{"key":"value"|null}}`)
	}
	return req.Values, nil
}

// ready refuses the writes where there is nothing to write to.
func (b *backupSettingsAPI) ready() error {
	if b.managed {
		return errBackupManaged
	}
	if b.sup == nil || b.creds == nil {
		return errSettingsUnavailable
	}
	return nil
}

func (b *backupSettingsAPI) put(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	if err := b.superAdmin(r, sess, &audit.BackupSettings); err != nil {
		return err
	}
	if err := b.ready(); err != nil {
		return err
	}
	values, err := decodeBackupValues(r)
	if err != nil {
		return err
	}
	if len(values) == 0 {
		return errNothingToChange
	}
	st := b.sup.Store()
	if f, err := st.Load(); err == nil && f.Pending != nil {
		// A rollback of that change would put back these settings too.
		return errChangePending
	}
	c, err := b.candidate(values, sess)
	if err != nil {
		return err
	}
	if len(c.changed) == 0 {
		return errNothingToChange
	}
	if _, err := b.check(r.Context(), c, false); err != nil {
		b.record(r, sess, audit.BackupSettings, audit.Failure, c.changed, "reason="+codeOf(err))
		return err
	}
	if err := b.restore.allowSettingsWrite(r.Context()); err != nil {
		return err
	}
	prev, err := b.creds.raw()
	if err != nil {
		return settingsErr(http.StatusInternalServerError, "settings_unwritable", "cannot read the stored access key")
	}
	switch c.credsOp {
	case "set":
		err = b.creds.save(*c.creds)
	case "remove":
		err = b.creds.remove()
	}
	if err != nil {
		b.log.Error("backup settings: cannot store the access key", "err", err)
		return settingsErr(http.StatusInternalServerError, "settings_unwritable", "cannot store the access key")
	}
	_, err = st.Update(func(cur *settings.File) error {
		if err := b.restore.allowSettingsWrite(r.Context()); err != nil {
			return err
		}
		if cur.Pending != nil {
			return errChangePending
		}
		for name, v := range c.diff {
			if v == nil {
				delete(cur.Values, name)
			} else {
				cur.Values[name] = *v
			}
		}
		return nil
	})
	if err != nil {
		if rerr := b.creds.restore(prev); rerr != nil {
			b.log.Error("backup settings: cannot put the previous access key back", "err", rerr)
		}
		var ae *auth.Error
		if errors.As(err, &ae) {
			return ae
		}
		return settingsErr(http.StatusInternalServerError, "settings_unwritable", "cannot write the settings file")
	}
	details := settings.AuditDetails(c.changes)
	switch c.credsOp {
	case "set":
		details = append(details, "credentials=changed")
	case "remove":
		details = append(details, "credentials=removed")
	}
	for _, d := range details {
		b.record(r, sess, audit.BackupSettings, audit.Success, c.changed, d)
	}
	b.sup.Restart("backup settings change by " + sess.Username)
	writeSettingsJSON(w, http.StatusAccepted, map[string]any{"restarting": true, "confirmBy": nil, "url": c.ncfg.AppURL()})
	return nil
}

func (b *backupSettingsAPI) record(r *http.Request, sess auth.Session, act audit.Action, out audit.Outcome, keys []string, detail string) {
	b.audit.Record(audit.Event{Time: b.now(), User: sess.Username, SourceIP: b.svc.ClientIP(r), Action: act, Resource: "backup-settings", Name: strings.Join(keys, ","), Outcome: out, Detail: detail})
}

func codeOf(err error) string {
	var ae *auth.Error
	if errors.As(err, &ae) {
		return ae.Code
	}
	return "error"
}

// testStep is one step of a storage test.
type testStep struct {
	Step    string `json:"step"`
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

func (b *backupSettingsAPI) test(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	if err := b.superAdmin(r, sess, &audit.BackupStorageTest); err != nil {
		return err
	}
	if err := b.ready(); err != nil {
		return err
	}
	if wait, ok := b.limit.allow(sess.Username, b.now()); !ok {
		return &auth.Error{Status: http.StatusTooManyRequests, Code: "rate_limited", RetryAfter: wait,
			Message: "too many storage tests (" + strconv.Itoa(backupTestsPerMinute) + " a minute per administrator); try again in " + strconv.Itoa(int((wait+time.Second-1)/time.Second)) + " s"}
	}
	values, err := decodeBackupValues(r)
	if err != nil {
		return err
	}
	c, err := b.candidate(values, sess)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(r.Context(), backupTestTimeout)
	defer cancel()
	client, err := b.check(ctx, c, true)
	if err != nil {
		b.record(r, sess, audit.BackupStorageTest, audit.Failure, nil, "reason="+codeOf(err))
		return err
	}
	oc := c.ncfg.ObjectBackup
	rs, _ := backup.ParseRecipients(oc.Recipients)
	steps := []testStep{{Step: "settings", OK: true, Message: fmt.Sprintf("the schedule and %d age public %s are valid", len(rs), plural(len(rs), "key", "keys"))}}
	steps = append(steps, probeBucket(ctx, client, oc.Prefix)...)
	ok := true
	failed := ""
	for _, s := range steps {
		if !s.OK {
			ok = false
			if failed == "" {
				failed = s.Step
			}
		}
	}
	host := oc.Endpoint
	if u, err := url.Parse(oc.Endpoint); err == nil {
		host = u.Host
	}
	detail := "endpoint=" + host + " bucket=" + oc.Bucket + " result=ok"
	out := audit.Success
	if !ok {
		detail, out = "endpoint="+host+" bucket="+oc.Bucket+" failed="+failed, audit.Failure
	}
	b.record(r, sess, audit.BackupStorageTest, out, nil, detail)
	writeSettingsJSON(w, http.StatusOK, map[string]any{"ok": ok, "steps": steps, "endpoint": client.Endpoint(), "bucket": oc.Bucket, "prefix": oc.Prefix})
	return nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// probeBucket writes a small object under prefix, finds it in the listing and
// deletes it: what a scheduled backup does (upload, list for the retention,
// delete the old ones). The object is deleted whatever fails after its write.
func probeBucket(ctx context.Context, c *objstore.Client, prefix string) []testStep {
	key := prefix + ".k9w-storage-test-" + strings.ToLower(rand.Text()[:16])
	steps := []testStep{}
	fail := func(step string, err error) []testStep {
		return append(steps, testStep{Step: step, Message: strings.TrimPrefix(err.Error(), "object storage: ")})
	}
	if err := c.Put(ctx, key, []byte(backupProbeBody), objstore.PutOptions{ContentType: "text/plain"}); err != nil {
		return fail("write", err)
	}
	steps = append(steps, testStep{Step: "write", OK: true, Message: "wrote " + key})
	// Deleted even when the list failed or the request was cancelled.
	list, lerr := c.List(ctx, key)
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	derr := c.Delete(dctx, key)
	switch {
	case lerr != nil:
		steps = append(steps, testStep{Step: "list", Message: strings.TrimPrefix(lerr.Error(), "object storage: ")})
	case !slices.ContainsFunc(list, func(o objstore.Object) bool { return o.Key == key }):
		steps = append(steps, testStep{Step: "list", Message: "the object written is not in the listing of " + prefix})
	default:
		steps = append(steps, testStep{Step: "list", OK: true, Message: "listed " + prefix})
	}
	if derr != nil {
		return append(steps, testStep{Step: "delete", Message: strings.TrimPrefix(derr.Error(), "object storage: ") + " (delete " + key + " by hand)"})
	}
	return append(steps, testStep{Step: "delete", OK: true, Message: "deleted the test object"})
}

// helmSnippet is the values of the chart that give o: what an administrator
// changes with helm upgrade in a cluster. It has no secret: the access key is
// a Secret the values name.
func helmSnippet(o config.ObjectBackup) string {
	q := func(s string) string {
		j, _ := json.Marshal(s)
		return string(j)
	}
	or := func(s, def string) string {
		if s == "" {
			return def
		}
		return s
	}
	var sb strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&sb, format, a...) }
	w("backup:\n  objectStorage:\n")
	w("    enabled: %t\n", o.Enabled())
	w("    endpoint: %s\n", q(or(o.Endpoint, "https://s3.eu-west-1.amazonaws.com")))
	w("    bucket: %s\n", q(or(o.Bucket, "my-k9w-backups")))
	w("    prefix: %s\n", q(o.Prefix))
	w("    region: %s\n", q(o.Region))
	w("    pathStyle: %t\n", o.PathStyle)
	w("    allowHTTP: %t\n", o.AllowHTTP)
	w("    schedule: %s\n", q(o.Schedule))
	w("    keep: %d\n", o.Keep)
	w("    catchup: %s\n", q(o.Catchup.String()))
	if rs := config.SplitAudiences(o.Recipients); len(rs) > 0 {
		w("    recipients:\n")
		for _, r := range rs {
			w("      - %s\n", q(r))
		}
	} else {
		w("    recipients: []  # the age public keys (age1...); the private keys stay outside the cluster\n")
	}
	w("    includeConversations: %t\n", o.IncludeConversations)
	if o.RoleARN != "" {
		w("    # IRSA: the role trusts the cluster's OIDC provider for this release's ServiceAccount.\n")
		w("    webIdentity:\n      roleArn: %s\n", q(o.RoleARN))
	} else {
		w("    # A Secret in the release namespace with the access key (never in the values).\n")
		w("    # Or, on EKS, webIdentity.roleArn (IRSA) instead of a Secret.\n")
		w("    credentials:\n      existingSecret: %s\n      accessKeyIdKey: access-key-id\n      secretAccessKeyKey: secret-access-key\n", q("k9w-backup-s3"))
	}
	w("networkPolicy:\n  objectStorage:\n")
	w("    # NetworkPolicyPeer list of the storage, e.g. - ipBlock: {cidr: 203.0.113.0/24}. Empty: any address on ports.\n")
	w("    to: []\n")
	w("    ports: []  # empty: the endpoint's port\n")
	w("    stsTo: []  # with webIdentity: where STS is (port 443)\n")
	return sb.String()
}
