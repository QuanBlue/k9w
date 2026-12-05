package server

import (
	"bufio"
	"net"
	"net/http/httptest"
	"testing"
)

type hijackRecorder struct {
	*httptest.ResponseRecorder
	hijacked bool
}

func (h *hijackRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h.hijacked = true
	return nil, nil, nil
}

func TestBaseWriterUnwrapAndHijack(t *testing.T) {
	rec := httptest.NewRecorder()
	bw := &baseWriter{ResponseWriter: rec, base: "/k9w"}
	if bw.Unwrap() != rec {
		t.Fatal("Unwrap did not return underlying ResponseWriter")
	}
	if _, _, err := bw.Hijack(); err == nil {
		t.Fatal("expected hijack not supported error")
	}
	hj := &hijackRecorder{ResponseRecorder: httptest.NewRecorder()}
	bw2 := &baseWriter{ResponseWriter: hj, base: "/k9w"}
	if _, _, err := bw2.Hijack(); err != nil || !hj.hijacked {
		t.Fatalf("Hijack supported = %v hijacked=%v", err, hj.hijacked)
	}
}
