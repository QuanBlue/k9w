package audit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

// statFile stats an open file; tests replace it to make Stat fail.
var statFile = (*os.File).Stat

// MaxFileSize is the size at which File rotates.
const MaxFileSize = 10 << 20

// File is an append-only audit file that rotates by size: once it holds
// MaxFileSize bytes it is renamed to path+".1" (replacing an older one) and a
// new file starts. It is safe for concurrent use.
type File struct {
	path string
	max  int64

	mu   sync.Mutex
	f    *os.File
	size int64
}

// OpenFile opens (creating, mode 0600) the audit file at path for appending.
func OpenFile(path string) (*File, error) { return openFile(path, MaxFileSize) }

func openFile(path string, max int64) (*File, error) {
	w := &File{path: path, max: max}
	if err := w.open(); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *File) open() error {
	f, err := os.OpenFile(w.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	st, err := statFile(f)
	if err != nil {
		_ = f.Close()
		return err
	}
	w.f, w.size = f, st.Size()
	return nil
}

// Path returns the path of the current file.
func (w *File) Path() string { return w.path }

// Write appends p, rotating first if the file is full. A line is never split
// across files when each Write is one line, as the Logger does.
func (w *File) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return 0, errors.New("audit: file closed")
	}
	if w.size >= w.max {
		if err := w.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := w.f.Write(p)
	w.size += int64(n)
	return n, err
}

func (w *File) rotate() error {
	_ = w.f.Close()
	w.f = nil
	if err := os.Rename(w.path, w.path+".1"); err != nil {
		// Keep appending to the old file rather than lose events.
		if oerr := w.open(); oerr != nil {
			return oerr
		}
		return err
	}
	return w.open()
}

// Close closes the file.
func (w *File) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	return err
}

// Entry is one logged event as the API returns it.
type Entry struct {
	Time      string `json:"time"`
	User      string `json:"user"`
	SourceIP  string `json:"sourceIP"`
	Action    string `json:"action"`
	Resource  string `json:"resource"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Outcome   string `json:"outcome"`
	Detail    string `json:"detail,omitempty"`
}

// Query selects events for Read.
type Query struct {
	Limit                 int       // events to return; 0 means 200, at most 1000
	Before                time.Time // only events strictly older; zero means no bound
	User, Action, Outcome string    // exact matches; empty means any
	IP                    string    // exact source address; empty means any
	Q                     string    // case-insensitive substring of user, action, resource, namespace, name, sourceIP or detail
	// Account selects events performed by that account (User == Account) or
	// targeting it (Resource == "users" && Name == Account). Events older than
	// the latest successful user_add for Account are hidden, across pages.
	Account string
	// NotBefore, when set, hides what happened before it. Reading stops a
	// little further back (notBeforeSlack): lines are only nearly in order.
	NotBefore time.Time
	// Clusters, when not nil, keeps the events of these clusters only
	// (EntryCluster); an event that names no cluster is left out.
	Clusters []string
}

// notBeforeSlack is how far out of order two events may have been written.
const notBeforeSlack = time.Minute

// past reports whether e, and so everything older, lies before q.NotBefore.
func (q Query) past(e Entry) bool {
	if q.NotBefore.IsZero() {
		return false
	}
	t, err := time.Parse(time.RFC3339Nano, e.Time)
	return err == nil && t.Before(q.NotBefore.Add(-notBeforeSlack))
}

func isAccountCreated(e Entry, account string) bool {
	return e.Action == UserAdd.String() && e.Resource == "users" && e.Name == account && e.Outcome == Success.String()
}

// EntryCluster is the cluster an event is about: the "cluster=<id>" note of an
// action on a cluster, or the cluster of a change in Admin > Clusters
// (Resource "clusters", Name the id); "" for an event of k9w itself (accounts,
// settings, sign-ins, the assistant's turns).
func EntryCluster(e Entry) string {
	for _, f := range strings.Fields(e.Detail) {
		if id, ok := strings.CutPrefix(f, "cluster="); ok && id != "" {
			return id
		}
	}
	if e.Resource == "clusters" {
		return e.Name
	}
	return ""
}

// Read returns the events of the audit file at path and its rotated
// predecessor path+".1", newest first, and whether more match beyond Limit.
// Missing files read as empty; lines that do not parse are skipped.
func Read(path string, q Query) ([]Entry, bool, error) {
	limit, needle := q.bounds()

	var out []Entry
	more := false
	stopped := false
	// Newest file first; within a file, newest line first. A file is read
	// from its end and the read stops at the limit (or at the latest
	// successful user_add when filtering by Account).
	for _, p := range []string{path, path + ".1"} {
		err := eachLineNewestFirst(p, func(line []byte) bool {
			var e Entry
			if json.Unmarshal(line, &e) != nil {
				return true
			}
			if q.past(e) {
				stopped = true
				return false
			}
			created := q.Account != "" && isAccountCreated(e, q.Account)
			if q.match(e, needle) {
				if len(out) == limit {
					more = true
					return false
				}
				out = append(out, e)
			}
			if created {
				stopped = true
				return false
			}
			return true
		})
		if err != nil {
			return nil, false, err
		}
		if more || stopped {
			return out, more, nil
		}
	}
	return out, more, nil
}

// Bounds of what Read takes from a file: k9w writes lines of about 1 KiB, so
// a longer line is not ours and is skipped, and nothing beyond a few rotation
// sizes is scanned for one request, whatever the file has grown to.
const (
	maxLineLen  = 16 << 10
	maxScanSize = 4 * MaxFileSize
)

// eachLineNewestFirst calls fn with each complete (newline-terminated) line of
// the file, last line first, until fn returns false. Lines longer than
// maxLineLen and blank lines are skipped. A missing file has no lines. Memory
// is bounded by one chunk and one line, not by the size of the file.
func eachLineNewestFirst(path string, fn func([]byte) bool) error {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := statFile(f)
	if err != nil {
		return err
	}
	pos := st.Size()
	stop := max(0, pos-maxScanSize)
	buf := make([]byte, 64<<10)
	var cur []byte      // the end of the line being assembled (its front is earlier)
	terminated := false // a newline has been seen: what follows it was the unfinished last line
	overflow := false   // the line being assembled is too long
	emit := func(line []byte) bool {
		if overflow {
			overflow = false
			return true
		}
		if line = bytes.TrimSpace(line); len(line) == 0 {
			return true
		}
		return fn(line)
	}
	for pos > stop {
		n := int(min(int64(len(buf)), pos-stop))
		pos -= int64(n)
		if _, err := f.ReadAt(buf[:n], pos); err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("audit: reading %s: %w", path, err)
		}
		chunk := buf[:n]
		end := n
		for {
			i := bytes.LastIndexByte(chunk[:end], '\n')
			if i < 0 {
				if terminated && !overflow {
					cur = append(slices.Clone(chunk[:end]), cur...)
					if len(cur) > maxLineLen {
						overflow, cur = true, nil
					}
				}
				break
			}
			if !terminated {
				terminated, cur = true, nil
			} else {
				var line []byte
				if !overflow {
					line = append(slices.Clone(chunk[i+1:end]), cur...)
					if len(line) > maxLineLen {
						overflow = true
					}
				}
				cur = nil
				if !emit(line) {
					return nil
				}
			}
			end = i
		}
	}
	// The front of the first line of the file (or of what was scanned).
	if pos == 0 && terminated && !overflow && len(cur) > 0 && len(cur) <= maxLineLen {
		emit(cur)
	}
	return nil
}

// bounds returns the page size (default 200, at most 1000) and the lower-case
// search text of the query.
func (q Query) bounds() (limit int, needle string) {
	limit = q.Limit
	if limit <= 0 {
		limit = 200
	}
	return min(limit, 1000), strings.ToLower(q.Q)
}

func (q Query) match(e Entry, needle string) bool {
	if q.Account != "" && e.User != q.Account && !(e.Resource == "users" && e.Name == q.Account) {
		return false
	}
	if q.User != "" && e.User != q.User || q.Action != "" && e.Action != q.Action || q.Outcome != "" && e.Outcome != q.Outcome || q.IP != "" && e.SourceIP != q.IP {
		return false
	}
	if q.Clusters != nil {
		if c := EntryCluster(e); c == "" || !slices.Contains(q.Clusters, c) {
			return false
		}
	}
	if !q.Before.IsZero() || !q.NotBefore.IsZero() {
		t, err := time.Parse(time.RFC3339Nano, e.Time)
		if err != nil || !q.Before.IsZero() && !t.Before(q.Before) || t.Before(q.NotBefore) {
			return false
		}
	}
	if needle != "" {
		for _, s := range []string{e.User, e.Action, e.Resource, e.Namespace, e.Name, e.SourceIP, e.Detail} {
			if strings.Contains(strings.ToLower(s), needle) {
				return true
			}
		}
		return false
	}
	return true
}
