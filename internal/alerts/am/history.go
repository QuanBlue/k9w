package am

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"slices"
	"time"
)

// The history of a cluster (ADR 0029 item 10): what happened to each alert,
// kept apart from the engine state, 7 days and at most 2000 records,
// compressed like the external alerts.

const (
	HistoryKeep = 7 * 24 * time.Hour
	MaxHistory  = 2000
	// maxHistoryBytes bounds the compressed value.
	maxHistoryBytes = 256 << 10
)

// The events of the history.
const (
	EventFired     = "fired"
	EventResolved  = "resolved"
	EventSilenced  = "silenced"
	EventInhibited = "inhibited"
	EventSent      = "sent"
	EventFailed    = "failed"
)

// Record is one event of one alert.
type Record struct {
	At          time.Time         `json:"at"`
	Sequence    uint64            `json:"sequence,omitempty"`
	Fingerprint string            `json:"fingerprint"`
	Alertname   string            `json:"alertname,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	Event       string            `json:"event"`
	SilencedBy  []string          `json:"silencedBy,omitempty"`
	InhibitedBy []string          `json:"inhibitedBy,omitempty"`
	Receiver    string            `json:"receiver,omitempty"`
	Channel     string            `json:"channel,omitempty"`
	Error       string            `json:"error,omitempty"`
}

// DecodeHistory reads a stored history (nil: empty).
func DecodeHistory(raw []byte) ([]Record, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	b, err := io.ReadAll(io.LimitReader(zr, 16<<20))
	if err != nil {
		return nil, err
	}
	var out []Record
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	// Older snapshots have no sequence. Preserve their stored order and
	// assign the same numbers when the next append writes them back.
	for i := range out {
		if out[i].Sequence == 0 {
			out[i].Sequence = uint64(i) + 1
		}
	}
	return out, nil
}

// AppendHistory adds records to a stored history at now, drops what is
// older than HistoryKeep, then the oldest beyond MaxHistory and beyond the
// stored size, and returns the value to store.
func AppendHistory(raw []byte, add []Record, now time.Time) ([]byte, error) {
	old, err := DecodeHistory(raw)
	if err != nil {
		old = nil // an unreadable history starts again
	}
	var seq uint64
	for _, r := range old {
		seq = max(seq, r.Sequence)
	}
	all := old
	for _, r := range add {
		seq++
		r.Sequence = seq
		all = append(all, r)
	}
	all = slices.DeleteFunc(all, func(r Record) bool { return now.Sub(r.At) > HistoryKeep })
	slices.SortStableFunc(all, func(a, b Record) int { return a.At.Compare(b.At) })
	if n := len(all) - MaxHistory; n > 0 {
		all = all[n:]
	}
	for {
		out, err := encodeHistory(all)
		if err != nil || len(out) <= maxHistoryBytes || len(all) == 0 {
			return out, err
		}
		all = all[len(all)/4+1:]
	}
}

func encodeHistory(rs []Record) ([]byte, error) {
	b, err := json.Marshal(rs)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	zw := gzip.NewWriter(&out)
	if _, err := zw.Write(b); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
