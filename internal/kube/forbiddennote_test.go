package kube

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// D6 of the authorization test: a 403 of the API server to a user client
// carries the factory's note, with its status and reason; other answers and a
// factory without a note are left as they are.
func TestForbiddenNote(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/configmaps/denied"):
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"Forbidden","code":403,"message":"configmaps \"denied\" is forbidden: User \"k9w:install:local\" cannot get resource \"configmaps\"."}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"NotFound","code":404,"message":"not found"}`)
		}
	}))
	t.Cleanup(srv.Close)
	f := impFactory(t, srv.URL)
	cm := GVR{Version: "v1", Resource: "configmaps"}
	get := func(name string) *StatusError {
		t.Helper()
		c, err := f.For(Identity{Username: "alice", Groups: []string{"k9w:viewer"}})
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.GetObject(context.Background(), cm, "team-a", name)
		se, ok := AsStatus(err)
		if !ok {
			t.Fatalf("%v", err)
		}
		return se
	}

	if se := get("denied"); strings.Contains(se.Message, "manifest") || strings.Contains(se.Message, "k9w:install") || se.Message != `configmaps "denied" is forbidden: cannot get resource "configmaps".` {
		t.Fatalf("a note without SetForbiddenNote, or the subject left in: %q", se.Message)
	}
	note := "the manifest is out of date"
	f.SetForbiddenNote(func() string { return note })
	se := get("denied")
	if se.Code != http.StatusForbidden || se.Reason != "Forbidden" || !strings.HasPrefix(se.Message, `configmaps "denied" is forbidden: cannot get`) || !strings.HasSuffix(se.Message, ". the manifest is out of date") || strings.Contains(se.Message, "User ") {
		t.Fatalf("403 with a note: %+v", se)
	}
	if se := get("missing"); se.Code != http.StatusNotFound || strings.Contains(se.Message, "manifest") {
		t.Fatalf("a 404 got the note: %+v", se)
	}
	note = "" // not out of date (any more)
	if se := get("denied"); strings.Contains(se.Message, "manifest") {
		t.Fatalf("an empty note was added: %q", se.Message)
	}
}

// Pentest 2026-12-14 F3: no refusal tells the person the identity k9w uses.
func TestScrubForbidden(t *testing.T) {
	for in, want := range map[string]string{
		`pods is forbidden: User "k9w:install:monitoring" cannot list resource "pods" in API group "" in the namespace "kube-system"`:               `pods is forbidden: cannot list resource "pods" in API group "" in the namespace "kube-system"`,
		`users "alice" is forbidden: User "system:serviceaccount:k9w:k9w" cannot impersonate resource "users" in API group "" at the cluster scope`: `users "alice" is forbidden: cannot impersonate resource "users" in API group "" at the cluster scope`,
		"plain": "plain",
	} {
		if got := ScrubForbidden(in); got != want {
			t.Errorf("ScrubForbidden(%q) = %q", in, got)
		}
	}
}
