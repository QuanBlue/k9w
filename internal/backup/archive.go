package backup

// The body of a backup: a tar archive of
//
//	manifest.json              the Manifest
//	parts/<name>.json          one part: its data keys and values (JSON, values base64)
//	reference-values.yaml      the reference values (optional)
//
// The manifest comes first and lists the SHA-256 of every other entry.

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"
)

// SchemaVersion is the version of the manifest's own format.
const SchemaVersion = 1

const (
	manifestEntry = "manifest.json"
	valuesEntry   = "reference-values.yaml"
	partDir       = "parts/"
	// Bounds of what a reader accepts: a part is at most a few MiB (a Secret
	// holds 1 MiB, a local file 2 MiB, base64 in JSON adds a third).
	maxEntry   = 16 << 20
	maxTotal   = 128 << 20
	maxEntries = 64
)

// Manifest describes a backup.
type Manifest struct {
	Schema int `json:"schema"`
	// K9WVersion is the release that wrote the backup.
	K9WVersion  string    `json:"k9wVersion"`
	Created     time.Time `json:"created"`
	Mode        string    `json:"mode"`
	Namespace   string    `json:"namespace,omitempty"`
	ExternalURL string    `json:"externalURL,omitempty"`
	// Installation is the installation ID of the keys (store.KeyInstallation;
	// "" before k9w recorded one). It is public: it names an installation,
	// Origin proves it.
	Installation string `json:"installation,omitempty"`
	// Origin is a MAC of the manifest keyed from the integrity key of the
	// installation that wrote the backup (origin.go): the preview treats a
	// backup as this installation's only when it verifies with the current
	// keys. "" before k9w signed its backups.
	Origin string `json:"origin,omitempty"`
	// Safety marks a safety backup: the state a restore replaced, as it was
	// (not checked when written). Only such a file may be restored with its
	// content problems (OpenSafety, 'k9w restore --force').
	Safety bool `json:"safety,omitempty"`
	// Conversations says whether the conversations were included.
	Conversations bool         `json:"conversations"`
	Counts        Counts       `json:"counts"`
	Parts         []PartInfo   `json:"parts"`
	Values        *EntryDigest `json:"referenceValues,omitempty"`
}

// Counts are what the backup holds, for the preview.
type Counts struct {
	Users         int `json:"users"`
	Admins        int `json:"admins"`
	Clusters      int `json:"clusters"`
	Conversations int `json:"conversations"`
	AIKeys        int `json:"aiKeys"`
}

// PartInfo is one part in the manifest.
type PartInfo struct {
	Name    string `json:"name"`
	Schema  int    `json:"schema"`
	Entries int    `json:"entries"`
	EntryDigest
}

// EntryDigest is the size and SHA-256 of an archive entry.
type EntryDigest struct {
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

func digest(b []byte) EntryDigest {
	s := sha256.Sum256(b)
	return EntryDigest{Size: int64(len(b)), SHA256: hex.EncodeToString(s[:])}
}

// Bundle is the decrypted content of a backup.
type Bundle struct {
	Manifest Manifest
	// Parts maps a part name to its data.
	Parts map[string]map[string][]byte
	// Values is the reference values, or nil.
	Values []byte
	// FileSHA256 is the SHA-256 of the whole file as read.
	FileSHA256 string
	// Problems are what the content checks found in a safety backup opened
	// with OpenSafety (empty for Open, which refuses such a file).
	Problems []string
	// unchecked: opened with OpenSafety; a restore then re-signs only the
	// user records that verify.
	unchecked bool
}

// writeArchive writes the bundle as a tar archive. The manifest's part list
// and digests are filled in here.
func writeArchive(w io.Writer, b *Bundle) error {
	type entry struct {
		name string
		body []byte
	}
	var entries []entry
	b.Manifest.Parts = nil
	for _, p := range parts() {
		data, ok := b.Parts[p.name]
		if !ok {
			continue
		}
		body, err := json.Marshal(data)
		if err != nil {
			return err
		}
		b.Manifest.Parts = append(b.Manifest.Parts, PartInfo{Name: p.name, Schema: p.schema, Entries: len(data), EntryDigest: digest(body)})
		entries = append(entries, entry{partDir + p.name + ".json", body})
	}
	b.Manifest.Values = nil
	if b.Values != nil {
		d := digest(b.Values)
		b.Manifest.Values = &d
		entries = append(entries, entry{valuesEntry, b.Values})
	}
	b.Manifest.Schema = SchemaVersion
	signOrigin(&b.Manifest, b.Parts[PartKeys])
	mb, err := json.MarshalIndent(b.Manifest, "", "  ")
	if err != nil {
		return err
	}
	entries = append([]entry{{manifestEntry, mb}}, entries...)
	tw := tar.NewWriter(w)
	mod := b.Manifest.Created.UTC().Truncate(time.Second)
	for _, e := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: e.name, Mode: 0o600, Size: int64(len(e.body)), ModTime: mod, Typeflag: tar.TypeReg, Format: tar.FormatPAX}); err != nil {
			return err
		}
		if _, err := tw.Write(e.body); err != nil {
			return err
		}
	}
	return tw.Close()
}

// readArchive reads a tar archive written by writeArchive and checks it
// against its manifest: every entry listed with the right digest, nothing
// else, nothing twice. Then it reads r to its end, so that the envelope
// authenticates every chunk (a cut file fails here).
func readArchive(r io.Reader) (*Bundle, error) {
	tr := tar.NewReader(r)
	b := &Bundle{Parts: map[string]map[string][]byte{}}
	var want map[string]EntryDigest
	seen := map[string]bool{}
	total := 0
	for n := 0; ; n++ {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, wrapRead(err)
		}
		if n >= maxEntries {
			return nil, fmt.Errorf("%w: too many entries", ErrInvalid)
		}
		if h.Typeflag != tar.TypeReg || h.Size < 0 || h.Size > maxEntry {
			return nil, fmt.Errorf("%w: unexpected entry %q", ErrInvalid, h.Name)
		}
		if total += int(h.Size); total > maxTotal {
			return nil, fmt.Errorf("%w: too large", ErrInvalid)
		}
		body, err := io.ReadAll(io.LimitReader(tr, h.Size))
		if err != nil {
			return nil, wrapRead(err)
		}
		if seen[h.Name] {
			return nil, fmt.Errorf("%w: entry %q appears twice", ErrInvalid, h.Name)
		}
		seen[h.Name] = true
		if n == 0 {
			if h.Name != manifestEntry {
				return nil, fmt.Errorf("%w: the manifest is not the first entry", ErrInvalid)
			}
			dec := json.NewDecoder(bytes.NewReader(body))
			if err := dec.Decode(&b.Manifest); err != nil {
				return nil, fmt.Errorf("%w: unreadable manifest: %v", ErrInvalid, err)
			}
			if b.Manifest.Schema > SchemaVersion {
				return nil, fmt.Errorf("%w: the manifest has format %d; this k9w reads up to %d (needs k9w >= %s)", ErrNewer, b.Manifest.Schema, SchemaVersion, b.Manifest.K9WVersion)
			}
			want = map[string]EntryDigest{}
			for _, p := range b.Manifest.Parts {
				name := partDir + p.Name + ".json"
				if _, dup := want[name]; dup {
					return nil, fmt.Errorf("%w: part %q listed twice", ErrInvalid, p.Name)
				}
				want[name] = p.EntryDigest
			}
			if b.Manifest.Values != nil {
				want[valuesEntry] = *b.Manifest.Values
			}
			continue
		}
		d, ok := want[h.Name]
		if !ok {
			return nil, fmt.Errorf("%w: entry %q is not in the manifest", ErrInvalid, h.Name)
		}
		if got := digest(body); got != d {
			return nil, fmt.Errorf("%w: entry %q does not match the SHA-256 of the manifest", ErrInvalid, h.Name)
		}
		if h.Name == valuesEntry {
			b.Values = body
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(h.Name, partDir), ".json")
		var data map[string][]byte
		if err := json.Unmarshal(body, &data); err != nil {
			return nil, fmt.Errorf("%w: part %q is unreadable", ErrInvalid, name)
		}
		if data == nil {
			data = map[string][]byte{}
		}
		b.Parts[name] = data
	}
	if want == nil {
		return nil, fmt.Errorf("%w: no manifest", ErrInvalid)
	}
	for _, name := range slices.Sorted(maps.Keys(want)) {
		if !seen[name] {
			return nil, fmt.Errorf("%w: entry %q of the manifest is missing", ErrInvalid, name)
		}
	}
	// The rest of the body: tar padding, then the end of the envelope.
	if _, err := io.Copy(io.Discard, r); err != nil {
		return nil, wrapRead(err)
	}
	return b, nil
}

// wrapRead keeps the envelope's errors (tampered, truncated) recognisable.
func wrapRead(err error) error {
	if errors.Is(err, ErrTampered) || errors.Is(err, ErrTruncated) {
		return err
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return ErrTruncated
	}
	return fmt.Errorf("%w: %v", ErrInvalid, err)
}

// Errors of the content. Compare with errors.Is.
var (
	ErrInvalid    = errors.New("backup: invalid content")
	ErrNewer      = errors.New("backup: written by a newer k9w")
	ErrIncomplete = errors.New("backup: incomplete")
)
