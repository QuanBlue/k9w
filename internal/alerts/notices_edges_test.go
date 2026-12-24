package alerts

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/store"
)

// plainNoticeAuth hides AccountID, so account checks go through Account.
type plainNoticeAuth struct {
	acct AccountInfo
	err  error
}

func (a plainNoticeAuth) Account(context.Context, string) (AccountInfo, error) { return a.acct, a.err }
func (a plainNoticeAuth) VerifyTOTP(context.Context, string, string) (AccountInfo, error) {
	return a.acct, ErrInvalidOTP
}

// deadNoticeBackend fails every read.
type deadNoticeBackend struct{ store.Backend }

func (deadNoticeBackend) Load(context.Context) (store.Snapshot, error) {
	return store.Snapshot{}, errStoreDown
}

// pairedNoticeService is alice paired with the bot of the primary cluster.
func pairedNoticeService(t *testing.T, change func(*Options)) (*Service, *noticeTGStub, *clock, *syncBuffer, Pairing) {
	t.Helper()
	s, tg, _, clk, logs := newNoticeTestEnv(t, change)
	if err := s.SetToken(t.Context(), clusters.DefaultID, testToken, "root"); err != nil {
		t.Fatal(err)
	}
	return s, tg, clk, logs, pairAccountOnBot(t, s, "alice", "uid-alice-1", 700, tokenHash(testToken))
}

func TestNoticeAccountCheckWithoutAccountIDLookup(t *testing.T) {
	for _, tc := range []struct {
		name string
		auth PrivateAuth
		sent int
		log  string
	}{
		{"no accounts source", nil, 0, ""},
		{"inactive account is silent", plainNoticeAuth{err: ErrAccountInactive}, 0, ""},
		{"failing lookup is logged", plainNoticeAuth{err: errors.New("directory down")}, 0, "cannot verify account"},
		{"active account is told", plainNoticeAuth{acct: AccountInfo{Username: "alice", ID: "uid-alice-1"}}, 1, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, tg, clk, logs, _ := pairedNoticeService(t, nil)
			s.o.Auth = tc.auth
			s.processNotice(t.Context(), noticeJob{notice: AccountNotice{User: "alice", Kind: NoticePasswordChanged, At: clk.now()}})
			if got := len(tg.messages()); got != tc.sent {
				t.Fatalf("sent %d notices, want %d", got, tc.sent)
			}
			if tc.log != "" && !strings.Contains(logs.String(), tc.log) {
				t.Fatalf("log misses %q: %s", tc.log, logs.String())
			}
		})
	}
}

func TestNoticeIsDroppedWhenItCannotBeAddressed(t *testing.T) {
	s, tg, clk, logs, p := pairedNoticeService(t, nil)
	n := AccountNotice{User: "alice", Kind: NoticePasswordChanged, At: clk.now()}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	s.processNotice(cancelled, noticeJob{notice: n})
	s.processNotice(t.Context(), noticeJob{notice: AccountNotice{Kind: NoticePasswordChanged}})
	muted := p
	muted.MuteSecurity = true
	s.processNotice(t.Context(), noticeJob{notice: n, pairing: &muted})
	if got := tg.messages(); len(got) != 0 || logs.String() != "" {
		t.Fatalf("dropped notices sent %+v, logged %q", got, logs.String())
	}

	// The store fails: the pairing, or the bot tokens, cannot be read.
	good := s.o.Backend
	s.o.Backend = deadNoticeBackend{good}
	s.processNotice(t.Context(), noticeJob{notice: n})
	if !strings.Contains(logs.String(), "cannot read pairings") {
		t.Fatalf("log: %s", logs.String())
	}
	s.processNotice(t.Context(), noticeJob{notice: n, pairing: &p})
	if !strings.Contains(logs.String(), "cannot read bot tokens") || len(tg.messages()) != 0 {
		t.Fatalf("log: %s, sent %+v", logs.String(), tg.messages())
	}
}

func TestNoticeTimesAreFilledInWhenMissing(t *testing.T) {
	s, tg, clk, _, p := pairedNoticeService(t, nil)
	s.Start()
	defer s.Close()
	at := "1 Jul 2026, 12:00 UTC"
	for _, notify := range []func(){
		func() { s.NotifyAccount("alice", AccountNotice{Kind: NoticePasswordChanged}) },
		func() { s.NotifyUnpaired(p, AccountNotice{}) },
		func() { s.NotifyNoticesOff(p, AccountNotice{}) },
	} {
		notify()
		s.DrainNotices(t.Context())
		msgs := tg.messages()
		if len(msgs) == 0 || !strings.Contains(msgs[len(msgs)-1].Text, at) {
			t.Fatalf("notice without the current time %s: %+v", clk.now(), msgs)
		}
	}
	if n := len(tg.messages()); n != 3 {
		t.Fatalf("sent %d notices", n)
	}
}

func TestDrainNoticesGivesUpWithItsContext(t *testing.T) {
	var none *Service
	none.DrainNotices(t.Context())

	// No worker runs: the drain marker is queued and never answered.
	s, _, _, _, _ := pairedNoticeService(t, nil)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		s.DrainNotices(ctx)
		close(done)
	}()
	waitFor(t, "drain marker queued", func() bool { return len(s.notices.ch) == 1 })
	cancel()
	<-done

	// A full queue cannot take the marker: the call still returns.
	for len(s.notices.ch) < cap(s.notices.ch) {
		s.notices.ch <- noticeJob{}
	}
	s.DrainNotices(ctx)
	if len(s.notices.ch) != cap(s.notices.ch) {
		t.Fatal("a cancelled drain changed the queue")
	}
}

func TestNoticeRateKeepsTheNewestSwitchOff(t *testing.T) {
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	u := &userNoticeRate{sent: []time.Time{now}, off: []time.Time{now.Add(time.Minute)}}
	if got := u.latest(); !got.Equal(now.Add(time.Minute)) {
		t.Fatalf("latest = %v", got)
	}
}

func TestPrivateNoticeDeliveryRefusals(t *testing.T) {
	s, tg, _, _, p := pairedNoticeService(t, nil)
	ctx := t.Context()
	bots, err := s.configuredNoticeBots(ctx)
	if err != nil || len(bots) != 1 {
		t.Fatalf("bots: %v %v", bots, err)
	}
	if err := s.deliverNotice(ctx, Pairing{}, "x", bots, false); err == nil || !strings.Contains(err.Error(), "invalid private Telegram") {
		t.Fatalf("no chat: %v", err)
	}
	if err := s.deliverMMNotice(ctx, Pairing{}, "x", nil, false); err == nil || !strings.Contains(err.Error(), "invalid private Mattermost") {
		t.Fatalf("no user: %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	other := p
	other.Bot = "gone"
	if err := s.deliverNotice(cancelled, other, "x", bots, false); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled telegram: %v", err)
	}
	if err := s.deliverMMNotice(cancelled, Pairing{MMUserID: testMMUserID}, "x", []mmNoticeBot{{}}, false); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled mattermost: %v", err)
	}
	tg.setFail(testToken, 403, "Forbidden: blocked")
	if err := s.deliverNotice(ctx, other, "x", bots, true); err == nil || !strings.Contains(err.Error(), "blocked") {
		t.Fatalf("every bot failing: %v", err)
	}
	if _, err := s.SendTestNotice(ctx, "alice", "uid-alice-1"); err == nil || !strings.Contains(err.Error(), "blocked") {
		t.Fatalf("test notice: %v", err)
	}
}

func TestPairingBotIsOnlySavedForTheSamePairing(t *testing.T) {
	e, _, fs, seed := faultFixture(t)
	ctx := t.Context()
	fs.reset(seed)
	_, before := fs.counts()
	e.s.savePairingBot(ctx, "alice", "uid-other", 700, "newbot")
	e.s.savePairingBot(ctx, "alice", "uid-alice", 999, "newbot")
	e.s.savePairingMMBot(ctx, "alice", "uid-other", testMMUserID, "newbot")
	e.s.savePairingMMBot(ctx, "alice", "uid-alice", "someoneelse", "newbot")
	e.s.savePairingBot(ctx, "alice", "uid-alice", 700, "")
	if _, after := fs.counts(); after != before {
		t.Fatalf("a mismatched pairing was written %d times", after-before)
	}
	e.s.savePairingMMBot(ctx, "alice", "uid-alice", testMMUserID, "newbot")
	st, err := e.s.readPrivate(ctx)
	if err != nil || st.Pairings["alice"].MMBot != "newbot" {
		t.Fatalf("pairing: %+v %v", st.Pairings["alice"], err)
	}
}

func TestNoticeBotsSkipUnusableAndDuplicateChannels(t *testing.T) {
	ctx := t.Context()
	e, fm, _ := newMMEnv(t, func(o *Options) {
		o.TokenFile = ""
		o.Clusters = func() []ClusterInfo {
			return []ClusterInfo{{ID: primaryID, Primary: true}, {ID: "prod"}, {ID: "stage"}, {ID: "broken"}}
		}
	})
	mm := MMConfigInput{APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID, Token: testMMToken}
	for _, c := range []string{primaryID, "prod"} {
		if err := e.s.SetMattermost(ctx, c, mm, "root"); err != nil {
			t.Fatal(err)
		}
		if err := e.s.SetToken(ctx, c, testToken, "root"); err != nil {
			t.Fatal(err)
		}
	}
	// "stage" keeps a Telegram token that is none and a server address that is none.
	seal := func(suffix, text string, aad []byte, v int) []byte {
		sealed, err := store.Seal(e.s.o.TokenKey, aad, []byte(text))
		if err != nil {
			t.Fatal(err)
		}
		data := map[string][]byte{}
		if err := setStoredJSON(data, suffix, tokenRecord{V: v, Sealed: sealed}); err != nil {
			t.Fatal(err)
		}
		return data[suffix]
	}
	snap, err := e.s.o.Backend.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	snap.Data[clusterKey("stage", keyToken)] = seal(keyToken, "not a token", tokenAAD("stage"), tokenVersion)
	snap.Data[clusterKey("stage", keyMMToken)] = seal(keyMMToken, testMMToken2, mmTokenAAD("stage"), mmTokenVersion)
	if err := setStoredJSON(snap.Data, clusterKey("stage", keyMM), mmConfig{APIURL: "ftp://nowhere", ChannelID: testMMChanID}); err != nil {
		t.Fatal(err)
	}
	snap.Data[clusterKey("broken", keyChannels)] = []byte("{")
	if err := e.s.o.Backend.Save(ctx, snap, snap.Data); err != nil {
		t.Fatal(err)
	}
	tgBots, err := e.s.configuredNoticeBots(ctx)
	if err != nil || len(tgBots) != 1 || tgBots[0].hash != tokenHash(testToken) {
		t.Fatalf("telegram bots: %+v %v", tgBots, err)
	}
	mmBots, err := e.s.configuredMMNoticeBots(ctx)
	if err != nil || len(mmBots) != 1 || mmBots[0].hash != tokenHash(testMMToken) {
		t.Fatalf("mattermost bots: %+v %v", mmBots, err)
	}
}

func TestMattermostNoticeFailuresAreReported(t *testing.T) {
	e, fm, _, _ := faultFixture(t)
	ctx := t.Context()
	bots, err := e.s.configuredMMNoticeBots(ctx)
	if err != nil || len(bots) != 1 {
		t.Fatalf("bots: %v %v", bots, err)
	}
	fm.Close()
	p := Pairing{Username: "alice", UserID: "uid-alice", MMUserID: testMMUserID}
	if err := e.s.deliverMMNotice(ctx, p, "x", bots, false); err == nil {
		t.Fatal("a closed server took a notice")
	}
	unknown := bots[0]
	unknown.botID = ""
	if err := e.s.sendMMDirectNotice(ctx, unknown, testMMUserID, "x"); err == nil {
		t.Fatal("an unknown bot identity was not looked up")
	}
	e.s.processNotice(ctx, noticeJob{notice: AccountNotice{User: "alice", Kind: NoticePasswordChanged, At: e.clock.now()}})
	if !strings.Contains(e.logs.String(), "cannot send account security notice\" channel=mattermost") {
		t.Fatalf("log: %s", e.logs.String())
	}
}

func TestNoticeWithoutAUsableBotIsNotSent(t *testing.T) {
	s, tg, clk, logs, p := pairedNoticeService(t, nil)
	mmOnly := p
	mmOnly.TGUserID, mmOnly.MMUserID = 0, testMMUserID
	s.processNotice(t.Context(), noticeJob{notice: AccountNotice{User: "alice", Kind: NoticePasswordChanged, At: clk.now()}, pairing: &mmOnly})
	if len(tg.messages()) != 0 || logs.String() != "" {
		t.Fatalf("sent %+v, log %q", tg.messages(), logs.String())
	}
	if err := s.deliverNotice(t.Context(), p, "x", nil, false); !errors.Is(err, ErrNoBotConfigured) {
		t.Fatalf("no bot: %v", err)
	}
}
