package portforward

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

func TestCreateRandReadError(t *testing.T) {
	m := New(Options{})
	t.Cleanup(m.Close)
	orig := randRead
	randRead = func([]byte) (int, error) { return 0, errors.New("no entropy") }
	t.Cleanup(func() { randRead = orig })
	_, _, err := m.Create(context.Background(), Spec{
		User:    "alice",
		Session: "s1",
		Target:  Target{Namespace: "default", Pod: "web-0", Port: 8080},
		Dial:    func(context.Context) (net.Conn, error) { return nil, errors.New("unused") },
		Expires: time.Now().Add(time.Hour),
	})
	if err == nil || !strings.Contains(err.Error(), "no entropy") {
		t.Fatalf("Create randRead err = %v, want no entropy", err)
	}
}

func TestStopAllEndsForwards(t *testing.T) {
	ctx := context.Background()
	recs := NewRecords(store.NewMemoryBackend(), nil)
	if err := recs.update(ctx, func(m map[string]Record) (bool, error) {
		m["remote1"] = Record{ID: "remote1", User: "bob", Expires: time.Now().Add(time.Hour)}
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	m := New(Options{Shared: recs})
	t.Cleanup(m.Close)
	c1, c2 := net.Pipe()
	t.Cleanup(func() { _ = c1.Close(); _ = c2.Close() })
	if _, _, err := m.Create(ctx, Spec{
		User:    "alice",
		Session: "s1",
		Target:  Target{Namespace: "default", Pod: "web-0", Port: 8080},
		Dial:    func(context.Context) (net.Conn, error) { return c1, nil },
		Seal:    func(Record) ([]byte, error) { return []byte("sealed"), nil },
		Expires: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	m.StopAll(ReasonDisabled)
	if list, err := m.List(ctx, "alice"); err != nil || len(list) != 0 {
		t.Fatalf("forwards after StopAll = (%v, %v), want empty", list, err)
	}
	// Non-shared manager also stops local forwards via held predicate.
	mLocal := New(Options{})
	t.Cleanup(mLocal.Close)
	c3, c4 := net.Pipe()
	t.Cleanup(func() { _ = c3.Close(); _ = c4.Close() })
	if _, _, err := mLocal.Create(ctx, Spec{
		User:    "alice",
		Session: "s2",
		Target:  Target{Namespace: "default", Pod: "web-1", Port: 8080},
		Dial:    func(context.Context) (net.Conn, error) { return c3, nil },
		Expires: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	mLocal.StopAll(ReasonDisabled)
	if list, err := mLocal.List(ctx, "alice"); err != nil || len(list) != 0 {
		t.Fatalf("local forwards after StopAll = (%v, %v), want empty", list, err)
	}
}
