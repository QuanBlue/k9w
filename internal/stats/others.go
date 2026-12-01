package stats

import (
	"cmp"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// The statistics files of the other replicas.

const (
	// maxOtherFiles is how many of them a query reads, newest first.
	maxOtherFiles = 32
	// maxOtherSize is well above what one file can reach.
	maxOtherSize = 16 << 20
)

type otherFile struct {
	path    string
	written time.Time
}

// otherFiles lists the statistics files in dir except own, newest first.
func otherFiles(dir, own string) []otherFile {
	list, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []otherFile
	for _, f := range list {
		n := f.Name()
		if n != FileName && !(strings.HasPrefix(n, "stats-") && strings.HasSuffix(n, ".json")) {
			continue
		}
		p := filepath.Join(dir, n)
		info, err := f.Info()
		if p == own || err != nil || !info.Mode().IsRegular() {
			continue
		}
		out = append(out, otherFile{p, info.ModTime()})
	}
	slices.SortFunc(out, func(a, b otherFile) int {
		return cmp.Or(b.written.Compare(a.written), cmp.Compare(a.path, b.path))
	})
	return out
}

// otherDocs reads the files of the other replicas. A file that cannot be read
// or understood is left out: it is its writer that repairs it.
func (c *Collector) otherDocs() []fileDoc {
	if c.others == "" {
		return nil
	}
	list := otherFiles(c.others, c.path)
	if len(list) > maxOtherFiles {
		list = list[:maxOtherFiles]
	}
	var out []fileDoc
	for _, f := range list {
		if d, ok := readDoc(f.path); ok {
			out = append(out, d)
		}
	}
	return out
}

func readDoc(path string) (d fileDoc, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return d, false
	}
	defer func() { _ = f.Close() }()
	if json.NewDecoder(io.LimitReader(f, maxOtherSize)).Decode(&d) != nil || d.Version != fileVersion {
		return d, false
	}
	d.Hours = slices.DeleteFunc(d.Hours, func(b *Bucket) bool { return b == nil })
	d.Days = slices.DeleteFunc(d.Days, func(b *Bucket) bool { return b == nil })
	return d, true
}
