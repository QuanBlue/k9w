package alerts

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/store"
)

// The deployment file takes over a channel after k9w checked it and before it
// writes: the file's channel is still not written to.
func TestDeploymentTakingOverAChannelDuringAWrite(t *testing.T) {
	for name, tc := range map[string]struct {
		mm  bool
		run func(context.Context, *Service) error
	}{
		"telegram link code": {false, func(ctx context.Context, s *Service) error {
			_, _, err := s.LinkCodeFor(ctx, primaryID, ChannelTelegram)
			return err
		}},
		"chat link code": {true, func(ctx context.Context, s *Service) error {
			_, _, err := s.LinkCodeFor(ctx, primaryID, ChannelMattermost)
			return err
		}},
		"telegram chat id": {false, func(ctx context.Context, s *Service) error {
			return s.SetChannels(ctx, primaryID, ChannelsInput{Channels: []ChannelInput{
				{ID: ChannelTelegram, Type: ChannelTelegram, Enabled: true, ChatID: ptr("")}}}, "root")
		}},
		"telegram unlink": {false, func(ctx context.Context, s *Service) error { return s.Unlink(ctx, primaryID) }},
		"chat unlink":     {true, func(ctx context.Context, s *Service) error { return s.UnlinkMattermost(ctx, primaryID) }},
	} {
		t.Run(name, func(t *testing.T) {
			mem := store.NewMemoryBackend()
			var onLoad func() // runs once, before the next Load
			hook := &hookBackend{save: mem.Save, load: func(ctx context.Context) (store.Snapshot, error) {
				if f := onLoad; f != nil {
					onLoad = nil
					f()
				}
				return mem.Load(ctx)
			}}
			e, _ := fileEnv(t, nil, nil, false, func(o *Options) { o.Backend = hook })
			storeChannels(t, e,
				ChannelRecord{ID: ChannelTelegram, Type: ChannelTelegram, Enabled: true, Link: &Link{ChatID: groupID}},
				ChannelRecord{ID: ChannelMattermost, Type: ChannelMattermost, Enabled: true, MM: &mmConfig{ChannelID: testMMChanID}})
			before := storedChannels(t, e)
			onLoad = func() {
				doc := map[string]any{"telegram": map[string]any{"clusters": map[string]any{primaryID: map[string]any{"chatId": groupID2}}}}
				if tc.mm {
					doc = map[string]any{"mattermost": map[string]any{"clusters": map[string]any{primaryID: map[string]any{
						"apiUrl": "https://chat.example.com", "channelId": testMMChanID2}}}}
				}
				writeAlertsConfigFile(t, e.s.o.ConfigFile, doc)
			}
			err := tc.run(t.Context(), e.s)
			if onLoad != nil {
				t.Fatal("the file was not changed during the call")
			}
			if !strings.HasSuffix(name, "unlink") {
				if !errors.Is(err, ErrConfigFromFile) {
					t.Fatalf("err %v", err)
				}
			}
			after := storedChannels(t, e)
			for i := range after {
				switch {
				case tc.mm && after[i].Type == ChannelMattermost:
					if after[i].CodeHash != "" || after[i].MM.ChannelID != before[i].MM.ChannelID {
						t.Fatalf("chat channel written: %+v %+v", after[i], after[i].MM)
					}
				case !tc.mm && after[i].Type == ChannelTelegram:
					if after[i].Link == nil || *after[i].Link != *before[i].Link {
						t.Fatalf("telegram channel written: %+v", after[i].Link)
					}
				}
			}
		})
	}
}
