package kube

import (
	"testing"

	"k8s.io/client-go/rest"
)

func TestParseNSGroup(t *testing.T) {
	for g, want := range map[string]bool{
		"k9w:ns:team-a:viewer": true, "k9w:ns:a:editor": true, "k9w:ns:a:admin": true,
		"k9w:ns::viewer": false, "k9w:ns:Team:viewer": false, "k9w:ns:a:root": false, "k9w:ns:a": false,
		"k9w:ns:a:b:viewer": false, "k9w:ns:-a:viewer": false, "k9w:ns:a_b:viewer": false, "k9w:viewer": false, "ns:a:viewer": false,
		"k9w:ns:" + string(make([]byte, 64)) + ":viewer": false,
	} {
		if _, _, ok := ParseNSGroup(g); ok != want {
			t.Errorf("ParseNSGroup(%q) = %v", g, ok)
		}
	}
	if NSGroup("a", "editor") != "k9w:ns:a:editor" {
		t.Fatal(NSGroup("a", "editor"))
	}
}

// The role groups of the access table are accepted only on an identity the
// cluster registry resolved (Member set); an account's own groups must be on the allowlist.
func TestRoleGroupsNeedAResolvedIdentity(t *testing.T) {
	f, err := NewImpersonatingFactory(&rest.Config{Host: "http://127.0.0.1:1"}, "x", []string{"k9w:viewer"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	raw := Identity{Username: "al", Groups: []string{"k9w:ns:a:admin"}}
	if err := f.CheckIdentity(raw); err == nil {
		t.Fatal("an account group that looks like a namespace role was accepted")
	}
	raw.Groups = []string{"k9w:editor"}
	if err := f.CheckIdentity(raw); err == nil {
		t.Fatal("a role group outside the allowlist was accepted for an account")
	}
	resolved := Identity{Username: "al", Groups: []string{"k9w:ns:a:admin", "k9w:editor"}, Member: []string{"x"}}
	if err := f.CheckIdentity(resolved); err != nil {
		t.Fatal(err)
	}
	resolved.Groups = []string{"k9w:ns:a:superuser"}
	if err := f.CheckIdentity(resolved); err == nil {
		t.Fatal("an invented role group was accepted")
	}
	resolved.Groups = []string{"team-x"}
	if err := f.CheckIdentity(resolved); err == nil {
		t.Fatal("a group outside the allowlist was accepted")
	}
	a := Identity{Username: "al", Groups: []string{"k9w:viewer"}, Member: []string{"a"}}
	b := a
	b.Member = []string{"b"}
	if a.Key() != b.Key() {
		t.Fatal("Member is part of the key")
	}
}
