package store

import (
	"context"
	"maps"
	"strconv"
	"sync"
)

// Snapshot is one read of a Backend. Data must be treated as read-only.
type Snapshot struct {
	Data    map[string][]byte
	Version string

	// meta is backend-private state needed to write back (Secret metadata).
	meta []byte
}

// Backend is a versioned map of byte values. Save succeeds only if the stored
// version still equals base.Version, otherwise it returns ErrConflict.
type Backend interface {
	Load(ctx context.Context) (Snapshot, error)
	Save(ctx context.Context, base Snapshot, data map[string][]byte) error
}

// MemoryBackend is an in-process Backend for tests.
type MemoryBackend struct {
	mu      sync.Mutex
	data    map[string][]byte
	version int
}

// NewMemoryBackend returns an empty MemoryBackend.
func NewMemoryBackend() *MemoryBackend { return &MemoryBackend{data: map[string][]byte{}} }

// Load implements Backend.
func (m *MemoryBackend) Load(context.Context) (Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return Snapshot{Data: maps.Clone(m.data), Version: strconv.Itoa(m.version)}, nil
}

// Save implements Backend.
func (m *MemoryBackend) Save(_ context.Context, base Snapshot, data map[string][]byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if base.Version != strconv.Itoa(m.version) {
		return ErrConflict
	}
	m.data = maps.Clone(data)
	m.version++
	return nil
}
