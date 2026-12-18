package ampull

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"

	"github.com/prometheus/common/model"

	"github.com/QuanBlue/k9w/internal/store"
)

const (
	maxSnapshotBytes = 512 << 10
	maxSnapshotJSON  = 16 << 20
)

func pullKey(cluster string) string { return "cluster." + cluster + ".pullalerts" }

func decodeState(raw []byte) (*state, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	z, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	defer z.Close()
	data, err := io.ReadAll(io.LimitReader(z, maxSnapshotJSON+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxSnapshotJSON {
		return nil, errors.New("pull snapshot is too large")
	}
	st := &state{Items: map[model.Fingerprint]*item{}}
	if err := json.Unmarshal(data, st); err != nil {
		return nil, err
	}
	if st.Items == nil || len(st.Items) > MaxAlerts {
		return nil, errors.New("invalid pull snapshot alerts")
	}
	for _, it := range st.Items {
		if it == nil {
			return nil, errors.New("invalid alert in pull snapshot")
		}
	}
	return st, nil
}

func encodeState(st *state) ([]byte, error) {
	data, err := json.Marshal(st)
	if err != nil {
		return nil, err
	}
	if len(data) > maxSnapshotJSON {
		return nil, errors.New("pull snapshot is too large")
	}
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	if _, err := z.Write(data); err != nil {
		return nil, err
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	if b.Len() > maxSnapshotBytes {
		return nil, fmt.Errorf("pull snapshot exceeds %d compressed bytes", maxSnapshotBytes)
	}
	return b.Bytes(), nil
}

// persist saves a batch only when an alert or pull status changes, or when
// the firing alerts' ends and the last poll times need a refresh. Two
// intervals leave one interval before a firing alert's stored end lapses.
func (p *Puller) persist(ctx context.Context, base store.Snapshot, leading, enabled []string) {
	now := p.now()
	write := make(map[string][]byte)
	for _, id := range leading {
		key := pullKey(id)
		if !slices.Contains(enabled, id) {
			if base.Data[key] != nil {
				write[id] = nil
			}
			continue
		}
		p.mu.Lock()
		st := p.clusters[id]
		if st != nil && (st.dirty || base.Data[key] == nil || now.Sub(st.savedAt) >= 2*p.interval) {
			raw, err := encodeState(st)
			if err != nil {
				p.log.Warn("alerts pull: cannot encode the shared snapshot", "cluster", id, "err", err)
			} else {
				write[id] = raw
			}
		}
		p.mu.Unlock()
	}
	if len(write) == 0 || ctx.Err() != nil {
		return
	}

	snap := base
	for attempt := range store.CASAttempts {
		if attempt > 0 {
			if err := store.CASBackoff(ctx, attempt); err != nil {
				return
			}
			var err error
			snap, err = p.o.Backend.Load(ctx)
			if err != nil {
				p.log.Warn("alerts pull: cannot reload the shared store", "err", err)
				return
			}
		}
		data := maps.Clone(snap.Data)
		if data == nil {
			data = make(map[string][]byte)
		}
		for id, raw := range write {
			key := pullKey(id)
			if !p.leader(id) || (raw != nil) != p.enabled(id) || !bytes.Equal(snap.Data[key], base.Data[key]) {
				delete(write, id)
				p.forget(id)
				continue
			}
			if raw == nil {
				delete(data, key)
			} else if !bytes.Equal(raw, snap.Data[key]) {
				data[key] = raw
			} else {
				delete(write, id)
			}
		}
		if len(write) == 0 {
			return
		}
		err := p.o.Backend.Save(ctx, snap, data)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		if err != nil {
			p.log.Warn("alerts pull: cannot save the shared snapshot", "err", err)
			return
		}
		p.mu.Lock()
		for id := range write {
			if st := p.clusters[id]; st != nil {
				st.savedAt, st.dirty = now, false
			}
		}
		p.mu.Unlock()
		return
	}
	p.log.Warn("alerts pull: cannot save the shared snapshot", "err", store.ErrConflict)
}
