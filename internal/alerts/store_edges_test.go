package alerts

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestStoredChatBotTokenWithoutAKey(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.TokenKey = nil })
	if _, _, err := e.s.openChannelMMToken(primaryID, ChannelMattermost, &tokenRecord{Sealed: []byte("x")}); !errors.Is(err, errNoMMToken) {
		t.Fatalf("err %v", err)
	}
}

// A token key of the wrong length stores nothing.
func TestBadTokenKeyStoresNoToken(t *testing.T) {
	for _, initialized := range []bool{false, true} {
		for name, set := range map[string]func(context.Context, *Service) error{
			"telegram": func(ctx context.Context, s *Service) error { return s.SetToken(ctx, primaryID, testToken2, "root") },
			"chat": func(ctx context.Context, s *Service) error {
				return s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: "http://127.0.0.1:1", ChannelID: testMMChanID, Token: testMMToken}, "root")
			},
		} {
			e := newEnv(t, func(o *Options) { o.TokenKey, o.TokenFile = []byte("short"), "" })
			if initialized {
				storeChannels(t, e)
			}
			before := snapData(t, e)
			err := set(t.Context(), e.s)
			if err == nil || !strings.Contains(err.Error(), "cannot seal") {
				t.Errorf("%s (channels %v): %v", name, initialized, err)
			}
			for k, v := range snapData(t, e) {
				if string(v) != string(before[k]) && k != keySchema {
					t.Errorf("%s (channels %v): wrote %s", name, initialized, k)
				}
			}
		}
	}
}

func TestMigratedGroupLeavesAnotherBotsLinkAlone(t *testing.T) {
	e, _, fs, seed := faultFixture(t)
	fs.reset(seed)
	recs := storedChannels(t, e)
	for i := range recs {
		if recs[i].Type == ChannelTelegram {
			recs[i].Link = &Link{ChatID: groupID}
		}
	}
	storeChannels(t, e, recs...)
	e.s.onMessage(t.Context(), tgClientFor(t, e, testToken), tokenHash(testToken), botSelf{id: 42, name: "k9w_test_bot"},
		&tgMessage{Chat: tgChat{ID: groupID, Type: "group"}, MigrateToChatID: -100777}, []string{primaryID})
	got := map[string]int64{}
	for _, r := range storedChannels(t, e) {
		if r.Link != nil {
			got[r.ID] = r.Link.ChatID
		}
	}
	if got[ChannelTelegram] != -100777 || got["second"] != groupID {
		t.Fatalf("links %v", got)
	}
}

func TestBotChatsNeedAReadableStore(t *testing.T) {
	fs := &faultStore{}
	e := newEnv(t, func(o *Options) { o.Backend = fs })
	fs.failLoad = 1
	if _, err := e.s.TelegramChats(t.Context(), primaryID, ""); !errors.Is(err, errStoreDown) {
		t.Fatalf("err %v", err)
	}
}

func TestTrailingBlankLinesMakeNoEmptyPost(t *testing.T) {
	line := strings.Repeat("a", 62)
	// The NUL is dropped after trimming, leaving blank lines at the end.
	if got := splitMMMarkdown(line+"\n\n\n\n\x00", 64); !slices.Equal(got, []string{line}) {
		t.Fatalf("chunks %q", got)
	}
}
