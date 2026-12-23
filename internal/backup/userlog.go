package backup

// The statistics per user and the event log (docs/plans/user-statistics.md).
// The counters are in every backup. The event log holds questions of the
// users, so it goes with the stored conversations: only when an admin asks for
// them.

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/QuanBlue/k9w/internal/store"
)

const (
	// PartUserStats is the statistics per user (Secret k9w-user-stats).
	PartUserStats = "user-stats"
	// eventsPrefix + 0..7 are the event log shards.
	eventsPrefix = "events-"

	// The formats this build writes and reads.
	userStatsSchema = 1
	eventsSchema    = 1

	// userStatsFile and eventsDir are where local mode keeps them, next to
	// the users file.
	userStatsFile = "user-stats.json"
	eventsDir     = "events"

	maxUserStats = 64 << 20 // unpacked
)

func isEvents(name string) bool {
	return len(name) > len(eventsPrefix) && strings.HasPrefix(name, eventsPrefix)
}

// private reports a part that holds what users wrote to the assistant: it is
// in a backup only with ExportOptions.Conversations.
func private(name string) bool { return isConv(name) || isEvents(name) }

// absent reports that p cannot be kept here: its Secret does not exist, or the
// Role of an older chart does not name it (a new image before the chart's
// upgrade). A backup must work then too.
func absent(p part, err error) bool {
	if p.required {
		return false
	}
	return errors.Is(err, store.ErrNotFound) || (p.name == PartUserStats || isEvents(p.name)) && errors.Is(err, store.ErrForbidden)
}

// keepsEvents reports whether a restore of b leaves the event log as it is: b
// was made without it and brings no other key, so what is stored stays
// readable. With another key it is cleared, as the conversations are.
func keepsEvents(b *Bundle, keys map[string][]byte) bool {
	if b.Manifest.Conversations {
		return false
	}
	k := store.KeyOf(keys, store.DataKeyConv)
	return len(k) > 0 && bytes.Equal(k, store.KeyOf(b.Parts[PartKeys], store.DataKeyConv))
}

const keptEventsNote = "the backup has none: the event log here stays"

// checkUserStats checks the stored counters: JSON, packed in a Secret, of a
// format this build reads.
func checkUserStats(raw []byte) error {
	if len(raw) == 0 {
		return nil
	}
	if bytes.HasPrefix(raw, []byte{0x1f, 0x8b}) {
		zr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return err
		}
		if raw, err = io.ReadAll(io.LimitReader(zr, maxUserStats+1)); err != nil {
			return err
		}
		if len(raw) > maxUserStats {
			return errors.New("too large")
		}
	}
	var d struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		return err
	}
	if d.Version > userStatsSchema {
		return store.ErrNewerSchema
	}
	return nil
}

// checkEvents checks one shard of the event log. The records are sealed with a
// key derived from convKey.
func checkEvents(_ int, data map[string][]byte, convKey []byte) error {
	if len(data) > 0 && len(convKey) == 0 {
		return errors.New("no key to read it with")
	}
	for name, raw := range data {
		if len(raw) == 0 {
			return fmt.Errorf("the value %q is empty", name)
		}
	}
	return nil
}
