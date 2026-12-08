package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/backup"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/store"
)

// Bounds of the Backup section of the admin console (ADR 0016, "The admin
// console").
const (
	// maxBackupUpload bounds an uploaded backup. The whole state of a cluster
	// installation is about 22 Secrets of at most 1 MiB each, about 30 MiB
	// once each value is base64 in the backup's JSON; the state of a local
	// installation is the same files, in practice a few MiB. 64 MiB covers
	// both with room. With one checked backup per process (in flight or
	// waiting, maxBackupPreviews) and one import step at a time, a server
	// holds at most argon2's derivation (up to 128 MiB, freed before the body
	// is decrypted) or one decrypted backup of at most this size, next to an
	// export's (64 MiB): inside the chart's 192 MiB limit. A larger backup is
	// restored with the CLI, which reads up to 128 MiB.
	maxBackupUpload = 64 << 20
	// backupUploadSlack is the room for the multipart framing and the
	// passphrase field around the file.
	backupUploadSlack = 64 << 10
	// maxBackupPassField bounds the passphrase field (the passphrase is at
	// most 1 KiB).
	maxBackupPassField = 4 << 10
	// backupPreviewTTL is how long a checked backup waits for the
	// confirmation.
	backupPreviewTTL = 10 * time.Minute
	// maxBackupPreviews bounds the checked backups a process holds, the one
	// being decrypted included: the slot is reserved before the upload is
	// read. A new upload of the same login replaces its previous one.
	maxBackupPreviews = 1
	// backupPreviewsPerMinute bounds the uploads and exports of one admin:
	// each one costs an argon2 derivation (64 MiB or more).
	backupPreviewsPerMinute = 5
	// backupIODeadline is the read or write deadline of an upload, an export
	// and a restore, past the server's 30 s read and 60 s write timeouts.
	backupIODeadline = 5 * time.Minute
	// maxExportBody bounds the export request: a passphrase of 1 KiB with
	// every byte escaped in JSON.
	maxExportBody = 16 << 10
)

// backupAPI serves /api/admin/backup: export, and import with a preview and
// a confirmation (docs/api.md, docs/decisions/0016-backup-restore.md). Every
// route needs k9w:super-admin; export, preview and restore also need the CSRF token
// and a step-up within 5 minutes, and the restore one made after its preview.
type backupAPI struct {
	svc     *auth.Service
	audit   audit.Auditor
	now     func() time.Time
	log     *slog.Logger
	version string
	np      *clusters.NetPolicy
	// env opens the installation (once; the result is kept).
	envFn   func() (*backup.Env, error)
	envOnce sync.Once
	env     *backup.Env
	envErr  error
	// hold keeps this server from reloading while its own restore answers.
	hold func() func()
	// settle replaces backup.DefaultSettle (tests).
	settle time.Duration
	// safetyDir is where a local installation also keeps the safety backup
	// ("": only the download).
	safetyDir string
	limit     *netLimiter
	// maxUpload bounds an uploaded file (maxBackupUpload; tests lower it).
	maxUpload int64

	mu      sync.Mutex
	pending map[string]*pendingRestore
	// busy admits one backup step at a time in this process: an export, the
	// decryption of an upload (argon2 takes up to 128 MiB) or a restore.
	busy chan struct{}
}

// pendingRestore is a checked backup waiting for its confirmation. It is
// bound to the login that uploaded it (a step-up keeps the login), used once
// and dropped after backupPreviewTTL. The decrypted backup is only in memory.
type pendingRestore struct {
	user, login string
	created     time.Time
	expires     time.Time
	bundle      *backup.Bundle
	pass        *backup.Passphrase
	timer       *time.Timer
}

func newBackupAPI(b *backupAPI) *backupAPI {
	b.pending = map[string]*pendingRestore{}
	if b.busy == nil {
		b.busy = make(chan struct{}, 1)
	}
	if b.maxUpload == 0 {
		b.maxUpload = maxBackupUpload
	}
	if b.limit == nil {
		b.limit = newNetLimiter(backupPreviewsPerMinute, time.Minute)
	}
	return b
}

func (b *backupAPI) mount(adm *http.ServeMux) {
	adm.Handle("GET /api/admin/backup", b.svc.AdminOnly(false, b.info))
	adm.Handle("POST /api/admin/backup/export", b.svc.AdminOnlyBody(maxExportBody, b.export))
	adm.Handle("POST /api/admin/backup/preview", b.svc.AdminUpload(b.maxUpload+backupUploadSlack, b.preview))
	adm.Handle("DELETE /api/admin/backup/preview/{token}", b.svc.AdminAction(b.cancel))
	adm.Handle("POST /api/admin/backup/restore", b.svc.AdminOnly(true, b.restore))
}

func (b *backupAPI) installation() (*backup.Env, error) {
	b.envOnce.Do(func() { b.env, b.envErr = b.envFn() })
	if b.envErr != nil {
		b.log.Error("backup: the installation cannot be opened", "err", b.envErr)
		return nil, &auth.Error{Status: http.StatusServiceUnavailable, Code: "backup_unavailable", Message: "backups are not available on this server (its state cannot be opened; see the server log)"}
	}
	return b.env, nil
}

// sourceAuditor fills the client address of the backup package's events.
type sourceAuditor struct {
	a  audit.Auditor
	ip netip.Addr
}

func (s sourceAuditor) Record(ev audit.Event) {
	if !ev.SourceIP.IsValid() {
		ev.SourceIP = s.ip
	}
	s.a.Record(ev)
}

func (b *backupAPI) auditor(r *http.Request) audit.Auditor {
	return sourceAuditor{a: b.audit, ip: b.svc.ClientIP(r)}
}

func (b *backupAPI) record(r *http.Request, sess auth.Session, a audit.Action, out audit.Outcome, detail string) {
	b.audit.Record(audit.Event{User: sess.Username, SourceIP: b.svc.ClientIP(r), Action: a, Resource: "backup", Name: b.envName(), Outcome: out, Detail: detail})
}

func (b *backupAPI) envName() string {
	if b.env != nil && b.env.Mode == backup.ModeCluster {
		return b.env.Namespace
	}
	return "local"
}

// errBackupClusterAdmin: a backup holds every account (password hashes, second
// factors) and the signing keys, and a restore replaces them, so either is a way
// to take over a k9w:super-admin account.
var errBackupClusterAdmin = &auth.Error{Status: http.StatusForbidden, Code: auth.ErrClusterAdminRequired.Code,
	Message: "only members of " + auth.AdminGroup + " can export, check or restore a backup: it holds every account and the signing keys"}

// clusterAdmin refuses, and records as act, a session outside k9w:super-admin.
func (b *backupAPI) clusterAdmin(r *http.Request, sess auth.Session, act audit.Action) error {
	if auth.IsSuperAdmin(sess) {
		return nil
	}
	b.record(r, sess, act, audit.Denied, "reason="+errBackupClusterAdmin.Code)
	return errBackupClusterAdmin
}

func backupErr(status int, code, msg string) *auth.Error {
	return &auth.Error{Status: status, Code: code, Message: msg}
}

// lockInfo is the restore lock as the section shows it.
type lockInfo struct {
	By    string    `json:"by"`
	Until time.Time `json:"until"`
}

// info answers what the section shows: where a backup comes from and what a
// restore needs.
func (b *backupAPI) info(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	env, err := b.installation()
	if err != nil {
		return err
	}
	out := map[string]any{
		"mode": env.Mode, "externalURL": env.ExternalURL, "confirm": env.ConfirmWord(),
		"maxUpload": b.maxUpload, "previewTTL": int(backupPreviewTTL / time.Second),
		"minPassphrase": backup.MinPassphrase, "safetyOnDisk": b.safetyDir != "",
	}
	if env.Mode == backup.ModeCluster {
		out["namespace"] = env.Namespace
	} else {
		out["dir"] = env.Dir
	}
	if kb := env.Backends[backup.PartKeys]; kb != nil {
		if snap, err := kb.Load(r.Context()); err == nil {
			// The restoring host's times, to show: the lock may hold a little
			// longer here (each server measures it by its own clock).
			if l, ok := store.ReadRestoreLock(snap.Data); ok && b.now().Before(l.At.Add(l.TTL())) {
				out["restoreLock"] = lockInfo{By: l.By, Until: l.At.Add(l.TTL())}
			}
		}
	}
	// How full the state Secrets are (empty in local mode: files).
	if u := store.Usage(); len(u) > 0 {
		out["usage"] = u
	}
	b.mu.Lock()
	for tok, p := range b.pending {
		if p.login == sess.LoginID() && b.now().Before(p.expires) {
			out["pending"] = map[string]any{"token": tok, "expiresAt": p.expires}
		}
	}
	b.mu.Unlock()
	return writeJSON(w, http.StatusOK, out)
}

type exportBody struct {
	Passphrase string `json:"passphrase"`
	// Conversations includes the stored assistant conversations. Absent or
	// false leaves them out: the admin opts in.
	Conversations bool `json:"conversations"`
}

// headerWriter sets the download's headers at the first byte, so that an
// error before it is still answered as JSON.
type headerWriter struct {
	w       http.ResponseWriter
	set     func(http.Header)
	started bool
}

func (h *headerWriter) Write(p []byte) (int, error) {
	if !h.started {
		h.started = true
		h.set(h.w.Header())
		h.w.WriteHeader(http.StatusOK)
	}
	return h.w.Write(p)
}

// enter takes the process's one backup slot: a backup being exported,
// checked or restored. It does not wait: 429 backup_busy when taken.
func (b *backupAPI) enter() (func(), error) {
	select {
	case b.busy <- struct{}{}:
		return func() { <-b.busy }, nil
	default:
		return nil, &auth.Error{Status: http.StatusTooManyRequests, Code: "backup_busy", RetryAfter: 5 * time.Second, Message: "another backup is being exported, checked or restored on this server; try again in a few seconds"}
	}
}

// rate spends one of the admin's backup operations of the minute. Called
// after the refusals that cost nothing (backup_busy), so those spend none.
func (b *backupAPI) rate(sess auth.Session) error {
	wait, ok := b.limit.allow(sess.Username, b.now())
	if ok {
		return nil
	}
	secs := int((wait + time.Second - 1) / time.Second)
	return &auth.Error{Status: http.StatusTooManyRequests, Code: "rate_limited", RetryAfter: wait,
		Message: "too many backup exports and uploads (" + strconv.Itoa(backupPreviewsPerMinute) + " a minute per administrator); try again in " + strconv.Itoa(secs) + " s"}
}

// noStore marks an answer that holds a backup: never cached, never buffered
// by a proxy (nginx honours X-Accel-Buffering), so each piece reaches the
// browser when it is flushed.
func noStore(h http.Header) {
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	h.Set("X-Content-Type-Options", "nosniff")
}

// export streams a new backup to the browser: the snapshot is read and
// checked first (P3 holds it in memory), then the file is encrypted chunk by
// chunk into the answer.
func (b *backupAPI) export(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	if err := b.clusterAdmin(r, sess, audit.BackupExport); err != nil {
		return err
	}
	var body exportBody
	if err := decodeBody(r, &body); err != nil {
		return err
	}
	pass, err := backup.NewExportPassphrase(body.Passphrase)
	if err != nil {
		return backupErr(http.StatusBadRequest, "weak_passphrase", strings.TrimPrefix(err.Error(), "backup: "))
	}
	env, err := b.installation()
	if err != nil {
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
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(backupIODeadline))
	name := backup.FileName(b.now())
	hw := &headerWriter{w: w, set: func(h http.Header) {
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Content-Disposition", `attachment; filename="`+name+`"`)
		noStore(h)
	}}
	_, err = backup.Export(r.Context(), env, hw, backup.ExportOptions{
		Conversations: body.Conversations, Version: b.version, Now: b.now, Audit: b.auditor(r), By: sess.Username,
	}, pass)
	if err == nil {
		return nil
	}
	if hw.started {
		// The file is cut: its last chunk is missing, so it never opens.
		// End the answer as broken rather than as complete.
		b.log.Warn("backup: an export failed while it was sent", "err", err)
		panic(http.ErrAbortHandler)
	}
	if errors.Is(err, backup.ErrBusy) {
		return &auth.Error{Status: http.StatusTooManyRequests, Code: "backup_busy", RetryAfter: 5 * time.Second,
			Message: "the state kept changing while it was read; try again in a few seconds"}
	}
	b.log.Error("backup: export failed", "err", err)
	return backupErr(http.StatusInternalServerError, "backup_failed", "the backup could not be made: "+strings.TrimPrefix(err.Error(), "backup: "))
}

// fileLabel is the uploaded file's name as shown back: its base name,
// printable, at most 128 bytes.
func fileLabel(name string) string {
	name = path.Base(strings.ReplaceAll(name, `\`, "/"))
	var sb strings.Builder
	for _, c := range name {
		if c < 0x20 || c == 0x7f || c == utf8.RuneError {
			continue
		}
		if sb.Len() >= 128 {
			break
		}
		sb.WriteRune(c)
	}
	if s := sb.String(); s != "" && s != "." && s != "/" {
		return s
	}
	return "backup"
}

// openError maps what backup.Open refuses to an answer and an audit reason.
func openError(err error, limit int64) *auth.Error {
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		return backupErr(http.StatusRequestEntityTooLarge, "backup_too_large", fmt.Sprintf("the backup is larger than %s, the limit of the admin console; restore it with the CLI (k9w restore)", sizeText(limit)))
	case errors.Is(err, backup.ErrPassphrase), errors.Is(err, backup.ErrNoMatch):
		return backupErr(http.StatusBadRequest, "wrong_passphrase", "wrong passphrase (or the file's header was changed)")
	case errors.Is(err, backup.ErrNotBackup):
		return backupErr(http.StatusBadRequest, "not_a_backup", "this is not a k9w backup file (.k9wb)")
	case errors.Is(err, backup.ErrNewFormat), errors.Is(err, backup.ErrNewer):
		return backupErr(http.StatusBadRequest, "backup_newer", strings.TrimPrefix(err.Error(), "backup: "))
	case errors.Is(err, backup.ErrTampered), errors.Is(err, backup.ErrTruncated):
		return backupErr(http.StatusBadRequest, "backup_damaged", strings.TrimPrefix(err.Error(), "backup: "))
	}
	// A damaged safety backup can be restored as it was only with the CLI
	// (k9w restore --force): the admin console never offers it.
	return backupErr(http.StatusBadRequest, "backup_invalid", "the backup does not pass the checks: "+strings.TrimPrefix(err.Error(), "backup: ")+" (a safety backup of a damaged state can be restored only with the CLI: k9w restore --force)")
}

// preview reads an upload (the passphrase field first, then the file),
// decrypts and checks it, and answers what a restore would change. Nothing
// is written: the checked backup waits in memory for the confirmation.
func (b *backupAPI) preview(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	if err := b.clusterAdmin(r, sess, audit.BackupPreview); err != nil {
		return err
	}
	release, err := b.enter()
	if err != nil {
		return err
	}
	defer release()
	// Room for the backup before a byte of it is read: the decrypted copy
	// must fit next to what is held (maxBackupPreviews).
	if err := b.reserve(sess); err != nil {
		return err
	}
	if err := b.rate(sess); err != nil {
		return err
	}
	env, err := b.installation()
	if err != nil {
		return err
	}
	// The upload, the derivation, the clusters' connection test and the
	// answer all take place in this one request: past the server's 30 s read
	// and 60 s write timeouts.
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(backupIODeadline))
	_ = rc.SetWriteDeadline(time.Now().Add(backupIODeadline))
	fail := func(e *auth.Error) error {
		b.record(r, sess, audit.BackupPreview, audit.Failure, "reason="+e.Code)
		return e
	}
	mr, err := r.MultipartReader()
	if err != nil {
		return fail(backupErr(http.StatusBadRequest, "bad_request", "the upload is not multipart/form-data"))
	}
	part, err := mr.NextPart()
	if err != nil || part.FormName() != "passphrase" || part.FileName() != "" {
		return fail(backupErr(http.StatusBadRequest, "bad_request", "the upload must hold the field passphrase, then the field file"))
	}
	raw, err := io.ReadAll(io.LimitReader(part, maxBackupPassField+1))
	if err != nil {
		return fail(openError(err, b.maxUpload))
	}
	if len(raw) > maxBackupPassField {
		return fail(backupErr(http.StatusBadRequest, "bad_request", "the passphrase field is too long"))
	}
	pass, err := backup.NewPassphrase(string(raw))
	clear(raw)
	if err != nil {
		return fail(backupErr(http.StatusBadRequest, "weak_passphrase", strings.TrimPrefix(err.Error(), "backup: ")))
	}
	part, err = mr.NextPart()
	if err != nil || part.FormName() != "file" {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return fail(openError(err, b.maxUpload))
		}
		return fail(backupErr(http.StatusBadRequest, "bad_request", "the upload must hold the field passphrase, then the field file"))
	}
	label := fileLabel(part.FileName())
	cr := &countReader{r: part, max: b.maxUpload}
	bundle, err := backup.Open(cr, pass)
	if cr.over {
		err = &http.MaxBytesError{Limit: b.maxUpload}
	}
	if err != nil {
		return fail(openError(err, b.maxUpload))
	}
	if _, err := mr.NextPart(); !errors.Is(err, io.EOF) {
		return fail(backupErr(http.StatusBadRequest, "bad_request", "the upload holds more than the passphrase and one file"))
	}
	pv, err := backup.MakePreview(r.Context(), bundle, env, backup.PreviewOptions{CheckClusters: true, UserAgent: "k9w/" + b.version, NetPolicy: b.np, Version: b.version})
	if err != nil {
		b.log.Error("backup: preview failed", "err", err)
		return fail(backupErr(http.StatusInternalServerError, "backup_failed", "the current state cannot be read for the comparison: "+strings.TrimPrefix(err.Error(), "backup: ")))
	}
	tok, exp, err := b.keep(sess, bundle, pass)
	if err != nil {
		return fail(err.(*auth.Error))
	}
	b.record(r, sess, audit.BackupPreview, audit.Success, "sha256="+bundle.FileSHA256)
	return writeJSON(w, http.StatusOK, map[string]any{
		"token": tok, "expiresAt": exp,
		"file":    map[string]any{"name": label, "size": cr.n, "sha256": bundle.FileSHA256},
		"preview": pv,
		// Where the safety backup goes besides the download.
		"safetyDir": b.safetyDir,
	})
}

// countReader counts the bytes of the file and stops past max: whatever
// error backup.Open makes of that, the answer says "too large".
type countReader struct {
	r    io.Reader
	n    int64
	max  int64
	over bool
}

func (c *countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	if c.n > c.max {
		c.over = true
		return n, &http.MaxBytesError{Limit: c.max}
	}
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		c.over = true
	}
	return n, err
}

// reserve makes room for a new checked backup of sess: it drops the account's
// previous one and the expired ones, and refuses when the others fill the
// process. It runs under the busy slot, so no other upload is in flight.
func (b *backupAPI) reserve(sess auth.Session) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.reserveLocked(sess.Username)
}

// reserveLocked drops the previous checked backup of the same account, of
// whatever login: an administrator who lost the tab or signed in again is not
// blocked by their own (state-5).
func (b *backupAPI) reserveLocked(user string) error {
	now := b.now()
	for tok, p := range b.pending {
		if p.user == user || !now.Before(p.expires) {
			b.dropLocked(tok)
		}
	}
	if len(b.pending) >= maxBackupPreviews {
		return &auth.Error{Status: http.StatusTooManyRequests, Code: "backup_busy", RetryAfter: time.Minute,
			Message: "another administrator has a restore waiting for its confirmation on this server; try again when it is done or dropped (at most 10 minutes)"}
	}
	return nil
}

// backupPreviewTimer is how long a pending preview stays in memory before the
// cleanup timer drops it; a var so tests can trigger the cleanup quickly.
var backupPreviewTimer = backupPreviewTTL + time.Minute

// keep holds a checked backup for the confirmation and returns its token.
func (b *backupAPI) keep(sess auth.Session, bundle *backup.Bundle, pass *backup.Passphrase) (string, time.Time, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	login := sess.LoginID()
	if err := b.reserveLocked(sess.Username); err != nil {
		return "", time.Time{}, err
	}
	tok := rand.Text()
	p := &pendingRestore{user: sess.Username, login: login, created: now, expires: now.Add(backupPreviewTTL), bundle: bundle, pass: pass}
	// Real time, not b.now: this only frees the memory; the expiry itself
	// is checked against b.now when the token is used.
	p.timer = time.AfterFunc(backupPreviewTimer, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.pending[tok] == p {
			b.dropLocked(tok)
		}
	})
	b.pending[tok] = p
	return tok, p.expires, nil
}

func (b *backupAPI) dropLocked(tok string) {
	if p, ok := b.pending[tok]; ok {
		if p.timer != nil {
			p.timer.Stop()
		}
		p.bundle, p.pass = nil, nil
		delete(b.pending, tok)
	}
}

// lookup finds the pending restore of tok for sess: unknown, expired, used or
// another login's are all "gone", alike.
func (b *backupAPI) lookup(tok string, sess auth.Session) (*pendingRestore, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	p, ok := b.pending[tok]
	if ok && !b.now().Before(p.expires) {
		b.dropLocked(tok)
		ok = false
	}
	if !ok || p.login != sess.LoginID() || p.user != sess.Username {
		return nil, backupErr(http.StatusNotFound, "preview_gone", "this restore preview is gone (used, expired after 10 minutes, or made in another session): upload the backup again")
	}
	return p, nil
}

func (b *backupAPI) cancel(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	tok := r.PathValue("token")
	if _, err := b.lookup(tok, sess); err != nil {
		return err
	}
	b.mu.Lock()
	b.dropLocked(tok)
	b.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
	return nil
}

type restoreBody struct {
	Token   string `json:"token"`
	Confirm string `json:"confirm"`
}

// restoreStream is the answer of a restore once it has started, as JSON
// lines: {"start":{...}}, {"safety":"<base64>"} for each piece of the safety
// backup, then {"done":{...}} or {"failed":{...}}. The safety backup comes
// before anything is written: a restore whose safety backup the browser did
// not take stops with nothing changed.
type restoreStream struct {
	w       http.ResponseWriter
	rc      *http.ResponseController
	started bool
	err     error
}

func (s *restoreStream) line(v any) error {
	if s.err != nil {
		return s.err
	}
	if !s.started {
		s.started = true
		h := s.w.Header()
		h.Set("Content-Type", "application/x-ndjson")
		noStore(h)
		s.w.WriteHeader(http.StatusOK)
	}
	b, err := json.Marshal(v)
	if err == nil {
		_, err = s.w.Write(append(b, '\n'))
	}
	if err == nil {
		err = s.rc.Flush()
	}
	s.err = err
	return err
}

// safetyWriter sends the safety backup as lines of the stream.
type safetyWriter struct{ s *restoreStream }

func (sw safetyWriter) Write(p []byte) (int, error) {
	if err := sw.s.line(map[string]string{"safety": base64.StdEncoding.EncodeToString(p)}); err != nil {
		return 0, err
	}
	return len(p), nil
}

// safetySink writes the safety backup to the stream and, in local mode, to a
// file in the data directory. Close ends it with {"safetyDone": {...}}: the
// restore closes the safety backup before it writes anything, so the browser
// saves the file at that line, and a line that cannot be sent stops the
// restore with nothing written.
type safetySink struct {
	w    io.Writer
	h    hashWriter
	f    *os.File
	s    *restoreStream
	name string
}

type hashWriter struct {
	sum interface {
		io.Writer
		Sum([]byte) []byte
	}
	n int64
}

func (t *safetySink) Write(p []byte) (int, error) {
	n, err := t.w.Write(p)
	_, _ = t.h.sum.Write(p[:n])
	t.h.n += int64(n)
	return n, err
}

func (t *safetySink) Close() error {
	var err error
	if t.f != nil {
		if err = t.f.Sync(); err == nil {
			err = t.f.Close()
		} else {
			_ = t.f.Close()
		}
	}
	if err != nil {
		return err
	}
	return t.s.line(map[string]any{"safetyDone": map[string]any{
		"name": t.name, "size": t.h.n, "sha256": hex.EncodeToString(t.h.sum.Sum(nil)),
	}})
}

// restore replaces the whole state with the confirmed backup.
func (b *backupAPI) restore(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	if err := b.clusterAdmin(r, sess, audit.BackupRestore); err != nil {
		return err
	}
	var body restoreBody
	if err := decodeBody(r, &body); err != nil {
		return err
	}
	p, err := b.lookup(body.Token, sess)
	if err != nil {
		return err
	}
	// A step-up made after the preview: the confirmation is its own decision.
	if !sess.StepUpAt().After(p.created) {
		return auth.ErrStepUpRequired
	}
	env, err := b.installation()
	if err != nil {
		return err
	}
	if body.Confirm != env.ConfirmWord() {
		return backupErr(http.StatusBadRequest, "confirm_mismatch", fmt.Sprintf("type %q to confirm the restore", env.ConfirmWord()))
	}
	release, err := b.enter()
	if err != nil {
		return err
	}
	defer release()
	// Used once, whatever happens next.
	b.mu.Lock()
	if b.pending[body.Token] != p {
		b.mu.Unlock()
		return backupErr(http.StatusNotFound, "preview_gone", "this restore preview is gone: upload the backup again")
	}
	bundle, pass := p.bundle, p.pass
	b.dropLocked(body.Token)
	b.mu.Unlock()

	unhold := b.hold()
	defer unhold()
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(backupIODeadline))
	st := &restoreStream{w: w, rc: rc}
	safetyName := "k9w-safety-" + b.now().UTC().Format("20060102-150405") + ".k9wb"
	safetyPath := ""
	safety := func() (io.WriteCloser, string, error) {
		start := map[string]any{"name": safetyName}
		var f *os.File
		if b.safetyDir != "" {
			p := filepath.Join(b.safetyDir, safetyName)
			var err error
			if f, err = os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600); err != nil {
				return nil, "", err
			}
			// Only a file this restore created is ever removed.
			safetyPath = p
			start["path"] = safetyPath
		}
		if err := st.line(map[string]any{"start": start}); err != nil {
			if f != nil {
				_ = f.Close()
				_ = os.Remove(safetyPath)
			}
			return nil, "", err
		}
		var out io.Writer = safetyWriter{st}
		if f != nil {
			out = io.MultiWriter(f, out)
		}
		name := safetyName
		if safetyPath != "" {
			name = safetyPath
		}
		return &safetySink{w: out, h: hashWriter{sum: sha256.New()}, f: f, s: st, name: safetyName}, name, nil
	}
	// A browser that goes away must not leave a mixed state: the restore
	// runs to its end once it has started writing.
	ctx := context.WithoutCancel(r.Context())
	res, err := backup.Restore(ctx, bundle, env, backup.RestoreOptions{
		Recipient: pass, Safety: safety, By: sess.Username, Version: b.version,
		Audit: b.auditor(r), Now: b.now, Settle: b.settle,
	})
	if err != nil && res != nil && len(res.Written) == 0 && safetyPath != "" {
		// Nothing changed: the safety backup on disk is not needed.
		_ = os.Remove(safetyPath)
	}
	if !st.started {
		if err == nil {
			err = errors.New("the restore ended without a safety backup")
		}
		if errors.Is(err, backup.ErrLocked) {
			return backupErr(http.StatusConflict, "restore_locked", strings.TrimPrefix(err.Error(), "backup: "))
		}
		b.log.Error("backup: restore failed before it started", "err", err)
		return backupErr(http.StatusInternalServerError, "restore_failed", "the restore did not start; nothing was written: "+strings.TrimPrefix(err.Error(), "backup: "))
	}
	if err != nil {
		var pe *backup.PartialError
		out := map[string]any{"message": err.Error(), "written": []string{}, "lockReleased": false}
		if errors.As(err, &pe) {
			out["part"] = pe.Part
			if pe.Written != nil {
				out["written"] = pe.Written
			}
		}
		if res != nil {
			out["lockReleased"] = res.LockReleased
			out["safetySHA256"] = res.SafetySHA256
		}
		b.log.Error("backup: restore failed", "err", err)
		_ = st.line(map[string]any{"failed": out})
		return nil
	}
	skipped := res.Skipped
	if skipped == nil {
		skipped = []string{}
	}
	_ = st.line(map[string]any{"done": map[string]any{
		"written": res.Written, "skipped": skipped, "lockReleased": res.LockReleased,
		"safetySHA256": res.SafetySHA256, "safetyPath": safetyPath,
	}})
	return nil
}

// writeJSON answers v as JSON.
func writeJSON(w http.ResponseWriter, status int, v any) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(v)
}

// installationEnv is the installation this server runs: the data directory of
// the users file in local mode, the release's Secrets in a cluster, with the
// external URL and the reference values of the running configuration.
func installationEnv(cfg *config.Config) (*backup.Env, error) {
	var env *backup.Env
	var err error
	switch {
	case cfg.UsersFile != "":
		env, err = backup.LocalEnv(cfg.UsersFile)
	case cfg.Mode == config.ModeInCluster:
		rc, rerr := inClusterConfig()
		if rerr != nil {
			return nil, rerr
		}
		ns, nerr := inClusterNamespace()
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

// sizeText writes a byte count in MiB, or in KiB below one MiB.
func sizeText(n int64) string {
	if n >= 1<<20 {
		return strconv.FormatInt(n>>20, 10) + " MiB"
	}
	return strconv.FormatInt(max(n>>10, 1), 10) + " KiB"
}
