package alerts

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

// shownDirect is a private chat environment with its store open to faults,
// called without the update loop.
func shownDirect(t *testing.T) (*env, *faultStore, *client) {
	t.Helper()
	fs := &faultStore{}
	e, _ := newBotPrivateEnv(t, func(o *Options) { o.Backend = fs })
	c, err := newClient(e.tg.URL, testToken, e.s.o.HTTPClient)
	if err != nil {
		t.Fatal(err)
	}
	return e, fs, c
}

func revealing(e *env, data map[string][]byte, err error) {
	e.s.SetReveal(func(context.Context, SecretTicket) (map[string][]byte, error) { return data, err })
}

func shownNotes(t *testing.T, e *env, notes ...shownMessage) {
	t.Helper()
	if err := e.s.mutatePrivate(t.Context(), func(st *privateState, _ time.Time) error {
		st.Shown = append(st.Shown, notes...)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSecretValuesWithoutAReaderAreSentAsALink(t *testing.T) {
	e, _, c := shownDirect(t)
	if e.s.sendSecretValues(t.Context(), c, "h", 700, 0, SecretTicket{}, "") {
		t.Fatal("handled without a reader")
	}
	if n := len(e.tg.messages()); n != 0 {
		t.Fatalf("sent %d messages", n)
	}
	if got := (&RevealRefused{Reason: "no rights"}).Error(); got != "alerts: reveal refused: no rights" {
		t.Fatal(got)
	}
	if got := e.s.shownFor(); got != time.Minute {
		t.Fatalf("messages are kept %v by default", got)
	}
}

func TestSecretValuesSendsThePrefixFirstAndLogsASendFailure(t *testing.T) {
	e, _, c := shownDirect(t)
	revealing(e, map[string][]byte{"k": []byte("v")}, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if !e.s.sendSecretValues(ctx, c, "h", 700, 5, SecretTicket{Namespace: "a", Name: "s"}, "Verified.\n") {
		t.Fatal("not handled")
	}
	m := e.tg.messages()
	if len(m) != 2 || m[0].Text != "Verified." || !strings.Contains(m[1].Text, "a/s") || !m[1].Guarded {
		t.Fatalf("messages: %+v", m)
	}
	e.tg.mu.Lock()
	e.tg.fail["sendMessage"] = "Bad Request: blocked"
	e.tg.mu.Unlock()
	if !e.s.sendSecretValues(ctx, c, "h", 700, 5, SecretTicket{Namespace: "a", Name: "s"}, "") {
		t.Fatal("a failed send must not fall back to a link")
	}
	if !strings.Contains(e.logs.String(), "cannot send to a private chat") {
		t.Fatal(e.logs.String())
	}
}

func TestSecretValuesThatCannotBeNotedAreDeletedAtOnce(t *testing.T) {
	e, _, c := shownDirect(t)
	revealing(e, map[string][]byte{"k": []byte("v")}, nil)
	full := make([]shownMessage, maxShown)
	for i := range full {
		full[i] = shownMessage{Bot: "h", Chat: 1, Message: int64(i + 1), DeleteAt: e.clock.now().Add(time.Hour)}
	}
	shownNotes(t, e, full...)
	if !e.s.sendSecretValues(t.Context(), c, "h", 700, 0, SecretTicket{Namespace: "a", Name: "s"}, "") {
		t.Fatal("not handled")
	}
	msgs, del := e.tg.messages(), e.tg.deletedMessages()
	if len(del) != 1 || del[0].MessageID != msgs[0].ID || msgs[len(msgs)-1].Text != privateUnavailableHTML {
		t.Fatalf("deleted %+v, sent %+v", del, msgs)
	}
}

func TestResumeShownWithUnreadableRecordsIsLogged(t *testing.T) {
	e, fs, c := shownDirect(t)
	fs.reset(map[string][]byte{keyPrivate: []byte("{")})
	e.s.resumeShown(t.Context(), c, tokenHash(testToken))
	if !strings.Contains(e.logs.String(), "cannot read the messages to delete") {
		t.Fatal(e.logs.String())
	}
}

func TestDeleteShownStopsWithItsContext(t *testing.T) {
	e, _, c := shownDirect(t)
	sm := shownMessage{Bot: "h", Chat: 700, Message: 9, DeleteAt: e.clock.now().Add(time.Hour)}
	shownNotes(t, e, sm)

	// Already stopped: the failed call is not retried.
	done, stop := context.WithCancel(t.Context())
	stop()
	e.s.deleteShown(done, c, sm)

	// Stopped while waiting to try again: the note stays for the next leader.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	e.tg.mu.Lock()
	e.tg.onCall = func(method, _, _ string, _ int64, _ []button) (bool, int, string, int) {
		if method == "deleteMessage" {
			time.AfterFunc(20*time.Millisecond, cancel)
			return true, http.StatusInternalServerError, "try later", 0
		}
		return false, 0, "", 0
	}
	e.tg.mu.Unlock()
	start := time.Now()
	e.s.deleteShown(ctx, c, sm)
	if time.Since(start) > 900*time.Millisecond {
		t.Fatal("waited for the retry although the context ended")
	}
	if shownLeft(t, e) != 1 {
		t.Fatal("the note of an undeleted message is gone")
	}
}

func TestDeleteShownForgetsOnlyNotedMessages(t *testing.T) {
	e, fs, c := shownDirect(t)
	shownNotes(t, e, shownMessage{Bot: "h", Chat: 700, Message: 1, DeleteAt: e.clock.now().Add(time.Hour)})
	_, saves := fs.counts()
	e.s.deleteShown(t.Context(), c, shownMessage{Bot: "h", Chat: 700, Message: 2})
	if _, after := fs.counts(); after != saves {
		t.Fatal("wrote although nothing was noted")
	}
	fs.mu.Lock()
	fs.failLoad = fs.loads + 1
	fs.mu.Unlock()
	e.s.deleteShown(t.Context(), c, shownMessage{Bot: "h", Chat: 700, Message: 1})
	if !strings.Contains(e.logs.String(), "cannot forget a deleted message") {
		t.Fatal(e.logs.String())
	}
}

// mmShownDirect is shownDirect with a Mattermost-compatible bot.
func mmShownDirect(t *testing.T) (*env, *fakeMM, *faultStore, *mmMessenger) {
	t.Helper()
	fs := &faultStore{}
	e, fm, _ := newMMEnv(t, func(o *Options) { o.Backend = fs })
	openMMGate(e.s.mmGateFor(tokenHash(testMMToken)))
	c, err := newMMClientWithPolicy(fm.URL, "", testMMToken, e.s.mmHTTP, e.s.mmWSHTTP, e.s.mmNetPolicy(), e.s.mmGateFor(tokenHash(testMMToken)))
	if err != nil {
		t.Fatal(err)
	}
	return e, fm, fs, &mmMessenger{c: c, botUserID: testMMBotID}
}

func mmPostTexts(fm *fakeMM) []string {
	var out []string
	for _, p := range fm.allPosts() {
		out = append(out, p.Message)
	}
	return out
}

func TestMMSecretValuesRefusalsAndReadFailures(t *testing.T) {
	e, fm, _, m := mmShownDirect(t)
	tk := SecretTicket{Cluster: "c", Namespace: "a", Name: "s"}
	if e.s.sendMMSecretValues(t.Context(), m, testMMDMChan, tk, "") {
		t.Fatal("handled without a reader")
	}
	revealing(e, nil, &RevealRefused{Reason: "secrets are forbidden"})
	if !e.s.sendMMSecretValues(t.Context(), m, testMMDMChan, tk, "") {
		t.Fatal("not handled")
	}
	revealing(e, nil, errors.New("down"))
	if !e.s.sendMMSecretValues(t.Context(), m, testMMDMChan, tk, "") {
		t.Fatal("not handled")
	}
	got := mmPostTexts(fm)
	if len(got) != 2 || !strings.Contains(got[0], "secrets are forbidden") || got[1] != mmUnavailableText {
		t.Fatalf("posts: %q", got)
	}
	if !strings.Contains(e.logs.String(), "cannot read a Secret for a direct message") {
		t.Fatal(e.logs.String())
	}
}

func TestMMSecretValuesFallBackPrefixAndSendFailure(t *testing.T) {
	e, fm, _, m := mmShownDirect(t)
	tk := SecretTicket{Cluster: "c", Namespace: "a", Name: "s"}
	revealing(e, map[string][]byte{"k": []byte(strings.Repeat("x", 4000))}, nil)
	if e.s.sendMMSecretValues(t.Context(), m, testMMDMChan, tk, "p") || len(fm.allPosts()) != 0 {
		t.Fatal("values too long for a post must go as a link")
	}
	revealing(e, map[string][]byte{}, nil)
	if !e.s.sendMMSecretValues(t.Context(), m, testMMDMChan, tk, "Verified.\n") {
		t.Fatal("not handled")
	}
	got := mmPostTexts(fm)
	if len(got) != 2 || got[0] != "Verified." || !strings.Contains(got[1], "It has no values.") {
		t.Fatalf("posts: %q", got)
	}
	fm.mu.Lock()
	fm.onREST = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPost && r.URL.Path == "/api/v4/posts" {
			w.WriteHeader(http.StatusInternalServerError)
			return true
		}
		return false
	}
	fm.mu.Unlock()
	if !e.s.sendMMSecretValues(t.Context(), m, testMMDMChan, tk, "") {
		t.Fatal("a failed post must not fall back to a link")
	}
	if !strings.Contains(e.logs.String(), "cannot send Secret values to a direct message") {
		t.Fatal(e.logs.String())
	}
}

func TestMMSecretValuesThatCannotBeNotedAreDeletedAtOnce(t *testing.T) {
	e, fm, _, m := mmShownDirect(t)
	revealing(e, map[string][]byte{"k": []byte("v")}, nil)
	full := make([]shownMessage, maxShown)
	for i := range full {
		full[i] = shownMessage{Bot: "h", Chat: 1, Message: int64(i + 1), DeleteAt: e.clock.now().Add(time.Hour)}
	}
	shownNotes(t, e, full...)
	if !e.s.sendMMSecretValues(t.Context(), m, testMMDMChan, SecretTicket{Namespace: "a", Name: "s"}, "") {
		t.Fatal("not handled")
	}
	posts := fm.allPosts()
	if len(fm.allDeleted()) != 1 || fm.allDeleted()[0] != posts[0].ID || posts[len(posts)-1].Message != mmUnavailableText {
		t.Fatalf("deleted %v, posted %+v", fm.allDeleted(), posts)
	}
}

func TestResumeMMShown(t *testing.T) {
	e, fm, fs, m := mmShownDirect(t)
	tok := tokenHash(testMMToken)
	shownNotes(t, e,
		shownMessage{Bot: tok, MMPost: "mine", DeleteAt: e.clock.now()},
		shownMessage{Bot: "other", MMPost: "theirs", DeleteAt: e.clock.now()})
	e.s.resumeMMShown(t.Context(), m.c, tok)
	waitFor(t, "the post of this bot is deleted", func() bool { return len(fm.allDeleted()) == 1 })
	e.s.wg.Wait()
	if got := fm.allDeleted(); got[0] != "mine" {
		t.Fatalf("deleted %v", got)
	}
	e.clock.add(10 * time.Second)
	fs.reset(map[string][]byte{keyPrivate: []byte("{")})
	e.s.resumeMMShown(t.Context(), m.c, tok)
	if !strings.Contains(e.logs.String(), "cannot read the messages to delete") {
		t.Fatal(e.logs.String())
	}
	none := newEnv(t, nil) // no token key: nothing to resume, nothing to say
	none.s.resumeMMShown(t.Context(), m.c, tok)
	if none.logs.String() != "" {
		t.Fatal(none.logs.String())
	}
}

func TestDeleteMMShownRefusalsAndStops(t *testing.T) {
	e, fm, fs, m := mmShownDirect(t)
	status := http.StatusForbidden
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	fm.mu.Lock()
	fm.onREST = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodDelete {
			return false
		}
		if status >= 500 {
			time.AfterFunc(20*time.Millisecond, cancel)
		}
		w.WriteHeader(status)
		return true
	}
	fm.mu.Unlock()
	sm := shownMessage{Bot: "h", MMPost: "p1", DeleteAt: e.clock.now().Add(time.Hour)}
	shownNotes(t, e, sm)

	// Refused for good: said once and forgotten.
	e.s.deleteMMShown(t.Context(), m.c, sm)
	if shownLeft(t, e) != 0 || !strings.Contains(e.logs.String(), "refused to delete a post") {
		t.Fatal("a refusal: ", e.logs.String())
	}
	// Nothing noted: nothing written.
	status = http.StatusNotFound
	_, saves := fs.counts()
	e.s.deleteMMShown(t.Context(), m.c, sm)
	if _, after := fs.counts(); after != saves {
		t.Fatal("wrote although nothing was noted")
	}
	// The note cannot be removed.
	fs.mu.Lock()
	fs.failLoad = fs.loads + 1
	fs.mu.Unlock()
	e.s.deleteMMShown(t.Context(), m.c, sm)
	if !strings.Contains(e.logs.String(), "cannot forget a deleted post") {
		t.Fatal(e.logs.String())
	}
	shownNotes(t, e, sm)
	// Unreachable: waits, and stops with the context, keeping the note.
	status = http.StatusBadGateway
	start := time.Now()
	e.s.deleteMMShown(ctx, m.c, sm)
	e.s.deleteMMShown(ctx, m.c, sm) // already stopped
	if time.Since(start) > 900*time.Millisecond || shownLeft(t, e) != 1 {
		t.Fatal("stop while retrying")
	}
}
