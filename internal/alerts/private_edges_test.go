package alerts

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

// privateWith is a private chat environment whose sealed record is edited by fn.
func privateWith(t *testing.T, fn func(*privateState, time.Time)) *env {
	t.Helper()
	e := newEnv(t, func(o *Options) { o.TokenKey = mmTestKey() })
	editPrivate(t, e, fn)
	return e
}

func editPrivate(t *testing.T, e *env, fn func(*privateState, time.Time)) {
	t.Helper()
	if err := e.s.mutatePrivate(t.Context(), func(st *privateState, now time.Time) error {
		if st.Pairings == nil {
			st.Pairings = map[string]Pairing{}
		}
		if st.PendingPairs == nil {
			st.PendingPairs = map[string]PendingPair{}
		}
		fn(st, now)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func pending(user, code string, now time.Time) PendingPair {
	return PendingPair{Username: user, UserID: "uid-" + user, CodeHash: hashPairCode(code), ExpiresAt: now.Add(time.Minute)}
}

func TestPairCodeOfAnAlreadyPairedAccountIsRefused(t *testing.T) {
	ctx := t.Context()
	e := privateWith(t, func(st *privateState, now time.Time) {
		st.Pairings["alice"] = Pairing{Username: "alice", UserID: "uid-alice", TGUserID: 1, MMUserID: "m1"}
		st.PendingPairs["alice"] = pending("alice", "CODE", now)
	})
	if _, _, err := e.s.ClaimPairCode(ctx, "CODE", 2, "u", "n"); !errors.Is(err, ErrAlreadyPaired) {
		t.Fatal(err)
	}
	if _, _, err := e.s.ClaimMMPairCode(ctx, "CODE", "m2", "u", "h"); !errors.Is(err, ErrAlreadyPaired) {
		t.Fatal(err)
	}
}

// With no room to count one more sender's wrong codes, they are refused
// rather than allowed to guess without a limit.
func TestPairCodeGuessesAreRefusedWhenTheCountersAreFull(t *testing.T) {
	e := privateWith(t, func(st *privateState, now time.Time) {
		st.PairFails = map[string]failCounter{}
		for i := range maxFailCounters {
			st.PairFails["x"+strconv.Itoa(i)] = failCounter{Fails: []time.Time{now}}
		}
	})
	if _, _, err := e.s.ClaimMMPairCode(t.Context(), "BAD", "m2", "u", "h"); !errors.Is(err, ErrPrivateRateLimit) {
		t.Fatal(err)
	}
}

func TestConfirmingAPairingChecksTheClaim(t *testing.T) {
	ctx := t.Context()
	claim := func(st *privateState, user string, tg int64, mm string, now time.Time) {
		p := pending(user, "C", now)
		p.ClaimedTG, p.ClaimedMM = tg, mm
		st.PendingPairs[user] = p
	}
	e := privateWith(t, func(st *privateState, now time.Time) {
		st.Pairings["alice"] = Pairing{Username: "alice", UserID: "uid-alice", TGUserID: 1, MMUserID: "m1"}
		st.Pairings["carol"] = Pairing{Username: "carol", UserID: "uid-carol", MMUserID: "m3"}
		claim(st, "alice", 2, "", now)
		claim(st, "bob", 0, "m3", now)
	})
	if _, err := e.s.ConfirmPairing(ctx, "alice", "uid-alice", 0); !errors.Is(err, ErrAlreadyPaired) {
		t.Fatal("a second Telegram user: ", err)
	}
	if _, err := e.s.ConfirmMMPairing(ctx, "bob", "uid-bob", ""); !errors.Is(err, ErrAlreadyPaired) {
		t.Fatal("a chat user of someone else: ", err)
	}
	editPrivate(t, e, func(st *privateState, now time.Time) { claim(st, "alice", 0, "m2", now) })
	if _, err := e.s.ConfirmMMPairing(ctx, "alice", "uid-alice", ""); !errors.Is(err, ErrAlreadyPaired) {
		t.Fatal("a second chat user: ", err)
	}
	editPrivate(t, e, func(st *privateState, now time.Time) {
		for i := len(st.Pairings); i < maxPairings; i++ {
			u := "u" + strconv.Itoa(i)
			st.Pairings[u] = Pairing{Username: u}
		}
		claim(st, "dave", 0, "m9", now)
	})
	if _, err := e.s.ConfirmMMPairing(ctx, "dave", "uid-dave", ""); !errors.Is(err, ErrPrivateFull) {
		t.Fatal(err)
	}
}

func TestUnpairDropsPendingChatRequestsAndUnclaimedCodes(t *testing.T) {
	ctx := t.Context()
	seed := func(st *privateState, now time.Time) {
		st.Pairings["alice"] = Pairing{Username: "alice", UserID: "uid-alice", TGUserID: 1, MMUserID: "m1"}
		st.PendingPairs["alice"] = pending("alice", "C", now)
		st.Requests = map[string]SecretRequest{"r1": {MMUserID: "m1", ExpiresAt: now.Add(time.Minute)}, "r2": {MMUserID: "other", ExpiresAt: now.Add(time.Minute)}}
		st.PendingReqs = map[string]string{"mm:m1:h": "r1", "mm:other:h": "r2"}
	}
	for name, unpair := range map[string]func(e *env) error{
		"both":       func(e *env) error { _, _, err := e.s.Unpair(ctx, "alice"); return err },
		"telegram":   func(e *env) error { _, _, err := e.s.UnpairTelegram(ctx, "alice"); return err },
		"mattermost": func(e *env) error { _, _, err := e.s.UnpairMattermost(ctx, "alice"); return err },
	} {
		e := privateWith(t, seed)
		if err := unpair(e); err != nil {
			t.Fatal(err)
		}
		st, err := e.s.readPrivate(ctx)
		if err != nil {
			t.Fatal(err)
		}
		e.clock.add(10 * time.Second)
		st, _ = e.s.readPrivate(ctx)
		if len(st.PendingPairs) != 0 {
			t.Errorf("%s: a pending code survived", name)
		}
		if _, mine := st.PendingReqs["mm:m1:h"]; mine != (name == "telegram") {
			t.Errorf("%s: pending request kept=%v", name, mine)
		}
	}
}

func TestChatWindowsAndConversationsAreBounded(t *testing.T) {
	ctx := t.Context()
	e := privateWith(t, func(st *privateState, now time.Time) {
		st.Windows = map[string]AuthWindow{}
		for i := range maxWindows {
			st.Windows["w"+strconv.Itoa(i)] = AuthWindow{ExpiresAt: now.Add(time.Duration(i+1) * time.Second)}
		}
		st.PrivateConvs = map[string]PrivateConv{}
		for i := range maxPrivateConvs {
			st.PrivateConvs["c"+strconv.Itoa(i)] = PrivateConv{ActiveAt: now.Add(-time.Duration(maxPrivateConvs-i) * time.Millisecond)}
		}
	})
	if _, err := e.s.OpenMMAuthWindow(ctx, AuthWindow{Username: "new", MMUserID: "m"}); err != nil {
		t.Fatal(err)
	}
	if err := e.s.SetMMPrivateConv(ctx, "m", "h", primaryID, "conv"); err != nil {
		t.Fatal(err)
	}
	e.clock.add(100 * time.Millisecond)
	st, err := e.s.readPrivate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := st.Windows["w0"]; ok || len(st.Windows) > maxWindows {
		t.Fatal("the window closest to its end makes room: ", len(st.Windows))
	}
	if _, ok := st.PrivateConvs["c0"]; ok || len(st.PrivateConvs) > maxPrivateConvs {
		t.Fatal("the idlest conversation makes room: ", len(st.PrivateConvs))
	}
}

func TestMuteButtonNeedsAUserAndAKnownDelivery(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t, nil)
	c, err := newClient(e.tg.URL, testToken, e.s.o.HTTPClient)
	if err != nil {
		t.Fatal(err)
	}
	var said []string
	call := func(args string, cb *tgCallback, data map[string][]byte) {
		e.s.onMuteCallback(ctx, c, cb, data, []string{"bad", primaryID}, map[string][]string{primaryID: {ChannelTelegram}}, args,
			func(s string) { said = append(said, s) })
	}
	cb := &tgCallback{From: tgUser{ID: 7}, Message: &tgMessage{Chat: tgChat{ID: groupID}, MessageID: 5}}
	call("1h", cb, nil)
	call("1h:x", &tgCallback{From: tgUser{ID: 7, IsBot: true}}, nil)
	call("1h:x", cb, map[string][]byte{clusterKey("bad", keyRuntime): []byte("{")})
	if len(said) != 3 || said[0] != "" || said[1] != "" || said[2] != "This alert is too old to mute." {
		t.Fatalf("%q", said)
	}
}

// The mute holds even when the confirmation cannot be posted.
func TestMuteConfirmationFailureIsLogged(t *testing.T) {
	ctx := t.Context()
	e, _ := newBotPrivateEnv(t, func(o *Options) { o.CanMute = func(AccountInfo, string, string) bool { return true } })
	e.linkGroup(t)
	pairAccount(t, e, "alice", "uid-alice", 7)
	if err := mutate(ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime), func(rt *runtime) error {
		f := Finding{Kind: KindCrashLoop, Namespace: "web", Name: "api"}
		rt.Open = map[string]*Open{f.key(): {Kind: f.Kind, Namespace: f.Namespace, Name: f.Name}}
		rt.Deliveries = []Delivery{{ID: "d1", ChannelID: ChannelTelegram, Kind: KindCrashLoop, MuteKeys: []string{f.key()},
			TelegramChat: formatTGID(groupID), TelegramMessage: "5"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	c, err := newClient(e.tg.URL, testToken, e.s.o.HTTPClient)
	if err != nil {
		t.Fatal(err)
	}
	e.tg.mu.Lock()
	e.tg.fail["sendMessage"] = "Bad Request: not enough rights"
	e.tg.mu.Unlock()
	var said string
	cb := &tgCallback{From: tgUser{ID: 7}, Message: &tgMessage{Chat: tgChat{ID: groupID}, MessageID: 5}}
	e.s.onMuteCallback(ctx, c, cb, storeData(t, e), []string{primaryID}, map[string][]string{primaryID: {ChannelTelegram}}, "1h:d1",
		func(s string) { said = s })
	if !strings.Contains(e.logs.String(), "cannot confirm mute") {
		t.Fatal(said, e.logs.String())
	}
}
