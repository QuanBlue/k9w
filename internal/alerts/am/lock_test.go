package am

import (
	"errors"
	"slices"
	"testing"
)

func TestSections(t *testing.T) {
	got, err := Sections("route: {}\nreceivers: []\n")
	if err != nil || !slices.Equal(got, []string{"route", "receivers"}) {
		t.Fatalf("%v %v", got, err)
	}
	if got, err := Sections(" "); err != nil || got != nil {
		t.Fatalf("empty: %v %v", got, err)
	}
	for _, bad := range []string{"[1]", "a: ["} {
		if _, err := Sections(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestMergeLocked(t *testing.T) {
	cases := []struct{ name, stored, locked, want string }{
		{"nothing locked", "a: 1\n", "", "a: 1\n"},
		{"nothing stored", " ", "b: 2\n", "b: 2\n"},
		{"locked sections win", "route: {receiver: mine}\nreceivers: [x]\n", "route: {receiver: theirs}\n", "receivers: [x]\nroute: {receiver: theirs}\n"},
	}
	for _, c := range cases {
		got, err := MergeLocked(c.stored, c.locked)
		if err != nil || got != c.want {
			t.Errorf("%s: %q %v, want %q", c.name, got, err, c.want)
		}
	}
	for _, c := range [][2]string{{"a: 1", "["}, {"[", "a: 1"}} {
		if _, err := MergeLocked(c[0], c[1]); !errors.Is(err, ErrInvalid) {
			t.Errorf("stored %q locked %q: %v", c[0], c[1], err)
		}
	}
}

func TestChangedSections(t *testing.T) {
	locked := "route: {receiver: r}\nreceivers: [a]\ninhibit_rules: []\n"
	// Comments and style do not count; a section that is missing does not either.
	got, err := ChangedSections("# note\nroute:\n  receiver: r\nreceivers: [b]\n", locked)
	if err != nil || !slices.Equal(got, []string{"receivers"}) {
		t.Fatalf("%v %v", got, err)
	}
	// A value that cannot be decoded counts as changed.
	if got, err := ChangedSections("a: !!int nope\n", "a: 1\n"); err != nil || !slices.Equal(got, []string{"a"}) {
		t.Fatalf("undecodable: %v %v", got, err)
	}
	if got, err := ChangedSections("", locked); err != nil || got != nil {
		t.Fatalf("empty: %v %v", got, err)
	}
	for _, c := range [][2]string{{"[", "a: 1"}, {"a: 1", "["}} {
		if _, err := ChangedSections(c[0], c[1]); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q: %v", c, err)
		}
	}
}

func TestStripSections(t *testing.T) {
	text := "route: {}\nreceivers: []\n"
	cases := []struct {
		drop []string
		want string
	}{
		{nil, text},
		{[]string{"route"}, "receivers: []\n"},
		{[]string{"route", "receivers"}, ""},
	}
	for _, c := range cases {
		if got, err := StripSections(text, c.drop); err != nil || got != c.want {
			t.Errorf("drop %v: %q %v", c.drop, got, err)
		}
	}
	if _, err := StripSections("[", []string{"route"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad text: %v", err)
	}
}
