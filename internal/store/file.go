package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// maxFileBytes matches the 1 MiB Kubernetes Secret limit, with headroom for
// the base64 encoding used in the file.
const maxFileBytes = 2 << 20

// FileBackend stores a Backend blob in a JSON file, for local development.
//
// The file is written with mode 0600 through a temporary file and rename, so
// readers see either the old or the new content. Writers take an exclusive
// lock on "<path>.lock" and compare the version counter in the file, so a
// running server and the CLI cannot lose each other's updates. A file that is
// readable or writable by group or others is refused.
type FileBackend struct {
	path string
}

// NewFileBackend returns a backend for path. The file is created on the first
// write; its directory must exist.
func NewFileBackend(path string) *FileBackend { return &FileBackend{path: path} }

// DefaultKeysFile returns the keys file that goes with a users file:
// "users.json" -> "users.keys.json".
func DefaultKeysFile(usersFile string) string {
	return strings.TrimSuffix(usersFile, ".json") + ".keys.json"
}

// DefaultAIFile returns the assistant store that goes with a users file:
// "ai.json" in the same directory.
func DefaultAIFile(usersFile string) string {
	return filepath.Join(filepath.Dir(usersFile), "ai.json")
}

// DefaultAIUsageFile returns the store of the assistant's usage counters that
// goes with a users file: "ai-usage.json" in the same directory.
func DefaultAIUsageFile(usersFile string) string {
	return filepath.Join(filepath.Dir(usersFile), "ai-usage.json")
}

// DefaultLoginsFile returns the store of the sign-in limits that goes with a
// users file: "logins.json" in the same directory.
func DefaultLoginsFile(usersFile string) string {
	return filepath.Join(filepath.Dir(usersFile), "logins.json")
}

// DefaultClustersFile returns the clusters store that goes with a users file:
// "clusters.json" in the same directory.
func DefaultClustersFile(usersFile string) string {
	return filepath.Join(filepath.Dir(usersFile), "clusters.json")
}

// DefaultPrefsFile returns the store of the accounts' UI preferences that
// goes with a users file: "prefs.json" in the same directory.
func DefaultPrefsFile(usersFile string) string {
	return filepath.Join(filepath.Dir(usersFile), "prefs.json")
}

// DefaultAlertsFile returns the store of the Telegram alerts that goes with a
// users file: "alerts.json" in the same directory.
func DefaultAlertsFile(usersFile string) string {
	return filepath.Join(filepath.Dir(usersFile), "alerts.json")
}

// DefaultAlertmanagerFile returns the store of the alerts receiver that goes
// with a users file: "alertmanager.json" in the same directory.
func DefaultAlertmanagerFile(usersFile string) string {
	return filepath.Join(filepath.Dir(usersFile), "alertmanager.json")
}

type fileFormat struct {
	Version uint64            `json:"version"`
	Data    map[string][]byte `json:"data"`
}

// Hooks for tests: none of these fails on a file that was just opened or on
// the data the code passes.
var (
	statOpenFile      = func(fh *os.File) (fs.FileInfo, error) { return fh.Stat() }
	readAll           = io.ReadAll
	jsonMarshalIndent = json.MarshalIndent
	createTemp        = func(dir, pattern string) (tempFile, error) { return os.CreateTemp(dir, pattern) }
)

// tempFile is the part of *os.File that writeFileAtomic uses.
type tempFile interface {
	Name() string
	Chmod(os.FileMode) error
	Write([]byte) (int, error)
	Sync() error
	Close() error
}

func (f *FileBackend) read() (fileFormat, error) {
	fh, err := os.Open(f.path)
	if errors.Is(err, fs.ErrNotExist) {
		return fileFormat{Data: map[string][]byte{}}, nil
	}
	if err != nil {
		return fileFormat{}, err
	}
	defer fh.Close()
	st, err := statOpenFile(fh)
	if err != nil {
		return fileFormat{}, err
	}
	if !st.Mode().IsRegular() {
		return fileFormat{}, fmt.Errorf("store: %s is not a regular file", f.path)
	}
	if st.Mode().Perm()&0o077 != 0 {
		return fileFormat{}, fmt.Errorf("store: %s has mode %04o; it holds credentials and must not be accessible to group or others (chmod 600)", f.path, st.Mode().Perm())
	}
	b, err := readAll(io.LimitReader(fh, maxFileBytes+1))
	if err != nil {
		return fileFormat{}, err
	}
	if len(b) > maxFileBytes {
		return fileFormat{}, fmt.Errorf("store: %s is larger than %d bytes", f.path, maxFileBytes)
	}
	var ff fileFormat
	if err := json.Unmarshal(b, &ff); err != nil {
		return fileFormat{}, fmt.Errorf("%w: %s: %v", ErrCorrupt, f.path, err)
	}
	if ff.Data == nil {
		ff.Data = map[string][]byte{}
	}
	return ff, nil
}

// Load implements Backend.
func (f *FileBackend) Load(context.Context) (Snapshot, error) {
	ff, err := f.read()
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{Data: ff.Data, Version: strconv.FormatUint(ff.Version, 10)}, nil
}

// Save implements Backend.
func (f *FileBackend) Save(_ context.Context, base Snapshot, data map[string][]byte) error {
	unlock, err := lockFile(f.path + ".lock")
	if err != nil {
		return err
	}
	defer unlock()

	cur, err := f.read()
	if err != nil {
		return err
	}
	if strconv.FormatUint(cur.Version, 10) != base.Version {
		return ErrConflict
	}
	if data == nil {
		data = map[string][]byte{}
	}
	b, err := jsonMarshalIndent(fileFormat{Version: cur.Version + 1, Data: data}, "", "  ")
	if err != nil {
		return err
	}
	if len(b) > maxFileBytes {
		return fmt.Errorf("store: %s would exceed %d bytes", f.path, maxFileBytes)
	}
	return writeFileAtomic(f.path, append(b, '\n'))
}

// writeFileAtomic writes b to a 0600 temporary file in the same directory,
// syncs it and renames it over path.
func writeFileAtomic(path string, b []byte) (err error) {
	dir := filepath.Dir(path)
	tmp, err := createTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}()
	// CreateTemp uses 0600 already; Chmod makes it explicit and independent
	// of the umask.
	if err = tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err = tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	if d, derr := os.Open(dir); derr == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}
