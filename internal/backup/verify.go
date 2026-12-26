package backup

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/alerts"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/history"
	"github.com/QuanBlue/k9w/internal/prefs"
	"github.com/QuanBlue/k9w/internal/rightsizing"
	"github.com/QuanBlue/k9w/internal/secscan"
	"github.com/QuanBlue/k9w/internal/settings"
	"github.com/QuanBlue/k9w/internal/stats"
	"github.com/QuanBlue/k9w/internal/store"
)

// Open decrypts a backup with id and checks everything a restore needs before
// it writes anything (step 1 of a restore): the envelope (magic, format
// version, every chunk, nothing cut), every entry against the SHA-256 of the
// manifest, the complete set of parts, the format of every part against this
// build, and the integrity of the records with the keys of the same backup
// (user and settings MACs, sealed cluster credentials, API keys and
// conversations). Nothing is written. An older format is accepted: the
// restore writes it the way an upgrade would read it.
func Open(r io.Reader, id Identity) (*Bundle, error) {
	b, err := openArchive(r, id)
	if err != nil {
		return nil, err
	}
	c, err := check(b)
	if err != nil {
		return nil, err
	}
	b.Manifest.Counts = c
	return b, nil
}

// ErrNotSafety: OpenSafety was given a file that is not a safety backup.
var ErrNotSafety = errors.New("backup: not a safety backup; only a safety backup can be restored despite failed checks")

// OpenSafety opens a safety backup (Manifest.Safety) for a restore despite
// failed content checks: it holds the state a restore replaced, as it was,
// and when that state was damaged, restoring it must stay possible. The
// envelope is authenticated and every entry checked against the manifest as
// by Open, and a format newer than this build is still refused; what the
// content checks find (Open's errors) is listed in Bundle.Problems. A restore
// of such a bundle re-signs only the user records that verify. Any other file
// is refused with ErrNotSafety.
func OpenSafety(r io.Reader, id Identity) (*Bundle, error) {
	b, err := openArchive(r, id)
	if err != nil {
		return nil, err
	}
	if !b.Manifest.Safety {
		return nil, ErrNotSafety
	}
	b.unchecked = true
	c, err := check(b)
	switch {
	case err == nil:
		b.Manifest.Counts = c
	case errors.Is(err, ErrNewer):
		return nil, err
	default:
		b.Problems = append(b.Problems, err.Error())
	}
	return b, nil
}

// openArchive decrypts r and reads the archive, checking every entry against
// the manifest, and hashes the whole file.
func openArchive(r io.Reader, id Identity) (*Bundle, error) {
	h := sha256.New()
	dr, err := Decrypt(io.TeeReader(r, h), id)
	if err != nil {
		return nil, err
	}
	b, err := readArchive(dr)
	if err != nil {
		return nil, err
	}
	// The tee has seen what Decrypt read ahead; read what is left so the
	// hash covers the whole file (Decrypt already refused trailing data).
	if _, err := io.Copy(h, r); err != nil {
		return nil, err
	}
	b.FileSHA256 = sum(h)
	return b, nil
}

// check is the content check of Open, also run on a new export.
func check(b *Bundle) (Counts, error) {
	var c Counts
	m := b.Manifest
	if m.Mode != ModeLocal && m.Mode != ModeCluster {
		return c, fmt.Errorf("%w: unknown mode %q", ErrInvalid, m.Mode)
	}
	listed := map[string]PartInfo{}
	for _, pi := range m.Parts {
		listed[pi.Name] = pi
	}
	for name := range b.Parts {
		p, ok := partByName(name)
		if !ok {
			return c, fmt.Errorf("%w: unknown part %q", ErrInvalid, name)
		}
		// The manifest records the admin's choice: a backup made without the
		// conversations holds none (a missing shard is then intended).
		if private(name) && !m.Conversations {
			return c, fmt.Errorf("%w: part %s in a backup made without the conversations", ErrInvalid, name)
		}
		// A new export fills the manifest when it is written.
		if pi, ok := listed[name]; ok && pi.Schema > p.schema {
			return c, fmt.Errorf("%w: part %s has format %d and this k9w reads up to %d; restore it with k9w %s or later", ErrNewer, name, pi.Schema, p.schema, versionOr(m.K9WVersion))
		}
	}
	var missing []string
	for _, p := range parts() {
		if _, ok := b.Parts[p.name]; p.required && !ok {
			missing = append(missing, p.name)
		}
	}
	if len(missing) > 0 {
		return c, fmt.Errorf("%w: the backup has no %v", ErrIncomplete, missing)
	}
	keys := b.Parts[PartKeys]
	if err := store.CheckKeys(keys); err != nil {
		return c, fmt.Errorf("keys: %w", err)
	}
	ik, pending := store.IntegrityKeyOf(keys)
	us, err := store.CheckUsers(b.Parts[PartUsers], ik, pending, auth.AdminGroup)
	if err != nil {
		return c, newerOr(err, m, "users")
	}
	c.Users, c.Admins = us.Users, us.Admins
	as, err := ai.CheckStored(b.Parts[PartAI], store.KeyOf(keys, store.DataKeyAI))
	if err != nil {
		return c, fmt.Errorf("%w: assistant settings: %v", store.ErrIntegrity, err)
	}
	c.AIKeys = as.Keys
	ids, err := clusters.CheckStored(b.Parts[PartClusters], store.KeyOf(keys, store.DataKeyTOTP))
	if err != nil {
		return c, newerOr(err, m, "clusters")
	}
	c.Clusters = len(ids)
	if d, ok := b.Parts[PartStats]; ok && len(d[stats.DataKey]) > 0 {
		if err := stats.Check(d[stats.DataKey]); err != nil {
			return c, newerOr(err, m, "statistics")
		}
	}
	if d, ok := b.Parts[PartUserStats]; ok && len(d[stats.DataKey]) > 0 {
		if _, err := stats.UsersForSecret(d[stats.DataKey]); err != nil {
			return c, newerOr(err, m, "statistics per user")
		}
	}
	if d, ok := b.Parts[PartAIUsage]; ok {
		if err := ai.CheckUsage(d); err != nil {
			return c, newerOr(err, m, "assistant usage")
		}
	}
	if d, ok := b.Parts[PartPrefs]; ok {
		if err := prefs.Check(d); err != nil {
			return c, newerOr(err, m, "preferences")
		}
	}
	if d, ok := b.Parts[PartAlerts]; ok {
		if err := alerts.Check(d); err != nil {
			return c, newerOr(err, m, "alerts")
		}
	}
	if d, ok := b.Parts[PartAlertmanager]; ok {
		if err := alerts.CheckAM(d); err != nil {
			return c, fmt.Errorf("%w: alertmanager: %v", ErrInvalid, err)
		}
	}
	if d, ok := b.Parts[PartRightSizing]; ok {
		if err := rightsizing.Check(d); err != nil {
			return c, newerOr(err, m, "right-sizing")
		}
	}
	if d, ok := b.Parts[PartRuntime]; ok {
		if err := settings.CheckRuntime(d); err != nil {
			if errors.Is(err, settings.ErrNewer) {
				return c, fmt.Errorf("%w: %v; restore it with k9w %s or later", ErrNewer, err, versionOr(m.K9WVersion))
			}
			return c, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
	}
	ck := store.KeyOf(keys, store.DataKeyConv)
	if d, ok := b.Parts[PartSecurity]; ok {
		if err := secscan.CheckState(d, ck); err != nil {
			if errors.Is(err, store.ErrNewerSchema) {
				return c, newerOr(err, m, "security check")
			}
			return c, fmt.Errorf("%w: security check: %v", store.ErrIntegrity, err)
		}
	}
	for i := range store.HistoryShards {
		d, ok := b.Parts[fmt.Sprintf("%s%d", historyPrefix, i)]
		if !ok {
			continue
		}
		if err := history.CheckShard(i, d, ck); err != nil {
			if errors.Is(err, store.ErrNewerSchema) {
				return c, newerOr(err, m, fmt.Sprintf("history (shard %d)", i))
			}
			return c, fmt.Errorf("%w: history (shard %d): %v", store.ErrIntegrity, i, err)
		}
	}
	for i := range store.EventsShards {
		d, ok := b.Parts[fmt.Sprintf("%s%d", eventsPrefix, i)]
		if !ok {
			continue
		}
		if err := checkEvents(i, d, ck); err != nil {
			if errors.Is(err, store.ErrNewerSchema) {
				return c, newerOr(err, m, fmt.Sprintf("event log (shard %d)", i))
			}
			return c, fmt.Errorf("%w: event log (shard %d): %v", store.ErrIntegrity, i, err)
		}
	}
	for i := range store.ConvShards {
		d, ok := b.Parts[fmt.Sprintf("%s%d", convPrefix, i)]
		if !ok {
			continue
		}
		n, err := ai.CheckConversations(d, ck)
		if err != nil {
			return c, fmt.Errorf("%w: conversations (shard %d): %v", store.ErrIntegrity, i, err)
		}
		c.Conversations += n
	}
	if d, ok := b.Parts[PartSettings]; ok && len(d) > 0 {
		raw, ok := d[settingsKey]
		if !ok || len(d) != 1 {
			return c, fmt.Errorf("%w: unexpected settings part", ErrInvalid)
		}
		if _, err := settings.Check(raw, ik, pending); err != nil {
			if errors.Is(err, settings.ErrNewer) {
				return c, fmt.Errorf("%w: %v; restore it with k9w %s or later", ErrNewer, err, versionOr(m.K9WVersion))
			}
			return c, err
		}
	}
	return c, nil
}

// newerOr turns a record of a newer format into ErrNewer with the release
// that wrote the backup.
func newerOr(err error, m Manifest, what string) error {
	if errors.Is(err, store.ErrNewerSchema) {
		return fmt.Errorf("%w: %s: %v; restore it with k9w %s or later", ErrNewer, what, err, versionOr(m.K9WVersion))
	}
	return fmt.Errorf("%s: %w", what, err)
}

func versionOr(v string) string {
	if v == "" {
		return "(unknown version)"
	}
	return v
}

// Included lists the parts of a bundle in restore order.
func (b *Bundle) Included() []string {
	var out []string
	for _, p := range parts() {
		if _, ok := b.Parts[p.name]; ok {
			out = append(out, p.name)
		}
	}
	return slices.Clip(out)
}
