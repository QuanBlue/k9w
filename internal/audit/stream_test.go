package audit

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func entryLine(i int) string {
	return fmt.Sprintf(`{"time":"2026-01-01T00:00:%02dZ","user":"u%d","action":"login","outcome":"success"}`, i%60, i)
}

func collect(t *testing.T, path string) []string {
	t.Helper()
	var out []string
	if err := eachLineNewestFirst(path, func(b []byte) bool { out = append(out, string(b)); return true }); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestEachLineNewestFirstEdges(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if got := collect(t, filepath.Join(dir, "missing")); len(got) != 0 {
		t.Fatal(got)
	}
	if got := collect(t, write("empty", "")); len(got) != 0 {
		t.Fatal(got)
	}
	// Newest first; a blank line and an unfinished last line are not lines.
	got := collect(t, write("a", "one\n\ntwo\nthree\npartial"))
	if strings.Join(got, ",") != "three,two,one" {
		t.Fatalf("%v", got)
	}
	if got := collect(t, write("b", "only")); len(got) != 0 {
		t.Fatalf("%v", got)
	}
	if got := collect(t, write("c", "x\n")); strings.Join(got, ",") != "x" {
		t.Fatalf("%v", got)
	}
	// A line longer than the cap is skipped, whatever its place, and the
	// neighbours survive; lines span several 64 KiB chunks.
	long := strings.Repeat("z", maxLineLen+10)
	huge := strings.Repeat("y", 300<<10)
	got = collect(t, write("d", "first\n"+long+"\nmid\n"+huge+"\nlast\n"))
	if strings.Join(got, ",") != "last,mid,first" {
		t.Fatalf("%d lines: %.60v", len(got), got)
	}
	got = collect(t, write("e", huge+"\nsecond\n"))
	if strings.Join(got, ",") != "second" {
		t.Fatalf("%v", got)
	}
	// A line of exactly the cap is kept.
	ok := strings.Repeat("k", maxLineLen)
	if got = collect(t, write("f", "a\n"+ok+"\nb\n")); len(got) != 3 || got[1] != ok {
		t.Fatalf("%d lines", len(got))
	}
}

func TestReadStopsAtTheLimitAndSkipsHugeLines(t *testing.T) {
	p := filepath.Join(t.TempDir(), "audit.jsonl")
	var b strings.Builder
	for i := range 3000 {
		b.WriteString(entryLine(i))
		b.WriteByte('\n')
		if i == 100 {
			b.WriteString(strings.Repeat("g", 1<<20)) // 1 MiB of garbage, no newline limit in sight
			b.WriteByte('\n')
		}
	}
	if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	got, more, err := Read(p, Query{Limit: 5})
	if err != nil || len(got) != 5 || !more {
		t.Fatalf("%d %v %v", len(got), more, err)
	}
	if got[0].User != "u2999" || got[4].User != "u2995" {
		t.Fatalf("%v", got)
	}
	// Everything: the garbage line is not an entry and costs nothing.
	got, more, err = Read(p, Query{Limit: 1000})
	if err != nil || len(got) != 1000 || !more {
		t.Fatalf("%d %v %v", len(got), more, err)
	}
	// A filter that reaches past the garbage line still works.
	got, _, err = Read(p, Query{User: "u3"})
	if err != nil || len(got) != 1 || got[0].User != "u3" {
		t.Fatalf("%v %v", got, err)
	}
}

func TestReadScansOnlyABoundedTail(t *testing.T) {
	p := filepath.Join(t.TempDir(), "audit.jsonl")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	// An old entry, then more bytes than one request scans.
	fmt.Fprintln(f, entryLine(7))
	pad := strings.Repeat("p", 8000)
	for range maxScanSize/8000 + 10 {
		fmt.Fprintln(f, pad)
	}
	fmt.Fprintln(f, entryLine(8))
	f.Close()
	got, _, err := Read(p, Query{Limit: 1000})
	if err != nil || len(got) != 1 || got[0].User != "u8" {
		t.Fatalf("%v %v", got, err)
	}
}
