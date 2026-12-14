package alerts

import (
	"context"
	"slices"
	"strings"
)

func muteButtons(id, kind string) []button {
	buttons := []button{
		{Text: "Mute 1h", Data: "mute:1h:" + id},
		{Text: "Mute 1d", Data: "mute:1d:" + id},
	}
	if kind != KindSecurity {
		buttons = append(buttons, button{Text: "Mute until resolved", Data: "mute:resolved:" + id})
	}
	return buttons
}

func (s *Service) onMuteCallback(ctx context.Context, c *client, cb *tgCallback, data map[string][]byte, clusters []string, channelIDs map[string][]string, args string, answer func(string)) {
	duration, id, ok := strings.Cut(args, ":")
	if !ok || cb.From.IsBot {
		answer("")
		return
	}
	chat, msg := cb.Message.Chat.ID, cb.Message.MessageID
	for _, cid := range clusters {
		rt, err := decode[runtime](data, clusterKey(cid, keyRuntime))
		if err != nil {
			continue
		}
		i := slices.IndexFunc(rt.Deliveries, func(d Delivery) bool {
			return d.ID == id && slices.Contains(channelIDs[cid], d.ChannelID) &&
				d.TelegramChat == formatTGID(chat) && d.TelegramMessage == formatTGID(msg)
		})
		if i < 0 {
			continue
		}
		_, acct, state, _ := s.checkPairedAccount(ctx, cb.From.ID)
		reply, muted := s.chatMute(ctx, cid, rt.Deliveries[i], duration, acct, state == pairOK, ChannelTelegram)
		answer(reply)
		if muted {
			if _, err := c.sendPlain(ctx, chat, reply, msg, nil); err != nil {
				s.log.Warn("alerts: cannot confirm mute in Telegram", "cluster", cid, "err", err)
			}
		}
		return
	}
	answer("This alert is too old to mute.")
}
