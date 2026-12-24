package alerts

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/events"
	"github.com/QuanBlue/k9w/internal/store"
)

type fakePrivateAuth struct {
	mu       sync.Mutex
	accounts map[string]AccountInfo
	accErr   map[string]error
	validOTP map[string]string
	usedOTP  map[string]bool
	totpErr  map[string]error
}

func newFakePrivateAuth() *fakePrivateAuth {
	return &fakePrivateAuth{
		accounts: map[string]AccountInfo{
			"alice": {
				Username: "alice", ID: "uid-alice", Groups: []string{"k9w:admin"},
				SessionEpoch: 1, TOTPEnabled: true, TOTPFingerprint: "fp-alice-1",
			},
			"bob": {
				Username: "bob", ID: "uid-bob", Groups: []string{"k9w:viewer"},
				SessionEpoch: 1, TOTPEnabled: false, TOTPFingerprint: "",
			},
		},
		accErr:   map[string]error{},
		validOTP: map[string]string{"alice": "123456"},
		usedOTP:  map[string]bool{},
		totpErr:  map[string]error{},
	}
}

func (f *fakePrivateAuth) Account(_ context.Context, username string) (AccountInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.accErr[username]; err != nil {
		return AccountInfo{}, err
	}
	a, ok := f.accounts[username]
	if !ok {
		return AccountInfo{}, ErrAccountInactive
	}
	return a, nil
}

func (f *fakePrivateAuth) VerifyTOTP(_ context.Context, username, code string) (AccountInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.totpErr[username]; err != nil {
		return AccountInfo{}, err
	}
	if err := f.accErr[username]; err != nil {
		return AccountInfo{}, err
	}
	a, ok := f.accounts[username]
	if !ok {
		return AccountInfo{}, ErrAccountInactive
	}
	if !a.TOTPEnabled {
		return AccountInfo{}, ErrTOTPNotEnrolled
	}
	key := username + ":" + code
	if f.validOTP[username] != code || f.usedOTP[key] {
		return AccountInfo{}, ErrInvalidOTP
	}
	f.usedOTP[key] = true
	return a, nil
}

func nextUID() int64 {
	updateSeq++
	return updateSeq
}

func privateUpdate(tgID int64, text string) tgUpdate {
	return update(tgID, tgID, text)
}

func newBotPrivateEnv(t *testing.T, change func(*Options)) (*env, *fakePrivateAuth) {
	t.Helper()
	fa := newFakePrivateAuth()
	e := newEnv(t, func(o *Options) {
		o.TokenKey = bytes.Repeat([]byte{0x44}, store.KeySize)
		o.Auth = fa
		if change != nil {
			change(o)
		}
	})
	return e, fa
}

func enablePrivateSecrets(t *testing.T, e *env, cluster string, on bool) {
	t.Helper()
	st, err := e.s.Settings(t.Context(), cluster)
	if err != nil {
		t.Fatal(err)
	}
	st.PrivateSecrets = on
	if _, err := e.s.PutSettings(t.Context(), cluster, st); err != nil {
		t.Fatal(err)
	}
}

func pairAccount(t *testing.T, e *env, username, uid string, tgID int64) {
	t.Helper()
	code, _, err := e.s.StartPairing(t.Context(), username, uid)
	if err != nil {
		t.Fatal(err)
	}
	e.deliver(t, privateUpdate(tgID, "/pair "+code))
	if _, err := e.s.ConfirmPairing(t.Context(), username, uid, tgID); err != nil {
		t.Fatal(err)
	}
}

func TestPrivateChatFilteringAndPairingFlow(t *testing.T) {
	ctx := t.Context()
	e, _ := newBotPrivateEnv(t, nil)
	e.linkGroup(t)

	// Private message with chat.id != from.id is ignored completely.
	e.deliver(t, update(700, 701, "hello"))
	// Private message from GroupAnonymousBot or another bot is ignored completely.
	anonPriv := privateUpdate(1087968824, "hello")
	anonPriv.Message.From.IsBot = true
	anonPriv.Message.From.Username = "GroupAnonymousBot"
	botPriv := privateUpdate(900, "/start")
	botPriv.Message.From.IsBot = true
	botPriv.Message.From.Username = "somebot"
	e.deliver(t, anonPriv, botPriv)
	if got := e.tg.messages(); len(got) != 0 {
		t.Fatalf("expected ignored private msgs, got %+v", got)
	}

	// Real unpaired private chat gets pairing steps (not "not linked") on free text, /start, /help, /lock, /secret, /new, /unknown, 6 digits.
	for _, msg := range []string{"hello", "/start", "/help", "/lock", "/secret default/s", "/new", "/other", "123456"} {
		e.deliver(t, privateUpdate(700, msg))
		m := last(t, e)
		if !strings.Contains(m.Text, "Pair your Telegram account") || strings.Contains(m.Text, "Chat not linked") {
			t.Fatalf("unpaired %q got: %s", msg, m.Text)
		}
	}
	// The 6-digit message was deleted best-effort.
	if del := e.tg.deletedMessages(); len(del) == 0 {
		t.Fatal("expected 6-digit message to be deleted")
	}
	// Unpaired /unpair says not paired.
	e.deliver(t, privateUpdate(700, "/unpair"))
	if !strings.Contains(last(t, e).Text, "not paired") {
		t.Fatalf("unpaired /unpair: %s", last(t, e).Text)
	}

	// /pair sent in a group is deleted best-effort and rejected, never claiming the code.
	code, _, err := e.s.StartPairing(ctx, "alice", "uid-alice")
	if err != nil {
		t.Fatal(err)
	}
	delBefore := len(e.tg.deletedMessages())
	e.deliver(t, update(groupID, 700, "/pair "+code))
	if len(e.tg.deletedMessages()) != delBefore+1 {
		t.Fatal("expected group /pair to be deleted")
	}
	if !strings.Contains(last(t, e).Text, "private chat") {
		t.Fatalf("group /pair reply: %s", last(t, e).Text)
	}
	if m := last(t, e); strings.Contains(m.Text, code) || !strings.Contains(m.Text, "cancelled") || strings.Contains(m.Text, "could not delete") ||
		len(m.Buttons) != 1 || m.Buttons[0].URL != "https://t.me/k9w_test_bot?start=pair" {
		t.Fatalf("group /pair answer: %+v", m)
	}
	// The code was seen by the group: it is void, also in the private chat.
	if st, _ := e.s.GetPairingStatus(ctx, "alice", "uid-alice"); st.Pending != nil {
		t.Fatalf("group /pair left the code usable: %+v", st)
	}
	// The button opens the private chat with the pairing steps.
	e.deliver(t, privateUpdate(700, "/start pair"))
	if !strings.Contains(last(t, e).Text, "Pair your Telegram account") {
		t.Fatalf("/start pair: %s", last(t, e).Text)
	}
	// A bot that may not delete says so. An unknown code voids nothing.
	e.tg.mu.Lock()
	e.tg.fail["deleteMessage"] = "Bad Request: message can't be deleted"
	e.tg.mu.Unlock()
	e.deliver(t, update(groupID, 700, "/pair WRONGCODE"))
	if m := last(t, e); !strings.Contains(m.Text, "could not delete") || strings.Contains(m.Text, "cancelled") {
		t.Fatalf("undeleted group /pair: %+v", m)
	}
	e.tg.mu.Lock()
	delete(e.tg.fail, "deleteMessage")
	e.tg.mu.Unlock()
	// A 6-digit code for the bot is deleted too and never becomes a question.
	asked := aiQuestions(e.ai)
	delBefore = len(e.tg.deletedMessages())
	e.deliver(t, update(groupID, 700, "/ask 123 456"))
	if m := last(t, e); !strings.Contains(m.Text, "Send codes in a private chat") || len(e.tg.deletedMessages()) != delBefore+1 || aiQuestions(e.ai) != asked {
		t.Fatalf("code in the group: %+v", m)
	}
	if code, _, err = e.s.StartPairing(ctx, "alice", "uid-alice"); err != nil {
		t.Fatal(err)
	}

	// Empty /pair in private chat deletes and shows pairing steps.
	e.deliver(t, privateUpdate(700, "/pair"))
	if !strings.Contains(last(t, e).Text, "Pair your Telegram account") {
		t.Fatalf("empty /pair: %s", last(t, e).Text)
	}

	// Wrong /pair codes trigger rate limit after 5 tries, and never echo the code.
	for i := range 5 {
		e.deliver(t, privateUpdate(701, "/pair WRONGCODE"))
		if i < 4 && !strings.Contains(last(t, e).Text, "Invalid pairing code") {
			t.Fatalf("wrong pair %d: %s", i, last(t, e).Text)
		}
		if strings.Contains(last(t, e).Text, "WRONGCODE") {
			t.Fatal("reply leaked pair code")
		}
	}
	if !strings.Contains(last(t, e).Text, "Too many wrong codes") {
		t.Fatalf("expected pair rate limit: %s", last(t, e).Text)
	}
	// Rate-limited user gets denied even with the real code.
	e.deliver(t, privateUpdate(701, "/pair "+code))
	if !strings.Contains(last(t, e).Text, "Too many wrong codes") {
		t.Fatalf("expected rate limit on real code: %s", last(t, e).Text)
	}

	// Valid /pair in private chat claims code, deletes message, asks to confirm in k9w.
	delBefore = len(e.tg.deletedMessages())
	e.deliver(t, privateUpdate(700, "/pair "+code))
	if len(e.tg.deletedMessages()) != delBefore+1 {
		t.Fatal("expected private /pair message deleted")
	}
	if !strings.Contains(last(t, e).Text, "700") || !strings.Contains(last(t, e).Text, "alice") {
		t.Fatalf("valid /pair reply: %s", last(t, e).Text)
	}
	if _, err := e.s.ConfirmPairing(ctx, "alice", "uid-alice", 700); err != nil {
		t.Fatal(err)
	}
	// Already paired TG user trying /pair again gets ErrAlreadyPaired message.
	code2, _, _ := e.s.StartPairing(ctx, "bob", "uid-bob")
	e.deliver(t, privateUpdate(700, "/pair "+code2))
	if !strings.Contains(last(t, e).Text, "already paired") {
		t.Fatalf("already paired reply: %s", last(t, e).Text)
	}
	// No audit event ever contains pair codes.
	for _, ev := range e.audit.events {
		if strings.Contains(ev.Detail+ev.Name, code) || strings.Contains(ev.Detail+ev.Name, "WRONGCODE") {
			t.Fatalf("audit leaked pair code: %+v", ev)
		}
	}
}

func TestGroupSecretRefusalButtonAndMultiClusterPicker(t *testing.T) {
	ctx := t.Context()
	e, _ := newBotPrivateEnv(t, func(o *Options) {
		o.TokenFile = ""
		o.Clusters = func() []ClusterInfo {
			return []ClusterInfo{{ID: primaryID, Primary: true}, {ID: "prod"}, {ID: "other"}}
		}
	})
	if err := e.s.SetToken(ctx, primaryID, testToken, "root"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.SetToken(ctx, "prod", testToken, "root"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.SetToken(ctx, "other", testToken2, "root"); err != nil {
		t.Fatal(err)
	}
	e.linkClusterGroup(t, primaryID, groupID, "Ops")
	pairAccount(t, e, "alice", "uid-alice", 700)

	// GroupAnonymousBot refused on /secret.
	anonSec := update(groupID, 1087968824, "/secret default/db")
	anonSec.Message.From.IsBot = true
	anonSec.Message.From.Username = "GroupAnonymousBot"
	e.deliver(t, anonSec)
	if !strings.Contains(last(t, e).Text, "cannot request Secrets") {
		t.Fatalf("anon /secret: %s", last(t, e).Text)
	}

	// Bad /secret syntax -> usage.
	for _, bad := range []string{"/secret", "/secret badref", "/secret default/a/b", "/secret unknown default/s", "/secret default badref", "/secret a b c"} {
		e.deliver(t, update(groupID, 700, bad))
		if !strings.Contains(last(t, e).Text, "<b>Usage</b>") {
			t.Fatalf("bad %q: %s", bad, last(t, e).Text)
		}
	}

	// PrivateSecrets OFF -> tells user to open k9w and audits denied; says nothing about Secret existence.
	e.deliver(t, update(groupID, 700, "/secret default/db-pass"))
	if !strings.Contains(last(t, e).Text, "Open k9w") || len(last(t, e).Buttons) != 0 {
		t.Fatalf("off /secret: %+v", last(t, e))
	}
	if ev := e.audit.events[len(e.audit.events)-1]; ev.Action != audit.TelegramSecretRequest || ev.User != "alice" || ev.Outcome != audit.Denied {
		t.Fatalf("off audit: %+v", ev)
	}

	// Turn PrivateSecrets ON for primaryID.
	enablePrivateSecrets(t, e, primaryID, true)
	e.deliver(t, update(groupID, 700, "/secret default/db-pass"))
	m := last(t, e)
	if len(m.Buttons) != 1 || !strings.HasPrefix(m.Buttons[0].URL, "https://t.me/k9w_test_bot?start=v_") {
		t.Fatalf("group /secret button: %+v", m)
	}
	if strings.Contains(strings.ToLower(m.Text), "exists") || strings.Contains(strings.ToLower(m.Text), "not found") {
		t.Fatalf("group /secret leaked existence: %s", m.Text)
	}

	// Assistant refusal button: added when PrivateSecrets is ON and asker is not a bot.
	e.ai.answer = Answer{Conv: "c-ref", Text: "Secrets cannot be read here.", RefusedSecret: &SecretRef{Namespace: "app", Name: "api-key"}}
	e.deliver(t, update(groupID, 700, "/ask show me app/api-key"))
	m = last(t, e)
	if len(m.Buttons) == 0 || m.Buttons[0].Text != "View Secret privately" || !strings.HasPrefix(m.Buttons[0].URL, "https://t.me/k9w_test_bot?start=v_") {
		t.Fatalf("refusal button missing: %+v", m.Buttons)
	}
	// Invalid SecretRef from assistant does not attach button.
	e.ai.answer = Answer{Conv: "c-ref2", Text: "No.", RefusedSecret: &SecretRef{Namespace: "BAD NS", Name: "x"}}
	e.deliver(t, update(groupID, 700, "/ask bad ref"))
	if len(last(t, e).Buttons) > 0 && last(t, e).Buttons[0].Text == "View Secret privately" {
		t.Fatalf("unexpected button for invalid ref: %+v", last(t, e).Buttons)
	}
	// GroupAnonymousBot asking -> no refusal button.
	e.ai.answer = Answer{Conv: "c-ref3", Text: "No.", RefusedSecret: &SecretRef{Namespace: "app", Name: "api-key"}}
	anonAsk := update(groupID, 1087968824, "/ask show secret")
	anonAsk.Message.From.IsBot = true
	anonAsk.Message.From.Username = "GroupAnonymousBot"
	e.deliver(t, anonAsk)
	if len(last(t, e).Buttons) > 0 && last(t, e).Buttons[0].Text == "View Secret privately" {
		t.Fatalf("unexpected button for GroupAnonymousBot: %+v", last(t, e).Buttons)
	}

	// Multi-cluster group: /secret without cluster offers cluster picker buttons.
	e.linkClusterGroup(t, "prod", groupID, "Ops")
	e.deliverClusters(t, primaryID, []string{primaryID, "prod"}, update(groupID, 700, "/secret app/db-pass"))
	picker := last(t, e)
	if len(picker.Buttons) != 2 || !strings.HasPrefix(picker.Buttons[0].Data, "secpick:") {
		t.Fatalf("expected 2 cluster pick buttons: %+v", picker)
	}
	pickData0 := picker.Buttons[0].Data // primaryID (enabled)
	pickData1 := picker.Buttons[1].Data // prod (disabled)

	// Different user pressing picker is refused.
	e.deliverClusters(t, primaryID, []string{primaryID, "prod"}, tgUpdate{
		UpdateID: nextUID(), Callback: &tgCallback{
			ID: "cb-other", From: tgUser{ID: 888}, Data: pickData0,
			Message: &tgMessage{MessageID: e.tg.nextID, Chat: tgChat{ID: groupID, Type: "supergroup"}},
		},
	})
	if got := e.tg.callbacks[len(e.tg.callbacks)-1]; !strings.Contains(got, "someone else") {
		t.Fatalf("other user pick: %q", got)
	}

	// Bot pressing picker is refused.
	e.deliverClusters(t, primaryID, []string{primaryID, "prod"}, tgUpdate{
		UpdateID: nextUID(), Callback: &tgCallback{
			ID: "cb-bot", From: tgUser{ID: 700, IsBot: true}, Data: pickData0,
			Message: &tgMessage{MessageID: e.tg.nextID, Chat: tgChat{ID: groupID, Type: "supergroup"}},
		},
	})
	if got := e.tg.callbacks[len(e.tg.callbacks)-1]; !strings.Contains(got, "Bots") {
		t.Fatalf("bot pick: %q", got)
	}

	// Same user pressing picker on a DIFFERENT bot is refused.
	e.linkClusterGroup(t, "other", groupID2, "Other")
	e.deliverClusters(t, "other", []string{"other"}, tgUpdate{
		UpdateID: nextUID(), Callback: &tgCallback{
			ID: "cb-bot2", From: tgUser{ID: 700}, Data: pickData0,
			Message: &tgMessage{MessageID: e.tg.nextID, Chat: tgChat{ID: groupID2, Type: "supergroup"}},
		},
	})
	if got := e.tg.callbacks[len(e.tg.callbacks)-1]; !strings.Contains(got, "with this bot") {
		t.Fatalf("wrong bot pick: %q", got)
	}

	// Malformed & out-of-range & missing picker callbacks.
	for _, bad := range []string{"secpick:bad", "secpick:missing:0", strings.TrimSuffix(pickData0, ":0") + ":99"} {
		e.deliverClusters(t, primaryID, []string{primaryID, "prod"}, tgUpdate{
			UpdateID: nextUID(), Callback: &tgCallback{
				ID: "cb-bad", From: tgUser{ID: 700}, Data: bad,
				Message: &tgMessage{MessageID: e.tg.nextID, Chat: tgChat{ID: groupID, Type: "supergroup"}},
			},
		})
	}

	// Cluster no longer served by this bot refused on picker.
	e.deliverClusters(t, primaryID, []string{primaryID}, tgUpdate{
		UpdateID: nextUID(), Callback: &tgCallback{
			ID: "cb-unserved", From: tgUser{ID: 700}, Data: pickData1,
			Message: &tgMessage{MessageID: e.tg.nextID, Chat: tgChat{ID: groupID, Type: "supergroup"}},
		},
	})
	if got := e.tg.callbacks[len(e.tg.callbacks)-1]; !strings.Contains(got, "not served") {
		t.Fatalf("unserved cluster pick: %q", got)
	}

	// Right user picks prod (PrivateSecrets OFF) -> tells to open k9w.
	e.deliverClusters(t, primaryID, []string{primaryID, "prod"}, tgUpdate{
		UpdateID: nextUID(), Callback: &tgCallback{
			ID: "cb-off", From: tgUser{ID: 700}, Data: pickData1,
			Message: &tgMessage{MessageID: e.tg.nextID, Chat: tgChat{ID: groupID, Type: "supergroup"}},
		},
	})
	if !strings.Contains(last(t, e).Text, "Open k9w") {
		t.Fatalf("picked off cluster: %s", last(t, e).Text)
	}

	// Pick again after choosing -> primaryID (enabled) gives private button.
	e.deliverClusters(t, primaryID, []string{primaryID, "prod"}, update(groupID, 700, "/secret app/db-pass"))
	pickOK := last(t, e).Buttons[0].Data
	e.deliverClusters(t, primaryID, []string{primaryID, "prod"}, tgUpdate{
		UpdateID: nextUID(), Callback: &tgCallback{
			ID: "cb-ok", From: tgUser{ID: 700}, Data: pickOK,
			Message: &tgMessage{MessageID: e.tg.nextID, Chat: tgChat{ID: groupID, Type: "supergroup"}},
		},
	})
	if len(last(t, e).Buttons) != 1 || !strings.HasPrefix(last(t, e).Buttons[0].URL, "https://t.me/k9w_test_bot?start=v_") {
		t.Fatalf("picked enabled cluster: %+v", last(t, e))
	}
}

func TestPrivateOTPWindowSecretsAndAssistant(t *testing.T) {
	ctx := t.Context()
	e, fa := newBotPrivateEnv(t, func(o *Options) {
		o.TokenFile = ""
		o.Clusters = func() []ClusterInfo {
			return []ClusterInfo{{ID: primaryID, Primary: true}, {ID: "prod"}, {ID: "other"}}
		}
	})
	if err := e.s.SetToken(ctx, primaryID, testToken, "root"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.SetToken(ctx, "prod", testToken, "root"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.SetToken(ctx, "other", testToken2, "root"); err != nil {
		t.Fatal(err)
	}
	e.linkClusterGroup(t, primaryID, groupID, "Ops")
	enablePrivateSecrets(t, e, primaryID, true)
	enablePrivateSecrets(t, e, "prod", true)

	pairAccount(t, e, "alice", "uid-alice", 700)
	pairAccount(t, e, "bob", "uid-bob", 800) // passkey-only (no TOTP)

	// /secret in group by alice creates a request.
	e.deliver(t, update(groupID, 700, "/secret app/db-pass"))
	btnURL := last(t, e).Buttons[0].URL
	payload := strings.TrimPrefix(btnURL, "https://t.me/k9w_test_bot?start=")

	// Different person (bob) using alice's /start v_<id> is refused.
	e.deliver(t, privateUpdate(800, "/start "+payload))
	if !strings.Contains(last(t, e).Text, "Secret request invalid or expired") {
		t.Fatalf("bob using alice payload: %s", last(t, e).Text)
	}

	// Same person (alice) using payload on a DIFFERENT bot (testToken2) is refused.
	e.deliverClusters(t, "other", []string{"other"}, privateUpdate(700, "/start "+payload))
	if !strings.Contains(last(t, e).Text, "Secret request invalid or expired") {
		t.Fatalf("wrong bot payload: %s", last(t, e).Text)
	}

	// Passkey-only user (bob) gets TOTP-required message on /secret, 6 digits, and free text.
	e.deliver(t, privateUpdate(800, "/secret app/s"))
	if !strings.Contains(last(t, e).Text, "passkeys cannot be used") {
		t.Fatalf("bob /secret: %s", last(t, e).Text)
	}
	e.deliver(t, privateUpdate(800, "111111"))
	if !strings.Contains(last(t, e).Text, "passkeys cannot be used") {
		t.Fatalf("bob otp: %s", last(t, e).Text)
	}
	e.deliver(t, privateUpdate(800, "why is pod down?"))
	if !strings.Contains(last(t, e).Text, "passkeys cannot be used") {
		t.Fatalf("bob text: %s", last(t, e).Text)
	}

	// Alice sends /start v_<id> -> asks for 6-digit OTP and stores pending request.
	e.deliver(t, privateUpdate(700, "/start "+payload))
	if !strings.Contains(last(t, e).Text, "Send your k9w authenticator code") || !strings.Contains(last(t, e).Text, "6 digits (TOTP)") || !strings.Contains(last(t, e).Text, "Secret: <code>app/db-pass</code> · cluster <code>default</code>") {
		t.Fatalf("expected OTP prompt: %s", last(t, e).Text)
	}

	// Free text before OTP -> locked prompt.
	e.deliver(t, privateUpdate(700, "list pods"))
	if !strings.Contains(last(t, e).Text, "Private session locked") {
		t.Fatalf("locked free text: %s", last(t, e).Text)
	}

	// 5 wrong OTPs lock for 15 minutes; OTP message is deleted; OTP never logged.
	for i := range 5 {
		e.deliver(t, privateUpdate(700, "999999"))
		if i < 4 && !strings.Contains(last(t, e).Text, "Wrong authenticator code") {
			t.Fatalf("wrong otp %d: %s", i, last(t, e).Text)
		}
	}
	if !strings.Contains(last(t, e).Text, "Too many wrong codes") {
		t.Fatalf("expected OTP lock: %s", last(t, e).Text)
	}
	// While locked, even valid OTP is rejected.
	e.deliver(t, privateUpdate(700, "123456"))
	if !strings.Contains(last(t, e).Text, "Too many wrong codes") {
		t.Fatalf("expected locked rejection: %s", last(t, e).Text)
	}

	// Advance past 15-min lock, re-request and submit valid OTP -> deletes message, opens 30-min window, sends #tgsecret= link!
	e.clock.add(16 * time.Minute)
	e.deliver(t, update(groupID, 700, "/secret app/db-pass"))
	payload = strings.TrimPrefix(last(t, e).Buttons[0].URL, "https://t.me/k9w_test_bot?start=")
	e.deliver(t, privateUpdate(700, "/start "+payload))
	delBefore := len(e.tg.deletedMessages())
	e.deliver(t, privateUpdate(700, "123456"))
	if len(e.tg.deletedMessages()) != delBefore+1 {
		t.Fatal("expected valid OTP message deleted")
	}
	m := last(t, e)
	if !strings.Contains(m.Text, "/#tgsecret=") || len(m.Buttons) != 1 || !strings.Contains(m.Buttons[0].URL, "/#tgsecret=") {
		t.Fatalf("expected #tgsecret link after OTP: %+v", m)
	}
	for _, ev := range e.audit.events {
		if strings.Contains(ev.Detail+ev.Name, "123456") || strings.Contains(ev.Detail+ev.Name, "999999") || strings.Contains(ev.Detail+ev.Name, "tgsecret") {
			t.Fatalf("audit leaked OTP or token: %+v", ev)
		}
	}

	// Check fixed 30-minute window expiry and ValidateWindow.
	win, ok, err := e.s.GetAuthWindow(ctx, "alice")
	if err != nil || !ok {
		t.Fatalf("window missing: %v %v", ok, err)
	}
	origExp := win.ExpiresAt
	if acct, valid, err := e.s.ValidateWindow(ctx, "alice", 700, "uid-alice", 1, "fp-alice-1"); err != nil || !valid || acct.Username != "alice" {
		t.Fatalf("ValidateWindow valid: %+v %v %v", acct, valid, err)
	}

	// Inside window: /help shows unlocked; /secret immediately sends link; window expiry does NOT slide!
	e.clock.add(10 * time.Minute)
	e.deliver(t, privateUpdate(700, "/help"))
	if !strings.Contains(last(t, e).Text, "Unlocked ·") {
		t.Fatalf("unlocked /help: %s", last(t, e).Text)
	}
	e.deliver(t, privateUpdate(700, "/secret app/other-secret"))
	if !strings.Contains(last(t, e).Text, "/#tgsecret=") {
		t.Fatalf("in-window /secret: %s", last(t, e).Text)
	}
	// Multi-cluster /secret in private chat opens cluster picker -> picking mints link!
	e.deliverClusters(t, primaryID, []string{primaryID, "prod"}, privateUpdate(700, "/secret app/mc-secret"))
	privPick := last(t, e).Buttons[1].Data // prod
	e.deliverClusters(t, primaryID, []string{primaryID, "prod"}, tgUpdate{
		UpdateID: nextUID(), Callback: &tgCallback{
			ID: "cb-priv-pick", From: tgUser{ID: 700}, Data: privPick,
			Message: &tgMessage{MessageID: e.tg.nextID, Chat: tgChat{ID: 700, Type: "private"}},
		},
	})
	if !strings.Contains(last(t, e).Text, "/#tgsecret=") || !strings.Contains(last(t, e).Text, "prod") {
		t.Fatalf("private cluster pick link: %+v", last(t, e))
	}

	// Free-text private chat question (ADR item 4): runs as alice's own identity, audited under alice, keeps private conv!
	e.ai.questions = nil
	e.ai.answer = Answer{Conv: "priv-conv-1", Text: "Your pods look healthy.", Tools: []string{"list"}, RefusedSecret: &SecretRef{Namespace: "app", Name: "db"}}
	e.deliverClusters(t, primaryID, []string{primaryID, "prod"}, privateUpdate(700, "why is api slow?"))
	if !strings.Contains(last(t, e).Text, "Name the cluster first") {
		t.Fatalf("expected multi-cluster disambiguation: %s", last(t, e).Text)
	}
	e.deliverClusters(t, primaryID, []string{primaryID, "prod"}, privateUpdate(700, "prod why is api slow?"))
	if len(e.ai.questions) != 1 {
		t.Fatalf("expected 1 private AI question, got %d", len(e.ai.questions))
	}
	pq := e.ai.questions[0]
	if pq.Cluster != "prod" || pq.Text != "why is api slow?" || pq.PrivateUser == nil || pq.PrivateUser.Username != "alice" || !pq.PrivateSecrets {
		t.Fatalf("unexpected private question: %+v", pq)
	}
	ansMsg := last(t, e)
	if !strings.Contains(ansMsg.Text, "healthy") || len(ansMsg.Buttons) < 2 || ansMsg.Buttons[0].Text != "View Secret privately" || ansMsg.Buttons[len(ansMsg.Buttons)-1].Data != "pnew:prod" {
		t.Fatalf("private answer buttons: %+v", ansMsg)
	}
	// Follow-up without cluster prefix continues active private conv on prod!
	e.deliverClusters(t, primaryID, []string{primaryID, "prod"}, privateUpdate(700, "what about events?"))
	if len(e.ai.questions) != 2 || e.ai.questions[1].Cluster != "prod" || e.ai.questions[1].Conv != "priv-conv-1" {
		t.Fatalf("private follow-up: %+v", e.ai.questions)
	}
	// Private pnew: callback clears private conv.
	e.deliverClusters(t, primaryID, []string{primaryID, "prod"}, tgUpdate{
		UpdateID: nextUID(), Callback: &tgCallback{
			ID: "cb-pnew", From: tgUser{ID: 700}, Data: "pnew:prod",
			Message: &tgMessage{MessageID: e.tg.nextID, Chat: tgChat{ID: 700, Type: "private"}},
		},
	})
	if pc, ok, _ := e.s.GetPrivateConv(ctx, 700, tokenHash(testToken)); ok || pc.Conv != "" {
		t.Fatalf("pnew did not clear conv: %+v", pc)
	}
	// Private /new command clears conv.
	e.deliver(t, privateUpdate(700, "/new"))
	if !strings.Contains(last(t, e).Text, "new private conversation") {
		t.Fatalf("private /new: %s", last(t, e).Text)
	}

	// Window expiry did NOT slide on use!
	win2, ok, _ := e.s.GetAuthWindow(ctx, "alice")
	if !ok || !win2.ExpiresAt.Equal(origExp) {
		t.Fatalf("window slid: orig=%v now=%v", origExp, win2.ExpiresAt)
	}

	// Replayed OTP fails.
	e.deliver(t, privateUpdate(700, "123456"))
	if !strings.Contains(last(t, e).Text, "Wrong authenticator code") {
		t.Fatalf("replayed OTP: %s", last(t, e).Text)
	}

	// Password change (epoch bump), TOTP reset, account ID change, disabled account all invalidate window immediately!
	fa.mu.Lock()
	fa.accounts["alice"] = AccountInfo{Username: "alice", ID: "uid-alice", Groups: []string{"k9w:admin"}, SessionEpoch: 2, TOTPEnabled: true, TOTPFingerprint: "fp-alice-1"}
	fa.mu.Unlock()
	if _, valid, _ := e.s.ValidateWindow(ctx, "alice", 700, "uid-alice", 1, "fp-alice-1"); valid {
		t.Fatal("ValidateWindow accepted bumped epoch")
	}
	e.deliver(t, privateUpdate(700, "check pods"))
	if !strings.Contains(last(t, e).Text, "locked") {
		t.Fatalf("epoch bump did not lock window: %s", last(t, e).Text)
	}

	// Restore epoch=1 and test TOTP reset (fingerprint change).
	fa.mu.Lock()
	fa.accounts["alice"] = AccountInfo{Username: "alice", ID: "uid-alice", Groups: []string{"k9w:admin"}, SessionEpoch: 1, TOTPEnabled: true, TOTPFingerprint: "fp-alice-NEW"}
	fa.mu.Unlock()
	if _, valid, _ := e.s.ValidateWindow(ctx, "alice", 700, "uid-alice", 1, "fp-alice-1"); valid {
		t.Fatal("ValidateWindow accepted changed TOTP fingerprint")
	}

	// Restore and test /lock.
	fa.mu.Lock()
	fa.accounts["alice"] = AccountInfo{Username: "alice", ID: "uid-alice", Groups: []string{"k9w:admin"}, SessionEpoch: 1, TOTPEnabled: true, TOTPFingerprint: "fp-alice-1"}
	fa.mu.Unlock()
	e.deliver(t, privateUpdate(700, "/lock"))
	if !strings.Contains(last(t, e).Text, "locked") {
		t.Fatalf("/lock: %s", last(t, e).Text)
	}
	if _, valid, _ := e.s.ValidateWindow(ctx, "alice", 700, "uid-alice", 1, "fp-alice-1"); valid {
		t.Fatal("ValidateWindow accepted locked window")
	}

	// Unlock again without pending request -> plain unlocked confirmation.
	fa.mu.Lock()
	fa.validOTP["alice"] = "234567"
	fa.mu.Unlock()
	e.deliver(t, privateUpdate(700, "234567"))
	if !strings.Contains(last(t, e).Text, "Private window open for 30 min") {
		t.Fatalf("plain unlock: %s", last(t, e).Text)
	}
	// /unpair removes pairing and ends window.
	e.deliver(t, privateUpdate(700, "/unpair"))
	if !strings.Contains(last(t, e).Text, "Unpaired") {
		t.Fatalf("/unpair: %s", last(t, e).Text)
	}
	if _, valid, _ := e.s.ValidateWindow(ctx, "alice", 700, "uid-alice", 1, "fp-alice-1"); valid {
		t.Fatal("ValidateWindow accepted unpaired account")
	}
}

func TestPrivateEdgeCasesAndCoverage(t *testing.T) {
	ctx := t.Context()

	// 1. Corrupt private store refuses everything and NEVER resets!
	eCorrupt, _ := newBotPrivateEnv(t, nil)
	eCorrupt.linkGroup(t)
	enablePrivateSecrets(t, eCorrupt, primaryID, true)
	snap, _ := eCorrupt.s.o.Backend.Load(ctx)
	badData := map[string][]byte{keyPrivate: []byte(`{"v":1,"sealed":"corrupt"}`)}
	for k, v := range snap.Data {
		if k != keyPrivate {
			badData[k] = v
		}
	}
	if err := eCorrupt.s.o.Backend.Save(ctx, snap, badData); err != nil {
		t.Fatal(err)
	}
	for _, msg := range []string{"/start", "/pair ABC", "/lock", "/unpair", "123456", "hello"} {
		eCorrupt.deliver(t, privateUpdate(700, msg))
		if !strings.Contains(last(t, eCorrupt).Text, "unavailable") {
			t.Fatalf("corrupt store %q: %s", msg, last(t, eCorrupt).Text)
		}
	}
	if _, _, err := eCorrupt.s.ValidateWindow(ctx, "alice", 700, "uid-alice", 1, "fp"); !errors.Is(err, ErrPrivateCorrupt) {
		t.Fatalf("ValidateWindow corrupt: %v", err)
	}
	// Verify corrupt record was NOT wiped!
	snapAfter, _ := eCorrupt.s.o.Backend.Load(ctx)
	if !bytes.Equal(snapAfter.Data[keyPrivate], badData[keyPrivate]) {
		t.Fatal("corrupt private record was silently overwritten!")
	}

	// 2. Private chat with Auth==nil / no TokenKey returns unavailable cleanly.
	eNoKey := newEnv(t, func(o *Options) { o.TokenKey = nil; o.Auth = nil })
	eNoKey.linkGroup(t)
	enablePrivateSecrets(t, eNoKey, primaryID, true)
	for _, msg := range []string{"/pair ABC", "/lock", "/unpair", "/start", "hello"} {
		eNoKey.deliver(t, privateUpdate(700, msg))
		if !strings.Contains(last(t, eNoKey).Text, "unavailable") {
			t.Fatalf("no key %q: %s", msg, last(t, eNoKey).Text)
		}
	}
	eNoKey.deliver(t, update(groupID, 700, "/secret default/s"))
	if !strings.Contains(last(t, eNoKey).Text, "unavailable") {
		t.Fatalf("no key group /secret: %s", last(t, eNoKey).Text)
	}
	// Multi-cluster picker without TokenKey.
	eNoKey.linkClusterGroup(t, "prod", groupID, "Ops")
	eNoKey.deliverClusters(t, primaryID, []string{primaryID, "prod"}, update(groupID, 700, "/secret default/s"))
	if !strings.Contains(last(t, eNoKey).Text, "unavailable") {
		t.Fatalf("no key cluster pick: %s", last(t, eNoKey).Text)
	}
	if _, ok, err := eNoKey.s.ValidateWindow(ctx, "alice", 700, "uid", 1, "fp"); ok || err != nil {
		t.Fatalf("ValidateWindow no key: %v %v", ok, err)
	}
	// makeRefusalSecretButton without TokenKey returns nil.
	if btn := eNoKey.s.makeRefusalSecretButton(ctx, ask{cluster: primaryID, user: tgUser{ID: 7}, botName: "b"}, SecretRef{"default", "s"}); btn != nil {
		t.Fatalf("expected nil button without key: %+v", btn)
	}

	// 3. Inactive account, store error in Auth, no PublicURL, empty cluster list, AI off, private callbacks.
	e, fa := newBotPrivateEnv(t, func(o *Options) { o.PublicURL = "" })
	e.linkGroup(t)
	enablePrivateSecrets(t, e, primaryID, true)
	pairAccount(t, e, "alice", "uid-alice", 700)

	// PublicURL empty -> sendSecretLink says no public URL configured.
	e.deliver(t, privateUpdate(700, "123456"))
	e.deliver(t, privateUpdate(700, "/secret app/s"))
	if !strings.Contains(last(t, e).Text, "no public URL") {
		t.Fatalf("empty PublicURL: %s", last(t, e).Text)
	}

	// Private /secret bad syntax, PrivateSecrets turned off between request and link.
	e.deliver(t, privateUpdate(700, "/secret bad"))
	if !strings.Contains(last(t, e).Text, "<b>Usage</b>") {
		t.Fatalf("private bad /secret: %s", last(t, e).Text)
	}
	enablePrivateSecrets(t, e, primaryID, false)
	e.deliver(t, privateUpdate(700, "/secret app/s"))
	if !strings.Contains(last(t, e).Text, "Open k9w") {
		t.Fatalf("private /secret off: %s", last(t, e).Text)
	}
	// Private /start v_<id> when PrivateSecrets was turned off AFTER group request!
	enablePrivateSecrets(t, e, primaryID, true)
	e.deliver(t, update(groupID, 700, "/secret app/s2"))
	pl := strings.TrimPrefix(last(t, e).Buttons[0].URL, "https://t.me/k9w_test_bot?start=")
	enablePrivateSecrets(t, e, primaryID, false)
	e.deliver(t, privateUpdate(700, "/start "+pl))
	if !strings.Contains(last(t, e).Text, "Open k9w") {
		t.Fatalf("private /start off: %s", last(t, e).Text)
	}

	// sendSecretLink when PrivateSecrets turned off between OTP prompt and OTP submit.
	enablePrivateSecrets(t, e, primaryID, true)
	e.deliver(t, privateUpdate(700, "/lock"))
	e.deliver(t, privateUpdate(700, "/secret app/s3"))
	enablePrivateSecrets(t, e, primaryID, false)
	fa.mu.Lock()
	fa.validOTP["alice"] = "345678"
	fa.mu.Unlock()
	e.deliver(t, privateUpdate(700, "345678"))
	if !strings.Contains(last(t, e).Text, "Open k9w") {
		t.Fatalf("off between OTP prompt and submit: %s", last(t, e).Text)
	}

	// Private question with empty clusterIDs, single cluster, rate limit, AI nil.
	e.deliverClusters(t, primaryID, nil, privateUpdate(700, "hello?"))
	if !strings.Contains(last(t, e).Text, "No cluster") {
		t.Fatalf("empty clusters: %s", last(t, e).Text)
	}
	e.deliver(t, privateUpdate(700, "single cluster question"))
	if len(e.ai.questions) == 0 {
		t.Fatal("single cluster private question did not run")
	}
	// Enqueue with AI nil in private chat.
	savedAI := e.s.o.AI
	e.s.o.AI = nil
	e.deliver(t, privateUpdate(700, "no ai?"))
	if last(t, e).Text != globalAIOffHTML {
		t.Fatalf("private AI nil: %s", last(t, e).Text)
	}
	e.s.o.AI = savedAI

	// Private callback edge cases: mismatched chat/from, bot, unknown data, unpaired private secpick.
	c, _ := e.s.clientCtx(ctx, primaryID)
	e.s.onCallback(ctx, c, tokenHash(testToken), botSelf{id: 42, name: "k9w_test_bot"}, &tgCallback{
		ID: "c1", From: tgUser{ID: 700}, Data: "pnew:default",
		Message: &tgMessage{MessageID: 1, Chat: tgChat{ID: 701, Type: "private"}},
	}, []string{primaryID})
	e.s.onCallback(ctx, c, tokenHash(testToken), botSelf{id: 42, name: "k9w_test_bot"}, &tgCallback{
		ID: "c2", From: tgUser{ID: 700}, Data: "other",
		Message: &tgMessage{MessageID: 1, Chat: tgChat{ID: 700, Type: "private"}},
	}, []string{primaryID})
	// Unpaired user pressing private secpick (after unpair).
	req, _ := e.s.CreateSecretRequest(ctx, SecretRequest{TGUserID: 777, BotHash: tokenHash(testToken), Namespace: "a", Name: "b", Choices: []string{primaryID}})
	e.s.onCallback(ctx, c, tokenHash(testToken), botSelf{id: 42, name: "k9w_test_bot"}, &tgCallback{
		ID: "c3", From: tgUser{ID: 777}, Data: "secpick:" + req.ID + ":0",
		Message: &tgMessage{MessageID: 1, Chat: tgChat{ID: 777, Type: "private"}},
	}, []string{primaryID})
	if !strings.Contains(last(t, e).Text, "Pair your Telegram account") {
		t.Fatalf("unpaired private secpick: %s", last(t, e).Text)
	}

	// Auth errors: ErrAccountInactive, transient error, Account ID mismatch, VerifyTOTP errors.
	fa.mu.Lock()
	fa.accErr["alice"] = ErrAccountInactive
	fa.mu.Unlock()
	e.deliver(t, privateUpdate(700, "hi"))
	if last(t, e).Text != accountInactiveHTML {
		t.Fatalf("inactive account: %s", last(t, e).Text)
	}
	if _, valid, err := e.s.ValidateWindow(ctx, "alice", 700, "uid-alice", 1, "fp-alice-1"); valid || err != nil {
		t.Fatalf("ValidateWindow inactive: %v %v", valid, err)
	}
	fa.mu.Lock()
	fa.accErr["alice"] = errors.New("db down")
	fa.mu.Unlock()
	e.deliver(t, privateUpdate(700, "hi"))
	if last(t, e).Text != privateUnavailableHTML {
		t.Fatalf("auth db down: %s", last(t, e).Text)
	}
	if _, valid, err := e.s.ValidateWindow(ctx, "alice", 700, "uid-alice", 1, "fp-alice-1"); valid || err == nil {
		t.Fatalf("ValidateWindow db down: %v %v", valid, err)
	}
	// ID mismatch (recreated account).
	fa.mu.Lock()
	delete(fa.accErr, "alice")
	fa.accounts["alice"] = AccountInfo{Username: "alice", ID: "uid-alice-NEW", Groups: []string{"k9w:admin"}, SessionEpoch: 1, TOTPEnabled: true, TOTPFingerprint: "fp-alice-1"}
	fa.mu.Unlock()
	e.deliver(t, privateUpdate(700, "hi"))
	if last(t, e).Text != accountInactiveHTML {
		t.Fatalf("recreated account ID mismatch: %s", last(t, e).Text)
	}
	// VerifyTOTP returning ErrTOTPNotEnrolled, ErrAccountInactive, and transient error.
	fa.mu.Lock()
	fa.accounts["alice"] = AccountInfo{Username: "alice", ID: "uid-alice", Groups: []string{"k9w:admin"}, SessionEpoch: 1, TOTPEnabled: true, TOTPFingerprint: "fp-alice-1"}
	fa.totpErr["alice"] = ErrTOTPNotEnrolled
	fa.mu.Unlock()
	e.deliver(t, privateUpdate(700, "456789"))
	if last(t, e).Text != noTOTPHTML {
		t.Fatalf("VerifyTOTP no TOTP: %s", last(t, e).Text)
	}
	fa.mu.Lock()
	fa.totpErr["alice"] = ErrAccountInactive
	fa.mu.Unlock()
	e.deliver(t, privateUpdate(700, "456789"))
	if last(t, e).Text != accountInactiveHTML {
		t.Fatalf("VerifyTOTP inactive: %s", last(t, e).Text)
	}
	fa.mu.Lock()
	fa.totpErr["alice"] = errors.New("store err")
	fa.mu.Unlock()
	e.deliver(t, privateUpdate(700, "456789"))
	if last(t, e).Text != privateUnavailableHTML {
		t.Fatalf("VerifyTOTP transient err: %s", last(t, e).Text)
	}
	fa.mu.Lock()
	delete(fa.totpErr, "alice")
	fa.mu.Unlock()

	// answerOne drops private ask if token changed, unpaired/wrong username, or locked before dequeuing.
	e.s.answerOne(ctx, ask{cluster: primaryID, chat: "700", user: tgUser{ID: 700}, botHash: "wrong-hash", private: true, username: "alice", text: "q"})
	e.s.answerOne(ctx, ask{cluster: primaryID, chat: "700", user: tgUser{ID: 700}, botHash: tokenHash(testToken), private: true, username: "other", text: "q"})
	e.deliver(t, privateUpdate(700, "/lock"))
	e.s.answerOne(ctx, ask{cluster: primaryID, chat: "700", user: tgUser{ID: 700}, botHash: tokenHash(testToken), private: true, username: "alice", text: "q"})

	// sendGroupSecretButton when self.name is empty, and send error warning logs.
	e.s.sendGroupSecretButton(ctx, c, botSelf{}, groupID, 0, tgUser{ID: 700}, SecretRequest{Cluster: primaryID, Namespace: "a", Name: "b"})
	enablePrivateSecrets(t, e, primaryID, true)
	e.s.sendGroupSecretButton(ctx, c, botSelf{}, groupID, 0, tgUser{ID: 700}, SecretRequest{Cluster: primaryID, Namespace: "a", Name: "b"})
	if !strings.Contains(last(t, e).Text, "unavailable") {
		t.Fatalf("empty botName: %s", last(t, e).Text)
	}
	e.tg.fail["sendMessage"] = "send err"
	e.s.sendClusterPick(ctx, c, tokenHash(testToken), groupID, 0, 700, "a", "b", []string{primaryID, "prod"})
	e.s.sendGroupSecretButton(ctx, c, botSelf{name: "k9w_test_bot"}, groupID, 0, tgUser{ID: 700}, SecretRequest{ID: "r1", Cluster: primaryID, Namespace: "a", Name: "b"})
	e.s.o.PublicURL = "https://k9w.example.com"
	e.s.sendSecret(ctx, c, tokenHash(testToken), 700, 0, Pairing{TGUserID: 700, Username: "alice"}, fa.accounts["alice"], SecretRequest{Cluster: primaryID, Namespace: "a", Name: "b"}, "")
	delete(e.tg.fail, "sendMessage")

	// deleteMessage with msgID==0 is a no-op.
	c.deleteMessage(ctx, 700, 0)

	// BotNames returns sorted unique bot names and handles load/token errors cleanly.
	e.s.setBotStatus(ctx, tokenHash(testToken), "k9w_test_bot", nil)
	if names := e.s.BotNames(ctx); len(names) != 1 || names[0] != "k9w_test_bot" {
		t.Fatalf("BotNames: %v", names)
	}
	if _, err := e.s.GetPairingStatus(ctx, "alice", "uid-alice"); err != nil {
		t.Fatal(err)
	}
	eBad := newBotPrivateEnvWithBackend(t, &conflictBackend{inner: store.NewMemoryBackend(), loadErr: errors.New("down")})
	if names := eBad.s.BotNames(ctx); names != nil {
		t.Fatalf("BotNames load err: %v", names)
	}
	// Backend error branches on storeSecretRequest, sendGroupSecretButton, handlePrivateSecretRequest, sendSecretLink,
	// onPrivateLock, onPrivateUnpair, onPrivateStartSecret, onPrivateOTP, onPrivateQuestion, sendClusterPick, makeRefusalSecretButton.
	cBad, _ := e.s.clientCtx(ctx, primaryID)
	eBad.s.sendClusterPick(ctx, cBad, "h", groupID, 0, 700, "a", "b", []string{primaryID, "prod"})
	eBad.s.storeSecretRequest(ctx, cBad, groupID, 0, 700, "h", primaryID, "a", "b")
	eBad.s.sendGroupSecretButton(ctx, cBad, botSelf{name: "b"}, groupID, 0, tgUser{ID: 700}, SecretRequest{Cluster: primaryID, Namespace: "a", Name: "b"})
	eBad.s.handlePrivateSecretRequest(ctx, cBad, "h", 700, 0, Pairing{Username: "alice", TGUserID: 700}, fa.accounts["alice"], SecretRequest{Cluster: primaryID, Namespace: "a", Name: "b"})
	eBad.s.sendSecret(ctx, cBad, "h", 700, 0, Pairing{Username: "alice", TGUserID: 700}, fa.accounts["alice"], SecretRequest{Cluster: primaryID, Namespace: "a", Name: "b"}, "")
	eBad.s.makeRefusalSecretButton(ctx, ask{cluster: primaryID, user: tgUser{ID: 7}, botName: "b"}, SecretRef{"a", "b"})
	eBad.s.onPrivateStartSecret(ctx, cBad, "h", &tgMessage{From: &tgUser{ID: 700}, Chat: tgChat{ID: 700, Type: "private"}}, "r1", []string{primaryID})
	eBad.s.onPrivateLock(ctx, cBad, &tgMessage{From: &tgUser{ID: 700}, Chat: tgChat{ID: 700, Type: "private"}})
	eBad.s.onPrivateUnpair(ctx, cBad, &tgMessage{From: &tgUser{ID: 700}, Chat: tgChat{ID: 700, Type: "private"}})

	// Fail on Save (after Load succeeds) to exercise write error branches cleanly.
	cbSave := &conflictBackend{inner: store.NewMemoryBackend()}
	eSave := newBotPrivateEnvWithBackend(t, cbSave)
	enablePrivateSecrets(t, eSave, primaryID, true)
	pairAccount(t, eSave, "alice", "uid-alice", 700)
	// Open a window so LockWindow actually writes and hits Save failure.
	if _, err := eSave.s.OpenAuthWindow(ctx, AuthWindow{Username: "alice", UserID: "uid-alice", TGUserID: 700, Epoch: 1, TOTPHash: "fp-alice-1"}); err != nil {
		t.Fatal(err)
	}
	// Create a multi-cluster request so PickSecretRequestCluster hits Save failure.
	pickReq, err := eSave.s.CreateSecretRequest(ctx, SecretRequest{TGUserID: 700, BotHash: tokenHash(testToken), Namespace: "a", Name: "b", Choices: []string{primaryID, "prod"}})
	if err != nil {
		t.Fatal(err)
	}
	cbSave.failSaves = store.CASAttempts + 200
	eSave.s.sendClusterPick(ctx, cBad, tokenHash(testToken), groupID, 0, 700, "a", "b", []string{primaryID, "prod"})
	eSave.s.storeSecretRequest(ctx, cBad, groupID, 0, 700, tokenHash(testToken), primaryID, "a", "b")
	eSave.s.onSecretPickCallback(ctx, cBad, tokenHash(testToken), botSelf{name: "b"}, &tgCallback{
		ID: "cb-save-fail", From: tgUser{ID: 700}, Data: "secpick:" + pickReq.ID + ":0",
		Message: &tgMessage{MessageID: 1, Chat: tgChat{ID: groupID, Type: "supergroup"}},
	}, []string{primaryID, "prod"}, false, func(string) {})
	eSave.s.onPrivateLock(ctx, cBad, &tgMessage{From: &tgUser{ID: 700}, Chat: tgChat{ID: 700, Type: "private"}})
	eSave.s.onPrivateUnpair(ctx, cBad, &tgMessage{From: &tgUser{ID: 700}, Chat: tgChat{ID: 700, Type: "private"}})
	eSave.s.sendSecret(ctx, cBad, "h", 700, 0, Pairing{Username: "alice", TGUserID: 700}, fa.accounts["alice"], SecretRequest{Cluster: primaryID, Namespace: "a", Name: "b"}, "")
	eSave.s.onPrivateOTP(ctx, cBad, tokenHash(testToken), &tgMessage{MessageID: 1, From: &tgUser{ID: 700}, Chat: tgChat{ID: 700, Type: "private"}}, "123456", []string{primaryID})
	// Unlock alice (clear window) then fail SetPendingRequest in handlePrivateSecretRequest.
	cbSave.failSaves = 0
	_, _ = eSave.s.LockWindow(ctx, "alice", 700)
	realReq, err := eSave.s.CreateSecretRequest(ctx, SecretRequest{TGUserID: 700, BotHash: tokenHash(testToken), Cluster: primaryID, Namespace: "a", Name: "b"})
	if err != nil {
		t.Fatal(err)
	}
	cbSave.failSaves = store.CASAttempts + 20
	eSave.s.handlePrivateSecretRequest(ctx, cBad, tokenHash(testToken), 700, 0, Pairing{Username: "alice", TGUserID: 700}, fa.accounts["alice"], realReq)
	cbSave.failSaves = 0

	// Fail on the Nth Load (after checkPairedAccount succeeds) to cover downstream read error paths.
	fl := &nthLoadFailBackend{inner: cbSave.inner}
	eNth := newBotPrivateEnvWithBackend(t, fl)
	// onPrivateStartSecret: load #1 = PairingByTG succeeds, load #2 = GetSecretRequest fails.
	fl.failOn(2)
	eNth.s.onPrivateStartSecret(ctx, cBad, tokenHash(testToken), &tgMessage{From: &tgUser{ID: 700}, Chat: tgChat{ID: 700, Type: "private"}}, "r1", []string{primaryID})
	// handlePrivateSecretRequest: load #1 = Settings succeeds, load #2 = windowValid fails.
	fl.failOn(2)
	eNth.s.handlePrivateSecretRequest(ctx, cBad, tokenHash(testToken), 700, 0, Pairing{Username: "alice", TGUserID: 700}, fa.accounts["alice"], SecretRequest{ID: "r1", Cluster: primaryID, Namespace: "a", Name: "b"})
	// onPrivateOTP: load #1 = PairingByTG succeeds, load #2 = CheckOTPLock fails.
	fl.failOn(2)
	eNth.s.onPrivateOTP(ctx, cBad, tokenHash(testToken), &tgMessage{MessageID: 1, From: &tgUser{ID: 700}, Chat: tgChat{ID: 700, Type: "private"}}, "123456", []string{primaryID})
	// onPrivateQuestion: load #1 = PairingByTG succeeds, load #2 = windowValid fails.
	fl.failOn(2)
	eNth.s.onPrivateQuestion(ctx, cBad, tokenHash(testToken), botSelf{name: "b"}, &tgMessage{From: &tgUser{ID: 700}, Chat: tgChat{ID: 700, Type: "private"}}, "hi", []string{primaryID})
	// answerOne with Settings load failure returns early cleanly.
	fl.failOn(1)
	eNth.s.answerOne(ctx, ask{cluster: primaryID, chat: formatTGID(groupID), user: tgUser{ID: 7}})

	if _, ok := isSixDigits("12345a"), isSixDigits("123"); ok {
		t.Fatal("isSixDigits accepted bad input")
	}
	if c, ns, nm, need, ok := parseSecretArgs("prod app/db", []string{primaryID, "prod"}); !ok || need || c != "prod" || ns != "app" || nm != "db" {
		t.Fatalf("parseSecretArgs 2-arg: %q %q %q %v %v", c, ns, nm, need, ok)
	}
	if _, _, _, _, ok := parseSecretArgs("a/b", nil); ok {
		t.Fatal("parseSecretArgs accepted empty allowed")
	}
	if formatSecretUsage([]string{"a", "b"}) == formatSecretUsage([]string{"a"}) {
		t.Fatal("expected different multi-cluster usage")
	}
	if e.s.secretURL("tok") != "https://k9w.example.com/#tgsecret=tok" {
		t.Fatalf("secretURL: %q", e.s.secretURL("tok"))
	}
	// Check BotNames skips cluster without token.
	eNoTok := newEnv(t, func(o *Options) { o.TokenFile = "" })
	if names := eNoTok.s.BotNames(ctx); len(names) != 0 {
		t.Fatalf("BotNames no tok: %v", names)
	}
	// Multi-cluster private /help.
	eMulti, _ := newBotPrivateEnv(t, nil)
	pairAccount(t, eMulti, "alice", "uid-alice", 700)
	eMulti.deliverClusters(t, primaryID, []string{primaryID, "prod"}, privateUpdate(700, "/help"))
	if !strings.Contains(last(t, eMulti).Text, "/secret prod ") {
		t.Fatalf("multi-cluster private /help: %s", last(t, eMulti).Text)
	}
}

type nthLoadFailBackend struct {
	inner store.Backend
	mu    sync.Mutex
	n     int
	fail  int
}

func (b *nthLoadFailBackend) failOn(k int) {
	b.mu.Lock()
	b.n = 0
	b.fail = k
	b.mu.Unlock()
}

func (b *nthLoadFailBackend) Load(ctx context.Context) (store.Snapshot, error) {
	b.mu.Lock()
	b.n++
	hit := b.fail > 0 && b.n == b.fail
	b.mu.Unlock()
	if hit {
		return store.Snapshot{}, errors.New("injected load error")
	}
	return b.inner.Load(ctx)
}

func (b *nthLoadFailBackend) Save(ctx context.Context, prev store.Snapshot, data map[string][]byte) error {
	return b.inner.Save(ctx, prev, data)
}

func newBotPrivateEnvWithBackend(t *testing.T, b store.Backend) *env {
	t.Helper()
	fa := newFakePrivateAuth()
	return newEnv(t, func(o *Options) {
		o.Backend = b
		o.TokenKey = bytes.Repeat([]byte{0x44}, store.KeySize)
		o.Auth = fa
	})
}

func TestPrivateQuestionsFollowTheChatSwitch(t *testing.T) {
	e, _ := newBotPrivateEnv(t, nil)
	pairAccount(t, e, "alice", "uid-alice", 501)
	e.deliver(t, privateUpdate(501, "123456"))
	st, err := e.s.Settings(t.Context(), "default")
	if err != nil {
		t.Fatal(err)
	}
	st.Chat = false
	if _, err := e.s.PutSettings(t.Context(), "default", st); err != nil {
		t.Fatal(err)
	}
	e.deliver(t, privateUpdate(501, "why is api down"))
	if len(e.s.asks) != 0 {
		t.Fatal("a private question was queued with the chat of the cluster off")
	}
}

func TestOTPOf(t *testing.T) {
	for in, want := range map[string]bool{"123456": true, "123 456": true, "123-456": true, "12345": false, "123 456 pods": false, "": false} {
		if code, ok := otpOf(in); ok != want || ok && code != "123456" {
			t.Errorf("otpOf(%q) = %q, %v", in, code, ok)
		}
	}
}

func TestDirectLimiter(t *testing.T) {
	e, _ := newBotPrivateEnv(t, nil)
	e.linkGroup(t)
	now := e.s.now()
	for range directPerMinute {
		if ok, _ := e.s.direct.allow(900, now); !ok {
			t.Fatal("refused below the limit")
		}
	}
	ok900, first900 := e.s.direct.allow(900, now)
	ok900Again, first900Again := e.s.direct.allow(900, now)
	ok901, _ := e.s.direct.allow(901, now)
	if ok900 || !first900 || ok900Again || first900Again || !ok901 {
		t.Fatalf("the limit must hold per account and warn once: ok900=%v first=%v again=%v/%v ok901=%v", ok900, first900, ok900Again, first900Again, ok901)
	}
	if ok, _ := e.s.direct.allow(900, now.Add(time.Minute)); !ok {
		t.Fatal("the limit must end after a minute")
	}
}

func TestFloodIsDropped(t *testing.T) {
	e, _ := newBotPrivateEnv(t, nil)
	e.linkGroup(t)
	for range directPerMinute {
		_, _ = e.s.direct.allow(900, e.s.now())
	}
	before := len(e.tg.messages())
	// First excess message receives one rate-limit notice; further flood messages in the same minute are dropped.
	e.deliver(t, privateUpdate(900, "hello"))
	e.deliver(t, privateUpdate(900, "hello again"))
	e.deliver(t, update(groupID, 900, "/secret dms4/dms-secret"))
	if n := len(e.tg.messages()); n != before+1 || !strings.Contains(last(t, e).Text, "Rate limit reached") {
		t.Fatalf("expected exactly one rate-limit notice, got %d messages: %+v", n-before, e.tg.messages()[before:])
	}
	// Group /secret also sends one rate-limit notice on first excess.
	for range directPerMinute {
		_, _ = e.s.direct.allow(901, e.s.now())
	}
	before2 := len(e.tg.messages())
	e.deliver(t, update(groupID, 901, "/secret dms4/dms-secret"))
	e.deliver(t, update(groupID, 901, "/secret dms4/dms-secret"))
	if n := len(e.tg.messages()); n != before2+1 || !strings.Contains(last(t, e).Text, "Rate limit reached") {
		t.Fatalf("expected one group /secret rate-limit notice, got %d", n-before2)
	}
}

func TestPairingOfAnotherAccountOfTheSameName(t *testing.T) {
	if matchesUserID("", "uid-new") || matchesUserID("uid-old", "uid-new") || !matchesUserID("", "") || !matchesUserID("a", "a") {
		t.Fatal("a pairing must belong to exactly the account that made it")
	}
}

func TestGroupQuestionLanguageUserForPairedAndUnpaired(t *testing.T) {
	e, _ := newBotPrivateEnv(t, nil)
	e.linkGroup(t)
	pairAccount(t, e, "alice", "uid-alice", 700)

	// 1. Paired Telegram user asking in a group sets Question.LanguageUser to their k9w account.
	e.deliver(t, update(groupID, 700, "/ask why is api crashing?"))
	if len(e.ai.questions) != 1 || e.ai.questions[0].LanguageUser != "alice" || e.ai.questions[0].PrivateUser != nil {
		t.Fatalf("paired group question: got=%+v, want LanguageUser=alice and PrivateUser=nil", e.ai.questions)
	}
	if q := e.ai.questions[0]; q.Account != "alice" || q.Sender != "700" {
		t.Fatalf("paired group question: account %q, sender %q", q.Account, q.Sender)
	}

	// 2. Unpaired Telegram user asking in a group leaves Question.LanguageUser empty.
	e.deliver(t, update(groupID, 701, "/ask why is api crashing?"))
	if len(e.ai.questions) != 2 || e.ai.questions[1].LanguageUser != "" || e.ai.questions[1].PrivateUser != nil {
		t.Fatalf("unpaired group question: got=%+v, want empty LanguageUser", e.ai.questions[1])
	}
	if q := e.ai.questions[1]; q.Account != "" || q.Sender != "701" {
		t.Fatalf("unpaired group question: account %q, sender %q", q.Account, q.Sender)
	}

	// 3. "Ask AI" alert button clicked by paired vs unpaired user sets LanguageUser the same way.
	_ = mutate(t.Context(), e.s.o.Backend, clusterKey(primaryID, keyRuntime), func(rt *runtime) error {
		rt.Deliveries = append(rt.Deliveries, Delivery{ID: "d-lang", Kind: KindCrashLoop, Items: []string{"default/api"}})
		return nil
	})
	e.deliver(t, tgUpdate{UpdateID: nextUID(), Callback: &tgCallback{
		ID: "cb-paired", From: tgUser{ID: 700, FirstName: "Alice"},
		Message: &tgMessage{MessageID: 50, Chat: tgChat{ID: groupID, Type: "supergroup"}},
		Data:    "ask:d-lang",
	}})
	e.deliver(t, tgUpdate{UpdateID: nextUID(), Callback: &tgCallback{
		ID: "cb-unpaired", From: tgUser{ID: 701, FirstName: "Bob"},
		Message: &tgMessage{MessageID: 50, Chat: tgChat{ID: groupID, Type: "supergroup"}},
		Data:    "ask:d-lang",
	}})
	if len(e.ai.questions) != 4 {
		t.Fatalf("the two buttons asked %d questions; answers %q", len(e.ai.questions)-2, e.tg.callbacks)
	}
	if e.ai.questions[2].LanguageUser != "alice" || e.ai.questions[3].LanguageUser != "" {
		t.Fatalf("callback LanguageUser: paired=%q unpaired=%q", e.ai.questions[2].LanguageUser, e.ai.questions[3].LanguageUser)
	}
}

func TestPairStepsAndK9wLinksAndFallback(t *testing.T) {
	// 1. FQDN PublicURL -> inline URL button "Open k9w Telegram settings" to Profile > Telegram, clean text steps.
	e, fa := newBotPrivateEnv(t, func(o *Options) { o.PublicURL = "https://k9w.example.com/" })
	e.deliver(t, privateUpdate(700, "/start"))
	m := last(t, e)
	if !strings.Contains(m.Text, "Pair your Telegram account with k9w") || strings.Contains(m.Text, "<a href=") {
		t.Fatalf("FQDN /start text should stay clean without duplicate inline href:\n%s", m.Text)
	}
	if len(m.Buttons) != 1 || m.Buttons[0].Text != "Open k9w Telegram settings" || m.Buttons[0].URL != "https://k9w.example.com/ns/_/k9w-profile/telegram" {
		t.Fatalf("FQDN /start button: %+v", m.Buttons)
	}

	// Claimed pair code and invalid pair code also get the Telegram settings button.
	code, _, err := e.s.StartPairing(t.Context(), "alice", "uid-alice")
	if err != nil {
		t.Fatal(err)
	}
	e.deliver(t, privateUpdate(700, "/pair "+code))
	mClaim := last(t, e)
	if !strings.Contains(mClaim.Text, "Code accepted") || len(mClaim.Buttons) != 1 || mClaim.Buttons[0].URL != "https://k9w.example.com/ns/_/k9w-profile/telegram" {
		t.Fatalf("claimed /pair button: %+v", mClaim)
	}
	e.deliver(t, privateUpdate(701, "/pair WRON-GCOD-E123"))
	mBad := last(t, e)
	if !strings.Contains(mBad.Text, "Invalid pairing code") || len(mBad.Buttons) != 1 || mBad.Buttons[0].URL != "https://k9w.example.com/ns/_/k9w-profile/telegram" {
		t.Fatalf("invalid /pair button: %+v", mBad)
	}

	// Paired account without TOTP gets Security settings button.
	if _, err := e.s.ConfirmPairing(t.Context(), "alice", "uid-alice", 700); err != nil {
		t.Fatal(err)
	}
	fa.mu.Lock()
	a := fa.accounts["alice"]
	a.TOTPEnabled = false
	fa.accounts["alice"] = a
	fa.mu.Unlock()
	e.deliver(t, privateUpdate(700, "check pods"))
	mNoTOTP := last(t, e)
	if mNoTOTP.Text != noTOTPHTML || len(mNoTOTP.Buttons) != 1 || mNoTOTP.Buttons[0].Text != "Open k9w Security settings" || mNoTOTP.Buttons[0].URL != "https://k9w.example.com/ns/_/k9w-profile/security" {
		t.Fatalf("no-TOTP security button: %+v", mNoTOTP)
	}

	// 2. Localhost and bare IP hosts -> Telegram rejects URL buttons, so fall back to plain <a href> in text.
	for _, hostURL := range []string{"http://localhost:8080", "http://127.0.0.1:8080", "http://192.168.1.5:8080", "http://[::1]:8080"} {
		eLocal, _ := newBotPrivateEnv(t, func(o *Options) { o.PublicURL = hostURL })
		if eLocal.s.link() != "" {
			t.Errorf("link() should reject button URL for %q, got %q", hostURL, eLocal.s.link())
		}
		eLocal.deliver(t, privateUpdate(700, "/start"))
		ml := last(t, eLocal)
		wantHref := `<a href="` + hostURL + `/ns/_/k9w-profile/telegram"><b>Telegram</b> in k9w</a>`
		if len(ml.Buttons) != 0 || !strings.Contains(ml.Text, wantHref) {
			t.Errorf("%s /start fallback: buttons=%+v text=%s", hostURL, ml.Buttons, ml.Text)
		}
		// replyWithLink also falls back to <a href> when button would be rejected.
		eLocal.deliver(t, privateUpdate(700, "/pair WRON-GCOD-E123"))
		mlBad := last(t, eLocal)
		if len(mlBad.Buttons) != 0 || !strings.Contains(mlBad.Text, `<a href="`+hostURL+`/ns/_/k9w-profile/telegram">Open k9w Telegram settings</a>`) {
			t.Errorf("%s replyWithLink fallback: buttons=%+v text=%s", hostURL, mlBad.Buttons, mlBad.Text)
		}
	}

	// 3. Empty PublicURL -> no button, no <a href>.
	eEmpty, _ := newBotPrivateEnv(t, func(o *Options) { o.PublicURL = "" })
	eEmpty.deliver(t, privateUpdate(700, "/start"))
	me := last(t, eEmpty)
	if len(me.Buttons) != 0 || strings.Contains(me.Text, "<a href=") {
		t.Fatalf("empty PublicURL /start should have no links/buttons: %+v", me)
	}
}

type eventSink struct{ evs []events.Event }

func (s *eventSink) Add(e events.Event) { s.evs = append(s.evs, e) }

// A question over the bot's limit is recorded for the person, once for each
// notice; an account deleted and made again under the name is not that person.
func TestChatLimitIsRecordedForTheSender(t *testing.T) {
	sink := &eventSink{}
	e, _ := newBotPrivateEnv(t, func(o *Options) { o.Events = sink })
	e.linkGroup(t)
	pairAccount(t, e, "alice", "uid-alice", 700)
	flood := func(user int64) events.Event {
		t.Helper()
		sink.evs = nil
		for range 60 {
			e.deliver(t, update(groupID, user, "/ask why?"))
		}
		if len(sink.evs) != 1 {
			t.Fatalf("%d events: %+v", len(sink.evs), sink.evs)
		}
		return sink.evs[0]
	}
	if ev := flood(700); ev.Type != events.TypeRateLimited || ev.User != "alice" || ev.Sender != "700" || ev.Channel != events.ChannelTelegram || ev.Cluster != primaryID {
		t.Errorf("paired: %+v", ev)
	}
	if ev := flood(701); ev.User != UsernameFor(primaryID) || ev.Sender != "701" {
		t.Errorf("not paired: %+v", ev)
	}
	if name, verified := e.s.pairedWith(t.Context(), ask{user: tgUser{ID: 700}}); name != "alice" || verified != "alice" {
		t.Errorf("%q %q", name, verified)
	}
	pairAccount(t, e, "bob", "uid-of-a-deleted-bob", 702)
	if name, verified := e.s.pairedWith(t.Context(), ask{user: tgUser{ID: 702}}); name != "bob" || verified != "" {
		t.Errorf("another account of the name: %q %q", name, verified)
	}
}
