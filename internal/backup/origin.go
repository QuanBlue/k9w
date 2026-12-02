package backup

// The origin of a backup: a MAC that only the installation that wrote it can
// make. The installation ID names an installation but proves nothing: it is
// public (the metadata of a bucket's objects names it) and anyone can copy it
// into a file of their own, encrypted to the public recipient of the
// scheduled backups. The MAC is keyed from the integrity key, which never
// leaves the installation except inside its encrypted backups.

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// originKey derives the key of the origin MACs from the integrity key of a
// keys blob: nil when it has none (a blob from before the key existed).
func originKey(keys map[string][]byte) []byte {
	ik, _ := store.IntegrityKeyOf(keys)
	if ik == nil {
		return nil
	}
	m := hmac.New(sha256.New, ik)
	_, _ = m.Write([]byte("k9w backup origin v1"))
	return m.Sum(nil)
}

// originInput is what the origin MAC of a manifest covers: who wrote the
// backup, when, how, and the SHA-256 of every entry, so all of its content.
type originInput struct {
	Installation  string       `json:"installation"`
	Created       time.Time    `json:"created"`
	Mode          string       `json:"mode"`
	Namespace     string       `json:"namespace"`
	ExternalURL   string       `json:"externalURL"`
	Safety        bool         `json:"safety"`
	Conversations bool         `json:"conversations"`
	Parts         []PartInfo   `json:"parts"`
	Values        *EntryDigest `json:"referenceValues"`
}

func originMAC(key []byte, m *Manifest) []byte {
	in, _ := json.Marshal(originInput{
		Installation: m.Installation, Created: m.Created, Mode: m.Mode, Namespace: m.Namespace, ExternalURL: m.ExternalURL,
		Safety: m.Safety, Conversations: m.Conversations, Parts: m.Parts, Values: m.Values,
	})
	h := hmac.New(sha256.New, key)
	_, _ = h.Write([]byte("manifest\x00"))
	_, _ = h.Write(in)
	return h.Sum(nil)
}

// signOrigin sets the origin MAC of m, keyed from the keys being backed up
// ("" without an integrity key: such a backup proves no origin).
func signOrigin(m *Manifest, keys map[string][]byte) {
	m.Origin = ""
	if k := originKey(keys); k != nil {
		m.Origin = hex.EncodeToString(originMAC(k, m))
	}
}

// provenOrigin reports whether m carries an origin MAC made with the
// integrity key of keys (the installation's current keys blob). A backup
// without one (written before k9w signed its backups) proves nothing.
func provenOrigin(m *Manifest, keys map[string][]byte) bool {
	k := originKey(keys)
	got, err := hex.DecodeString(m.Origin)
	if k == nil || err != nil || len(got) == 0 {
		return false
	}
	return hmac.Equal(got, originMAC(k, m))
}

// OriginTag is the tag of a bucket object that holds this backup under key
// (its metadata k9w-origin): a MAC of the key and sha (the file's SHA-256)
// keyed from the integrity key of the installation that wrote the backup.
// Only that installation can make it, and a tag copied to another key or
// file does not match. "" when the keys have no integrity key.
func (r *ExportResult) OriginTag(key, sha string) string {
	if r.origin == nil {
		return ""
	}
	h := hmac.New(sha256.New, r.origin)
	_, _ = h.Write([]byte("object\x00" + key + "\x00" + sha))
	return hex.EncodeToString(h.Sum(nil))
}
