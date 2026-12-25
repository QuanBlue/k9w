package audit

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// ReadLevel says which reads that worked are recorded (--audit-reads). A read
// that was refused is recorded at every level.
type ReadLevel string

// The levels: nothing, the reads of one object, and also every list and
// overview that is opened.
const (
	ReadsOff     ReadLevel = "off"
	ReadsObjects ReadLevel = "objects"
	ReadsAll     ReadLevel = "all"
)

// ParseReadLevel is the level of a setting; empty means off.
func ParseReadLevel(s string) (ReadLevel, error) {
	switch l := ReadLevel(s); l {
	case "":
		return ReadsOff, nil
	case ReadsOff, ReadsObjects, ReadsAll:
		return l, nil
	}
	return ReadsOff, fmt.Errorf("%q: want off, objects or all", s)
}

// objectViews are the views of one object. Every other view is a list or an
// overview.
var objectViews = map[string]bool{
	"yaml": true, "describe": true, "history": true, "rollout": true, "logs": true,
	"helm_history": true, "helm_manifest": true, "helm_notes": true, "helm_release": true,
}

const (
	// readEvery is how often the same read of the same user is recorded.
	readEvery = time.Minute
	// maxReadKeys bounds the reads remembered for that.
	maxReadKeys = 4096
)

// ReadEvent is one read of cluster data. It names what was looked at, never what was
// in it, nor a selector or filter.
type ReadEvent struct {
	User, Cluster string // Cluster is the public id ("default" for the primary one)
	Event         Event  // SourceIP, Resource, Namespace, Name and Outcome
	View          string // "yaml", "describe", "list", ...
	Via           string // "ai", "telegram", ...; empty for the web page
	// Background: the page says it asked on its own. The page is the user's, so
	// this is a note and never a reason to leave the read out.
	Background bool
}

// Reads writes reads as object_read lines. A nil *Reads drops them.
type Reads struct {
	to    Auditor
	level ReadLevel
	now   func() time.Time

	mu   sync.Mutex
	seen map[string]time.Time
}

// NewReads returns a recorder that writes to to. It must not be the auditor the
// statistics listen to: a read is not an action, nor a refused one an attack.
func NewReads(to Auditor, level ReadLevel, now func() time.Time) *Reads {
	return &Reads{to: to, level: level, now: now, seen: map[string]time.Time{}}
}

// Level is what is recorded.
func (r *Reads) Level() ReadLevel {
	if r == nil {
		return ReadsOff
	}
	return r.level
}

// Record writes one line for the read, unless the level leaves it out or the
// same one was written within the last minute.
func (r *Reads) Record(v ReadEvent) {
	if r == nil {
		return
	}
	if v.Event.Outcome != Denied {
		if r.level != ReadsAll && (r.level != ReadsObjects || !objectViews[v.View]) {
			return
		}
	}
	e := v.Event
	e.Action, e.User = ObjectRead, v.User
	e.Detail = "cluster=" + v.Cluster + " view=" + v.View
	if v.Via != "" {
		e.Detail += " via=" + v.Via
	}
	if v.Background {
		e.Detail += " background=true"
	}
	now := r.now()
	if r.repeated(strings.Join([]string{e.User, e.SourceIP.String(), e.Resource, e.Namespace, e.Name, e.Outcome.String(), e.Detail}, "\x00"), now) {
		return
	}
	if e.Time.IsZero() {
		e.Time = now
	}
	r.to.Record(e)
}

func (r *Reads) repeated(key string, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if t, ok := r.seen[key]; ok && now.Sub(t) < readEvery {
		return true
	}
	if len(r.seen) >= maxReadKeys {
		for k, t := range r.seen {
			if now.Sub(t) >= readEvery {
				delete(r.seen, k)
			}
		}
		if len(r.seen) >= maxReadKeys {
			// Too many distinct reads to remember: record them all.
			return false
		}
	}
	r.seen[key] = now
	return false
}
