package alerts

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
)

func TestAlertMuteLifecycle(t *testing.T) {
	e := newEnv(t, nil)
	ctx, st := t.Context(), DefaultSettings()
	rk := clusterKey(primaryID, keyRuntime)
	one := AlertObject{Kind: KindCrashLoop, Namespace: "web", Name: "one"}
	two := AlertObject{Kind: KindCrashLoop, Namespace: "web", Name: "two"}
	condition := func(obj AlertObject) Finding {
		return Finding{Kind: obj.Kind, Namespace: obj.Namespace, Name: obj.Name}
	}
	check := func(found ...Finding) {
		t.Helper()
		var after runtime
		if err := mutate(ctx, e.s.o.Backend, rk, func(rt *runtime) error {
			e.s.reconcile(rt, st, found, nil, e.s.mutesAt(ctx, primaryID, st))
			after = *rt
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		// As check does: a mute until resolved ends with its condition.
		e.s.endResolvedMutes(ctx, primaryID, after)
	}
	load := func() runtime {
		t.Helper()
		rt, err := read[runtime](ctx, e.s.o.Backend, rk)
		if err != nil {
			t.Fatal(err)
		}
		return rt
	}

	check(condition(one), condition(two))
	if err := e.s.MuteOpen(ctx, primaryID, one, "1h", "alice"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.MuteOpen(ctx, primaryID, two, "resolved", "bob"); err != nil {
		t.Fatal(err)
	}
	e.clock.add(e.s.o.Window)
	rt := load()
	if due := e.s.due(primaryID, &rt, st); len(due) != 0 {
		t.Fatalf("muted alerts fired: %+v", due)
	}
	restarted, err := New(e.s.o)
	if err != nil {
		t.Fatal(err)
	}
	view, err := restarted.View(ctx, primaryID)
	if err != nil || view.Open != 2 || len(view.Muted) != 2 || len(view.OpenObjects) != 0 ||
		view.Muted[0].By != "alice" || view.Muted[0].At.IsZero() || !view.Muted[1].Until.IsZero() {
		t.Fatalf("view after restart: %+v, %v", view, err)
	}
	if list, err := restarted.Mutes(ctx, "prod"); err != nil || len(list) != 0 {
		t.Fatalf("mute leaked to another cluster: %+v, %v", list, err)
	}

	if err := restarted.Unmute(ctx, primaryID, one); err != nil {
		t.Fatal(err)
	}
	e.s.flush(ctx, primaryID, st, groupID)
	if sent := e.tg.messages(); len(sent) != 1 || !strings.Contains(sent[0].Text, "web/one") {
		t.Fatalf("unmuted firing: %+v", sent)
	}

	if err := e.s.MuteOpen(ctx, primaryID, one, "1d", "alice"); err != nil {
		t.Fatal(err)
	}
	e.clock.add(time.Duration(st.RepeatHours) * time.Hour)
	check(condition(one), condition(two))
	e.s.flush(ctx, primaryID, st, groupID)
	if len(e.tg.messages()) != 1 {
		t.Fatal("muted alert repeated")
	}
	// Give both conditions prior delivery state, so either would ordinarily resolve.
	if err := mutate(ctx, e.s.o.Backend, rk, func(rt *runtime) error {
		rt.Open[two.key()].Sent = e.s.now()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	e.clock.add(e.s.o.ResolveAfter)
	check()
	e.s.flush(ctx, primaryID, st, groupID)
	rt = load()
	left, err := e.s.Mutes(ctx, primaryID)
	if err != nil || len(e.tg.messages()) != 1 || len(rt.Open) != 0 || len(left) != 1 || left[0].key() != one.key() || left[0].By != "alice" {
		t.Fatalf("resolution changed the wrong state: open=%+v mutes=%+v messages=%+v", rt.Open, left, e.tg.messages())
	}
	// The timed mute still covers a recurrence. The resolved mute no longer does.
	check(condition(one), condition(two))
	e.clock.add(e.s.o.Window)
	e.s.flush(ctx, primaryID, st, groupID)
	if sent := e.tg.messages(); len(sent) != 2 || !strings.Contains(sent[1].Text, "web/two") || strings.Contains(sent[1].Text, "web/one") {
		t.Fatalf("recurrence: %+v", sent)
	}
	e.clock.add(24 * time.Hour)
	if list, err := e.s.Mutes(ctx, primaryID); err != nil || len(list) != 0 {
		t.Fatalf("expired mute is visible: %+v, %v", list, err)
	}
	e.s.flush(ctx, primaryID, st, groupID)
	if list, err := e.s.Mutes(ctx, primaryID); err != nil || len(list) != 0 {
		t.Fatalf("expired mute was not pruned: %+v, %v", list, err)
	}
	if sent := e.tg.messages(); len(sent) != 4 || !strings.Contains(sent[2].Text, "web/one") {
		t.Fatalf("expired mute still suppressed an alert: %+v", sent)
	}
}

func TestAlertMuteLimitIsAtomic(t *testing.T) {
	e := newEnv(t, nil)
	var keys []string
	for i := range maxMutes + 1 {
		keys = append(keys, (AlertObject{Kind: KindCrashLoop, Namespace: "web", Name: fmt.Sprintf("pod-%d", i)}).key())
	}
	if err := e.s.muteObjects(t.Context(), primaryID, keys, "1h", "alice", false); err != ErrMuteLimit {
		t.Fatalf("over-limit group: %v", err)
	}
	if list, err := e.s.Mutes(t.Context(), primaryID); err != nil || len(list) != 0 {
		t.Fatalf("over-limit group partially muted: %+v, %v", list, err)
	}
}

func TestTelegramMuteCallbackChecksEveryObject(t *testing.T) {
	ctx := t.Context()
	e, auth := newBotPrivateEnv(t, func(o *Options) {
		o.CanMute = func(account AccountInfo, cluster, ns string) bool {
			return cluster == primaryID && (account.Username == "alice" || ns == "web")
		}
	})
	e.linkGroup(t)
	auth.accounts["alice"] = AccountInfo{Username: "alice", ID: "a1"}
	auth.accounts["bob"] = AccountInfo{Username: "bob", ID: "b1"}
	pairAccount(t, e, "alice", "a1", 701)
	pairAccount(t, e, "bob", "b1", 702)
	st := DefaultSettings()
	if err := mutate(ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime), func(rt *runtime) error {
		e.s.reconcile(rt, st, []Finding{
			{Kind: KindCrashLoop, Namespace: "web", Name: "front"},
			{Kind: KindCrashLoop, Namespace: "api", Name: "back"},
		}, nil, nil)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	e.clock.add(e.s.o.Window)
	e.s.flush(ctx, primaryID, st, 0)
	msg := last(t, e)
	labels := []string{}
	var data string
	for _, b := range msg.Buttons {
		if strings.HasPrefix(b.Data, "mute:") {
			labels = append(labels, b.Text)
		}
		if b.Text == "Mute 1h" {
			data = b.Data
		}
	}
	if !slices.Equal(labels, []string{"Mute 1h", "Mute 1d", "Mute until resolved"}) {
		t.Fatalf("mute buttons: %v", msg.Buttons)
	}
	press := func(who, message int64, want string) {
		t.Helper()
		e.deliver(t, tgUpdate{UpdateID: nextUID(), Callback: &tgCallback{
			ID: "mute", Data: data, From: tgUser{ID: who},
			Message: &tgMessage{MessageID: message, Chat: tgChat{ID: groupID}},
		}})
		if got := e.tg.callbacks[len(e.tg.callbacks)-1]; !strings.Contains(got, want) {
			t.Fatalf("callback for %d: got %q want %q", who, got, want)
		}
	}
	press(703, msg.ID, "Pair your chat account")
	press(702, msg.ID, "do not have permission")
	press(701, msg.ID+1, "too old")
	if list, err := e.s.Mutes(ctx, primaryID); err != nil || len(list) != 0 {
		t.Fatalf("refused group partially muted: %+v, %v", list, err)
	}
	press(701, msg.ID, "muted 1h by @alice")
	if list, err := e.s.Mutes(ctx, primaryID); err != nil || len(list) != 2 || list[0].By != "alice" || list[1].By != "alice" {
		t.Fatalf("group mute: %+v, %v", list, err)
	}
	if ack := last(t, e); ack.ReplyTo != msg.ID || !strings.Contains(ack.Text, "🔕 muted 1h by @alice") {
		t.Fatalf("mute reply: %+v", ack)
	}
	if event := e.audit.events[len(e.audit.events)-1]; event.Action != audit.AlertMute || event.User != "alice" || event.Outcome != audit.Success {
		t.Fatalf("mute audit event: %+v", event)
	}
}

func TestMattermostMuteReply(t *testing.T) {
	ctx := t.Context()
	e, fm, _ := newMMEnv(t, func(o *Options) {
		o.CanMute = func(account AccountInfo, cluster, ns string) bool {
			return account.Username == "alice" && cluster == primaryID && ns == "web"
		}
	})
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID, Token: testMMToken}, "root"); err != nil {
		t.Fatal(err)
	}
	st := DefaultSettings()
	st.Delivery = ChannelMattermost
	if _, err := e.s.PutSettings(ctx, primaryID, st); err != nil {
		t.Fatal(err)
	}
	snap, err := e.s.loadSnap(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c, _, hash, _, err := e.s.mmClientFromData(snap.Data, primaryID)
	if err != nil {
		t.Fatal(err)
	}
	code, _, err := e.s.StartPairing(ctx, "alice", "uid-alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.s.ClaimMMPairCode(ctx, code, testMMUserID, "alice_mm", hash); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.ConfirmMMPairing(ctx, "alice", "uid-alice", testMMUserID); err != nil {
		t.Fatal(err)
	}
	if err := mutate(ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime), func(rt *runtime) error {
		e.s.reconcile(rt, st, []Finding{{Kind: KindCrashLoop, Namespace: "web", Name: "api"}}, nil, nil)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	e.clock.add(e.s.o.Window)
	e.s.flush(ctx, primaryID, st, 0)
	posts := fm.allPosts()
	if len(posts) != 1 || !strings.Contains(posts[0].Message, "Reply `mute 1h`") {
		t.Fatalf("alert post: %+v", posts)
	}
	root := posts[0].ID
	self := mmBotSelf{id: testMMBotID, name: "k9w_mm_bot"}
	post := mmPost{ID: "reply", RootID: root, ChannelID: testMMChanID, UserID: testMMUserID, Message: "mute resolved"}
	e.s.onMMChannelMessage(ctx, c, &mmMessenger{c: c}, hash, self, post, func() string { return "alice_mm" }, post.Message, []string{primaryID})
	if list, err := e.s.Mutes(ctx, primaryID); err != nil || len(list) != 1 || list[0].By != "alice" || !list[0].Until.IsZero() {
		t.Fatalf("reply mute: %+v, %v", list, err)
	}
	posts = fm.allPosts()
	if len(posts) != 2 || posts[1].RootID != root || !strings.Contains(posts[1].Message, "muted until resolved") {
		t.Fatalf("confirmation: %+v", posts)
	}
}
