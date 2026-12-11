package audit

import (
	"bytes"
	"encoding/json"
	"sync"
	"time"
)

// RingSize is how many events a cluster pod keeps in memory for the admin
// console.
const RingSize = 5000

// Ring keeps the most recent audit events in memory, oldest overwritten first.
// It is an io.Writer for the Logger (one JSON line per Write, as the file
// gets), so what it holds is exactly what was logged: the same closed set of
// sanitised fields. In a cluster there is no audit file; the full log is the
// pod's stdout, and the Ring serves the admin console. Safe for concurrent use.
type Ring struct {
	since time.Time

	mu   sync.RWMutex
	buf  []Entry
	next int // where the next entry goes
	n    int // entries held
}

// NewRing returns a Ring of the given capacity (RingSize when not positive);
// since is when the process started, reported to the console.
func NewRing(capacity int, since time.Time) *Ring {
	if capacity <= 0 {
		capacity = RingSize
	}
	return &Ring{since: since, buf: make([]Entry, capacity)}
}

// Since is when the Ring started collecting: it holds nothing older.
func (r *Ring) Since() time.Time { return r.since }

// Write implements io.Writer. Lines that do not parse are dropped; Write never
// fails, so it cannot take the audit sink down.
func (r *Ring) Write(p []byte) (int, error) {
	for _, l := range bytes.Split(p, []byte{'\n'}) {
		if l = bytes.TrimSpace(l); len(l) == 0 {
			continue
		}
		var e Entry
		if json.Unmarshal(l, &e) != nil {
			continue
		}
		r.add(e)
	}
	return len(p), nil
}

func (r *Ring) add(e Entry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf[r.next] = e
	r.next = (r.next + 1) % len(r.buf)
	r.n = min(r.n+1, len(r.buf))
}

// Query returns the held events that match q, newest first, and whether more
// match beyond the limit: the same selection as Read.
func (r *Ring) Query(q Query) ([]Entry, bool) {
	limit, needle := q.bounds()
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []Entry
	for i := 1; i <= r.n; i++ {
		e := r.buf[(r.next-i+len(r.buf))%len(r.buf)]
		if q.past(e) {
			return out, false
		}
		created := q.Account != "" && isAccountCreated(e, q.Account)
		if q.match(e, needle) {
			if len(out) == limit {
				return out, true
			}
			out = append(out, e)
		}
		if created {
			return out, false
		}
	}
	return out, false
}
