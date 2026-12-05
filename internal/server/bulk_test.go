package server

// Bulk actions (assessment 1, k9s-ux-3 and 17) are the browser sending one
// ordinary write per marked row: there is no bulk endpoint, so every object
// passes the gates and gets its own audit line. These tests pin that, and the
// delete propagation choice.

import (
	"strings"
	"testing"
)

func TestDeletePropagation(t *testing.T) {
	const pod = "/api/object/_/v1/pods/default/web-0"
	const call = "DELETE /api/v1/namespaces/default/pods/web-0 application/json"
	for _, tt := range []struct{ body, policy, detail string }{
		{``, "Background", ""},
		{`{"propagationPolicy":"Background"}`, "Background", ""},
		{`{"propagationPolicy":"Foreground"}`, "Foreground", "propagation=Foreground"},
		{`{"propagationPolicy":"Orphan"}`, "Orphan", "propagation=Orphan"},
	} {
		e := newWriteEnv(t, false, &writeAuth{stepUp: true}, "--read-only=false")
		if w := e.do("DELETE", pod, tt.body, true); w.Code != 200 {
			t.Fatalf("%s: %d %s", tt.body, w.Code, w.Body)
		}
		want := `{"apiVersion":"v1","kind":"DeleteOptions","propagationPolicy":"` + tt.policy + `"}`
		if got := e.api.bodyOf(call); got != want {
			t.Errorf("%s: options %s, want %s", tt.body, got, want)
		}
		evs := e.rec.Events()
		if len(evs) != 1 || evs[0].Detail != strings.TrimSpace(tt.detail+" cluster=default") {
			t.Errorf("%s: audit %+v", tt.body, evs)
		}
	}
}

func TestDeletePropagationRefusesUnknown(t *testing.T) {
	e := newWriteEnv(t, false, &writeAuth{stepUp: true}, "--read-only=false")
	w := e.do("DELETE", "/api/object/_/v1/pods/default/web-0", `{"propagationPolicy":"orphan"}`, true)
	if w.Code != 400 || errorCode(t, w) != "bad_request" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got := e.api.bodyOf("DELETE /api/v1/namespaces/default/pods/web-0 application/json"); got != "" {
		t.Fatalf("a delete was sent: %s", got)
	}
}

// A batch is many single writes: a protected object in the middle is refused on
// its own line and the rows around it go through.
func TestBulkRowsPassTheGateOneByOne(t *testing.T) {
	e := protectedEnv(t, "k9w:editor")
	var got []string
	for _, ns := range []string{"default", "k9w", "default"} {
		w := e.do("DELETE", "/api/object/_/v1/pods/"+ns+"/web-0", `{"propagationPolicy":"Orphan"}`, true)
		got = append(got, errorCodeOf(w))
	}
	if strings.Join(got, ",") != ",namespace_protected," {
		t.Fatalf("codes %q", got)
	}
	if n := len(e.rec.Events()); n != 3 {
		t.Fatalf("%d audit lines, want one per object", n)
	}
}

func TestMeNamesProtectedNamespacesToAdminsOnly(t *testing.T) {
	admin := protectedEnv(t, "k9w:super-admin")
	if w := admin.do("GET", "/api/me", "", true); !strings.Contains(w.Body.String(), `"protectedNamespaces":["k9w","other-prot"]`) {
		t.Fatalf("admin: %d %s", w.Code, w.Body)
	}
	ed := protectedEnv(t, "k9w:editor")
	if w := ed.do("GET", "/api/me", "", true); w.Code != 200 || strings.Contains(w.Body.String(), "protectedNamespaces") || strings.Contains(w.Body.String(), "other-prot") {
		t.Fatalf("editor: %d %s", w.Code, w.Body)
	}
}
