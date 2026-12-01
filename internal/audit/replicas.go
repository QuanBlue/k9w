package audit

import (
	"cmp"
	"encoding/json"
	"errors"
	"io/fs"
	"iter"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Several replicas write to one directory: each its own file, named after the
// replica, which rotates like any other (File). Two processes never share a
// file, so no line is lost or interleaved whatever the volume does.

const (
	// MaxReadFiles is how many writers' files one read merges, the most
	// recently written first.
	MaxReadFiles = 32
	// KeepReplicaFiles is how many files of other replicas PruneReplicas
	// keeps: pod names change with every rollout.
	KeepReplicaFiles = 30
	// pruneAge protects files written recently, whatever their number.
	pruneAge = 24 * time.Hour
)

// ReplicaPath is the file of one replica: base with the replica's name before
// the extension, audit.jsonl becoming audit-<name>.jsonl.
func ReplicaPath(base, name string) string {
	ext := filepath.Ext(base)
	return strings.TrimSuffix(base, ext) + "-" + name + ext
}

type writerFile struct {
	path    string
	written time.Time
}

// replicaFiles lists base, if it or its rotation exists, and the files of
// replicas next to it, the most recently written first.
func replicaFiles(base string) ([]writerFile, error) {
	dir, name := filepath.Split(base)
	if dir == "" {
		dir = "."
	}
	list, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	ext := filepath.Ext(name)
	prefix := strings.TrimSuffix(name, ext) + "-"
	found := map[string]time.Time{}
	for _, f := range list {
		n := strings.TrimSuffix(f.Name(), ".1")
		if n != name {
			replica, ok := strings.CutPrefix(n, prefix)
			if ok {
				replica, ok = strings.CutSuffix(replica, ext)
			}
			if !ok || replica == "" || strings.ContainsFunc(replica, func(r rune) bool {
				return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '.')
			}) {
				continue
			}
		}
		info, err := f.Info()
		if errors.Is(err, fs.ErrNotExist) {
			continue // rotated or pruned just now
		}
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		p := filepath.Join(dir, n)
		if t, ok := found[p]; !ok || info.ModTime().After(t) {
			found[p] = info.ModTime()
		}
	}
	out := make([]writerFile, 0, len(found))
	for p, t := range found {
		out = append(out, writerFile{p, t})
	}
	slices.SortFunc(out, func(a, b writerFile) int {
		return cmp.Or(b.written.Compare(a.written), cmp.Compare(a.path, b.path))
	})
	return out, nil
}

type timedEntry struct {
	e Entry
	t time.Time
}

// matching yields the events of one writer's file and its rotation that match,
// newest first. A read error ends the sequence and is stored in failed.
func matching(path string, q Query, needle string, failed *error) iter.Seq[timedEntry] {
	return func(yield func(timedEntry) bool) {
		for _, p := range []string{path, path + ".1"} {
			stopped := false
			err := eachLineNewestFirst(p, func(line []byte) bool {
				var e Entry
				if json.Unmarshal(line, &e) != nil || !q.match(e, needle) {
					return true
				}
				t, _ := time.Parse(time.RFC3339Nano, e.Time)
				stopped = !yield(timedEntry{e, t})
				return !stopped
			})
			if err != nil {
				*failed = err
				return
			}
			if stopped {
				return
			}
		}
	}
}

// ReadReplicas is Read over the file at base and the files of replicas next to
// it, merged by time. files is how many writers' files were read. A file that
// cannot be read is left out; the error is for when none can.
func ReadReplicas(base string, q Query) (events []Entry, more bool, files int, err error) {
	list, err := replicaFiles(base)
	if err != nil {
		return nil, false, 0, err
	}
	if len(list) > MaxReadFiles {
		list = list[:MaxReadFiles]
	}
	limit, needle := q.bounds()
	type source struct {
		next func() (timedEntry, bool)
		head timedEntry
		ok   bool
		err  error
	}
	sources := make([]*source, len(list))
	for i, f := range list {
		s := &source{}
		next, stop := iter.Pull(matching(f.path, q, needle, &s.err))
		defer stop()
		s.next = next
		s.head, s.ok = next()
		sources[i] = s
	}
	for {
		var newest *source
		for _, s := range sources {
			if s.ok && (newest == nil || s.head.t.After(newest.head.t)) {
				newest = s
			}
		}
		if newest == nil {
			break
		}
		if len(events) == limit {
			more = true
			break
		}
		events = append(events, newest.head.e)
		newest.head, newest.ok = newest.next()
	}
	var failed error
	for _, s := range sources {
		if s.err != nil {
			failed = s.err
			continue
		}
		files++
	}
	if files == 0 && failed != nil {
		return nil, false, 0, failed
	}
	return events, more, files, nil
}

// PruneReplicas removes the files of the longest silent replicas: it keeps own
// (the file about to be written), base and the KeepReplicaFiles most recently
// written others, and never removes a file written in the last day.
func PruneReplicas(base, own string, now time.Time) (removed int, err error) {
	list, err := replicaFiles(base)
	if err != nil {
		return 0, err
	}
	others := 0
	for _, f := range list {
		if f.path == filepath.Clean(base) || f.path == filepath.Clean(own) {
			continue
		}
		if others++; others <= KeepReplicaFiles || now.Sub(f.written) < pruneAge {
			continue
		}
		for _, p := range []string{f.path, f.path + ".1"} {
			if rerr := os.Remove(p); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
				err = rerr
			}
		}
		removed++
	}
	return removed, err
}
