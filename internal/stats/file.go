package stats

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"github.com/QuanBlue/k9w/internal/store"
)

// fileBackend keeps the document of local mode in stats.json, as plain JSON.
// Its version is the hash of the content.
type fileBackend struct{ path string }

func newFileBackend(dir string) *fileBackend { return &fileBackend{filepath.Join(dir, FileName)} }

// fileWrites makes compare and write one step for the collectors of a process:
// during a restart of the settings two of them share the file.
var fileWrites sync.Mutex

func (f *fileBackend) read() (raw []byte, version string, err error) {
	raw, err = os.ReadFile(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:]), nil
}

// Load implements store.Backend.
func (f *fileBackend) Load(context.Context) (store.Snapshot, error) {
	raw, v, err := f.read()
	if err != nil {
		return store.Snapshot{}, err
	}
	data := map[string][]byte{}
	if raw != nil {
		data[dataKey] = raw
	}
	return store.Snapshot{Data: data, Version: v}, nil
}

// Save implements store.Backend.
func (f *fileBackend) Save(_ context.Context, base store.Snapshot, data map[string][]byte) error {
	fileWrites.Lock()
	defer fileWrites.Unlock()
	_, v, err := f.read()
	if err != nil {
		return err
	}
	if v != base.Version {
		return store.ErrConflict
	}
	return writeAtomic(f.path, data[dataKey])
}

func writeAtomic(path string, b []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".stats-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, err = tmp.Write(b)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(name, 0o600)
	}
	if err == nil {
		err = os.Rename(name, path)
	}
	if err != nil {
		_ = os.Remove(name)
	}
	return err
}
