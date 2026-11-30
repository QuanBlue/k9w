package ai

import (
	"context"
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

func TestBadMessages(t *testing.T) {
	big := strings.Repeat("x", MaxTurnBytes+1)
	cases := map[string]string{
		"empty":             ``,
		"null":              `null`,
		"empty object":      `{}`,
		"array":             `[]`,
		"string":            `"x"`,
		"number":            `7`,
		"no text":           `{"kind":"ask","model":"fake/m1"}`,
		"blank text":        `{"kind":"ask","model":"fake/m1","text":" \n\t "}`,
		"only controls":     `{"kind":"ask","model":"fake/m1","text":"\u0000\u0007"}`,
		"unknown kind":      `{"kind":"nope","model":"fake/m1","text":"x"}`,
		"no kind":           `{"model":"fake/m1","text":"x"}`,
		"unknown field":     `{"kind":"ask","model":"fake/m1","text":"x","extra":1}`,
		"trailing object":   `{"kind":"ask","model":"fake/m1","text":"x"}{}`,
		"trailing garbage":  `{"kind":"ask","model":"fake/m1","text":"x"} zzz`,
		"text too long":     `{"kind":"ask","model":"fake/m1","text":"` + strings.Repeat("é", MaxTextRunes+1) + `"}`,
		"detail too long":   `{"kind":"result","proposal":"p","outcome":"failed","detail":"` + strings.Repeat("é", MaxDetailRunes+1) + `"}`,
		"too large":         `{"kind":"ask","model":"fake/m1","text":"` + big + `"}`,
		"invalid utf8":      "{\"kind\":\"ask\",\"model\":\"fake/m1\",\"text\":\"\xff\xfe\"}",
		"garbage":           "\x00\x01\x02\xff\xfe garbage",
		"deep nesting":      strings.Repeat("[", 10000),
		"wrong type":        `{"kind":"ask","model":"fake/m1","text":5}`,
		"context wrong":     `{"kind":"ask","model":"fake/m1","text":"x","context":"nope"}`,
		"choice wrong":      `{"kind":"answer","question":"q","choice":"1"}`,
		"answer w/o target": `{"kind":"answer","text":"x"}`,
		"answer w/o answer": `{"kind":"answer","question":"q"}`,
		"negative choice":   `{"kind":"answer","question":"q","choice":-1}`,
		"result w/o id":     `{"kind":"result","outcome":"done"}`,
		"result bad":        `{"kind":"result","proposal":"p","outcome":"approved"}`,
		"huge conv id":      `{"kind":"ask","conv":"` + strings.Repeat("a", 300) + `","text":"x"}`,
	}
	e := newEnv(t)
	e.prov.fallback = stepText("never")
	for name, msg := range cases {
		evs := e.raw(idAlice, []byte(msg))
		if len(evs) != 1 || last(evs).End != EndError || last(evs).Code != "bad_request" || last(evs).Note == "" {
			t.Errorf("%s: %s", name, shape(evs))
		}
		if strings.Contains(last(evs).Note, "garbage") || strings.Contains(last(evs).Note, "zzz") {
			t.Errorf("%s: the note echoes the message: %q", name, last(evs).Note)
		}
	}
	if e.prov.calls() != 0 || len(e.svc.convs) != 0 || e.readers.Load() != 0 {
		t.Error("a bad message did work")
	}
	if len(e.aud.Events()) != 0 {
		t.Errorf("audit: %+v", e.aud.Events())
	}
}

func TestRandomBytesNeverBreakATurn(t *testing.T) {
	e := newEnv(t)
	e.prov.fallback = stepText("ok")
	rnd := rand.New(rand.NewSource(7))
	base := `{"conv":"","model":"fake/m1","kind":"ask","text":"hello","context":{"namespace":"a","gvr":"v1/pods","name":"b","view":"yaml"}}`
	for i := range 300 {
		var msg []byte
		if i%2 == 0 {
			msg = make([]byte, rnd.Intn(200))
			rnd.Read(msg)
		} else {
			msg = []byte(base)
			for range 1 + rnd.Intn(4) {
				msg[rnd.Intn(len(msg))] = byte(rnd.Intn(256))
			}
		}
		evs := e.raw(idAlice, msg) // checkEvents: exactly one done, last
		if d := last(evs); d.End == "" {
			t.Fatalf("%q: %+v", msg, d)
		}
	}
}

func TestTextIsCleaned(t *testing.T) {
	e := newEnv(t)
	e.script(stepText("ok"))
	e.prov.fallback = stepText("ok")
	long := strings.Repeat("é", MaxTextRunes)
	wantShape(t, e.ask(idAlice, "", "a\x00b\x07c\nd\te\rf\u0085g\x1b"), "conv text done:answer")
	if got := e.prov.req(0).Messages[0].Text; got != "abc\nd\tefg" {
		t.Errorf("cleaned text: %q", got)
	}
	wantShape(t, e.ask(idAlice, "", long), "conv text done:answer")
}

func TestHistoryIsAppendOnly(t *testing.T) {
	e := newEnv(t)
	podsTable(e)
	e.script(
		stepCalls("one", mkCall("c1", ToolList, listPods)),
		stepCalls("two", mkCall("c2", ToolAskUser, `{"question":"?","options":["a"]}`)),
		stepText("three"),
		stepText("four"),
	)
	c := convOf(e.ask(idAlice, "", "q"))
	e.ask(idAlice, c, "typed")
	e.ask(idAlice, c, "next")
	for i := 1; i < e.prov.calls(); i++ {
		prev, cur := e.prov.req(i-1).Messages, e.prov.req(i).Messages
		if len(cur) <= len(prev) || !reflect.DeepEqual(prev, cur[:len(prev)]) {
			t.Errorf("request %d does not extend request %d", i, i-1)
		}
	}
}

// ---- limits ----

func TestRequestsPerMinute(t *testing.T) {
	e := newEnv(t, func(c *Config, _ *Options) { c.Limits.RequestsPerMinute = 3 })
	e.prov.fallback = stepText("ok")
	c := convOf(e.ask(idAlice, "", "1"))
	e.ask(idAlice, c, "2")
	e.ask(idAlice, c, "3")
	evs := e.ask(idAlice, c, "4")
	wantShape(t, evs, "done:error/rate_limited")
	if n := last(evs).Note; !strings.Contains(n, "3 requests per minute") || !strings.Contains(n, "about 60 seconds") {
		t.Errorf("note: %q", n)
	}
	// Other people have their own window.
	wantShape(t, e.ask(idBob, "", "mine"), "conv text done:answer")
	e.clk.Advance(30 * time.Second)
	if n := last(e.ask(idAlice, c, "5")).Note; !strings.Contains(n, "about 30 seconds") {
		t.Errorf("note: %q", n)
	}
	e.clk.Advance(30 * time.Second)
	wantShape(t, e.ask(idAlice, c, "6"), "conv text done:answer")
	// A refused request does not extend the wait; the window slides.
	wantShape(t, e.ask(idAlice, c, "7"), "conv text done:answer")
	wantShape(t, e.ask(idAlice, c, "8"), "conv text done:answer")
	wantShape(t, e.ask(idAlice, c, "9"), "done:error/rate_limited")
}

func TestUnlimitedByDefault(t *testing.T) {
	e := newEnv(t)
	e.prov.fallback = stepText("ok")
	c := convOf(e.ask(idAlice, "", "1"))
	for i := range 60 {
		if d := last(e.ask(idAlice, c, fmt.Sprint(i))); d.End != EndAnswer {
			t.Fatalf("turn %d: %+v", i, d)
		}
	}
}

func TestTokensPerDay(t *testing.T) {
	e := newEnv(t, func(c *Config, _ *Options) { c.Limits.TokensPerDay = 100 })
	e.prov.fallback = stepText("ok") // 15 tokens a call
	c := convOf(e.ask(idAlice, "", "1"))
	for i := 2; i <= 7; i++ {
		wantShape(t, e.ask(idAlice, c, fmt.Sprint(i)), "conv text done:answer")
	}
	evs := e.ask(idAlice, c, "8")
	wantShape(t, evs, "done:error/rate_limited")
	if n := last(evs).Note; !strings.Contains(n, "100 tokens") || !strings.Contains(n, "00:00 UTC") || !strings.Contains(n, "14 hours") {
		t.Errorf("note: %q", n)
	}
	wantShape(t, e.ask(idBob, "", "x"), "conv text done:answer")
	e.clk.Advance(13*time.Hour + 59*time.Minute)
	wantShape(t, e.ask(idAlice, "", "9"), "done:error/rate_limited")
	e.clk.Advance(2 * time.Minute) // past midnight UTC
	wantShape(t, e.ask(idAlice, "", "10"), "conv text done:answer")
}

// ---- store ----

func TestPerIdentityEviction(t *testing.T) {
	e := newEnv(t)
	e.prov.fallback = stepText("ok")
	var cs []string
	for i := range maxConvsPerIdentity {
		cs = append(cs, convOf(e.ask(idAlice, "", fmt.Sprint("q", i))))
		e.clk.Advance(time.Minute)
	}
	e.ask(idAlice, cs[0], "touch the oldest")
	e.clk.Advance(time.Minute)
	d := convOf(e.ask(idAlice, "", "a fourth"))
	if _, ok := e.svc.Conversation(idAlice, cs[1]); ok {
		t.Error("the least recently used conversation survived")
	}
	for _, id := range append([]string{cs[0], d}, cs[2:]...) {
		if _, ok := e.svc.Conversation(idAlice, id); !ok {
			t.Errorf("%s was dropped", id)
		}
	}
	if len(e.svc.Conversations(idAlice)) != maxConvsPerIdentity {
		t.Error("more conversations than the cap")
	}
	// Bob is untouched by Alice's churn.
	b := convOf(e.ask(idBob, "", "mine"))
	e.ask(idAlice, "", "a fifth")
	if _, ok := e.svc.Conversation(idBob, b); !ok {
		t.Error("bob lost a conversation")
	}
}

func TestGlobalEviction(t *testing.T) {
	e := newEnv(t)
	e.prov.fallback = stepText("ok")
	var first, second string
	var ids []kube.Identity
	for i := range maxConvsTotal {
		id := kube.Identity{Username: fmt.Sprint("u", i), Groups: []string{"k9w:editor"}}
		ids = append(ids, id)
		c := convOf(e.ask(id, "", "q"))
		switch i {
		case 0:
			first = c
		case 1:
			second = c
		}
		e.clk.Advance(time.Second)
	}
	if len(e.svc.convs) != maxConvsTotal {
		t.Fatalf("%d conversations", len(e.svc.convs))
	}
	e.ask(kube.Identity{Username: "newcomer", Groups: []string{"k9w:editor"}}, "", "q")
	if len(e.svc.convs) != maxConvsTotal {
		t.Errorf("%d conversations after the 101st", len(e.svc.convs))
	}
	if _, ok := e.svc.Conversation(ids[0], first); ok {
		t.Error("the least recently used conversation of the process survived")
	}
	if _, ok := e.svc.Conversation(ids[1], second); !ok {
		t.Error("the second oldest was dropped")
	}
}

func TestIdleExpiry(t *testing.T) {
	e := newEnv(t)
	e.prov.fallback = stepText("ok")
	c := convOf(e.ask(idAlice, "", "q"))
	e.clk.Advance(29 * time.Minute)
	e.ask(idAlice, c, "still here")
	e.clk.Advance(29 * time.Minute) // 58 minutes in all, 29 since the last use
	if _, ok := e.svc.Conversation(idAlice, c); !ok {
		t.Fatal("expired too early")
	}
	e.clk.Advance(2 * time.Minute)
	if _, ok := e.svc.Conversation(idAlice, c); ok {
		t.Error("an idle conversation survived 31 minutes")
	}
	if len(e.svc.Conversations(idAlice)) != 0 {
		t.Error("listed after expiry")
	}
	wantShape(t, e.ask(idAlice, c, "hello?"), "done:error/not_found")
}

func TestSizeCap(t *testing.T) {
	e := newEnv(t)
	huge := strings.Repeat("x", maxConvBytes/2-3000)
	// The summary calls of compaction fail here: this test is about the cap.
	noSummary := func(step provStep) provStep {
		return func(ctx context.Context, req Request, on func(string)) (*Response, error) {
			if req.System == compactSystem {
				return nil, &ProviderError{Code: "bad_request", Status: 400, Message: "no"}
			}
			return step(ctx, req, on)
		}
	}
	e.prov.fallback = noSummary(stepText(huge))
	c := convOf(e.ask(idAlice, "", "one"))
	wantShape(t, e.ask(idAlice, c, "two"), "conv text done:answer")
	// The third answer would pass the cap: the turn ends with a note.
	evs := e.ask(idAlice, c, "three")
	d := last(evs)
	if d.End != EndLimit || !strings.Contains(d.Note, "new conversation") {
		t.Fatalf("done: %s %+v", shape(evs), d)
	}
	snap, _ := e.svc.Conversation(idAlice, c)
	if n := snap.Items[len(snap.Items)-1]; n.Kind != ItemNote || len(snap.Items) != 6 {
		t.Errorf("items: %+v", snap.Items)
	}
	// The history stayed valid and a small answer still fits.
	e.prov.fallback = noSummary(stepText("small"))
	wantShape(t, e.ask(idAlice, c, "four"), "conv text done:answer")
	// A message that does not fit is refused before the model is called.
	before := e.prov.calls()
	evs = e.ask(idAlice, c, strings.Repeat("y", 8000))
	wantShape(t, evs, "conv done:limit")
	if e.prov.calls() != before {
		t.Error("a message over the cap reached the model")
	}
	// Other conversations are not affected.
	wantShape(t, e.ask(idAlice, "", "fresh"), "conv text done:answer")
}

func TestDropUser(t *testing.T) {
	e := newEnv(t)
	e.put("apps/v1/deployments", "default", "web", deployment(3))
	c, conv := e.proposal(actionJSON("restart", "apps/v1/deployments", "default", "web", ""))
	e.prov.fallback = stepText("ok")
	other := convOf(e.ask(idAlice, "", "second"))
	b := convOf(e.ask(idBob, "", "bob's"))
	e.svc.DropUser("alice")
	if len(e.svc.Conversations(idAlice)) != 0 {
		t.Error("alice still has conversations")
	}
	for _, id := range []string{conv, other} {
		if _, ok := e.svc.Conversation(idAlice, id); ok {
			t.Errorf("%s survived", id)
		}
	}
	if _, ok := e.svc.Conversation(idBob, b); !ok {
		t.Error("bob lost his conversation")
	}
	if _, err := e.svc.BeginProposal(idAlice, c.ID, exOf(c)); err == nil {
		t.Error("a proposal of a dropped user can begin")
	}
	e.svc.DropUser("nobody") // harmless
}
