package portforward

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// The forwards of every replica, in one store (Secret k9w-portforwards in a
// cluster; docs/decisions/0015-central-state.md). A record never holds the
// token, only its hash. What a replica needs to serve a forward made
// elsewhere is in Sealed, which only the server's keys open and which is bound
// to the record's id and token hash; the other fields are for counting,
// listing and stopping.

const (
	recordsKey     = "forwards"
	recordsVersion = 1

	// recordsFresh is how old the copy of the records may be when a request of
	// a forward held here is checked against it, and recordsGrace how old it
	// may become while the store cannot be read before such requests are
	// refused.
	recordsFresh = 2 * time.Second
	recordsGrace = 10 * time.Second
	// recordsMinGap is the shortest time between two reads: unknown tokens
	// cannot make a replica read the store without end.
	recordsMinGap = 500 * time.Millisecond

	recordsReadTimeout = 3 * time.Second
)

// recordsWriteTimeout bounds one update of the records (a var for tests).
var recordsWriteTimeout = 10 * time.Second

// ErrUnavailable: the shared records of the forwards cannot be read or written.
var ErrUnavailable = errors.New("portforward: the shared list of port forwards cannot be reached")

// Record is what the deployment knows of one forward.
type Record struct {
	ID string `json:"id"`
	// Token is the hex SHA-256 of the token.
	Token      string    `json:"token"`
	User       string    `json:"user"`
	Session    string    `json:"session,omitempty"`
	Target     Target    `json:"target"`
	Created    time.Time `json:"created"`
	Expires    time.Time `json:"expires"`
	LastActive time.Time `json:"lastActive"`
	BytesIn    int64     `json:"bytesIn,omitempty"`
	BytesOut   int64     `json:"bytesOut,omitempty"`
	// Sealed is what Spec.Seal returned.
	Sealed []byte `json:"sealed"`
}

func (r Record) info() Info {
	return Info{ID: r.ID, User: r.User, Target: r.Target, Created: r.Created, LastActive: r.LastActive,
		Expires: r.Expires, BytesIn: r.BytesIn, BytesOut: r.BytesOut}
}

func tokenKey(h [32]byte) string { return hex.EncodeToString(h[:]) }

type recordsDoc struct {
	Version int `json:"version"`
	// Forwards are keyed by Record.Token.
	Forwards map[string]Record `json:"forwards"`
}

// Records are the forwards of every replica, kept in a store. It is safe for
// concurrent use.
type Records struct {
	b   store.Backend
	log *slog.Logger

	mu sync.Mutex
	// m is the last state seen, never changed once set; it was current at at.
	m       map[string]Record
	at      time.Time
	started time.Time // when the latest read began
	reading *recordsRead
}

type recordsRead struct {
	done  chan struct{}
	start time.Time
	err   error
}

// NewRecords keeps the forwards in b.
func NewRecords(b store.Backend, log *slog.Logger) *Records {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Records{b: b, log: log}
}

// since returns the records as of notBefore or later, reading the store when
// the copy is older, and the moment they are of. Callers must not change the map.
func (s *Records) since(ctx context.Context, notBefore time.Time) (map[string]Record, time.Time, error) {
	for {
		s.mu.Lock()
		if !s.at.IsZero() && !s.at.Before(notBefore) {
			defer s.mu.Unlock()
			return s.m, s.at, nil
		}
		read := s.reading
		if read == nil {
			wait := time.Until(s.started.Add(recordsMinGap))
			read = &recordsRead{done: make(chan struct{}), start: time.Now().Add(max(wait, 0))}
			s.reading = read
			go s.read(read, wait)
		}
		s.mu.Unlock()
		select {
		case <-read.done:
		case <-ctx.Done():
			return nil, time.Time{}, ErrUnavailable
		}
		if read.err != nil && !read.start.Before(notBefore) {
			return nil, time.Time{}, fmt.Errorf("%w: %w", ErrUnavailable, read.err)
		}
	}
}

// recent is since(now - recordsFresh), falling back to an older copy while it
// is younger than recordsGrace.
func (s *Records) recent(ctx context.Context) (map[string]Record, time.Time, error) {
	m, at, err := s.since(ctx, time.Now().Add(-recordsFresh))
	if err == nil {
		return m, at, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.at.IsZero() && time.Since(s.at) <= recordsGrace {
		return s.m, s.at, nil
	}
	return nil, time.Time{}, err
}

// read reads the store after wait. Its context is not a request's: others
// wait for the same read.
func (s *Records) read(r *recordsRead, wait time.Duration) {
	if wait > 0 {
		time.Sleep(wait)
	}
	start := time.Now()
	s.mu.Lock()
	s.started = start
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), recordsReadTimeout)
	defer cancel()
	snap, err := s.b.Load(ctx)
	var m map[string]Record
	if err == nil {
		m = s.decode(snap.Data[recordsKey])
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	defer close(r.done)
	s.reading = nil
	r.start = start
	if err != nil {
		r.err = err
		s.log.Warn("port forwards: cannot read the shared list", "err", err)
		return
	}
	s.setLocked(m, start)
}

func (s *Records) setLocked(m map[string]Record, at time.Time) {
	if at.After(s.at) {
		s.m, s.at = m, at
	}
}

// decode reads the stored records. A damaged document is empty: it only ends
// forwards.
func (s *Records) decode(raw []byte) map[string]Record {
	d := recordsDoc{}
	if len(raw) > 0 && (json.Unmarshal(raw, &d) != nil || d.Version != recordsVersion) {
		s.log.Error("port forwards: the shared list is unreadable and starts empty")
		d = recordsDoc{}
	}
	if d.Forwards == nil {
		d.Forwards = map[string]Record{}
	}
	return d.Forwards
}

// update lets edit change the records and writes them, again when another
// replica wrote in between. edit reports whether it changed anything; an error
// of it ends the update.
func (s *Records) update(ctx context.Context, edit func(map[string]Record) (bool, error)) error {
	// A caller that goes away must not leave a change half made.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordsWriteTimeout)
	defer cancel()
	for attempt := range store.CASAttempts {
		if err := store.CASBackoff(ctx, attempt); err != nil {
			return fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		start := time.Now()
		snap, err := s.b.Load(ctx)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		m := s.decode(snap.Data[recordsKey])
		changed, err := edit(m)
		if err != nil {
			return err
		}
		if changed {
			raw, err := json.Marshal(recordsDoc{Version: recordsVersion, Forwards: m})
			if err != nil {
				return err
			}
			data := maps.Clone(snap.Data)
			if data == nil {
				data = map[string][]byte{}
			}
			data[recordsKey] = raw
			err = s.b.Save(ctx, snap, data)
			if errors.Is(err, store.ErrConflict) {
				continue
			}
			if err != nil {
				return fmt.Errorf("%w: %w", ErrUnavailable, err)
			}
		}
		s.mu.Lock()
		s.setLocked(m, start)
		s.mu.Unlock()
		return nil
	}
	return fmt.Errorf("%w: %w", ErrUnavailable, store.ErrConflict)
}

// remove deletes the records that match and returns them. Only the caller that
// removed a record gets it, so that the end of a forward is reported once.
func (s *Records) remove(ctx context.Context, match func(Record) bool) (gone []Record, err error) {
	err = s.update(ctx, func(m map[string]Record) (bool, error) {
		gone = gone[:0]
		for k, r := range m {
			if match(r) {
				gone = append(gone, r)
				delete(m, k)
			}
		}
		return len(gone) > 0, nil
	})
	if err != nil {
		return nil, err
	}
	return gone, nil
}
