package secscan

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// Schema is the security check state format used in backups.
const Schema = 1

// FileName is the security check state file in local mode.
const FileName = "security.json"

const (
	documentKey = "security"
	stateBudget = 900 << 10
	maxDecoded  = 48 << 20
	resolvedFor = 7 * 24 * time.Hour
)

var stateAAD = []byte("k9w security check state")

type document struct {
	Version  int                      `json:"v"`
	Clusters map[string]*clusterState `json:"clusters"`
}

type clusterState struct {
	Report            Report     `json:"report"`
	Resolved          []resolved `json:"resolved,omitempty"`
	Lease             *scanLease `json:"lease,omitempty"`
	LastSchedule      time.Time  `json:"lastSchedule,omitzero"`
	LastManual        time.Time  `json:"lastManual,omitzero"`
	CriticalTruncated bool       `json:"criticalTruncated,omitempty"`
	Scanned           bool       `json:"scanned,omitempty"`
}

type resolved struct {
	Finding Finding   `json:"finding"`
	At      time.Time `json:"at"`
}

type scanLease struct {
	ID      string    `json:"id"`
	Expires time.Time `json:"expires"`
}

func sealKey(convKey []byte) []byte {
	m := hmac.New(sha256.New, convKey)
	m.Write([]byte("k9w security check seal"))
	return m.Sum(nil)
}

func decodeState(raw, key []byte) (document, error) {
	d := document{Version: Schema, Clusters: map[string]*clusterState{}}
	if raw == nil {
		return d, nil
	}
	compressed, err := store.Open(key, stateAAD, raw)
	if err != nil {
		return d, err
	}
	r, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return d, err
	}
	defer r.Close()
	plain, err := io.ReadAll(io.LimitReader(r, maxDecoded+1))
	if err != nil {
		return d, err
	}
	if len(plain) > maxDecoded {
		return d, store.ErrCorrupt
	}
	var version struct{ V int }
	if err := json.Unmarshal(plain, &version); err != nil {
		return d, err
	}
	if version.V > Schema {
		return d, store.ErrNewerSchema
	}
	if version.V != Schema {
		return d, store.ErrCorrupt
	}
	if err := json.Unmarshal(plain, &d); err != nil {
		return d, err
	}
	if d.Clusters == nil {
		return d, store.ErrCorrupt
	}
	for _, state := range d.Clusters {
		if state == nil {
			return d, store.ErrCorrupt
		}
	}
	return d, nil
}

// CheckState verifies the security check part with the backup's keys.
func CheckState(data map[string][]byte, convKey []byte) error {
	_, err := decodeState(data[documentKey], sealKey(convKey))
	return err
}

// RestoreState removes in-flight leases from a restored document. A backup
// may have been taken while a scan was running in another installation.
func RestoreState(data map[string][]byte, convKey []byte) error {
	if data[documentKey] == nil {
		return nil
	}
	key := sealKey(convKey)
	d, err := decodeState(data[documentKey], key)
	if err != nil {
		return err
	}
	for _, st := range d.Clusters {
		st.Lease = nil
	}
	raw, err := encodeState(d, key, stateBudget-otherSize(data))
	if err == nil {
		data[documentKey] = raw
	}
	return err
}

func otherSize(data map[string][]byte) int {
	size := len(documentKey)
	for k, v := range data {
		if k != documentKey {
			size += len(k) + len(v)
		}
	}
	return size
}

func encodeState(d document, key []byte, budget int) ([]byte, error) {
	if budget <= 0 {
		return nil, errTooLarge
	}
	for {
		raw, err := compressedState(d)
		if err != nil {
			return nil, err
		}
		// The seal adds a 12-byte nonce and a 16-byte tag.
		if raw != nil && len(raw)+28 < budget {
			return store.Seal(key, stateAAD, raw)
		}
		if !dropFindings(d) && !compactCoverage(d) {
			return nil, errTooLarge
		}
	}
}

func compressedState(d document) ([]byte, error) {
	plain, err := json.Marshal(d)
	if err != nil || len(plain) > maxDecoded {
		return nil, err
	}
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	if _, err := w.Write(plain); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

var errTooLarge = errors.New("security check state exceeds the storage budget")

func storedSeverityRank(severity Severity) int {
	switch severity {
	case Critical:
		return 4
	case High:
		return 3
	case Medium:
		return 2
	case Low:
		return 1
	default:
		return 0
	}
}

func findingsOrder(a, b Finding) int {
	if n := cmp.Compare(storedSeverityRank(b.Severity), storedSeverityRank(a.Severity)); n != 0 {
		return n
	}
	return cmp.Compare(a.ID, b.ID)
}

// dropFindings removes the weakest retained entries across all clusters. The
// batch grows with the number of entries to bound repeated compression work.
func dropFindings(d document) bool {
	type entry struct {
		cluster  string
		finding  Finding
		resolved bool
	}
	var entries []entry
	for cluster, st := range d.Clusters {
		for _, f := range st.Report.Findings {
			entries = append(entries, entry{cluster, f, false})
		}
		for _, r := range st.Resolved {
			entries = append(entries, entry{cluster, r.Finding, true})
		}
	}
	if len(entries) == 0 {
		return false
	}
	slices.SortFunc(entries, func(a, b entry) int {
		if n := cmp.Compare(storedSeverityRank(a.finding.Severity), storedSeverityRank(b.finding.Severity)); n != 0 {
			return n
		}
		if a.resolved != b.resolved {
			if a.resolved {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(a.cluster, b.cluster), cmp.Compare(a.finding.ID, b.finding.ID))
	})
	removed := make(map[entryKey]bool)
	for _, e := range entries[:max(1, len(entries)/16)] {
		removed[entryKey{e.cluster, e.finding.ID, e.resolved}] = true
		st := d.Clusters[e.cluster]
		st.Report.Truncated++
		st.CriticalTruncated = st.CriticalTruncated || e.finding.Severity == Critical
	}
	for cluster, st := range d.Clusters {
		st.Report.Findings = slices.DeleteFunc(st.Report.Findings, func(f Finding) bool {
			return removed[entryKey{cluster, f.ID, false}]
		})
		st.Resolved = slices.DeleteFunc(st.Resolved, func(r resolved) bool {
			return removed[entryKey{cluster, r.Finding.ID, true}]
		})
	}
	return true
}

type entryKey struct {
	cluster, id string
	resolved    bool
}

// compactCoverage keeps a category-wide record of gaps when the details alone
// exceed the budget. The merge has already applied the original scoped gaps.
func compactCoverage(d document) bool {
	changed := false
	for _, st := range d.Clusters {
		counts := map[Category]int{}
		detailed := false
		for _, gap := range st.Report.Gaps {
			counts[gap.Category] += max(gap.Count, 1)
			detailed = detailed || gap.Code != "coverage_truncated"
		}
		if !detailed {
			continue
		}
		changed = true
		st.Report.Gaps = nil
		for _, category := range slices.Sorted(maps.Keys(counts)) {
			st.Report.Gaps = append(st.Report.Gaps, Gap{Category: category, Code: "coverage_truncated",
				Text: "Coverage details exceeded the report size limit.", Count: counts[category]})
		}
	}
	return changed
}
