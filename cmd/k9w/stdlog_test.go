package main

import (
	"bytes"
	"log"
	"strings"
	"testing"
)

func TestStdLogFilterDropsQuotedBytes(t *testing.T) {
	var out bytes.Buffer
	l := log.New(stdLogFilter{&out}, "", 0)
	l.Printf("Unsolicited response received on idle HTTP channel starting with %q; err=%v", "secret-body", "<nil>")
	l.Print("something else")
	got := out.String()
	if strings.Contains(got, "secret-body") {
		t.Fatalf("the pod's bytes reached the log: %q", got)
	}
	want := "Unsolicited response received on idle HTTP channel (content not logged)\nsomething else\n"
	if got != want {
		t.Fatalf("log %q, want %q", got, want)
	}
}
