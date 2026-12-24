package alerts

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/audit"
)

func TestMuteRequestsThatAreRefused(t *testing.T) {
	fs := &faultStore{}
	e := newEnv(t, func(o *Options) { o.Backend = fs })
	ctx := t.Context()
	open := crashOpen(e, "a")
	open.Resolved = true
	setOpen(t, e, map[string]*Open{"crashloop|web|a": open}, nil)
	for _, tc := range []struct {
		name     string
		keys     []string
		duration string
		openOnly bool
		want     error
	}{
		{"nothing named", nil, "1h", false, ErrMuteInactive},
		{"one-time alert until resolved", []string{"security||x"}, "resolved", false, ErrMuteEvent},
		{"unknown duration", []string{"crashloop|web|a"}, "2h", false, ErrMuteDuration},
		{"resolved alert only", []string{"crashloop|web|a"}, "1h", true, ErrMuteInactive},
		{"until resolved of a closed alert", []string{"crashloop|web|b"}, "resolved", false, ErrMuteInactive},
	} {
		if err := e.s.muteObjects(ctx, primaryID, tc.keys, tc.duration, "root", tc.openOnly); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	// The first read, of the mutes to move, fails.
	fs.mu.Lock()
	fs.failLoad = fs.loads + 1
	fs.mu.Unlock()
	if err := e.s.muteObjects(ctx, primaryID, []string{"crashloop|web|a"}, "1h", "root", false); !errors.Is(err, errStoreDown) {
		t.Errorf("without a store: %v", err)
	}
	if _, err := e.s.Mutes(ctx, "Bad Cluster!"); !errors.Is(err, ErrInvalid) {
		t.Errorf("invalid cluster: %v", err)
	}
}

func TestMutingClosesResolvedAndOneTimeAlerts(t *testing.T) {
	e := newEnv(t, nil)
	ctx := t.Context()
	done := crashOpen(e, "a")
	done.Resolved = true
	setOpen(t, e, map[string]*Open{
		"crashloop|web|a": done,
		"security||x":     {Kind: KindSecurity, Name: "x", FirstSeen: e.clock.now()},
		"crashloop|web|b": crashOpen(e, "b"),
	}, nil)
	if err := e.s.muteObjects(ctx, primaryID, []string{"crashloop|web|a", "security||x", "crashloop|web|b"}, "1d", "root", false); err != nil {
		t.Fatal(err)
	}
	if open := amRuntime(t, e).Open; len(open) != 1 || open["crashloop|web|b"] == nil {
		t.Fatalf("open: %v", open)
	}
	// Muting again replaces the mute.
	if err := e.s.muteObjects(ctx, primaryID, []string{"crashloop|web|b"}, "1h", "ann", true); err != nil {
		t.Fatal(err)
	}
	ms, err := e.s.Mutes(ctx, primaryID)
	if err != nil || len(ms) != 3 {
		t.Fatalf("mutes: %+v %v", ms, err)
	}
	for _, m := range ms {
		if m.Name == "b" && m.By != "ann" {
			t.Fatalf("mute not replaced: %+v", m)
		}
	}
	if got := activeMutes([]byte("junk"), runtime{}, e.clock.now()); len(got) != 0 {
		t.Fatalf("mutes from unreadable silences: %v", got)
	}
}

func TestChatMuteAnswersAndAudits(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.CanMute = func(AccountInfo, string, string) bool { return true } })
	ctx := context.Background()
	setOpen(t, e, map[string]*Open{"crashloop|web|a": crashOpen(e, "a")}, nil)
	ann := AccountInfo{Username: "ann"}
	a := []string{"crashloop|web|a"}
	for _, tc := range []struct {
		name, duration, reply, detail string
		keys                          []string
		paired, ok                    bool
	}{
		{"unpaired", "1h", "Pair your chat account", "reason=unpaired", a, false, false},
		{"message without alerts", "1h", "Reply to a recent firing", "reason=no_objects", nil, true, false},
		{"closed alert", "resolved", ErrMuteInactive.Error(), "reason=closed", []string{"crashloop|web|gone"}, true, false},
		{"one-time alert", "resolved", ErrMuteEvent.Error(), "reason=duration", []string{"security||x"}, true, false},
		{"bad duration", "9y", ErrMuteDuration.Error(), "reason=duration", a, true, false},
		{"accepted", "resolved", "muted until resolved by @ann", "objects=1", a, true, true},
	} {
		before := len(e.audit.events)
		reply, ok := e.s.chatMute(ctx, primaryID, Delivery{ID: "d", MuteKeys: tc.keys}, tc.duration, ann, tc.paired, ChannelTelegram)
		if ok != tc.ok || !strings.Contains(reply, tc.reply) {
			t.Errorf("%s: %q %v", tc.name, reply, ok)
		}
		if got := e.audit.events[before:]; len(got) != 1 || !strings.Contains(got[0].Detail, tc.detail) || (got[0].Outcome == audit.Success) != tc.ok {
			t.Errorf("%s: audit %+v", tc.name, got)
		}
	}
	// A full store, and a store that fails.
	raw := fullSilences(t, e.clock.now())
	if err := e.s.mutateAM(ctx, clusterKey(primaryID, keySilences), func([]byte) ([]byte, error) { return raw, nil }); err != nil {
		t.Fatal(err)
	}
	if reply, ok := e.s.chatMute(ctx, primaryID, Delivery{MuteKeys: a}, "1h", ann, true, ChannelTelegram); ok || reply != ErrMuteLimit.Error() {
		t.Errorf("full store: %q", reply)
	}
	e.s.o.Backend = &faultStore{failLoad: 1}
	reply, ok := e.s.chatMute(ctx, primaryID, Delivery{MuteKeys: a}, "1h", ann, true, ChannelTelegram)
	if ok || !strings.Contains(reply, "Try again") || !strings.Contains(e.logs.String(), "cannot mute") {
		t.Errorf("failing store: %q", reply)
	}
}
