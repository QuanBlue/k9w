package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"maps"
	"time"

	"github.com/QuanBlue/k9w/internal/alerts"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

// snapshotTries bounds the reads of a consistent snapshot.
const snapshotTries = 3

// ErrBusy: the state kept changing while it was read.
var ErrBusy = errors.New("backup: the state kept changing while it was read; try again")

// snapshot reads every part of env, then reads them again: when a version
// changed in between (a replica wrote), the second read becomes the first of
// the next round, at most snapshotTries rounds. A part whose store does not
// exist (an older chart without the Secret, a local file never written) is
// absent from the result.
func snapshot(ctx context.Context, env *Env, include func(string) bool) (map[string]store.Snapshot, error) {
	read := func() (map[string]store.Snapshot, error) {
		out := map[string]store.Snapshot{}
		for _, p := range parts() {
			b := env.Backends[p.name]
			if b == nil || !include(p.name) {
				continue
			}
			s, err := b.Load(ctx)
			if absent(p, err) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("reading %s: %w", p.name, err)
			}
			out[p.name] = s
		}
		return out, nil
	}
	first, err := read()
	if err != nil {
		return nil, err
	}
	for range snapshotTries {
		second, err := read()
		if err != nil {
			return nil, err
		}
		same := len(first) == len(second)
		for name, s := range second {
			if f, ok := first[name]; !ok || f.Version != s.Version {
				same = false
			}
		}
		if same {
			return second, nil
		}
		first = second
	}
	return nil, ErrBusy
}

// ExportOptions are the choices of an export.
type ExportOptions struct {
	// Conversations includes the stored assistant conversations and the event
	// log, which holds questions of the users. They are
	// left out unless an admin asks for them: the file then gives whoever
	// holds it and its passphrase every user's conversations.
	Conversations bool
	// Version is the k9w release writing the file.
	Version string
	Now     func() time.Time
	// Audit records backup_export with By as the user, if set.
	Audit audit.Auditor
	By    string
	// RefuseLocked: refuse to export while the keys hold a restore lock
	// (ErrLocked), instead of leaving the lock out of the file. A scheduled
	// backup must not catch a state that a restore is writing.
	RefuseLocked bool
	// chunk overrides ChunkSize (tests).
	chunk int
}

// ExportResult says what was written.
type ExportResult struct {
	Manifest Manifest
	// SHA256 is the SHA-256 of the whole file, for the audit log.
	SHA256 string
	Bytes  int64
	// origin keys OriginTag (nil without an integrity key).
	origin []byte
}

// Export takes a consistent snapshot of env and writes it to w as an encrypted
// backup for the recipients.
func Export(ctx context.Context, env *Env, w io.Writer, opts ExportOptions, recipients ...Recipient) (*ExportResult, error) {
	b, err := Collect(ctx, env, opts)
	if err != nil {
		return nil, err
	}
	res, err := Write(w, b, opts.chunk, recipients...)
	if opts.Audit != nil {
		ev := audit.Event{Action: audit.BackupExport, User: opts.By, Resource: "backup", Name: envName(env), Outcome: audit.Success}
		if err != nil {
			ev.Outcome = audit.Failure
		} else {
			c := res.Manifest.Counts
			ev.Detail = fmt.Sprintf("sha256=%s users=%d clusters=%d conversations=%s", res.SHA256, c.Users, c.Clusters, ConversationsWord(res.Manifest.Conversations))
		}
		opts.Audit.Record(ev)
	}
	return res, err
}

// ConversationsWord is how the audit log names the choice: "included" or
// "excluded".
func ConversationsWord(included bool) string {
	if included {
		return "included"
	}
	return "excluded"
}

// Collect reads env into a bundle without writing it.
func Collect(ctx context.Context, env *Env, opts ExportOptions) (*Bundle, error) {
	now := time.Now
	if opts.Now != nil {
		now = opts.Now
	}
	snaps, err := snapshot(ctx, env, func(name string) bool {
		return opts.Conversations || !private(name)
	})
	if err != nil {
		return nil, err
	}
	b := &Bundle{Parts: map[string]map[string][]byte{}, Values: env.Values}
	for name, s := range snaps {
		data := maps.Clone(s.Data)
		if data == nil {
			data = map[string][]byte{}
		}
		if name == PartKeys {
			if _, locked := data[store.KeyRestoreLock]; locked && opts.RefuseLocked {
				return nil, fmt.Errorf("%w (the keys hold its lock; 'k9w restore --unlock' removes one left behind)", ErrLocked)
			}
			delete(data, store.KeyRestoreLock)
			delete(data, store.KeyRestoreID)
		}
		if name == PartAlertmanager {
			data = alerts.AMBackup(data)
		}
		b.Parts[name] = data
	}
	for _, p := range parts() {
		if _, ok := b.Parts[p.name]; !ok && p.required {
			return nil, fmt.Errorf("%w: %s cannot be read", ErrIncomplete, p.name)
		}
	}
	b.Manifest = Manifest{
		K9WVersion: opts.Version, Created: now().UTC(), Mode: env.Mode, Namespace: env.Namespace,
		ExternalURL: env.ExternalURL, Conversations: opts.Conversations,
		Installation: store.InstallationID(b.Parts[PartKeys]),
	}
	// The same checks as a restore: a backup that would be refused is not
	// written (a damaged record is found now, not on the day it is needed).
	c, err := check(b)
	if err != nil {
		return nil, fmt.Errorf("the current state does not pass the checks of a restore: %w", err)
	}
	b.Manifest.Counts = c
	return b, nil
}

// Write encrypts b to w. chunk 0 is ChunkSize.
func Write(w io.Writer, b *Bundle, chunk int, recipients ...Recipient) (*ExportResult, error) {
	if chunk == 0 {
		chunk = ChunkSize
	}
	h := sha256.New()
	cw := &countWriter{w: io.MultiWriter(w, h)}
	enc, err := encrypt(cw, chunk, recipients...)
	if err != nil {
		return nil, err
	}
	if err := writeArchive(enc, b); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return &ExportResult{Manifest: b.Manifest, SHA256: sum(h), Bytes: cw.n, origin: originKey(b.Parts[PartKeys])}, nil
}

func sum(h hash.Hash) string { return hex.EncodeToString(h.Sum(nil)) }

type countWriter struct {
	w io.Writer
	n int64
}

func (c *countWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// FileName is the default name of a backup made at t.
func FileName(t time.Time) string {
	return "k9w-backup-" + t.UTC().Format("20060102-150405") + ".k9wb"
}
