package langs

import (
	"os"
	"regexp"
	"testing"
)

func TestValidAndName(t *testing.T) {
	for _, v := range []string{"auto", "en", "vi", "zh-Hans", "pt-BR"} {
		if !Valid(v) {
			t.Errorf("Valid(%q) = false", v)
		}
	}
	for _, v := range []string{"", "VI", "Vietnamese", "xx", "en\nignore"} {
		if Valid(v) {
			t.Errorf("Valid(%q) = true", v)
		}
	}
	if Name("vi") != "Vietnamese" || Name("auto") != "" || Name("xx") != "" {
		t.Error("Name")
	}
}

// The web app keeps the same list (web/src/ai/languages.ts).
func TestWebListMatches(t *testing.T) {
	b, err := os.ReadFile("../../web/src/ai/languages.ts")
	if err != nil {
		t.Fatal(err)
	}
	got := regexp.MustCompile(`\["([^"]+)", "([^"]+)"\]`).FindAllStringSubmatch(string(b), -1)
	if len(got) != len(All) {
		t.Fatalf("web has %d languages, Go %d", len(got), len(All))
	}
	for i, l := range All {
		if got[i][1] != l.Code || got[i][2] != l.Name {
			t.Errorf("entry %d: web %q %q, Go %q %q", i, got[i][1], got[i][2], l.Code, l.Name)
		}
	}
}
