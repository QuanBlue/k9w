package portforward

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"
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
