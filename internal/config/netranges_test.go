package config

import (
	"net/netip"
	"slices"
	"testing"

	"github.com/QuanBlue/k9w/internal/netguard"
)

func TestParseNetRangesPrivateKeyword(t *testing.T) {
	got, err := ParseNetRanges("Private, 203.0.113.0/24")
	if err != nil {
		t.Fatal(err)
	}
	want := append(slices.Clone(netguard.Private), netip.MustParsePrefix("203.0.113.0/24"))
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if _, err := ParseNetRanges("private,nope"); err == nil {
		t.Fatal("a bad entry next to the keyword was accepted")
	}
	if got, err := ParseNetRanges(""); err != nil || len(got) != 0 {
		t.Fatalf("empty: %v %v", got, err)
	}
}
