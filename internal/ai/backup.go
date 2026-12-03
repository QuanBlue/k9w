package ai

// What a backup (internal/backup) needs to know of the assistant's stores.

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// Versions of the stored formats, as a backup's manifest names them.
const (
	// StoreSchema is the format of the settings store (Secret k9w-ai, ai.json).
	StoreSchema = 1
	// UsageSchema is the format of the usage counters (k9w-ai-usage).
	UsageSchema = usageVersion
	// ConvSchema is the format of a stored conversation (k9w-conv-N).
	ConvSchema = convRecordVersion
)

// StoredSummary describes the settings store of a backup.
type StoredSummary struct {
	// Providers are the providers of the configuration saved on the web, as
	// "id (type)"; none when the file configuration applies.
	Providers []string
	// Keys counts the stored API keys (shared and per person).
	Keys int
}

// CheckStored opens everything sealed in the data of a settings store with
// key (the ai-key of the same keys): a backup whose keys do not open its API
// keys is refused before it replaces anything.
func CheckStored(data map[string][]byte, key []byte) (StoredSummary, error) {
	var sum StoredSummary
	if raw, ok := data[entryConfig]; ok {
		d, err := DecodeDoc(raw)
		if err != nil {
			return sum, fmt.Errorf("the assistant configuration is unreadable: %w", err)
		}
		for _, p := range d.Providers {
			sum.Providers = append(sum.Providers, p.ID+" ("+p.Type+")")
		}
	}
	for _, name := range slices.Sorted(func(yield func(string) bool) {
		for k := range data {
			if !yield(k) {
				return
			}
		}
	}) {
		var aad []byte
		switch {
		case name == entryPromSecret:
			aad = promAAD()
		case strings.HasPrefix(name, entrySharedPfx):
			aad = sharedAAD(strings.TrimPrefix(name, entrySharedPfx))
		case strings.HasPrefix(name, entryUserPfx):
			u, p, ok := parseUserEntry(name)
			if !ok {
				return sum, fmt.Errorf("unexpected entry %q", name)
			}
			aad = userAAD(u, p)
		default:
			continue
		}
		if key == nil {
			return sum, errors.New("the keys have no ai-key, but API keys are stored")
		}
		if _, err := store.Open(key, aad, data[name]); err != nil {
			return sum, fmt.Errorf("the stored secret %q does not open with the ai-key of the same backup", name)
		}
		if name != entryPromSecret {
			sum.Keys++
		}
	}
	return sum, nil
}

// CheckConversations reads the entries of one conversation shard and opens
// their summaries with key (the conv-key of the same keys). It returns how
// many conversations the shard holds. The shard's deletion markers (entry
// "deleted") are part of its data: a restore writes them back as they were,
// with the conversations of the same moment.
func CheckConversations(data map[string][]byte, key []byte) (int, error) {
	n := 0
	for id, raw := range data {
		if id == tombKey {
			var t tombs
			if err := json.Unmarshal(raw, &t); err != nil {
				return n, errors.New("the deletion markers are unreadable")
			}
			for _, at := range t {
				if at < 0 {
					return n, errors.New("a deletion marker has a negative time")
				}
			}
			continue
		}
		if !validConvID(id) {
			return n, fmt.Errorf("unexpected entry %q", id)
		}
		e, ok := parseEntry(raw)
		if !ok {
			return n, fmt.Errorf("conversation %s is unreadable", id)
		}
		if key == nil {
			return n, errors.New("the keys have no conv-key, but conversations are stored")
		}
		if _, err := store.Open(key, convAAD("summary", id, e.meta.Owner, e.meta.Cluster), e.meta.Sum); err != nil {
			return n, fmt.Errorf("conversation %s does not open with the conv-key of the same backup", id)
		}
		n++
	}
	return n, nil
}

// CountConversations counts the entries of a shard that parse, without keys.
func CountConversations(data map[string][]byte) int {
	n := 0
	for id, raw := range data {
		if _, ok := parseEntry(raw); ok && validConvID(id) {
			n++
		}
	}
	return n
}

// CheckUsage reads the usage counters: a newer format is refused.
func CheckUsage(data map[string][]byte) error {
	_, err := decodeUsage(data[usageDataKey])
	if errors.Is(err, errNewerUsage) {
		return fmt.Errorf("%w: the usage counters", store.ErrNewerSchema)
	}
	return err
}

// KeepUsedToday returns the usage counters of a backup being restored with
// what was already counted today kept: a restore must not give today's token
// budgets back, nor end a running cooldown. For every person it takes the
// higher count of today and the later end of a cooldown. Counters that cannot
// be read (a damaged current state) leave the backup's as they are.
func KeepUsedToday(restored, current map[string][]byte, now time.Time) (map[string][]byte, error) {
	cur, err := decodeUsage(current[usageDataKey])
	if err != nil {
		return restored, nil
	}
	d, err := decodeUsage(restored[usageDataKey])
	if err != nil {
		return nil, err
	}
	today := dayKey(now)
	changed := false
	for key, n := range cur.Days[today] {
		if have := d.Days[today][key]; n > have {
			d.addTokens(today, key, n-have)
			changed = true
		}
	}
	for user, end := range cur.Cool {
		if end > now.UnixMilli() && end > d.Cool[user] {
			if d.Cool == nil {
				d.Cool = map[string]int64{}
			}
			d.Cool[user] = end
			changed = true
		}
	}
	if !changed {
		return restored, nil
	}
	raw, err := encodeUsage(d)
	if err != nil {
		return nil, err
	}
	out := maps.Clone(restored)
	if out == nil {
		out = map[string][]byte{}
	}
	out[usageDataKey] = raw
	return out, nil
}
