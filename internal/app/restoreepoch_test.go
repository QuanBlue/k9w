package app

import (
	"testing"
	"time"
)

// A restore brings back an account deleted after the backup with a session
// epoch that no cookie issued since can carry: a cookie of a login made
// after the backup (and after a sign-out everywhere) stays refused.
func TestRestoreDoesNotReviveDeletedAccountSessions(t *testing.T) {
	e, _ := newBackupEnv(t, 0)
	e.addUser("root", "k9w:super-admin")
	e.addUser("bob", "k9w:viewer")
	root := e.client()
	root.enroll("root")
	bob := e.client()
	bob.enroll("bob")
	root.stepUp()
	file := root.exportBackup(false)
	if file.status != 200 {
		t.Fatalf("export %d %s", file.status, file.body)
	}

	// After the backup: bob signs out everywhere, signs in again, and the
	// account is deleted.
	if r := bob.post("/api/auth/logout-all", `{}`); r.status != 200 {
		t.Fatalf("logout-all %d %s", r.status, r.body)
	}
	if r := bob.login("bob", testPassword); r.status != 200 {
		t.Fatalf("login %d %s", r.status, r.body)
	}
	e.clock.Advance(31 * time.Second)
	if r := bob.post("/api/auth/totp", `{"code":"`+e.code(bob.totp)+`"}`); r.status != 200 {
		t.Fatalf("totp %d %s", r.status, r.body)
	}
	if r := bob.me(); r.status != 200 {
		t.Fatalf("me %d %s", r.status, r.body)
	}
	old := bob.cookie
	root.stepUp()
	if r := root.do("DELETE", "/api/admin/users/bob", ""); r.status != 204 {
		t.Fatalf("delete %d %s", r.status, r.body)
	}

	r := root.upload(previewPath, [2]string{"passphrase", backupPass}, [2]string{"file", string(file.body)})
	if r.status != 200 {
		t.Fatalf("preview %d %s", r.status, r.body)
	}
	tok, _ := r.json()["token"].(string)
	root.stepUp()
	r = root.post(restorePath, `{"token":"`+tok+`","confirm":"restore"}`)
	if _, done := readRestoreStream(t, r.body); r.status != 200 || done["done"] == nil {
		t.Fatalf("restore %d %s", r.status, r.body)
	}

	e.expire()
	bob.cookie = old
	if r := bob.me(); r.status != 401 {
		t.Fatalf("the deleted account's session came back with the restore: %d %s", r.status, r.body)
	}
	// The account itself is back and can sign in.
	fresh := e.client()
	if r := fresh.login("bob", testPassword); r.status != 200 {
		t.Fatalf("login after the restore %d %s", r.status, r.body)
	}
}
