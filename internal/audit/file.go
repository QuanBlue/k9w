package audit

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"sync"
	"time"
)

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
	st, err := f.Stat()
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
	Q                     string    // case-insensitive substring of user, action, resource, namespace, name, sourceIP or detail
}

// Read returns the events of the audit file at path and its rotated
// predecessor path+".1", newest first, and whether more match beyond Limit.
// Missing files read as empty; lines that do not parse are skipped.
func Read(path string, q Query) ([]Entry, bool, error) {
	limit, needle := q.bounds()

	var out []Entry
	more := false
	// Newest file first; within a file, newest line first.
	for _, p := range []string{path, path + ".1"} {
		lines, err := readLines(p)
		if err != nil {
			return nil, false, err
		}
		for i := len(lines) - 1; i >= 0; i-- {
			var e Entry
			if json.Unmarshal(lines[i], &e) != nil {
				continue
			}
			if !q.match(e, needle) {
				continue
			}
			if len(out) == limit {
				return out, true, nil
			}
			out = append(out, e)
		}
	}
	return out, more, nil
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
	if q.User != "" && e.User != q.User || q.Action != "" && e.Action != q.Action || q.Outcome != "" && e.Outcome != q.Outcome {
		return false
	}
	if !q.Before.IsZero() {
		t, err := time.Parse(time.RFC3339Nano, e.Time)
		if err != nil || !t.Before(q.Before) {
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

// readLines returns the complete lines of the file; a missing file has none.
func readLines(path string) ([][]byte, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var lines [][]byte
	r := bufio.NewReaderSize(f, 64<<10)
	for {
		b, err := r.ReadBytes('\n')
		if len(b) > 0 && b[len(b)-1] == '\n' {
			if b = bytes.TrimSpace(b); len(b) > 0 {
				lines = append(lines, b)
			}
		}
		if err == io.EOF {
			return lines, nil
		}
		if err != nil {
			return nil, fmt.Errorf("audit: reading %s: %w", path, err)
		}
	}
}
