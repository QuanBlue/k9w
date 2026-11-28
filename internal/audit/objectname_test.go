package audit

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"unicode"
)

func TestObjectNamesAreKeptAndMadePrintable(t *testing.T) {
	for _, name := range []string{
		"breakglass@example.com", "ops+admin", "team=ops", "Zo\u00eb's", `a"b<c>`,
		"c1\u0085\u009b", "bidi\u202e\u2066\u200f\u061c", "zw\u200b\ufeff", "tag\U000e0041",
	} {
		var buf bytes.Buffer
		New(&buf).Record(Event{Action: ObjectDelete, Name: name, Outcome: Success})
		out := buf.String()
		var m map[string]string
		if err := json.Unmarshal([]byte(out), &m); err != nil || m["name"] != name {
			t.Errorf("%q: written as %q (%v)", name, out, err)
		}
		if strings.ContainsFunc(strings.TrimSuffix(out, "\n"), func(r rune) bool { return !unicode.IsPrint(r) }) {
			t.Errorf("%q: raw non-printable rune in %q", name, out)
		}
	}
	for _, name := range []string{"a b", "a\nb", "a\x7f", "a/b", "a%b", `a\b`, "a\xff", strings.Repeat("a", 254)} {
		var buf bytes.Buffer
		New(&buf).Record(Event{Name: name})
		if !strings.Contains(buf.String(), `"name":"<invalid>"`) {
			t.Errorf("%q: %s", name, buf.String())
		}
	}
}
