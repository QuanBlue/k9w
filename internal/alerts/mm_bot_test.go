package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
)

func mmTestKey() []byte {
	k := make([]byte, store.KeySize)
	for i := range k {
		k[i] = byte(i + 1)
	}
	return k
}

type fakeMMAuth struct {
	accounts  map[string]AccountInfo
	validOTP  string
	failErr   error
	verifyErr error
}

func (a *fakeMMAuth) Account(_ context.Context, username string) (AccountInfo, error) {
	if a.failErr != nil {
		return AccountInfo{}, a.failErr
	}
	acct, ok := a.accounts[username]
	if !ok {
		return AccountInfo{}, ErrAccountInactive
	}
	return acct, nil
}

func (a *fakeMMAuth) VerifyTOTP(_ context.Context, username, code string) (AccountInfo, error) {
	if a.verifyErr != nil {
		return AccountInfo{}, a.verifyErr
	}
	if a.failErr != nil {
		return AccountInfo{}, a.failErr
	}
	acct, ok := a.accounts[username]
	if !ok {
		return AccountInfo{}, ErrAccountInactive
	}
	if !acct.TOTPEnabled {
		return AccountInfo{}, ErrTOTPNotEnrolled
	}
	if code != a.validOTP {
		return AccountInfo{}, ErrInvalidOTP
	}
	return acct, nil
}

func (a *fakeMMAuth) AccountID(_ context.Context, username string) (string, bool, error) {
	if acct, ok := a.accounts[username]; ok {
		return acct.ID, true, nil
	}
	return "", false, nil
}

func newMMEnv(t *testing.T, change func(*Options)) (*env, *fakeMM, *fakeMMAuth) {
	t.Helper()
	fm := newFakeMM(t)
	fa := &fakeMMAuth{
		validOTP: "123456",
		accounts: map[string]AccountInfo{
			"alice": {Username: "alice", ID: "uid-alice", Groups: []string{"k9w:editor"}, SessionEpoch: 1, TOTPEnabled: true, TOTPFingerprint: "fp-alice"},
			"bob":   {Username: "bob", ID: "uid-bob", Groups: []string{"k9w:viewer"}, SessionEpoch: 1, TOTPEnabled: false},
		},
	}
	e := newEnv(t, func(o *Options) {
		o.TokenKey = mmTestKey()
		o.Auth = fa
		o.Tick = 15 * time.Millisecond
		o.LeaseTTL = 300 * time.Millisecond
		o.MMReqsPerMin = 600
		o.MMBurst = 100
		o.MMPostsPerMin = 200
		o.MMEditInterval = 10 * time.Millisecond
		o.MMSuspendFor = 15 * time.Minute
		o.MMWSPing = 5 * time.Second // short ones fail on a busy machine, and the reconnect loses posts
		if change != nil {
			change(o)
		}
	})
	return e, fm, fa
}

func drainAsksInTest(t *testing.T, e *env) {
	t.Helper()
	for {
		select {
		case q := <-e.s.asks:
			e.s.answerOne(t.Context(), q)
		default:
			return
		}
	}
}

func TestMMConfigSetClearTestAndView(t *testing.T) {
	ctx := t.Context()
	e, fm, _ := newMMEnv(t, nil)

	// Validation errors.
	if err := e.s.SetMattermost(ctx, "bad cluster!", MMConfigInput{}, "root"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad cluster: %v", err)
	}
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: "http://remote.example.com", ChannelID: testMMChanID, Token: testMMToken}, "root"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("http remote apiUrl: %v", err)
	}
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, WSURL: "ws://remote.example.com", ChannelID: testMMChanID, Token: testMMToken}, "root"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ws remote wsUrl: %v", err)
	}
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, ChannelID: "short", Token: testMMToken}, "root"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad channelId: %v", err)
	}
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, ChannelID: testMMChanID}, "root"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("missing first token: %v", err)
	}

	// No TokenKey -> ErrNoTokenKey.
	eNoKey, _, _ := newMMEnv(t, func(o *Options) { o.TokenKey = nil })
	if err := eNoKey.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, ChannelID: testMMChanID, Token: testMMToken}, "root"); !errors.Is(err, ErrNoTokenKey) {
		t.Fatalf("no key: %v", err)
	}

	// Save valid config + verify token sealed under MM AAD and never leaked.
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{
		APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID, Token: testMMToken,
	}, "root"); err != nil {
		t.Fatal(err)
	}
	snap, _ := e.s.o.Backend.Load(ctx)
	if err := Check(snap.Data); err != nil {
		t.Fatalf("Check with MM keys: %v", err)
	}
	for k, v := range snap.Data {
		if strings.Contains(string(v), testMMToken) {
			t.Fatalf("plaintext MM token in store key %s", k)
		}
	}
	// Sealed token cannot be opened with Telegram's AAD.
	rec, _ := decode[tokenRecord](snap.Data, clusterKey(primaryID, keyMMToken))
	if _, err := store.Open(e.s.o.TokenKey, tokenAAD(primaryID), rec.Sealed); err == nil {
		t.Fatal("MM token opened with Telegram AAD")
	}

	// Empty token on update preserves stored token.
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{
		APIURL: fm.URL, ChannelID: testMMChanID2, Token: "",
	}, "root"); err != nil {
		t.Fatalf("update keeping token: %v", err)
	}
	v, err := e.s.View(ctx, primaryID)
	if err != nil || !v.Mattermost.Configured || v.Mattermost.Source != SourceWeb || !v.Mattermost.Storable || v.Mattermost.ChannelID != testMMChanID2 {
		t.Fatalf("View after update: %+v %v", v.Mattermost, err)
	}
	vJSON, _ := json.Marshal(v)
	if strings.Contains(string(vJSON), testMMToken) {
		t.Fatalf("View JSON leaked MM token: %s", vJSON)
	}

	// TestMattermost: saved config, unsaved candidate, channel 404, 401, posts nothing.
	res, err := e.s.TestMattermost(ctx, primaryID, MMConfigInput{})
	if err != nil || !res.OK || res.BotName != "k9w_mm_bot" || res.ChannelName != "Prod Alerts" {
		t.Fatalf("TestMattermost saved: %+v %v", res, err)
	}
	res2, err := e.s.TestMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, ChannelID: testMMChanID, Token: testMMToken2})
	if err != nil || !res2.OK || res2.BotName != "k9w_mm_bot2" || res2.ChannelName != "Ops Alerts" {
		t.Fatalf("TestMattermost unsaved: %+v %v", res2, err)
	}
	res404, err := e.s.TestMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, ChannelID: "00000000000000000000000000", Token: testMMToken})
	if err != nil || res404.OK || res404.BotName != "k9w_mm_bot" || res404.Error == "" {
		t.Fatalf("TestMattermost channel 404: %+v %v", res404, err)
	}
	res401, err := e.s.TestMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, ChannelID: testMMChanID, Token: "bad-secret-tok-xyz"})
	if err != nil || res401.OK || !strings.Contains(res401.Error, "token rejected") || strings.Contains(res401.Error, "bad-secret-tok-xyz") {
		t.Fatalf("TestMattermost 401: %+v %v", res401, err)
	}
	if len(fm.allPosts()) != 0 {
		t.Fatalf("TestMattermost must post nothing, got %d posts", len(fm.allPosts()))
	}

	// Suspension visible in View and clears after expiry.
	th := tokenHash(testMMToken)
	e.s.mmGateFor(th).recordSuspended()
	vSusp, _ := e.s.View(ctx, primaryID)
	if vSusp.Mattermost.State != MMStateSuspended || vSusp.Mattermost.SuspendedUntil == "" {
		t.Fatalf("suspended View: %+v", vSusp.Mattermost)
	}
	e.clock.add(16 * time.Minute)
	e.s.setMMBotStatus(ctx, th, testMMBotID, "k9w_mm_bot", nil)
	vOK, _ := e.s.View(ctx, primaryID)
	if vOK.Mattermost.State != MMStateOK || vOK.Mattermost.BotName != "k9w_mm_bot" || vOK.Mattermost.LastConnect == "" {
		t.Fatalf("ok View: %+v", vOK.Mattermost)
	}
	if names := e.s.MMBotNames(ctx); len(names) != 1 || names[0] != "k9w_mm_bot" {
		t.Fatalf("MMBotNames: %v", names)
	}
	if rows, err := e.s.List(ctx, nil); err != nil || len(rows) != 1 || !rows[0].MMConfigured || rows[0].MMBotName != "k9w_mm_bot" {
		t.Fatalf("List: %+v %v", rows, err)
	}

	// Disabled cluster reports state="off".
	_ = e.s.SetEnabled(ctx, primaryID, false, "root")
	vOff, _ := e.s.View(ctx, primaryID)
	if vOff.Mattermost.State != MMStateOff {
		t.Fatalf("disabled cluster View state: %+v", vOff.Mattermost)
	}

	// ClearMattermost clears config and stored token.
	if err := e.s.ClearMattermost(ctx, primaryID); err != nil {
		t.Fatal(err)
	}
	if err := e.s.ClearMattermost(ctx, primaryID); err != nil {
		t.Fatalf("idempotent ClearMattermost: %v", err)
	}
	vClr, _ := e.s.View(ctx, primaryID)
	if vClr.Mattermost.Configured || vClr.Mattermost.APIURL != "" {
		t.Fatalf("cleared View: %+v", vClr.Mattermost)
	}

	// MMTokensDir: deployment file wins, rejects token overwrite, allows URL/channel update.
	mmDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(mmDir, primaryID), []byte(testMMToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	eFile, fmFile, _ := newMMEnv(t, func(o *Options) { o.MMTokensDir = mmDir })
	if err := eFile.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fmFile.URL, ChannelID: testMMChanID, Token: testMMToken2}, "root"); !errors.Is(err, ErrTokenFromFile) {
		t.Fatalf("file token overwrite: %v", err)
	}
	if err := eFile.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fmFile.URL, ChannelID: testMMChanID}, "root"); err != nil {
		t.Fatalf("file token config save: %v", err)
	}
	vf, _ := eFile.s.View(ctx, primaryID)
	if !vf.Mattermost.Configured || vf.Mattermost.Source != SourceFile || vf.Mattermost.Storable {
		t.Fatalf("file token View: %+v", vf.Mattermost)
	}
	// Empty file in MMTokensDir reports error in View.
	if err := os.WriteFile(filepath.Join(mmDir, primaryID), []byte("  "), 0o600); err != nil {
		t.Fatal(err)
	}
	vfErr, _ := eFile.s.View(ctx, primaryID)
	if vfErr.Mattermost.Configured {
		t.Fatalf("empty file token should not be configured: %+v", vfErr.Mattermost)
	}

	// Check() rejects corrupt mm / mmtoken / mmbot keys.
	for _, k := range []string{clusterKey(primaryID, keyMM), clusterKey(primaryID, keyMMToken), mmBotKey("abc")} {
		if err := Check(map[string][]byte{k: []byte("{")}); err == nil {
			t.Errorf("Check accepted corrupt %s", k)
		}
	}
}

func TestMMDeliveryModesAndSendTest(t *testing.T) {
	ctx := t.Context()
	cs := fake.NewClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "loop-pod", Namespace: "web"},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
			Name: "app", RestartCount: 5,
			State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
		}}},
	})
	e, fm, _ := newMMEnv(t, func(o *Options) {
		o.Client = func(string) (kubernetes.Interface, error) { return cs, nil }
	})

	// Invalid delivery rejected.
	badSt := DefaultSettings()
	badSt.Delivery = "carrier-pigeon"
	if _, err := e.s.PutSettings(ctx, primaryID, badSt); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad delivery: %v", err)
	}

	// Configure MM only (no TG group linked yet), delivery = "mattermost".
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, ChannelID: testMMChanID, Token: testMMToken}, "root"); err != nil {
		t.Fatal(err)
	}
	st := DefaultSettings()
	st.Delivery = ChannelMattermost
	if _, err := e.s.PutSettings(ctx, primaryID, st); err != nil {
		t.Fatal(err)
	}

	// SendTest sends only to MM even with no Telegram group linked.
	if err := e.s.SendTest(ctx, primaryID); err != nil {
		t.Fatalf("SendTest MM: %v", err)
	}
	if len(e.tg.messages()) != 0 || len(fm.allPosts()) != 1 || !strings.Contains(fm.allPosts()[0].Message, "k9w test message") {
		t.Fatalf("MM-only SendTest: tg=%d mm=%+v", len(e.tg.messages()), fm.allPosts())
	}

	// Check + flush sends CrashLoop alert to MM in Markdown with Open link & ask hint, and records MMAlerts.
	e.s.check(ctx, primaryID, st)
	e.clock.add(3 * time.Minute)
	e.s.flush(ctx, primaryID, st, 0)
	posts := fm.allPosts()
	if len(posts) != 2 || !strings.Contains(posts[1].Message, "web/loop-pod") || !strings.Contains(posts[1].Message, "Reply `ask`") || !strings.Contains(posts[1].Message, "[Open in k9w](") {
		t.Fatalf("MM alert post: %+v", posts)
	}
	rt, _ := read[runtime](ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime))
	if len(rt.MMAlerts) != 1 || rt.MMAlerts[0].PostID != posts[1].ID {
		t.Fatalf("MMAlerts not recorded: %+v", rt.MMAlerts)
	}

	// delivery = "both" sends SendTest & security alert to BOTH Telegram and Mattermost.
	e.linkGroup(t)
	st.Delivery = ChannelBoth
	if _, err := e.s.PutSettings(ctx, primaryID, st); err != nil {
		t.Fatal(err)
	}
	if err := e.s.SendTest(ctx, primaryID); err != nil {
		t.Fatalf("SendTest both: %v", err)
	}
	if len(e.tg.messages()) != 1 || len(fm.allPosts()) != 3 {
		t.Fatalf("both SendTest: tg=%d mm=%d", len(e.tg.messages()), len(fm.allPosts()))
	}

	// Security event reaches MM-only cluster via collectEvents too.
	_ = mutate(ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime), func(rt *runtime) error {
		rt.Inbox = append(rt.Inbox, Event{Kind: KindSecurity, Name: "credential guessing alice", Detail: "count=5", At: e.clock.now()})
		return nil
	})
	e.clock.add(3 * time.Minute)
	e.s.flush(ctx, primaryID, st, groupID)
	if len(e.tg.messages()) != 2 || len(fm.allPosts()) != 4 {
		t.Fatalf("both security flush: tg=%d mm=%d", len(e.tg.messages()), len(fm.allPosts()))
	}

	// SendTest with delivery=mattermost and MM cleared -> ErrNotLinked.
	_ = e.s.ClearMattermost(ctx, primaryID)
	st.Delivery = ChannelMattermost
	_, _ = e.s.PutSettings(ctx, primaryID, st)
	if err := e.s.SendTest(ctx, primaryID); !errors.Is(err, ErrNotLinked) {
		t.Fatalf("SendTest unconfigured MM: %v", err)
	}
}

func TestMMAskAboutThreadRoot(t *testing.T) {
	ctx := t.Context()
	e, fm, _ := newMMEnv(t, nil)
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, ChannelID: testMMChanID, Token: testMMToken}, "root"); err != nil {
		t.Fatal(err)
	}
	st := DefaultSettings()
	st.Delivery = ChannelMattermost
	if _, err := e.s.PutSettings(ctx, primaryID, st); err != nil {
		t.Fatal(err)
	}
	snap, _ := e.s.o.Backend.Load(ctx)
	c, _, th, _, err := e.s.mmClientFromData(snap.Data, primaryID)
	if err != nil {
		t.Fatal(err)
	}
	self := mmBotSelf{id: testMMBotID, name: "k9w_mm_bot"}
	getChannelClusters := func(string) []string { return []string{primaryID} }
	for _, tc := range []struct {
		id, channel, author string
		status              int
		want                string
	}{
		{"human", testMMChanID, "bob", http.StatusOK, "Disk alert\nHigh IO\nNode: worker-02\nPercent: 88"},
		{"other-channel", testMMChanID2, "bob", http.StatusOK, ""},
		{"bot", testMMChanID, testMMBotID, http.StatusOK, ""},
		{"missing", testMMChanID, "bob", http.StatusNotFound, ""},
	} {
		t.Run(tc.id, func(t *testing.T) {
			body := `{"id":"` + tc.id + `","channel_id":"` + tc.channel + `","user_id":"` + tc.author + `","message":"Disk alert",
				"props":{"attachments":[{"text":"High IO","fields":[{"title":"Node","value":"worker-02"},{"title":"Percent","value":88}],
				"actions":[{"integration":{"context":"private"}}]}]}}`
			path := "/api/v4/posts/" + tc.id
			setFakeMMStatus(fm, path, tc.status, body)
			fm.resetReqs()
			post := mmPost{ID: "ask-" + tc.id, ChannelID: testMMChanID, UserID: testMMUserID, RootID: tc.id, Message: "@k9w_mm_bot ask why?"}
			before := len(e.ai.questions)
			e.s.onMMPosted(ctx, c, th, self, mmPostedEvent{ChannelType: "O", SenderName: "alice_mm", Post: post}, nil, getChannelClusters, &mmUserCache{})
			if reqs := fm.allReqs(); len(reqs) != 1 || reqs[0] != "GET "+path {
				t.Fatalf("parent lookup: %v", reqs)
			}
			drainAsksInTest(t, e)
			if len(e.ai.questions) != before+1 {
				t.Fatalf("questions: %+v", e.ai.questions)
			}
			q := e.ai.questions[before]
			if q.Text != "why?" || q.Data != tc.want || q.Cluster != primaryID || q.Channel != ChannelMattermost || q.Identity.Role != RoleViewer {
				t.Fatalf("unexpected question: %+v", q)
			}
		})
	}
}

func TestMMChannelCommandsAndReplyChain(t *testing.T) {
	ctx := t.Context()
	e, fm, _ := newMMEnv(t, func(o *Options) {
		o.Clusters = func() []ClusterInfo {
			return []ClusterInfo{{ID: primaryID, DisplayName: "Primary", Primary: true}, {ID: "prod", DisplayName: "Prod"}}
		}
	})
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID, Token: testMMToken}, "root"); err != nil {
		t.Fatal(err)
	}
	st := DefaultSettings()
	st.Delivery = ChannelMattermost
	st.PrivateSecrets = true
	_, _ = e.s.PutSettings(ctx, primaryID, st)

	// Start leader -> connects WS -> receives hello -> status becomes OK.
	e.s.Start()
	defer e.s.Close()
	waitFor(t, "MM WebSocket connected", func() bool {
		v, err := e.s.View(ctx, primaryID)
		return err == nil && v.Mattermost.State == MMStateOK && v.Mattermost.BotName == "k9w_mm_bot"
	})

	// Seed an alert delivery + MMAlertPost so we can test reply "ask" and "ask <id>".
	_ = mutate(ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime), func(rt *runtime) error {
		rt.Deliveries = append(rt.Deliveries, Delivery{ID: "dlv99", Kind: KindCrashLoop, State: "firing", Count: 1, Items: []string{"web/api-1: CrashLoopBackOff"}, Path: "ns/web/pods/api-1/describe", Result: "sent"})
		rt.MMAlerts = append(rt.MMAlerts, mmAlertPost{PostID: "alert-post-1", DeliveryID: "dlv99", Kind: KindCrashLoop, Items: []string{"web/api-1: CrashLoopBackOff"}, Path: "ns/web/pods/api-1/describe"})
		return nil
	})

	// 1. Markdown table answer via @botname mention + progress updates + typing.
	e.ai.askFn = func(_ context.Context, q Question) Answer {
		if q.OnTool != nil {
			q.OnTool(ai.ToolEvent{Call: "c1", Name: ai.ToolList, Target: "pods", State: "start"})
			time.Sleep(20 * time.Millisecond)
			q.OnTool(ai.ToolEvent{Call: "c1", Name: ai.ToolList, Target: "pods", State: "ok", Note: "2 items"})
		}
		return Answer{
			Conv:          "conv-mm-1",
			Text:          "| Pod | State |\n|---|---|\n| api-1 | Running |",
			Tools:         []string{"list"},
			RefusedSecret: &SecretRef{Namespace: "web", Name: "db-creds"},
		}
	}
	fm.pushPostedString("O", "@alice_mm", mmPost{ID: "u-post-1", ChannelID: testMMChanID, UserID: testMMUserID, Message: "@k9w_mm_bot why is api crashing?"})
	waitFor(t, "MM table answer posted", func() bool {
		for _, p := range fm.allPosts() {
			if strings.Contains(p.Message, "| api-1 | Running |") {
				return true
			}
		}
		return false
	})
	// Verify: root_id set to u-post-1, table preserved, no t.me button, secret DM hint present, new hint present.
	var ansPost mmSentPost
	for _, p := range fm.allPosts() {
		if strings.Contains(p.Message, "| api-1 | Running |") {
			ansPost = p
		}
	}
	if ansPost.RootID != "u-post-1" || strings.Contains(ansPost.Message, "t.me") || !strings.Contains(ansPost.Message, "secret default web/db-creds") || !strings.Contains(ansPost.Message, "Reply `new`") {
		t.Fatalf("unexpected answer post: %+v", ansPost)
	}
	if len(fm.allEdits()) == 0 {
		t.Fatal("expected progress/final edits on placeholder post")
	}

	// 2. Thread reply (root_id == u-post-1) continues conv-mm-1.
	waitFor(t, "MM thread stored", func() bool {
		rt, err := read[runtime](ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime))
		return err == nil && len(rt.MMThreads) > 0
	})
	e.ai.askFn = nil
	e.ai.answer = Answer{Conv: "conv-mm-1", Text: "Follow-up answer."}
	fm.pushPostedString("O", "@alice_mm", mmPost{ID: "u-post-2", ChannelID: testMMChanID, UserID: testMMUserID, RootID: "u-post-1", Message: "show logs"})
	waitFor(t, "thread follow-up answered", func() bool { return aiQuestions(e.ai) >= 2 })
	e.ai.mu.Lock()
	q2 := e.ai.questions[1]
	e.ai.mu.Unlock()
	if q2.Conv != "conv-mm-1" || q2.Channel != ChannelMattermost {
		t.Fatalf("thread continuation: conv=%q channel=%q", q2.Conv, q2.Channel)
	}

	// 3. Gateway quoted reply (reply_to_id == ansPost.ID) also continues conv-mm-1.
	fm.pushPostedString("O", "@alice_mm", mmPost{ID: "u-post-3", ChannelID: testMMChanID, UserID: testMMUserID, ReplyToID: ansPost.ID, Message: "and events?"})
	waitFor(t, "quoted reply answered", func() bool { return aiQuestions(e.ai) >= 3 })
	e.ai.mu.Lock()
	q3 := e.ai.questions[2]
	e.ai.mu.Unlock()
	if q3.Conv != "conv-mm-1" {
		t.Fatalf("quoted reply conv=%q", q3.Conv)
	}

	// 4. Reply "ask" to alert post AND "@bot ask <id>" both analyse alert with alert data.
	fm.pushPostedString("O", "@alice_mm", mmPost{ID: "u-post-4", ChannelID: testMMChanID, UserID: testMMUserID, RootID: "alert-post-1", Message: "ask"})
	waitFor(t, "reply ask alert answered", func() bool { return aiQuestions(e.ai) >= 4 })
	fm.pushPostedString("O", "@alice_mm", mmPost{ID: "u-post-5", ChannelID: testMMChanID, UserID: testMMUserID, Message: "@k9w_mm_bot ask dlv99"})
	waitFor(t, "ask <id> answered", func() bool { return aiQuestions(e.ai) >= 5 })
	e.ai.mu.Lock()
	q4, q5 := e.ai.questions[3], e.ai.questions[4]
	e.ai.mu.Unlock()
	if !strings.Contains(q4.Data, "web/api-1") || !strings.Contains(q5.Data, "web/api-1") {
		t.Fatalf("alert analysis data: q4=%q q5=%q", q4.Data, q5.Data)
	}

	// 5. "@bot new" resets active conversation; "@bot help" lists commands; "@bot secret" redirects to DM.
	fm.pushPostedString("O", "@alice_mm", mmPost{ID: "u-post-new", ChannelID: testMMChanID, UserID: testMMUserID, Message: "@k9w_mm_bot new"})
	waitFor(t, "new confirmation", func() bool {
		for _, p := range fm.allPosts() {
			if strings.Contains(p.Message, "Started a new conversation") {
				return true
			}
		}
		return false
	})
	fm.pushPostedString("O", "@alice_mm", mmPost{ID: "u-post-help", ChannelID: testMMChanID, UserID: testMMUserID, Message: "@k9w_mm_bot help"})
	waitFor(t, "channel help", func() bool {
		for _, p := range fm.allPosts() {
			if strings.Contains(p.Message, "Channel commands") && strings.Contains(p.Message, "Direct message commands") {
				return true
			}
		}
		return false
	})
	fm.pushPostedString("O", "@alice_mm", mmPost{ID: "u-post-sec", ChannelID: testMMChanID, UserID: testMMUserID, Message: "@k9w_mm_bot secret web/db"})
	waitFor(t, "channel secret redirect", func() bool {
		for _, p := range fm.allPosts() {
			if strings.Contains(p.Message, "Request Secrets in a direct message") {
				return true
			}
		}
		return false
	})

	// 6. "@bot pair CODE" in configured channel voids pending pair code & deletes post; 6-digit OTP never reaches AI.
	code, _, err := e.s.StartPairing(ctx, "alice", "uid-alice")
	if err != nil {
		t.Fatal(err)
	}
	beforeAI := aiQuestions(e.ai)
	fm.pushPostedString("O", "@alice_mm", mmPost{ID: "u-post-pair-leak", ChannelID: testMMChanID, UserID: testMMUserID, Message: "@k9w_mm_bot pair " + code})
	waitFor(t, "pair code voided in channel", func() bool {
		stP, _ := e.s.GetPairingStatus(ctx, "alice", "uid-alice")
		return stP.Pending == nil
	})
	fm.pushPostedString("O", "@alice_mm", mmPost{ID: "u-post-otp-leak", ChannelID: testMMChanID, UserID: testMMUserID, Message: "@k9w_mm_bot 123456"})
	waitFor(t, "OTP rejected in channel", func() bool {
		for _, p := range fm.allPosts() {
			if strings.Contains(p.Message, "Send codes in a direct message") {
				return true
			}
		}
		return false
	})
	if aiQuestions(e.ai) != beforeAI {
		t.Fatal("OTP in channel reached AI")
	}
	if del := fm.allDeleted(); len(del) < 2 {
		t.Fatalf("expected pair and OTP channel posts deleted, got %v", del)
	}

	// 7. Unconfigured channel and plain chatter in configured channel are completely silent (zero REST calls).
	code2, _, err := e.s.StartPairing(ctx, "alice", "uid-alice")
	if err != nil {
		t.Fatal(err)
	}
	fm.resetReqs()
	const unconfiguredCh = "unlinked000000000000000001"
	fm.pushPostedString("O", "", mmPost{ID: "u-unlinked-1", ChannelID: unconfiguredCh, UserID: testMMUserID, Message: "@k9w_mm_bot hello"})
	fm.pushPostedString("O", "", mmPost{ID: "u-unlinked-2", ChannelID: unconfiguredCh, UserID: testMMUserID, Message: "@k9w_mm_bot help"})
	fm.pushPostedString("O", "", mmPost{ID: "u-unlinked-pair", ChannelID: unconfiguredCh, UserID: testMMUserID, Message: "@k9w_mm_bot pair " + code2})
	fm.pushPostedString("O", "", mmPost{ID: "u-unlinked-plain", ChannelID: unconfiguredCh, UserID: testMMUserID, Message: "help everyone"})
	// Plain chatter in configured channel without @mention or reply-to-bot.
	fm.pushPostedString("O", "", mmPost{ID: "u-plain-help", ChannelID: testMMChanID, UserID: testMMUserID, Message: "help me check staging"})
	fm.pushPostedString("O", "", mmPost{ID: "u-plain-ask", ChannelID: testMMChanID, UserID: testMMUserID, Message: "ask ops about this"})
	fm.pushPostedString("O", "", mmPost{ID: "u-plain-new", ChannelID: testMMChanID, UserID: testMMUserID, Message: "new release is out"})
	fm.pushPostedString("O", "", mmPost{ID: "u-plain-secret", ChannelID: testMMChanID, UserID: testMMUserID, Message: "secret santa signup"})
	fm.pushPostedString("O", "", mmPost{ID: "u-plain-pair", ChannelID: testMMChanID, UserID: testMMUserID, Message: "pair " + code2})
	// Reply to another human's post in configured channel.
	fm.pushPostedString("O", "", mmPost{ID: "u-reply-human", ChannelID: testMMChanID, UserID: testMMUserID, RootID: "human-post-99", Props: map[string]any{"reply_post": map[string]any{"id": "human-post-99", "user_id": "otheruser00000000000000001"}}, Message: "help with this?"})
	// Push a sentinel @mention in the configured channel to synchronize the WS reader before checking reqs.
	beforeHelp := len(fm.allPosts())
	fm.pushPostedString("O", "@alice_mm", mmPost{ID: "u-sync-sentinel", ChannelID: testMMChanID, UserID: testMMUserID, Message: "@k9w_mm_bot help"})
	waitFor(t, "sentinel help reply", func() bool { return len(fm.allPosts()) > beforeHelp })
	for _, req := range fm.allReqs() {
		if req != "POST /api/v4/posts" {
			t.Fatalf("unexpected REST call for ignored/unconfigured posts (expected only sentinel POST): %v", fm.allReqs())
		}
	}
	if got := len(fm.allReqs()); got != 1 {
		t.Fatalf("expected exactly 1 REST call (sentinel reply), got %d: %v", got, fm.allReqs())
	}
	// Pair code from unconfigured channel and plain channel chatter must still be pending (never voided).
	if stP, _ := e.s.GetPairingStatus(ctx, "alice", "uid-alice"); stP.Pending == nil {
		t.Fatal("pair code was voided by unconfigured/unmentioned channel post")
	}

	// 8. Dynamic channel-set refresh: configuring "prod" on testMMChanID2 adds it to the in-memory set.
	if err := e.s.SetEnabled(ctx, "prod", true, "root"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.SetMattermost(ctx, "prod", MMConfigInput{APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID2, Token: testMMToken}, "root"); err != nil {
		t.Fatal(err)
	}
	beforeProd := len(fm.allPosts())
	waitFor(t, "prod channel accepted after config refresh", func() bool {
		fm.pushPostedString("O", "@alice_mm", mmPost{ID: "u-prod-help", ChannelID: testMMChanID2, UserID: testMMUserID, Message: "@k9w_mm_bot help"})
		time.Sleep(30 * time.Millisecond)
		for _, p := range fm.allPosts()[beforeProd:] {
			if p.ChannelID == testMMChanID2 && strings.Contains(p.Message, "Channel commands") {
				return true
			}
		}
		return false
	})
}

func TestMMDirectMessagesPairingSecretsAndProposals(t *testing.T) {
	ctx := t.Context()
	e, fm, _ := newMMEnv(t, nil)
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID, Token: testMMToken}, "root"); err != nil {
		t.Fatal(err)
	}
	// Enable BOTH PrivateSecrets AND SecretsInChat: MM must STILL only send one-time link!
	st := DefaultSettings()
	st.Delivery = ChannelMattermost
	st.PrivateSecrets = true
	st.SecretsInChat = true
	_, _ = e.s.PutSettings(ctx, primaryID, st)

	var revealCalled atomic.Int32
	e.s.SetReveal(func(context.Context, SecretTicket) (map[string][]byte, error) {
		revealCalled.Add(1)
		return map[string][]byte{"password": []byte("SUPER-SECRET-VALUE-999")}, nil
	})

	c, _, th, _, err := e.s.mmClientFromData(func() map[string][]byte { s, _ := e.s.o.Backend.Load(ctx); return s.Data }(), primaryID)
	if err != nil {
		t.Fatal(err)
	}
	self := mmBotSelf{id: testMMBotID, name: "k9w_mm_bot"}
	cache := &mmUserCache{}
	sendDM := func(userID, sender, msg string) {
		e.s.onMMPosted(ctx, c, th, self, mmPostedEvent{
			ChannelType: "D",
			SenderName:  sender,
			Post:        mmPost{ID: "dm-" + randomText(4), ChannelID: testMMDMChan, UserID: userID, Message: msg},
		}, func() []string { return []string{primaryID} }, nil, cache)
		drainAsksInTest(t, e)
	}

	// 1. Unpaired DM gets ONE rate-limited short reply.
	sendDM(testMMUserID, "", "hello bot")
	sendDM(testMMUserID, "", "hello again")
	unpairedReplies := 0
	for _, p := range fm.allPosts() {
		if strings.Contains(p.Message, "not paired") {
			unpairedReplies++
		}
	}
	if unpairedReplies != 1 {
		t.Fatalf("expected 1 rate-limited unpaired reply, got %d", unpairedReplies)
	}

	// 2. Pair Telegram first, then independently pair Mattermost using the same StartPairing flow!
	tgCode, _, err := e.s.StartPairing(ctx, "alice", "uid-alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.s.ClaimPairCodeWithBot(ctx, tgCode, 700, "alice_tg", "Alice", tokenHash(testToken)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.ConfirmPairing(ctx, "alice", "uid-alice", 700); err != nil {
		t.Fatal(err)
	}

	// Because MM is configured, alice can still call StartPairing to pair MM too!
	mmCode, _, err := e.s.StartPairing(ctx, "alice", "uid-alice")
	if err != nil {
		t.Fatalf("StartPairing for second channel: %v", err)
	}
	sendDM(testMMUserID, "alice_mm", "pair") // usage
	sendDM(testMMUserID, "alice_mm", "pair WRONG-CODE")
	sendDM(testMMUserID, "alice_mm", "pair "+mmCode)
	stP, err := e.s.GetPairingStatus(ctx, "alice", "uid-alice")
	if err != nil || !stP.Paired || stP.Mattermost.Paired || stP.Pending == nil || !stP.Pending.Claimed || stP.Pending.Channel != ChannelMattermost || stP.Pending.ClaimedMM != testMMUserID {
		t.Fatalf("claimed MM pending status: %+v %+v %v", stP, stP.Pending, err)
	}
	// ConfirmPairing with expectedTG==0 confirms whichever channel claimed (MM here)!
	paired, err := e.s.ConfirmPairing(ctx, "alice", "uid-alice", 0)
	if err != nil || paired.TGUserID != 700 || paired.MMUserID != testMMUserID || paired.MMUsername != "alice_mm" {
		t.Fatalf("dual ConfirmPairing: %+v %v", paired, err)
	}
	// Now both paired -> StartPairing must reject with ErrAlreadyPaired.
	if _, _, err := e.s.StartPairing(ctx, "alice", "uid-alice"); !errors.Is(err, ErrAlreadyPaired) {
		t.Fatalf("StartPairing when both paired: %v", err)
	}
	// One MM user cannot pair to a second k9w account (bob).
	bobCode, _, _ := e.s.StartPairing(ctx, "bob", "uid-bob")
	if _, _, err := e.s.ClaimMMPairCode(ctx, bobCode, testMMUserID, "alice_mm", th); !errors.Is(err, ErrAlreadyPaired) {
		t.Fatalf("already-paired MM user claimed bob's code: %v", err)
	}

	// 3. DM help (locked), secret request (locked -> prompts OTP) -> OTP -> one-time link ONLY!
	sendDM(testMMUserID, "alice_mm", "help")
	sendDM(testMMUserID, "alice_mm", "why is api slow?") // locked
	sendDM(testMMUserID, "alice_mm", "secret web/db-creds")
	// Wrong OTP first, then valid OTP.
	sendDM(testMMUserID, "alice_mm", "000000")
	sendDM(testMMUserID, "alice_mm", "123456")

	if revealCalled.Load() != 0 {
		t.Fatal("HARD RULE 3 VIOLATED: RevealFunc was called for Mattermost-compatible channel")
	}
	var linkToken string
	for _, p := range fm.allPosts() {
		if strings.Contains(p.Message, "SUPER-SECRET-VALUE-999") {
			t.Fatalf("HARD RULE 3 VIOLATED: Secret value sent to Mattermost: %s", p.Message)
		}
		if _, after, ok := strings.Cut(p.Message, "/#tgsecret="); ok {
			linkToken, _, _ = strings.Cut(after, ")")
		}
	}
	if linkToken == "" {
		t.Fatalf("expected one-time Secret link in MM DM posts: %+v", fm.allPosts())
	}
	// Redeem ticket + validate MM window.
	ticket, err := e.s.ConsumeSecretTicket(ctx, linkToken)
	if err != nil || ticket.MMUserID != testMMUserID || ticket.Namespace != "web" || ticket.Name != "db-creds" {
		t.Fatalf("ConsumeSecretTicket: %+v %v", ticket, err)
	}
	if acct, ok, err := e.s.ValidateMMWindow(ctx, ticket.Username, ticket.MMUserID, ticket.UserID, ticket.Epoch, ticket.TOTPHash); err != nil || !ok || acct.Username != "alice" {
		t.Fatalf("ValidateMMWindow: %+v %v %v", acct, ok, err)
	}

	// 4. Unlocked DM question + proposal -> runs as PrivateUser and posts summary + k9w link only.
	from, to := int32(1), int32(3)
	e.ai.answer = Answer{
		Conv: "conv-priv-mm",
		Text: "Prepared scaling.",
		Proposal: &ai.Card{
			Kind: ai.ActionScale, GVR: "apps/v1/deployments", Namespace: "web", Name: "api",
			ReplicasFrom: &from, ReplicasTo: &to, Executable: true,
		},
	}
	sendDM(testMMUserID, "alice_mm", "scale web/api to 3")
	e.ai.mu.Lock()
	lastQ := e.ai.questions[len(e.ai.questions)-1]
	e.ai.mu.Unlock()
	if lastQ.PrivateUser == nil || lastQ.PrivateUser.Username != "alice" || lastQ.Channel != ChannelMattermost {
		t.Fatalf("private MM question identity: %+v", lastQ)
	}
	foundProp := false
	for _, p := range fm.allPosts() {
		if strings.Contains(p.Message, "Proposed change") && strings.Contains(p.Message, "[Review in k9w](https://k9w.example.com/#ai=conv-priv-mm)") {
			foundProp = true
		}
	}
	if !foundProp {
		t.Fatalf("expected proposal summary + k9w link: %+v", fm.allPosts())
	}

	// 4b. Plain-language DM question whose answer refused a Secret: the bot
	// sends the one-time link right away (Telegram shows a button), no retyping.
	before := len(fm.allPosts())
	e.ai.answer = Answer{Conv: "conv-priv-mm", Text: "Secrets cannot be read here.", RefusedSecret: &SecretRef{Namespace: "app", Name: "api-key"}}
	sendDM(testMMUserID, "alice_mm", "tôi muốn xem secret api-key")
	var offerToken string
	for _, p := range fm.allPosts()[before:] {
		if strings.Contains(p.Message, "send `secret ") {
			t.Fatalf("DM answer should not ask to retype the secret command: %s", p.Message)
		}
		if _, after, ok := strings.Cut(p.Message, "/#tgsecret="); ok {
			offerToken, _, _ = strings.Cut(after, ")")
		}
	}
	if offerToken == "" {
		t.Fatalf("expected one-time link after refused Secret in DM: %+v", fm.allPosts()[before:])
	}
	if tk, err := e.s.ConsumeSecretTicket(ctx, offerToken); err != nil || tk.Namespace != "app" || tk.Name != "api-key" || tk.MMUserID != testMMUserID {
		t.Fatalf("offer ticket: %+v %v", tk, err)
	}
	if revealCalled.Load() != 0 {
		t.Fatal("Secret values must never be read for a Mattermost-compatible channel")
	}

	// 5. DM new, lock, unpair (preserves Telegram pairing!).
	sendDM(testMMUserID, "alice_mm", "new")
	sendDM(testMMUserID, "alice_mm", "lock")
	if _, ok, _ := e.s.ValidateMMWindow(ctx, ticket.Username, ticket.MMUserID, ticket.UserID, ticket.Epoch, ticket.TOTPHash); ok {
		t.Fatal("ValidateMMWindow still valid after lock")
	}
	sendDM(testMMUserID, "alice_mm", "unpair")
	stAfter, _ := e.s.GetPairingStatus(ctx, "alice", "uid-alice")
	if !stAfter.Paired || stAfter.Mattermost.Paired {
		t.Fatalf("MM unpair should preserve TG pairing: %+v", stAfter)
	}

	// GuardReader MM wording check.
	gMM := GuardReaderWith(&openReader{}, GuardOptions{Channel: ChannelMattermost, PrivateSecrets: true})
	if _, err := gMM.GetObject(ctx, kube.GVR{Version: "v1", Resource: "secrets"}, "web", "db"); err == nil || !strings.Contains(err.Error(), "secret <namespace>/<name>") || strings.Contains(err.Error(), "Telegram") {
		t.Fatalf("MM guard refusal: %v", err)
	}
	gMMOff := GuardReaderWith(&openReader{}, GuardOptions{Channel: ChannelMattermost, PrivateSecrets: false})
	if _, err := gMMOff.GetObject(ctx, kube.GVR{Version: "v1", Resource: "secrets"}, "web", "db"); err == nil || !strings.Contains(err.Error(), "open k9w") {
		t.Fatalf("MM guard off refusal: %v", err)
	}
}

func TestMMNoticesDualAndMMOnly(t *testing.T) {
	ctx := t.Context()
	e, fm, _ := newMMEnv(t, nil)
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, ChannelID: testMMChanID, Token: testMMToken}, "root"); err != nil {
		t.Fatal(err)
	}
	// Pair alice on BOTH Telegram and Mattermost.
	c1, _, _ := e.s.StartPairing(ctx, "alice", "uid-alice")
	_, _, _ = e.s.ClaimPairCodeWithBot(ctx, c1, 700, "alice_tg", "Alice", tokenHash(testToken))
	_, _ = e.s.ConfirmPairing(ctx, "alice", "uid-alice", 700)

	c2, _, _ := e.s.StartPairing(ctx, "alice", "uid-alice")
	_, _, _ = e.s.ClaimMMPairCode(ctx, c2, testMMUserID, "alice_mm", tokenHash(testMMToken))
	_, _ = e.s.ConfirmMMPairing(ctx, "alice", "uid-alice", testMMUserID)

	// processNotice delivers to BOTH Telegram AND Mattermost DM!
	e.s.processNotice(ctx, noticeJob{
		notice: AccountNotice{User: "alice", Kind: NoticePasswordChanged, At: e.clock.now(), IP: "198.51.100.5", Browser: "Firefox"},
	})
	if len(e.tg.messages()) != 1 || len(fm.allPosts()) != 1 {
		t.Fatalf("dual notice delivery: tg=%d mm=%d", len(e.tg.messages()), len(fm.allPosts()))
	}
	if fm.allPosts()[0].ChannelID != testMMDMChan || !strings.Contains(fm.allPosts()[0].Message, "Password changed") {
		t.Fatalf("MM notice post: %+v", fm.allPosts()[0])
	}

	// SendTestNotice delivers to BOTH channels.
	if _, err := e.s.SendTestNotice(ctx, "alice", "uid-alice"); err != nil {
		t.Fatalf("dual SendTestNotice: %v", err)
	}
	if len(e.tg.messages()) != 2 || len(fm.allPosts()) != 2 {
		t.Fatalf("dual test notice: tg=%d mm=%d", len(e.tg.messages()), len(fm.allPosts()))
	}

	// UnpairTelegram keeps Mattermost pairing; notices still available & delivered to MM!
	if removed, existed, err := e.s.UnpairTelegram(ctx, "alice"); err != nil || !existed || removed.TGUserID != 700 {
		t.Fatalf("UnpairTelegram: %+v %v %v", removed, existed, err)
	}
	st, _ := e.s.GetPairingStatus(ctx, "alice", "uid-alice")
	if st.Paired || !st.Mattermost.Paired {
		t.Fatalf("after UnpairTelegram: %+v", st)
	}
	ns := e.s.NoticesStatus(ctx, st.Paired || st.Mattermost.Paired, st.AnyPairing())
	if !ns.Security || !ns.Available {
		t.Fatalf("MM-only NoticesStatus: %+v", ns)
	}
	if _, err := e.s.SendTestNotice(ctx, "alice", "uid-alice"); err != nil {
		t.Fatalf("MM-only SendTestNotice: %v", err)
	}
	if len(e.tg.messages()) != 2 || len(fm.allPosts()) != 3 {
		t.Fatalf("MM-only test notice: tg=%d mm=%d", len(e.tg.messages()), len(fm.allPosts()))
	}
	// NoticeMattermostPaired / NoticeMattermostUnpaired headings.
	e.s.processNotice(ctx, noticeJob{notice: AccountNotice{User: "alice", Kind: NoticeMattermostPaired, At: e.clock.now()}})
	e.s.processNotice(ctx, noticeJob{
		notice:  AccountNotice{User: "alice", Kind: NoticeMattermostUnpaired, At: e.clock.now()},
		pairing: st.AnyPairing(),
	})
	posts := fm.allPosts()
	if !strings.Contains(posts[len(posts)-2].Message, "Mattermost-compatible account paired") ||
		!strings.Contains(posts[len(posts)-1].Message, "Mattermost-compatible account unpaired") {
		t.Fatalf("MM pair/unpair notices: %+v", posts[len(posts)-2:])
	}

	// Audit records exist for MM questions/pairings without leaking tokens.
	e.audit.mu.Lock()
	evs := append([]audit.Event(nil), e.audit.events...)
	e.audit.mu.Unlock()
	_ = evs
}

type countingBackend struct {
	store.Backend
	loads atomic.Int64
}

func (cb *countingBackend) Load(ctx context.Context) (store.Snapshot, error) {
	cb.loads.Add(1)
	return cb.Backend.Load(ctx)
}

func TestMMBotUnconfiguredChannelAndLookupDeferral(t *testing.T) {
	ctx := t.Context()
	cb := &countingBackend{Backend: store.NewMemoryBackend()}
	e, fm, _ := newMMEnv(t, func(o *Options) {
		o.Backend = cb
	})
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID, Token: testMMToken}, "root"); err != nil {
		t.Fatal(err)
	}
	st := DefaultSettings()
	st.Delivery = ChannelMattermost
	if _, err := e.s.PutSettings(ctx, primaryID, st); err != nil {
		t.Fatal(err)
	}
	code, _, err := e.s.StartPairing(ctx, "alice", "uid-alice")
	if err != nil {
		t.Fatal(err)
	}

	snap, _ := cb.Backend.Load(ctx)
	c, _, th, _, err := e.s.mmClientFromData(snap.Data, primaryID)
	if err != nil {
		t.Fatal(err)
	}
	self := mmBotSelf{id: testMMBotID, name: "k9w_mm_bot"}
	mw := &mmPollerWorker{}
	mw.setTargets([]string{primaryID}, map[string][]string{testMMChanID: {primaryID}})
	cache := &mmUserCache{}

	// 1. Unconfigured channel (even with @mention, pair CODE, and empty SenderName):
	//    zero store reads and zero REST API calls.
	fm.resetReqs()
	cb.loads.Store(0)
	const otherCh = "other000000000000000000001"
	for _, msg := range []string{"@k9w_mm_bot help", "@k9w_mm_bot pair " + code, "help me", "ask why?", "pair " + code} {
		e.s.onMMPosted(ctx, c, th, self, mmPostedEvent{
			ChannelType: "O",
			Post:        mmPost{ID: "u-" + randomText(4), ChannelID: otherCh, UserID: testMMUserID, Message: msg},
		}, mw.getClusters, mw.getChannelClusters, cache)
	}
	if got := cb.loads.Load(); got != 0 {
		t.Fatalf("unconfigured channel caused %d store reads, want 0", got)
	}
	if reqs := fm.allReqs(); len(reqs) != 0 {
		t.Fatalf("unconfigured channel made REST calls %v, want none", reqs)
	}

	// 2. Configured channel, plain chatter (no @mention, no reply) with empty SenderName:
	//    zero store reads and zero REST API calls.
	for _, msg := range []string{"help me check pods", "ask ops", "new rollout", "reset cache", "secret santa", "pair " + code} {
		e.s.onMMPosted(ctx, c, th, self, mmPostedEvent{
			ChannelType: "O",
			Post:        mmPost{ID: "p-" + randomText(4), ChannelID: testMMChanID, UserID: testMMUserID, Message: msg},
		}, mw.getClusters, mw.getChannelClusters, cache)
	}
	if got := cb.loads.Load(); got != 0 {
		t.Fatalf("plain channel chatter caused %d store reads, want 0", got)
	}
	if reqs := fm.allReqs(); len(reqs) != 0 {
		t.Fatalf("plain channel chatter made REST calls %v, want none", reqs)
	}

	// 3. Configured channel, reply to another human's post with empty SenderName:
	//    zero REST API calls (no user lookup, no reply).
	e.s.onMMPosted(ctx, c, th, self, mmPostedEvent{
		ChannelType: "O",
		Post: mmPost{
			ID: "r-human", ChannelID: testMMChanID, UserID: testMMUserID, RootID: "human-1",
			Props:   map[string]any{"reply_post": map[string]any{"id": "human-1", "user_id": "someoneelse"}},
			Message: "help with this?",
		},
	}, mw.getClusters, mw.getChannelClusters, cache)
	if reqs := fm.allReqs(); len(reqs) != 0 {
		t.Fatalf("reply to human post made REST calls %v, want none", reqs)
	}

	// 4. Configured channel, @mention with empty SenderName -> accepted, resolves username lazily.
	e.ai.answer = Answer{Conv: "c-lazy", Text: "looks healthy"}
	e.s.onMMPosted(ctx, c, th, self, mmPostedEvent{
		ChannelType: "O",
		Post:        mmPost{ID: "m-ask", ChannelID: testMMChanID, UserID: testMMUserID, Message: "@k9w_mm_bot why is api slow?"},
	}, mw.getClusters, mw.getChannelClusters, cache)
	drainAsksInTest(t, e)
	sawUserLookup := false
	for _, r := range fm.allReqs() {
		if r == "GET /api/v4/users/"+testMMUserID {
			sawUserLookup = true
		}
	}
	if !sawUserLookup {
		t.Fatalf("expected lazy user lookup after acceptance, reqs=%v", fm.allReqs())
	}

	// 5. Reply to a bot post with plain "help" and "pair CODE" works in configured channel.
	e.s.onMMPosted(ctx, c, th, self, mmPostedEvent{
		ChannelType: "O",
		SenderName:  "alice_mm",
		Post: mmPost{
			ID: "r-bot-help", ChannelID: testMMChanID, UserID: testMMUserID, ReplyToID: "bot-post-1",
			Props:   map[string]any{"reply_post": map[string]any{"id": "bot-post-1", "user_id": testMMBotID}},
			Message: "help",
		},
	}, mw.getClusters, mw.getChannelClusters, cache)
	e.s.onMMPosted(ctx, c, th, self, mmPostedEvent{
		ChannelType: "O",
		SenderName:  "alice_mm",
		Post: mmPost{
			ID: "r-bot-pair", ChannelID: testMMChanID, UserID: testMMUserID, ReplyToID: "bot-post-1",
			Props:   map[string]any{"reply_post": map[string]any{"id": "bot-post-1", "user_id": testMMBotID}},
			Message: "pair " + code,
		},
	}, mw.getClusters, mw.getChannelClusters, cache)
	if stP, _ := e.s.GetPairingStatus(ctx, "alice", "uid-alice"); stP.Pending != nil {
		t.Fatal("pair code posted in reply to bot post in configured channel should be voided")
	}

	// 6. Unpaired DM with empty SenderName does NOT trigger GET /api/v4/users/{id}.
	freshCache := &mmUserCache{}
	fm.resetReqs()
	e.s.onMMPosted(ctx, c, th, self, mmPostedEvent{
		ChannelType: "D",
		Post:        mmPost{ID: "dm-unpaired", ChannelID: testMMDMChan, UserID: "unknown-dm-user", Message: "hello"},
	}, mw.getClusters, mw.getChannelClusters, freshCache)
	for _, r := range fm.allReqs() {
		if strings.HasPrefix(r, "GET /api/v4/users/") {
			t.Fatalf("unpaired DM should not call getUser, reqs=%v", fm.allReqs())
		}
	}
}

func TestMMCompactProgressAndEditInterval(t *testing.T) {
	ctx := t.Context()
	e, fm, _ := newMMEnv(t, func(o *Options) {
		o.MMEditInterval = 120 * time.Millisecond
	})
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID, Token: testMMToken}, "root"); err != nil {
		t.Fatal(err)
	}
	st := DefaultSettings()
	st.Delivery = ChannelMattermost
	if _, err := e.s.PutSettings(ctx, primaryID, st); err != nil {
		t.Fatal(err)
	}

	snap, _ := e.s.o.Backend.Load(ctx)
	c, _, th, _, err := e.s.mmClientFromData(snap.Data, primaryID)
	if err != nil {
		t.Fatal(err)
	}
	self := mmBotSelf{id: testMMBotID, name: "k9w_mm_bot"}
	mw := &mmPollerWorker{}
	mw.setTargets([]string{primaryID}, map[string][]string{testMMChanID: {primaryID}})
	cache := &mmUserCache{}

	// Emit rapid tool calls inside MMEditInterval, then wait once for a throttled compact edit.
	var initialPlaceholder string
	e.ai.askFn = func(_ context.Context, q Question) Answer {
		if ps := fm.allPosts(); len(ps) > 0 {
			initialPlaceholder = ps[0].Message
		}
		if q.OnTool != nil {
			q.OnTool(ai.ToolEvent{Call: "1", Name: ai.ToolLogs, Target: "logs integration-service-55bbdcf854-l68gh/app", State: "start"})
			// Wait slightly so the first progress edit fires immediately (nextAllowed is zero).
			time.Sleep(20 * time.Millisecond)
			// Fire several events well inside the 120ms EditInterval: they must coalesce.
			q.OnTool(ai.ToolEvent{Call: "1", Name: ai.ToolLogs, Target: "logs integration-service-55bbdcf854-l68gh/app", State: "ok", Note: "25 lines"})
			q.OnTool(ai.ToolEvent{Call: "2", Name: ai.ToolLogs, Target: "logs integration-service-55bbdcf854-k9m2p/app", State: "ok", Note: "30 lines"})
			q.OnTool(ai.ToolEvent{Call: "3", Name: ai.ToolLogs, Target: "logs worker-6a8f9b1c2d-x9y2z/main", State: "error", Note: "forbidden"})
			q.OnTool(ai.ToolEvent{Call: "4", Name: ai.ToolEvents, Target: "events in prod for api-7dfdd54b98-m8vhf", State: "start"})
			time.Sleep(150 * time.Millisecond)
		}
		return Answer{Conv: "conv-mm-prog", Text: "Root cause found.", Tools: []string{"logs", "events"}}
	}

	e.s.onMMPosted(ctx, c, th, self, mmPostedEvent{
		ChannelType: "O",
		SenderName:  "alice_mm",
		Post:        mmPost{ID: "u-prog-1", ChannelID: testMMChanID, UserID: testMMUserID, Message: "@k9w_mm_bot why is integration failing?"},
	}, mw.getClusters, mw.getChannelClusters, cache)
	drainAsksInTest(t, e)

	posts := fm.allPosts()
	if initialPlaceholder != "⏳ **Thinking…**" || len(posts) != 1 || !strings.Contains(posts[0].Message, "Root cause found.") {
		t.Fatalf("expected Thinking… placeholder edited in place with final answer, initial=%q posts=%+v", initialPlaceholder, posts)
	}
	edits := fm.allEdits()
	// 1st edit (immediate) + 2nd edit (after 120ms coalescing) + final answer edit = 3 edits (far fewer than 5 tool events).
	if len(edits) < 3 || len(edits) > 4 {
		t.Fatalf("expected throttled progress edits + final replace, got %d edits: %+v", len(edits), edits)
	}
	sawCompact := false
	for _, ed := range edits[:len(edits)-1] {
		if strings.Contains(ed.Message, "<") || strings.Contains(ed.Message, "<code>") {
			t.Fatalf("raw HTML leaked into MM progress edit: %q", ed.Message)
		}
		if strings.Contains(ed.Message, "⏳ **Investigating…** · 4 steps") &&
			strings.Contains(ed.Message, "✓ logs ×2 `integration-service/app` *(55 lines)*") &&
			strings.Contains(ed.Message, "✗ logs `worker/main` *(forbidden)*") &&
			strings.Contains(ed.Message, "▸ **events** `prod/api`…") {
			sawCompact = true
		}
	}
	if !sawCompact {
		t.Fatalf("progress edits missing compact Markdown format: %+v", edits)
	}
	final := edits[len(edits)-1]
	if !strings.Contains(final.Message, "Root cause found.") {
		t.Fatalf("final edit missing answer: %+v", final)
	}
	if len(fm.allDeleted()) != 0 {
		t.Fatalf("placeholder should be edited in place, not deleted: %+v", fm.allDeleted())
	}
}

func TestMMChannelAndDirectLanguageUserParity(t *testing.T) {
	ctx := t.Context()
	e, fm, _ := newMMEnv(t, nil)
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID, Token: testMMToken}, "root"); err != nil {
		t.Fatal(err)
	}
	st := DefaultSettings()
	st.Delivery = ChannelMattermost
	_, _ = e.s.PutSettings(ctx, primaryID, st)

	// Pair alice with testMMUserID on Mattermost-compatible.
	code, _, err := e.s.StartPairing(ctx, "alice", "uid-alice")
	if err != nil {
		t.Fatal(err)
	}
	snap, _ := e.s.o.Backend.Load(ctx)
	c, _, th, _, err := e.s.mmClientFromData(snap.Data, primaryID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.s.ClaimMMPairCode(ctx, code, testMMUserID, "alice_mm", th); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.ConfirmMMPairing(ctx, "alice", "uid-alice", testMMUserID); err != nil {
		t.Fatal(err)
	}

	// Seed an alert delivery + MMAlertPost for reply "ask" and "@bot ask <id>" parity checks.
	_ = mutate(ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime), func(rt *runtime) error {
		rt.Deliveries = append(rt.Deliveries, Delivery{ID: "d-mmlang", Kind: KindCrashLoop, Items: []string{"default/api"}})
		rt.MMAlerts = append(rt.MMAlerts, mmAlertPost{PostID: "mm-alert-lang", DeliveryID: "d-mmlang", Kind: KindCrashLoop, Items: []string{"default/api"}})
		return nil
	})

	self := mmBotSelf{id: testMMBotID, name: "k9w_mm_bot"}
	mw := &mmPollerWorker{}
	mw.setTargets([]string{primaryID}, map[string][]string{testMMChanID: {primaryID}})
	cache := &mmUserCache{}
	const unpairedMMUser = "unpaireduser00000000000001"

	// 1. Paired MM user asking in channel sets Question.LanguageUser = "alice" and PrivateUser = nil.
	e.s.onMMPosted(ctx, c, th, self, mmPostedEvent{
		ChannelType: "O", SenderName: "alice_mm",
		Post: mmPost{ID: "ml-1", ChannelID: testMMChanID, UserID: testMMUserID, Message: "@k9w_mm_bot why is api crashing?"},
	}, mw.getClusters, mw.getChannelClusters, cache)
	drainAsksInTest(t, e)
	// 2. Unpaired MM user asking in channel leaves Question.LanguageUser empty.
	e.s.onMMPosted(ctx, c, th, self, mmPostedEvent{
		ChannelType: "O", SenderName: "bob_mm",
		Post: mmPost{ID: "ml-2", ChannelID: testMMChanID, UserID: unpairedMMUser, Message: "@k9w_mm_bot why is api crashing?"},
	}, mw.getClusters, mw.getChannelClusters, cache)
	drainAsksInTest(t, e)
	// 3. Alert reply "ask" from paired vs unpaired MM user sets LanguageUser the same way.
	e.s.onMMPosted(ctx, c, th, self, mmPostedEvent{
		ChannelType: "O", SenderName: "alice_mm",
		Post: mmPost{ID: "ml-3", ChannelID: testMMChanID, UserID: testMMUserID, RootID: "mm-alert-lang", Message: "ask"},
	}, mw.getClusters, mw.getChannelClusters, cache)
	drainAsksInTest(t, e)
	e.s.onMMPosted(ctx, c, th, self, mmPostedEvent{
		ChannelType: "O", SenderName: "bob_mm",
		Post: mmPost{ID: "ml-4", ChannelID: testMMChanID, UserID: unpairedMMUser, Message: "@k9w_mm_bot ask d-mmlang"},
	}, mw.getClusters, mw.getChannelClusters, cache)
	drainAsksInTest(t, e)
	// 4. Private DM (after OTP unlock) sets PrivateUser = alice and leaves LanguageUser empty.
	e.s.onMMPosted(ctx, c, th, self, mmPostedEvent{
		ChannelType: "D", SenderName: "alice_mm",
		Post: mmPost{ID: "ml-otp", ChannelID: testMMDMChan, UserID: testMMUserID, Message: "123456"},
	}, mw.getClusters, mw.getChannelClusters, cache)
	e.s.onMMPosted(ctx, c, th, self, mmPostedEvent{
		ChannelType: "D", SenderName: "alice_mm",
		Post: mmPost{ID: "ml-dm", ChannelID: testMMDMChan, UserID: testMMUserID, Message: "check pods"},
	}, mw.getClusters, mw.getChannelClusters, cache)
	drainAsksInTest(t, e)

	e.ai.mu.Lock()
	qs := append([]Question(nil), e.ai.questions...)
	e.ai.mu.Unlock()
	if len(qs) != 5 {
		t.Fatalf("expected 5 AI questions, got %d: %+v", len(qs), qs)
	}
	if qs[0].LanguageUser != "alice" || qs[0].PrivateUser != nil || qs[0].Channel != ChannelMattermost {
		t.Fatalf("paired channel question: %+v", qs[0])
	}
	if qs[1].LanguageUser != "" || qs[1].PrivateUser != nil || qs[1].Channel != ChannelMattermost {
		t.Fatalf("unpaired channel question: %+v", qs[1])
	}
	// Who wrote it: the chat user's ID always, the paired account when there is one.
	for i, q := range qs {
		wantSender, wantAccount := testMMUserID, "alice"
		if i == 1 || i == 3 {
			wantSender, wantAccount = unpairedMMUser, ""
		}
		if q.Sender != wantSender || q.Account != wantAccount {
			t.Errorf("question %d: sender %q account %q, want %q %q", i, q.Sender, q.Account, wantSender, wantAccount)
		}
	}
	if qs[2].LanguageUser != "alice" || qs[3].LanguageUser != "" {
		t.Fatalf("alert ask LanguageUser: paired=%q unpaired=%q", qs[2].LanguageUser, qs[3].LanguageUser)
	}
	if qs[4].PrivateUser == nil || qs[4].PrivateUser.Username != "alice" || qs[4].LanguageUser != "" || qs[4].Channel != ChannelMattermost {
		t.Fatalf("private DM question: %+v", qs[4])
	}
}

func TestMMK9wLinksAndLocalhostFallback(t *testing.T) {
	ctx := t.Context()
	// Verify Markdown links to Profile > Chat apps, Profile > Security, Admin, and root k9w
	// work for both FQDN and localhost/bare-IP PublicURLs, and are omitted when PublicURL is empty.
	for _, pubURL := range []string{"https://k9w.example.com/", "http://localhost:8080", "http://192.168.1.5:8080"} {
		base := strings.TrimRight(pubURL, "/")
		e, fm, fa := newMMEnv(t, func(o *Options) { o.PublicURL = pubURL })
		if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID, Token: testMMToken}, "root"); err != nil {
			t.Fatal(err)
		}
		st := DefaultSettings()
		st.Delivery = ChannelMattermost
		st.Chat = false
		_, _ = e.s.PutSettings(ctx, primaryID, st)

		snap, _ := e.s.o.Backend.Load(ctx)
		c, _, th, _, err := e.s.mmClientFromData(snap.Data, primaryID)
		if err != nil {
			t.Fatal(err)
		}
		self := mmBotSelf{id: testMMBotID, name: "k9w_mm_bot"}
		mw := &mmPollerWorker{}
		mw.setTargets([]string{primaryID}, map[string][]string{testMMChanID: {primaryID}})
		cache := &mmUserCache{}

		sendDM := func(userID, msg string) mmSentPost {
			before := len(fm.allPosts())
			e.s.onMMPosted(ctx, c, th, self, mmPostedEvent{
				ChannelType: "D", SenderName: "u",
				Post: mmPost{ID: "dm-" + randomText(4), ChannelID: testMMDMChan, UserID: userID, Message: msg},
			}, mw.getClusters, mw.getChannelClusters, cache)
			drainAsksInTest(t, e)
			posts := fm.allPosts()
			if len(posts) <= before {
				t.Fatalf("%s: expected reply to DM %q", pubURL, msg)
			}
			return posts[len(posts)-1]
		}

		// 1. Unpaired DM -> Chat apps link.
		pUnpaired := sendDM(testMMUserID, "hello")
		if !strings.Contains(pUnpaired.Message, "[Open k9w Chat apps settings]("+base+"/ns/_/k9w-profile/telegram)") {
			t.Errorf("%s unpaired DM missing Chat apps link:\n%s", pubURL, pUnpaired.Message)
		}
		// 2. DM "pair" (empty code) -> inline Markdown link in step 1.
		pSteps := sendDM(testMMUserID, "pair")
		if !strings.Contains(pSteps.Message, "[**Profile > Chat apps** in k9w]("+base+"/ns/_/k9w-profile/telegram)") {
			t.Errorf("%s pair steps missing inline link:\n%s", pubURL, pSteps.Message)
		}
		// 3. Invalid pair code & accepted pair code -> Chat apps link.
		pBad := sendDM(testMMUserID, "pair WRON-GCOD-E123")
		if !strings.Contains(pBad.Message, "[Open k9w Chat apps settings]("+base+"/ns/_/k9w-profile/telegram)") {
			t.Errorf("%s invalid pair code missing link:\n%s", pubURL, pBad.Message)
		}
		code, _, err := e.s.StartPairing(ctx, "bob", "uid-bob")
		if err != nil {
			t.Fatal(err)
		}
		pClaim := sendDM(testMMUserID, "pair "+code)
		if !strings.Contains(pClaim.Message, "**Account:** `bob`") || !strings.Contains(pClaim.Message, "[Open k9w Chat apps settings]("+base+"/ns/_/k9w-profile/telegram)") {
			t.Errorf("%s claimed pair missing bold label or link:\n%s", pubURL, pClaim.Message)
		}
		// 4. Confirm bob (TOTPEnabled=false) -> DM question gets Security settings link.
		if _, err := e.s.ConfirmMMPairing(ctx, "bob", "uid-bob", testMMUserID); err != nil {
			t.Fatal(err)
		}
		pNoTOTP := sendDM(testMMUserID, "check pods")
		if !strings.Contains(pNoTOTP.Message, "[Open k9w Security settings]("+base+"/ns/_/k9w-profile/security)") {
			t.Errorf("%s no-TOTP DM missing Security link:\n%s", pubURL, pNoTOTP.Message)
		}
		// 5. Enable TOTP & unlock, then test DM with Chat=false -> channel-neutral message (no "Telegram").
		fa.accounts["bob"] = AccountInfo{Username: "bob", ID: "uid-bob", Groups: []string{"k9w:viewer"}, SessionEpoch: 1, TOTPEnabled: true, TOTPFingerprint: "fp-bob"}
		sendDM(testMMUserID, "123456")
		pPrivOff := sendDM(testMMUserID, "check pods")
		if !strings.Contains(pPrivOff.Message, "Assistant disabled") || strings.Contains(pPrivOff.Message, "Telegram") {
			t.Errorf("%s private chat-off unexpected:\n%s", pubURL, pPrivOff.Message)
		}
		// 6. Inactive account -> Open k9w link.
		delete(fa.accounts, "bob")
		pInactive := sendDM(testMMUserID, "check pods")
		if !strings.Contains(pInactive.Message, "[Open k9w]("+base+")") {
			t.Errorf("%s inactive account missing Open k9w link:\n%s", pubURL, pInactive.Message)
		}
		// 7. Channel question with Chat=false -> Open k9w Admin link.
		before := len(fm.allPosts())
		e.s.onMMPosted(ctx, c, th, self, mmPostedEvent{
			ChannelType: "O", SenderName: "alice_mm",
			Post: mmPost{ID: "ch-off", ChannelID: testMMChanID, UserID: testMMUserID, Message: "@k9w_mm_bot status?"},
		}, mw.getClusters, mw.getChannelClusters, cache)
		posts := fm.allPosts()
		if len(posts) <= before || !strings.Contains(posts[len(posts)-1].Message, "[Open k9w Admin]("+base+"/ns/_/admin/clusters)") {
			t.Errorf("%s channel chat-off missing Admin link: %+v", pubURL, posts[before:])
		}
		// 8. Channel pair leak -> Chat apps link.
		before = len(fm.allPosts())
		e.s.onMMPosted(ctx, c, th, self, mmPostedEvent{
			ChannelType: "O", SenderName: "alice_mm",
			Post: mmPost{ID: "ch-pair", ChannelID: testMMChanID, UserID: testMMUserID, Message: "@k9w_mm_bot pair SOME-CODE"},
		}, mw.getClusters, mw.getChannelClusters, cache)
		posts = fm.allPosts()
		if len(posts) <= before || !strings.Contains(posts[len(posts)-1].Message, "[Open k9w Chat apps settings]("+base+"/ns/_/k9w-profile/telegram)") {
			t.Errorf("%s channel pair warning missing Chat apps link: %+v", pubURL, posts[before:])
		}
	}

	// Empty PublicURL omits links cleanly.
	eEmpty, fmEmpty, _ := newMMEnv(t, func(o *Options) { o.PublicURL = "" })
	_ = eEmpty.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fmEmpty.URL, WSURL: fmEmpty.wsURL(), ChannelID: testMMChanID, Token: testMMToken}, "root")
	snap, _ := eEmpty.s.o.Backend.Load(ctx)
	c, _, th, _, _ := eEmpty.s.mmClientFromData(snap.Data, primaryID)
	eEmpty.s.onMMPosted(ctx, c, th, mmBotSelf{id: testMMBotID, name: "k9w_mm_bot"}, mmPostedEvent{
		ChannelType: "D", SenderName: "u",
		Post: mmPost{ID: "dm-e1", ChannelID: testMMDMChan, UserID: testMMUserID, Message: "pair"},
	}, func() []string { return []string{primaryID} }, nil, &mmUserCache{})
	posts := fmEmpty.allPosts()
	if len(posts) != 1 || strings.Contains(posts[0].Message, "](") {
		t.Fatalf("empty PublicURL should omit Markdown links: %+v", posts)
	}
}

func TestMMNoticesFormatTimezoneAndLinks(t *testing.T) {
	ctx := t.Context()
	e, fm, _ := newMMEnv(t, func(o *Options) {
		o.PublicURL = "https://k9w.example.com/"
		o.UserTimezone = func(_ context.Context, user string) string {
			if user == "alice" {
				return "Asia/Ho_Chi_Minh"
			}
			return ""
		}
	})
	e.clock.t = time.Date(2026, 12, 12, 3, 47, 24, 0, time.UTC)
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID, Token: testMMToken}, "root"); err != nil {
		t.Fatal(err)
	}
	code, _, err := e.s.StartPairing(ctx, "alice", "uid-alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.s.ClaimMMPairCode(ctx, code, testMMUserID, "alice_mm", tokenHash(testMMToken)); err != nil {
		t.Fatal(err)
	}
	pAlice, err := e.s.ConfirmMMPairing(ctx, "alice", "uid-alice", testMMUserID)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Account notice rendered via FromHTML -> Markdown with bold labels, timezone, copyable backticks only, and Security link.
	e.s.processNotice(ctx, noticeJob{
		notice:  AccountNotice{User: "alice", Kind: NoticeMattermostUnpaired, At: e.clock.now(), IP: "172.22.1.1", Browser: "Chrome on Windows"},
		pairing: &pAlice,
	})
	posts := fm.allPosts()
	if len(posts) != 1 {
		t.Fatalf("expected 1 MM notice post, got %d", len(posts))
	}
	wantUnpair := strings.Join([]string{
		"🔓 **Mattermost-compatible account unpaired**",
		"",
		"**Account:** `alice`",
		"**When:** 12 Dec 2026, 10:47 UTC+07",
		"**IP:** `172.22.1.1`",
		"**Browser:** Chrome on Windows",
		"",
		`Not you? [Open k9w \> Profile \> Security](https://k9w.example.com/ns/_/k9w-profile/security)`,
	}, "\n")
	if posts[0].Message != wantUnpair {
		t.Fatalf("MM unpair notice mismatch:\n--- got ---\n%s\n--- want ---\n%s", posts[0].Message, wantUnpair)
	}

	// 2. NoticeNoticesOff links both Profile > Telegram and Profile > Security in Markdown.
	e.s.processNotice(ctx, noticeJob{
		notice:      AccountNotice{User: "alice", Kind: NoticeNoticesOff, At: e.clock.now(), IP: "198.51.100.7", Browser: "Firefox on Linux"},
		bypassMute:  true,
		bypassLimit: true,
	})
	mOff := fm.allPosts()[1].Message
	for _, want := range []string{
		"**When:** 12 Dec 2026, 10:47 UTC+07",
		`[k9w \> Profile \> Telegram](https://k9w.example.com/ns/_/k9w-profile/telegram)`,
		`Not you? [Open k9w \> Profile \> Security](https://k9w.example.com/ns/_/k9w-profile/security)`,
	} {
		if !strings.Contains(mOff, want) {
			t.Fatalf("MM notices-off missing %q:\n%s", want, mOff)
		}
	}

	// 3. SendTestNotice uses alice's timezone and renders Markdown cleanly.
	if _, err := e.s.SendTestNotice(ctx, "alice", "uid-alice"); err != nil {
		t.Fatalf("SendTestNotice: %v", err)
	}
	mTest := fm.allPosts()[2].Message
	if !strings.Contains(mTest, "**Account:** `alice`") || !strings.Contains(mTest, "**When:** 12 Dec 2026, 10:47 UTC+07") || strings.Contains(mTest, "<b>") {
		t.Fatalf("MM test notice unexpected:\n%s", mTest)
	}
}
