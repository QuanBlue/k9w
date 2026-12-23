package backup

// The statistics per user and the event log (docs/plans/user-statistics.md).
// The counters are in every backup. The event log holds questions of the
// users, so it goes with the stored conversations: only when an admin asks for
// them.

import (
	"bytes"
	"errors"
	"strings"

	"github.com/QuanBlue/k9w/internal/events"
	"github.com/QuanBlue/k9w/internal/store"
)

const (
	// PartUserStats is the statistics per user (Secret k9w-user-stats).
	PartUserStats = "user-stats"
	// eventsPrefix + 0..7 are the event log shards.
	eventsPrefix = "events-"

	// eventsDir is where local mode keeps them, next to the users file.
	eventsDir = "events"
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

// keepsUserLog reports whether a restore of b leaves the part name as it is:
// the event log or the statistics per user, when b was made without them (also
// by an older k9w) and is of this installation, so what is stored stays
// readable. With another key they are cleared, as the conversations are.
func keepsUserLog(b *Bundle, keys map[string][]byte, name string) bool {
	if name != PartUserStats && !isEvents(name) {
		return false
	}
	for n := range b.Parts {
		if n == name || isEvents(n) && isEvents(name) {
			return false
		}
	}
	k := store.KeyOf(keys, store.DataKeyConv)
	return len(k) > 0 && bytes.Equal(k, store.KeyOf(b.Parts[PartKeys], store.DataKeyConv))
}

const keptUserLogNote = "the backup has none: what is here stays"

// checkEvents checks one shard of the event log. The records are sealed with a
// key derived from convKey.
func checkEvents(shard int, data map[string][]byte, convKey []byte) error {
	if len(data) > 0 && len(convKey) == 0 {
		return errors.New("no key to read it with")
	}
	return events.CheckShard(shard, data, convKey)
}
