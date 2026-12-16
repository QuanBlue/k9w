package rightsizing

// The stored hours. Like the statistics (internal/stats), several processes
// write the same document, so every write is a compare-and-swap on the version
// of the store. Two replicas that sample the same hour keep one view of it
// (mergeBucket), so nothing is counted twice.

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"

	"github.com/QuanBlue/k9w/internal/store"
)

const (
	dataKey = "rightsizing"
	// DataKey is the key of the right-sizing document in its store.
	DataKey = dataKey
	version = 1
	// Schema is the stored right-sizing format version this build reads and writes.
	Schema = version
	// MaxStored bounds the compressed document in a Secret, well below the
	// 1 MiB an object may have.
	MaxStored = 900 << 10
	// maxDecoded bounds what a stored document may expand to, maxSeries how
	// many containers are kept.
	maxDecoded = 64 << 20
	maxSeries  = 5000
)

// errNewer: a newer version wrote the document; this one leaves it alone.
var errNewer = errors.New("rightsizing: the stored data was written by a newer k9w")

// document is what is stored: per container (Key.String) its hours, each
// [hour, samples, cpu p95, cpu max, memory p95 KiB, memory max KiB, span hours].
type document struct {
	Version int                   `json:"version"`
	Series  map[string][][7]int64 `json:"series"`
}

type data map[string][]Bucket

func decode(raw []byte) (data, error) {
	out := data{}
	if len(raw) == 0 {
		return out, nil
	}
	if len(raw) > 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		zr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		if raw, err = io.ReadAll(io.LimitReader(zr, maxDecoded+1)); err != nil {
			return nil, err
		}
	}
	if len(raw) > maxDecoded {
		return nil, errors.New("rightsizing: the stored data is too large")
	}
	var d document
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, err
	}
	if d.Version > version {
		return nil, errNewer
	}
	if d.Version != version {
		return nil, errors.New("rightsizing: unknown version")
	}
	for k, hours := range d.Series {
		var list []Bucket
		for _, h := range hours {
			b := Bucket{Hour: h[0], N: h[1], CPUP95: h[2], CPUMax: h[3], MemP95: h[4] << 10, MemMax: h[5] << 10}
			if h[6] == coarseHours && b.Hour%coarseHours == 0 {
				b.Span = coarseHours
			}
			list = addBucket(list, b)
		}
		out[k] = list
	}
	return out, nil
}

// Check validates a stored right-sizing map (k9w-rightsizing / rightsizing.json).
func Check(rawMap map[string][]byte) error {
	raw := rawMap[dataKey]
	if len(raw) == 0 {
		return nil
	}
	if _, err := decode(raw); err != nil {
		if errors.Is(err, errNewer) {
			return store.ErrNewerSchema
		}
		return err
	}
	return nil
}

// ForSecret compresses and bounds raw for storage in a Kubernetes Secret.
func ForSecret(raw []byte) ([]byte, error) {
	d, err := decode(raw)
	if err != nil {
		if errors.Is(err, errNewer) {
			return nil, store.ErrNewerSchema
		}
		return nil, err
	}
	return encode(d, MaxStored)
}

// kib rounds up, so a stored peak is never below the observed one.
func kib(b int64) int64 { return (b + 1023) >> 10 }

// encode writes the document; with a limit it is gzip of at most that, the
// oldest hours dropped first and, once only MinHours are left, containers.
func encode(d data, limit int) ([]byte, error) {
	for {
		doc := document{Version: version, Series: make(map[string][][7]int64, len(d))}
		for k, list := range d {
			hours := make([][7]int64, len(list))
			for i, b := range list {
				hours[i] = [7]int64{b.Hour, b.N, b.CPUP95, b.CPUMax, kib(b.MemP95), kib(b.MemMax), b.span()}
			}
			doc.Series[k] = hours
		}
		raw, err := json.Marshal(doc)
		if err != nil || limit <= 0 {
			return raw, err
		}
		var out bytes.Buffer
		zw := gzip.NewWriter(&out)
		_, _ = zw.Write(raw)
		_ = zw.Close()
		if out.Len() <= limit {
			return out.Bytes(), nil
		}
		if !shrink(d) {
			return nil, fmt.Errorf("rightsizing: the data does not fit in %d bytes", limit)
		}
	}
}

// shrink drops the oldest hours of the document while more than MinHours (and
// one for the hour in progress) are kept, else the quarter of the containers
// with the least data. It reports whether anything was dropped.
func shrink(d data) bool {
	hours := map[int64]bool{}
	for _, list := range d {
		for _, b := range list {
			hours[b.Hour] = true
		}
	}
	if len(hours) > MinHours+1 {
		oldest := slices.Sorted(maps.Keys(hours))
		prune(d, oldest[max(1, min(len(oldest)/10, len(oldest)-MinHours-1))])
		return true
	}
	if len(d) == 0 {
		return false
	}
	dropSeries(d, max(1, len(d)/4))
	return true
}

func dropSeries(d data, n int) {
	keys := slices.SortedFunc(maps.Keys(d), func(a, b string) int {
		return cmp.Or(cmp.Compare(len(d[a]), len(d[b])), cmp.Compare(a, b))
	})
	for _, k := range keys[:min(n, len(keys))] {
		delete(d, k)
	}
}

// prune drops the hours before from, and containers left with none.
func prune(d data, from int64) {
	for k, list := range d {
		i := 0
		for i < len(list) && list[i].end() <= from {
			i++
		}
		if i == len(list) {
			delete(d, k)
		} else {
			d[k] = list[i:]
		}
	}
}

func load(ctx context.Context, b store.Backend) (data, error) {
	snap, err := b.Load(ctx)
	if err != nil {
		return nil, err
	}
	return decode(snap.Data[dataKey])
}

// save merges add into the stored document, folds the hours before hot into
// coarse buckets and drops what is older than from.
func save(ctx context.Context, b store.Backend, add data, from, hot int64, limit int) (data, error) {
	for attempt := range store.CASAttempts {
		if err := store.CASBackoff(ctx, attempt); err != nil {
			return nil, err
		}
		snap, err := b.Load(ctx)
		if err != nil {
			return nil, err
		}
		d, err := decode(snap.Data[dataKey])
		if errors.Is(err, errNewer) {
			return nil, err
		}
		if err != nil {
			d = data{} // unreadable: the samples are replaced, nothing else is lost
		}
		for k, list := range add {
			for _, bk := range list {
				d[k] = addBucket(d[k], bk)
			}
		}
		for k, list := range d {
			d[k] = compact(list, hot)
		}
		prune(d, from)
		if len(d) > maxSeries {
			dropSeries(d, len(d)-maxSeries)
		}
		raw, err := encode(d, limit)
		if err != nil {
			return nil, err
		}
		next := maps.Clone(snap.Data)
		if next == nil {
			next = map[string][]byte{}
		}
		next[dataKey] = raw
		err = b.Save(ctx, snap, next)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return d, nil
	}
	return nil, store.ErrConflict
}
