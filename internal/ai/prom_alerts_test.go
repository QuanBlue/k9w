package ai

import "testing"

func TestCompilePromFilter(t *testing.T) {
	ms, err := ParsePromFilter(`cluster="prod",team=~"web|api",env!="dev",tier!~"d.*"`)
	if err != nil {
		t.Fatal(err)
	}
	match := compilePromFilter(ms)
	ok := map[string]string{"cluster": "prod", "team": "api", "env": "stg", "tier": "web"}
	if !match(ok) {
		t.Fatal("should match")
	}
	for name, mod := range map[string]func(map[string]string){
		"=":           func(l map[string]string) { l["cluster"] = "other" },
		"=~ anchored": func(l map[string]string) { l["team"] = "webs" },
		"!=":          func(l map[string]string) { l["env"] = "dev" },
		"!~":          func(l map[string]string) { l["tier"] = "db" },
		"=~ missing":  func(l map[string]string) { delete(l, "team") },
		"= missing":   func(l map[string]string) { delete(l, "cluster") },
	} {
		l := map[string]string{}
		for k, v := range ok {
			l[k] = v
		}
		mod(l)
		if match(l) {
			t.Errorf("%s: should not match %v", name, l)
		}
	}
	// A missing label equals the empty string for != and !~.
	l := map[string]string{"cluster": "prod", "team": "web"}
	if !match(l) {
		t.Error("absent env and tier must pass != and !~")
	}
	// No matchers: everything; a broken matcher: nothing.
	if !compilePromFilter(nil)(nil) {
		t.Error("empty filter")
	}
	if compilePromFilter([]PromMatcher{{Label: "a", Op: "=~", Value: "("}})(map[string]string{"a": "x"}) {
		t.Error("bad regexp must match nothing")
	}
	if compilePromFilter([]PromMatcher{{Label: "a", Op: "??", Value: "x"}})(map[string]string{"a": "x"}) {
		t.Error("unknown operator must match nothing")
	}
}
