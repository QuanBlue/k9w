package app

// The access key of the scheduled backups stored from the admin console (local
// mode): a file next to the users file, with the access key id in clear and the
// secret access key sealed with AES-256-GCM (store.Seal) under the assistant's
// key (Keys.AI, the same key and keys file as the assistant's shared API keys),
// bound to the access key id. The secret never leaves the server again: the API
// says whether one is stored, never what it is.

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// backupCredsFile is the stored access key, next to the users file.
const backupCredsFile = "backup-s3-credentials.json"

// Bounds of a stored access key: an AWS key id is 20 characters, a secret 40;
// MinIO, R2 and GCS HMAC keys are of the same order.
const (
	maxAccessKeyID = 128
	maxSecretKey   = 256
)

var accessKeyIDRE = regexp.MustCompile(`^[A-Za-z0-9._+=/-]{3,128}$`)

// validAccessKeyID reports whether id looks like an access key id.
func validAccessKeyID(id string) bool { return accessKeyIDRE.MatchString(id) }

// validSecretKey reports whether s may be a secret access key: printable ASCII
// without spaces, bounded.
func validSecretKey(s string) bool {
	if len(s) < 8 || len(s) > maxSecretKey {
		return false
	}
	for i := range len(s) {
		if s[i] <= ' ' || s[i] >= 0x7f {
			return false
		}
	}
	return true
}

// webCreds is an access key stored from the admin console.
type webCreds struct {
	AccessKeyID string
	Secret      string
	Updated     time.Time
	By          string
}

// String hides the secret.
func (webCreds) String() string { return "webCreds{redacted}" }

// GoString hides the secret from %#v.
func (c webCreds) GoString() string { return c.String() }

type webCredsFile struct {
	Version     int       `json:"version"`
	AccessKeyID string    `json:"accessKeyId"`
	Sealed      string    `json:"secretAccessKey"`
	Updated     time.Time `json:"updated"`
	By          string    `json:"by,omitempty"`
}

// errCredsUnreadable: the file is there but the secret does not open (the
// keys file was replaced, or the file was changed outside k9w).
var errCredsUnreadable = errors.New("the access key stored in the admin console cannot be decrypted (was the keys file replaced?): set it again in Admin > Backup")

// credsStore is the stored access key of one installation.
type credsStore struct {
	path string
	key  []byte
}

func newCredsStore(usersFile string, key []byte) *credsStore {
	if usersFile == "" || len(key) != store.KeySize {
		return nil
	}
	return &credsStore{path: filepath.Join(filepath.Dir(usersFile), backupCredsFile), key: key}
}

func credsAAD(id string) []byte { return []byte("backup-s3\x00secret-access-key\x00" + id) }

// load returns the stored access key, nil when there is none.
func (s *credsStore) load() (*webCreds, error) {
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var f webCredsFile
	if err := json.Unmarshal(b, &f); err != nil || f.Version != 1 || !validAccessKeyID(f.AccessKeyID) {
		return nil, errCredsUnreadable
	}
	sealed, err := base64.StdEncoding.DecodeString(f.Sealed)
	if err != nil {
		return nil, errCredsUnreadable
	}
	pt, err := store.Open(s.key, credsAAD(f.AccessKeyID), sealed)
	if err != nil {
		return nil, errCredsUnreadable
	}
	return &webCreds{AccessKeyID: f.AccessKeyID, Secret: string(pt), Updated: f.Updated, By: f.By}, nil
}

// exists reports whether a file is stored (readable or not).
func (s *credsStore) exists() bool {
	_, err := os.Stat(s.path)
	return err == nil
}

// raw returns the file's bytes (nil when there is none), to put back if a
// later step of a save fails.
func (s *credsStore) raw() ([]byte, error) {
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return b, err
}

// restore puts back what raw returned.
func (s *credsStore) restore(b []byte) error {
	if b == nil {
		return s.remove()
	}
	return writeFileAtomic(s.path, b)
}

// save seals and stores c.
func (s *credsStore) save(c webCreds) error {
	sealed, err := store.Seal(s.key, credsAAD(c.AccessKeyID), []byte(c.Secret))
	if err != nil {
		return fmt.Errorf("sealing the access key: %w", err)
	}
	b, err := json.MarshalIndent(webCredsFile{Version: 1, AccessKeyID: c.AccessKeyID, Sealed: base64.StdEncoding.EncodeToString(sealed), Updated: c.Updated.UTC(), By: c.By}, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(s.path, append(b, '\n'))
}

// remove deletes the stored access key.
func (s *credsStore) remove() error {
	if err := os.Remove(s.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

type atomicTempFile interface {
	Name() string
	Chmod(os.FileMode) error
	Write([]byte) (int, error)
	Sync() error
	Close() error
}

var createCredsTemp = func(dir, pattern string) (atomicTempFile, error) {
	return os.CreateTemp(dir, pattern)
}

// writeFileAtomic writes b to path with mode 0600: a temporary file in the
// same directory, synced, then renamed.
func writeFileAtomic(path string, b []byte) error {
	tmp, err := createCredsTemp(filepath.Dir(path), ".k9w-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(name)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	ok = true
	return nil
}
