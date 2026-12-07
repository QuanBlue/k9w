package integrity

import (
	"errors"
	"strings"
	"testing"
)

var key = []byte(strings.Repeat("k", KeySize))

type rec struct {
	Name   string   `json:"name"`
	Groups []string `json:"groups"`
}

func TestSignVerify(t *testing.T) {
	r := rec{"alice", []string{"k9w:viewer"}}
	mac, err := Sign(key, "user/alice", r)
	if err != nil {
		t.Fatal(err)
	}
	if err := Verify(key, "user/alice", r, mac); err != nil {
		t.Fatal(err)
	}
	r2 := rec{"alice", []string{"k9w:viewer", "k9w:super-admin"}}
	if err := Verify(key, "user/alice", r2, mac); !errors.Is(err, ErrInvalid) {
		t.Fatalf("changed record: %v", err)
	}
	if err := Verify(key, "user/bob", r, mac); !errors.Is(err, ErrInvalid) {
		t.Fatalf("moved record: %v", err)
	}
	if err := Verify([]byte(strings.Repeat("x", KeySize)), "user/alice", r, mac); !errors.Is(err, ErrInvalid) {
		t.Fatalf("other key: %v", err)
	}
	if err := Verify(key, "user/alice", r, ""); !errors.Is(err, ErrMissing) {
		t.Fatalf("missing: %v", err)
	}
	if err := Verify(key, "user/alice", r, "!!not base64"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("malformed: %v", err)
	}
	if _, err := Sign([]byte("short"), "d", r); err == nil {
		t.Fatal("short key accepted")
	}
}

func TestCanonicalIgnoresMapOrder(t *testing.T) {
	a, _ := Canonical(map[string]any{"b": 1, "a": map[string]any{"y": 2, "x": 3}})
	b, _ := Canonical(map[string]any{"a": map[string]any{"x": 3, "y": 2}, "b": 1})
	if string(a) != string(b) || string(a) != `{"a":{"x":3,"y":2},"b":1}` {
		t.Fatalf("%s %s", a, b)
	}
}

func TestErrors(t *testing.T) {
	unmarshalable := make(chan int)
	if _, err := Canonical(unmarshalable); err == nil {
		t.Fatal("expected Canonical error for chan")
	}
	if _, err := Sign(key, "d", unmarshalable); err == nil {
		t.Fatal("expected Sign error for chan")
	}
	if err := Verify([]byte("short"), "d", rec{}, "sig"); err == nil || errors.Is(err, ErrInvalid) {
		t.Fatalf("expected key-length error from Verify, got %v", err)
	}
	if err := Verify(key, "d", unmarshalable, "sig"); err == nil || errors.Is(err, ErrInvalid) {
		t.Fatalf("expected marshal error from Verify, got %v", err)
	}

	orig := jsonMarshal
	t.Cleanup(func() { jsonMarshal = orig })
	jsonMarshal = func(any) ([]byte, error) { return []byte("{"), nil }
	if _, err := Canonical(rec{}); err == nil {
		t.Fatal("expected Canonical decode error for malformed JSON")
	}
}
