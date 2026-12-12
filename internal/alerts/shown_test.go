package alerts

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
)

func shownEnv(t *testing.T, keep time.Duration, data map[string][]byte, rerr error) (*env, *[]SecretTicket) {
	t.Helper()
	e, _ := newBotPrivateEnv(t, func(o *Options) { o.ShownFor, o.PublicURL = keep, "https://k9w.example.com" })
	var asked []SecretTicket
	e.s.SetReveal(func(_ context.Context, tk SecretTicket) (map[string][]byte, error) {
		asked = append(asked, tk)
		return data, rerr
	})
	enablePrivateSecrets(t, e, primaryID, true)
	st, err := e.s.Settings(t.Context(), primaryID)
	if err != nil {
		t.Fatal(err)
	}
	st.SecretsInChat = true
	if _, err := e.s.PutSettings(t.Context(), primaryID, st); err != nil {
		t.Fatal(err)
	}
	pairAccount(t, e, "alice", "uid-alice", 700)
	e.deliver(t, privateUpdate(700, "123456"))
	return e, &asked
}

func deletedIDs(e *env) []int64 {
	e.tg.mu.Lock()
	defer e.tg.mu.Unlock()
	var out []int64
	for _, d := range e.tg.deleted {
		out = append(out, d.MessageID)
	}
	return out
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out: %s", what)
}

func shownLeft(t *testing.T, e *env) int {
	t.Helper()
	e.clock.add(10 * time.Second) // past the cached copy of the store
	st, err := e.s.readPrivate(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return len(st.Shown)
}

func TestSecretValuesInChatAreDeleted(t *testing.T) {
	e, asked := shownEnv(t, 50*time.Millisecond, map[string][]byte{"password": []byte("p<w>"), "key.bin": {0, 1, 2}, "empty": nil}, nil)
	before := len(deletedIDs(e))
	e.deliver(t, privateUpdate(700, "/secret app/db-pass"))
	m := last(t, e)
	for _, want := range []string{"app/db-pass", "<code>p&lt;w&gt;</code>", "binary, 3 bytes", "(empty)", "is deleted in"} {
		if !strings.Contains(m.Text, want) {
			t.Errorf("no %q in %s", want, m.Text)
		}
	}
	if !m.Guarded || strings.Contains(m.Text, "#tgsecret=") || len(*asked) != 1 || (*asked)[0].Username != "alice" || (*asked)[0].Name != "db-pass" {
		t.Fatalf("asked %+v, message %s", *asked, m.Text)
	}
	eventually(t, "the message is deleted", func() bool { return len(deletedIDs(e)) == before+1 })
	eventually(t, "the note is gone", func() bool { return shownLeft(t, e) == 0 })
	for _, ev := range e.audit.events {
		if strings.Contains(ev.Detail, "p<w>") {
			t.Fatal("a value in the audit log")
		}
	}
}

func TestSecretValuesAreDeletedAfterARestart(t *testing.T) {
	e, _ := shownEnv(t, time.Hour, map[string][]byte{"password": []byte("pw")}, nil)
	e.deliver(t, privateUpdate(700, "/secret app/db-pass"))
	if shownLeft(t, e) != 1 {
		t.Fatal("the message is not noted")
	}
	before := len(deletedIDs(e))
	c, err := e.s.clientCtx(t.Context(), primaryID)
	if err != nil {
		t.Fatal(err)
	}
	// A new leader finds the note; its time has passed.
	e.clock.add(2 * time.Hour)
	e.s.resumeShown(t.Context(), c, "another-bot")
	e.s.resumeShown(t.Context(), c, tokenHash(testToken))
	eventually(t, "deleted by the new leader", func() bool { return len(deletedIDs(e)) == before+1 && shownLeft(t, e) == 0 })
}

func TestSecretValuesFallBackAndRefuse(t *testing.T) {
	e, _ := shownEnv(t, time.Hour, map[string][]byte{"big": []byte(strings.Repeat("x", 5000))}, nil)
	e.deliver(t, privateUpdate(700, "/secret app/big"))
	if !strings.Contains(last(t, e).Text, "#tgsecret=") {
		t.Fatalf("too long for a message: %s", last(t, e).Text)
	}
	e, _ = shownEnv(t, time.Hour, nil, &RevealRefused{Reason: "secrets <x> is forbidden"})
	e.deliver(t, privateUpdate(700, "/secret app/db-pass"))
	if m := last(t, e).Text; !strings.Contains(m, "secrets &lt;x&gt; is forbidden") || shownLeft(t, e) != 0 {
		t.Fatalf("refused: %s", m)
	}
	e, _ = shownEnv(t, time.Hour, nil, errors.New("down"))
	e.deliver(t, privateUpdate(700, "/secret app/db-pass"))
	if last(t, e).Text != privateUnavailableHTML {
		t.Fatalf("down: %s", last(t, e).Text)
	}
	e, _ = shownEnv(t, time.Hour, map[string][]byte{}, nil)
	e.deliver(t, privateUpdate(700, "/secret app/none"))
	if !strings.Contains(last(t, e).Text, "no values") {
		t.Fatalf("empty Secret: %s", last(t, e).Text)
	}
	// Telegram refuses the deletion for good: the person is told to do it.
	e, _ = shownEnv(t, 20*time.Millisecond, map[string][]byte{"password": []byte("pw")}, nil)
	e.tg.mu.Lock()
	e.tg.fail["deleteMessage"] = "Bad Request: message can't be deleted"
	e.tg.mu.Unlock()
	e.deliver(t, privateUpdate(700, "/secret app/db-pass"))
	eventually(t, "the person is told", func() bool { return strings.Contains(last(t, e).Text, "Please delete it yourself") })
	eventually(t, "not tried for ever", func() bool { return shownLeft(t, e) == 0 })
}

func TestProposalMessage(t *testing.T) {
	e, _ := newBotPrivateEnv(t, func(o *Options) { o.PublicURL = "https://k9w.example.com" })
	pairAccount(t, e, "alice", "uid-alice", 700)
	e.deliver(t, privateUpdate(700, "123456"))
	from, to := int32(1), int32(3)
	card := &ai.Card{
		ID: "c1", Kind: ai.ActionScale, GVR: "apps/v1/deployments", Namespace: "web", Name: "api", ReplicasFrom: &from, ReplicasTo: &to,
		Executable: true, Warnings: []string{"a <large> jump"}, Expires: e.s.now().Add(10 * time.Minute).Format(time.RFC3339),
	}
	e.ai.answer = Answer{Conv: "conv1", Proposal: card}
	e.deliver(t, privateUpdate(700, "scale api to 3"))
	m := last(t, e)
	for _, want := range []string{"not applied yet", "deployments/api", "1 → 3", "a &lt;large&gt; jump", "within 10 minutes"} {
		if !strings.Contains(m.Text, want) {
			t.Errorf("no %q in %s", want, m.Text)
		}
	}
	if len(m.Buttons) != 1 || m.Buttons[0].URL != "https://k9w.example.com/#ai=conv1" || m.Buttons[0].Text != "Review in k9w" {
		t.Fatalf("buttons: %+v", m.Buttons)
	}
	if e.s.proposalURL("prod", "c") != "https://k9w.example.com/c/prod/#ai=c" || e.s.proposalURL("prod", "") != "" {
		t.Fatal("proposalURL")
	}

	now := e.s.now()
	doc := func(n string) string { return "spec:\n  size: " + n + "\n" }
	apply := formatProposal(&ai.Card{Kind: ai.ActionApply, GVR: "v1/configmaps", Name: "c", Before: doc("1"), After: doc("2"), Executable: true}, primaryID, "", false, now)
	if !strings.Contains(apply, "-   size: 1\n+   size: 2") || !strings.Contains(apply, "/history") {
		t.Errorf("apply: %s", apply)
	}
	long := formatProposal(&ai.Card{Kind: ai.ActionApply, Before: "a: 1\n", After: "a:\n" + strings.Repeat("- "+strings.Repeat("x", 150)+"\n", 50), Executable: true}, primaryID, "", true, now)
	if !strings.Contains(long, "more lines in k9w") || units(long) > maxMessage {
		t.Errorf("long: %d", units(long))
	}
	hidden := formatProposal(&ai.Card{Kind: ai.ActionApply, Before: "password: aaaaaa\n", After: "password: bbbbbb\n", Executable: true}, primaryID, "", true, now)
	if strings.Contains(hidden, "aaaaaa") || !strings.Contains(hidden, "look like credentials") {
		t.Errorf("hidden: %s", hidden)
	}
	helm := formatProposal(&ai.Card{Kind: ai.ActionHelmRollback, Name: "rel", RevisionFrom: 4, RevisionTo: 3, Blocked: "this server is read-only"}, primaryID, "", true, now)
	if !strings.Contains(helm, "4 → 3") || !strings.Contains(helm, "this server is read-only") || strings.Contains(helm, "approve") {
		t.Errorf("helm: %s", helm)
	}
	if !strings.Contains(formatProposal(&ai.Card{Kind: "new"}, primaryID, "", true, now), "<b>Change</b>") {
		t.Error("unknown kind")
	}

	// A proposal never reaches a group.
	e.linkGroup(t)
	n := len(e.tg.sent)
	e.s.answerOne(t.Context(), ask{cluster: primaryID, chat: formatTGID(groupID), user: tgUser{ID: 7}, text: "q"})
	for _, m := range e.tg.sent[n:] {
		if strings.Contains(m.Text, "Proposed change") {
			t.Fatal("a proposal in the group")
		}
	}
}
