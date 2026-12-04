package app

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// watchSocket reads ws until it ends and reports how.
func watchSocket(ws *websocket.Conn) <-chan error {
	closed := make(chan error, 1)
	go func() {
		for {
			if _, _, err := ws.Read(context.Background()); err != nil {
				closed <- err
				return
			}
		}
	}()
	return closed
}

func stillOpen(t *testing.T, closed <-chan error, when string) {
	t.Helper()
	select {
	case err := <-closed:
		t.Fatalf("%s: the socket ended: %v", when, err)
	case <-time.After(300 * time.Millisecond): // many 20 ms re-checks
	}
}

func endsSoon(t *testing.T, closed <-chan error, when string) {
	t.Helper()
	select {
	case err := <-closed:
		if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
			t.Fatalf("%s: socket ended with %v, want a policy close", when, err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("%s: the socket stayed open", when)
	}
}

// A step-up replaces the session. What is open on a socket made before it
// stays, until the login ends.
func TestOpenSocketSurvivesStepUp(t *testing.T) {
	e := newEnv(t)
	e.addUser("bob", "k9w:super-admin")
	secret, recovery := e.client().enroll("bob")
	c := e.client()
	c.login("bob", testPassword)
	if r := c.post("/api/auth/totp", `{"recoveryCode":"`+recovery[0]+`"}`); r.status != 200 {
		t.Fatalf("recovery login: %d %s", r.status, r.body)
	}
	c.me()
	closed := watchSocket(c.mustDial())

	e.clock.Advance(30 * time.Second)
	if r := c.post("/api/auth/stepup", `{"code":"`+e.code(secret)+`"}`); r.status != 200 {
		t.Fatalf("stepup: %d %s", r.status, r.body)
	}
	stillOpen(t, closed, "after the step-up")

	c.me()
	if r := c.post("/api/auth/logout", `{}`); r.status != 200 {
		t.Fatalf("logout: %d %s", r.status, r.body)
	}
	endsSoon(t, closed, "after the logout")
}

// A logout and an administrator's change end sockets at once, not at the next
// periodic re-check.
func TestAccountChangesEndSocketsAtOnce(t *testing.T) {
	e := newEnvDeps(t, "", func(d *Deps) { d.RecheckInterval = time.Hour })
	admin := adminClient(t, e)
	e.addUser("bob", "k9w:viewer")
	e.addUser("eve", "k9w:viewer")
	bob, eve := e.client(), e.client()
	bob.enroll("bob")
	eve.enroll("eve")
	bobClosed, eveClosed := watchSocket(bob.mustDial()), watchSocket(eve.mustDial())

	if r := admin.do(http.MethodPatch, "/api/admin/users/bob", `{"disabled":true}`); r.status/100 != 2 {
		t.Fatalf("disable: %d %s", r.status, r.body)
	}
	endsSoon(t, bobClosed, "after the account was disabled")
	stillOpen(t, eveClosed, "another account")

	if r := eve.post("/api/auth/logout", `{}`); r.status != 200 {
		t.Fatalf("logout: %d %s", r.status, r.body)
	}
	endsSoon(t, eveClosed, "after the logout")
}
