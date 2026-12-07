package ai

import (
	"errors"
	"strings"
	"testing"
)

func TestRenameStoredAcrossReplicas(t *testing.T) {
	a, b, _ := replicas(t)
	a.script(stepText("x"))
	conv := convOf(a.ask(idAlice, "", "the first question"))
	a.flush()

	// Another account's id is not found; nothing changes.
	if _, ok, err := a.svc.Rename(idBob, conv, "mine"); ok || err != nil {
		t.Fatalf("bob renamed alice's conversation: ok=%v err=%v", ok, err)
	}
	if _, ok, err := a.svc.Rename(idAlice, strings.Repeat("a", 32), "x"); ok || err != nil {
		t.Fatalf("unknown id: ok=%v err=%v", ok, err)
	}
	sum, ok, err := a.svc.Rename(idAlice, conv, "  Pods in trouble \n")
	if !ok || err != nil || sum.Title != "Pods in trouble" {
		t.Fatalf("rename: %+v %v %v", sum, ok, err)
	}
	// Replica b sees the new title in the list and the snapshot's list row.
	list := b.svc.Conversations(idAlice)
	if len(list) != 1 || list[0].Title != "Pods in trouble" {
		t.Fatalf("list on b: %+v", list)
	}
	// A rename on b is seen by a, and a later turn on a keeps it.
	if _, ok, err := b.svc.Rename(idAlice, conv, "Second name"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	a.script(stepText("y"))
	a.ask(idAlice, conv, "more")
	a.flush()
	if list := b.svc.Conversations(idAlice); len(list) != 1 || list[0].Title != "Second name" {
		t.Fatalf("after another turn: %+v", list)
	}
	// Delete on b: a gets a 'not found' for it.
	if !b.svc.Delete(idAlice, conv) {
		t.Fatal("delete")
	}
	if _, ok, _ := a.svc.Rename(idAlice, conv, "gone"); ok {
		t.Fatal("renamed a deleted conversation")
	}
}

func TestRenameValidation(t *testing.T) {
	e := newEnv(t)
	e.script(stepText("x"))
	conv := convOf(e.ask(idAlice, "", "q"))
	for _, bad := range []string{"", "   ", strings.Repeat("é", 81), "a\x00b", "a\nb", "a\u0085b", "\xff"} {
		if _, ok, err := e.svc.Rename(idAlice, conv, bad); !ok || !errors.Is(err, ErrBadTitle) {
			t.Errorf("%q: ok=%v err=%v", bad, ok, err)
		}
	}
	sum, ok, err := e.svc.Rename(idAlice, conv, strings.Repeat("é", 80))
	if !ok || err != nil || len([]rune(sum.Title)) != 80 {
		t.Fatalf("80 runes: %v %v", ok, err)
	}
	if l := e.svc.Conversations(idAlice); len(l) != 1 || l[0].Title != sum.Title {
		t.Fatalf("list: %+v", l)
	}
}
