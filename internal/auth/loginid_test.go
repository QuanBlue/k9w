package auth

import "testing"

// LoginID stays across a step-up (a new SID, the same login) and differs for
// two logins of the same account in the same second.
func TestLoginID(t *testing.T) {
	a := payload{SID: "s1", LID: "l1", UID: "u", User: "root", Issued: 100}
	stepped := a
	stepped.SID = "s2"
	other := a
	other.SID, other.LID = "s3", "l2"
	if (Session{p: a}).LoginID() != (Session{p: stepped}).LoginID() {
		t.Fatal("a step-up changed the login")
	}
	if (Session{p: a}).LoginID() == (Session{p: other}).LoginID() {
		t.Fatal("two logins in the same second share an ID")
	}
	// A cookie of an older release, without LID, still has one.
	old := a
	old.LID = ""
	if id := (Session{p: old}).LoginID(); id == "" || id == (Session{p: a}).LoginID() {
		t.Fatalf("older cookie: %q", id)
	}
	if (Session{}).LoginID() != "" {
		t.Fatal("the zero session has a login")
	}
}
