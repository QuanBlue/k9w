package alerts

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
)

// Incoming Mattermost-compatible bot: one WebSocket loop per distinct bot token
// (on the alerts leader), alert channel commands and reply chains, direct
// messages (pairing, TOTP window, private questions, Secret one-time links).
// Secret values, OTP seeds and tokens are never sent to this channel.

const (
	mmNotLinkedText      = "This channel is not configured for k9w alerts."
	mmNotPairedText      = "Your account is not paired with k9w. Generate a pairing code in k9w Profile and send `pair <code>` here."
	mmOtherServerText    = "⚠️ **Paired through another chat server**\nUnpair in k9w > Profile > Chat apps, then pair again from here."
	mmUnavailableText    = "⚠️ **Private chat unavailable**\nPairing and private Secret viewing are not available right now."
	mmNoTOTPText         = "⚠️ **Authenticator app (TOTP) required**\nYour k9w account does not have TOTP enabled.\nAdd an authenticator app in k9w first — passkeys cannot be used in chat."
	mmPrivateLockedTxt   = "🔒 **Private session locked**\nSend your 6-digit k9w authenticator code (TOTP) to open a 30-min window."
	mmAccountInactText   = "⛔ **Account unavailable**\nYour k9w account is disabled, needs a password change, or has disallowed groups.\nSign in to k9w to check your account."
	mmPrivateChatOffHTML = "ℹ️ <b>Assistant disabled</b>\nQuestions from chat are turned off for this cluster."
	maxMMUserCache       = 500
	mmChannelRefreshMax  = 30 * time.Second
)

type mmBotSelf struct {
	id   string
	name string
}

type mmPollerWorker struct {
	cancel   context.CancelFunc
	done     chan struct{}
	apiURL   string
	wsURL    string
	gen      string
	mu       sync.RWMutex
	clusters []string
	channels map[string][]string
}

func (w *mmPollerWorker) getClusters() []string {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return slices.Clone(w.clusters)
}

func (w *mmPollerWorker) getChannelClusters(channelID string) []string {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return slices.Clone(w.channels[channelID])
}

func (w *mmPollerWorker) setTargets(cs []string, ch map[string][]string) {
	cp := make(map[string][]string, len(ch))
	for k, v := range ch {
		cp[k] = slices.Clone(v)
	}
	w.mu.Lock()
	w.clusters = slices.Clone(cs)
	w.channels = cp
	w.mu.Unlock()
}

type mmUserCache struct {
	mu    sync.Mutex
	users map[string]mmUser
}

func (uc *mmUserCache) resolveName(ctx context.Context, c *mmClient, userID, fallback string) string {
	if fallback != "" {
		return fallback
	}
	if userID == "" {
		return ""
	}
	uc.mu.Lock()
	if u, ok := uc.users[userID]; ok {
		uc.mu.Unlock()
		return u.Username
	}
	uc.mu.Unlock()
	u, err := c.getUser(ctx, userID)
	if err != nil {
		return ""
	}
	uc.mu.Lock()
	if uc.users == nil {
		uc.users = map[string]mmUser{}
	}
	if len(uc.users) >= maxMMUserCache {
		clear(uc.users)
	}
	uc.users[userID] = u
	uc.mu.Unlock()
	return u.Username
}

// mmRunToken maintains one Mattermost-compatible WebSocket connection for a
// distinct bot token until ctx ends. On HTTP 401/403 it records the status and
// waits for ctx cancellation instead of retrying in a loop.
func (s *Service) mmRunToken(ctx context.Context, tok, tokHash, apiURL, wsURL string, getClusters func() []string, getChannelClusters func(string) []string) {
	gate := s.mmGateFor(tokHash)
	if bs, err := read[mmBotState](ctx, s.o.Backend, mmBotKey(tokHash)); err == nil {
		gate.seedSuspension(bs.SuspendedUntil)
	}
	c, err := newMMClientWithPolicy(apiURL, wsURL, tok, s.mmHTTP, s.mmWSHTTP, s.mmNetPolicy(), gate)
	if err != nil {
		s.setMMBotStatus(ctx, tokHash, "", "", err)
		<-ctx.Done()
		return
	}
	if s.o.MMWSPing > 0 {
		c.pingInt = s.o.MMWSPing
	}

	var selfMu sync.RWMutex
	var self mmBotSelf
	cache := &mmUserCache{}

	c.runWS(ctx, mmWSHandlers{
		OnHello: func(hctx context.Context, botID string) (string, error) {
			me, merr := c.getMe(hctx)
			if merr != nil {
				if botID == "" {
					return "", merr
				}
				// We have botID from hello, but /users/me failed (401/403 stops the loop).
				var meErr *mmError
				if errors.As(merr, &meErr) && (meErr.Status == 401 || meErr.Status == 403) {
					return "", merr
				}
			}
			if botID == "" {
				botID = me.ID
			}
			selfMu.Lock()
			self = mmBotSelf{id: botID, name: me.Username}
			selfMu.Unlock()
			s.setMMBotStatus(hctx, tokHash, botID, me.Username, nil)
			s.resumeMMShown(ctx, c, tokHash)
			return botID, nil
		},
		OnPosted: func(pctx context.Context, ev mmPostedEvent) {
			selfMu.RLock()
			curSelf := self
			selfMu.RUnlock()
			s.onMMPosted(pctx, c, tokHash, curSelf, ev, getClusters, getChannelClusters, cache)
		},
		OnError: func(ectx context.Context, perr error) {
			if ectx.Err() != nil {
				return
			}
			selfMu.RLock()
			curSelf := self
			selfMu.RUnlock()
			s.log.Warn("alerts: Mattermost-compatible connection error", "err", perr)
			s.setMMBotStatus(ectx, tokHash, curSelf.id, curSelf.name, perr)
		},
	})
	// If runWS returned early (401/403), stay parked until config changes or shutdown.
	<-ctx.Done()
}

func (s *Service) setMMBotStatus(ctx context.Context, tokHash, botID, botName string, perr error) {
	wctx := ctx
	if wctx.Err() != nil {
		var cancel context.CancelFunc
		wctx, cancel = context.WithTimeout(context.Background(), storeTimeout)
		defer cancel()
	}
	err := mutate(wctx, s.o.Backend, mmBotKey(tokHash), func(bs *mmBotState) error {
		now := s.now().UTC()
		bs.Replica = s.o.Replica
		if botID != "" {
			bs.BotID = botID
		}
		if botName != "" {
			bs.BotName = botName
		}
		if perr != nil {
			bs.State = mmStateOf(perr)
			bs.LastError, bs.LastErrAt = perr.Error(), now
		} else {
			bs.State = MMStateOK
			bs.LastConnect = now
			bs.LastError, bs.LastErrAt = "", time.Time{}
		}
		return nil
	})
	if err != nil && ctx.Err() == nil {
		s.log.Warn("alerts: cannot write Mattermost-compatible status", "err", err)
	}
}

// mmCommand splits an optional-slash command word from the remainder.
func mmCommand(text string) (cmd, rest string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", ""
	}
	head, rest, _ := strings.Cut(text, " ")
	if i := strings.IndexByte(head, '\n'); i >= 0 {
		head, rest = head[:i], strings.TrimSpace(head[i+1:]+" "+rest)
	}
	head = strings.TrimPrefix(head, "/")
	return strings.ToLower(head), strings.TrimSpace(rest)
}

func (s *Service) mmReply(ctx context.Context, m messenger, channelID, rootID, md string) {
	if _, err := m.Send(ctx, channelID, md, rootID, nil); err != nil && ctx.Err() == nil {
		s.log.Warn("alerts: cannot reply in Mattermost-compatible chat", "err", err)
	}
}

func (s *Service) mmWithLink(md, path, label string) string {
	if href, _ := s.appPageURL(path); href != "" {
		md += "\n[" + escapeMDText(label, false) + "](" + escapeMDLinkURL(href) + ")"
	}
	return md
}

func (s *Service) mmReplyWithLink(ctx context.Context, m messenger, channelID, rootID, md, path, label string) {
	s.mmReply(ctx, m, channelID, rootID, s.mmWithLink(md, path, label))
}

// mmNotLinked replies at most once per 24h per key (unlinked channel or unpaired DM user).
func (s *Service) mmNotLinked(ctx context.Context, tokHash string, m messenger, channelID, rootID, key, text string) {
	send := false
	err := mutate(ctx, s.o.Backend, mmBotKey(tokHash), func(bs *mmBotState) error {
		now := s.now()
		send = false
		if at, ok := bs.NotLinked[key]; ok && now.Sub(at) < 24*time.Hour {
			return errKeep
		}
		if bs.NotLinked == nil {
			bs.NotLinked = map[string]time.Time{}
		}
		for k, at := range bs.NotLinked {
			if now.Sub(at) >= 24*time.Hour {
				delete(bs.NotLinked, k)
			}
		}
		if len(bs.NotLinked) >= maxNotLinked {
			return errKeep
		}
		bs.NotLinked[key] = now
		send = true
		return nil
	})
	if err == nil && send {
		s.mmReply(ctx, m, channelID, rootID, text)
	}
}

func (s *Service) onMMPosted(
	ctx context.Context,
	c *mmClient,
	tokHash string,
	self mmBotSelf,
	ev mmPostedEvent,
	getClusters func() []string,
	getChannelClusters func(string) []string,
	cache *mmUserCache,
) {
	post := ev.Post
	text := strings.TrimSpace(post.Message)
	if post.UserID == "" || (self.id != "" && post.UserID == self.id) || mmIsBotPost(post) || text == "" {
		return
	}
	if post.ID != "" {
		post.question = &questionSource{
			key:      questionKey{channel: ChannelMattermost, server: c.apiURL, bot: tokHash, chat: post.ChannelID, message: post.ID},
			author:   post.UserID,
			textHash: sha256.Sum256([]byte(post.Message)),
			edited:   ev.Edited,
		}
		if post.CreateAt > 0 {
			post.question.createdAt = time.UnixMilli(post.CreateAt)
		}
	}
	private := strings.EqualFold(ev.ChannelType, "D")
	if ev.Edited {
		originalPrivate, ok := s.editedQuestion(post.question)
		if !ok || (ev.ChannelType != "" && private != originalPrivate) {
			return
		}
		private = originalPrivate
	}
	m := &mmMessenger{c: c, botUserID: self.id, editInterval: s.mmEditInterval()}
	resolveSender := func() string {
		return cache.resolveName(ctx, c, post.UserID, ev.SenderName)
	}

	if private {
		if s.mmImpostor(ctx, post.UserID, c.apiURL) {
			s.log.Warn("alerts: a direct message was ignored: its user is paired through another chat server", "mmUser", post.UserID)
			s.mmReply(ctx, m, post.ChannelID, "", mmOtherServerText)
			return
		}
		var clusterIDs []string
		if getClusters != nil {
			clusterIDs = getClusters()
		}
		s.onMMDirectMessage(ctx, c, m, tokHash, self, post, resolveSender, text, clusterIDs)
		return
	}
	var linkedClusters []string
	if getChannelClusters != nil {
		linkedClusters = getChannelClusters(post.ChannelID)
	}
	// In an unconfigured channel the ONLY message handled is an explicit
	// `@bot link <code>` claim; everything else stays completely silent.
	if stripped, mentioned := mention(text, self.name); mentioned {
		if cmd, rest := mmCommand(stripped); cmd == "link" && rest != "" {
			if ev.Edited {
				return
			}
			var clusterIDs []string
			if getClusters != nil {
				clusterIDs = getClusters()
			}
			s.onMMChannelLink(ctx, c, m, tokHash, self, post, resolveSender, rest, clusterIDs, len(linkedClusters) > 0)
			return
		}
	}
	// Drop posts from unconfigured channels before any store read, user lookup,
	// or API call. In unconfigured channels the bot is completely silent.
	if len(linkedClusters) == 0 {
		return
	}
	s.onMMChannelMessage(ctx, c, m, tokHash, self, post, resolveSender, text, linkedClusters)
}

func (s *Service) onMMChannelLink(ctx context.Context, c *mmClient, m messenger, tokHash string, self mmBotSelf, post mmPost, resolveSender func() string, code string, clusterIDs []string, inConfiguredChannel bool) {
	if len(clusterIDs) == 0 {
		return
	}
	chanName := ""
	if ch, cerr := c.getChannel(ctx, post.ChannelID); cerr == nil {
		chanName = clipRunes(ch.title(), 128)
	}
	by := clipRunes(resolveSender(), 64)
	if by == "" {
		by = clipRunes(post.UserID, 64)
	}
	for _, cid := range clusterIDs {
		matchedChID, prevChan, otherSame, otherAny, ok, uerr := s.claimMMLinkCode(ctx, cid, tokHash, code, post.ChannelID, chanName, by, false)
		if uerr != nil {
			s.log.Warn("alerts: cannot claim link code for Mattermost-compatible channel", "cluster", cid, "err", uerr)
			return
		}
		if ok {
			if prevChan != "" && prevChan != post.ChannelID {
				s.forgetChannel(ctx, cid, ChannelMattermost, matchedChID, otherSame, otherAny)
			}
			s.o.Audit.Record(audit.Event{
				Time: s.now(), User: "mattermost", Action: audit.TelegramLink, Resource: "alerts",
				Name: auditName(chanName), Outcome: audit.Success,
				Detail: fmt.Sprintf("channel=mattermost channelId=%s cluster=%s mm_channel=%s mm_user=%s", matchedChID, cid, post.ChannelID, post.UserID),
			})
			replyRoot := post.ID
			if post.RootID != "" {
				replyRoot = post.RootID
			}
			info := s.clusterInfo(cid)
			s.mmReply(ctx, m, post.ChannelID, replyRoot, formatMMLinked(cid, info.DisplayName, self.name))
			s.Kick()
			return
		}
	}
	// No cluster matched: count wrong attempt against active pending codes of this bot.
	for _, cid := range clusterIDs {
		_, _, _, _, _, _ = s.claimMMLinkCode(ctx, cid, tokHash, code, post.ChannelID, chanName, by, true)
	}
	// Wrong/expired code stays completely silent in unconfigured channels;
	// only an already-configured channel gets the invalid-code hint.
	if inConfiguredChannel {
		replyRoot := post.ID
		if post.RootID != "" {
			replyRoot = post.RootID
		}
		s.mmReplyWithLink(ctx, m, post.ChannelID, replyRoot, m.FromHTML(invalidCodeHTML), pathAdminClusters, "Open k9w Admin")
	}
}

func (s *Service) onMMChannelMessage(ctx context.Context, c *mmClient, m messenger, tokHash string, self mmBotSelf, post mmPost, resolveSender func() string, text string, linkedClusters []string) {
	if len(linkedClusters) == 0 {
		return
	}
	stripped, mentioned := mention(text, self.name)
	parent := mmParentID(post)
	edited := post.question.isEdit()
	// Plain top-level channel chatter that neither @mentions the bot nor
	// replies to a post is ignored before any store read or API call.
	if !edited && !mentioned && parent == "" {
		return
	}

	snap, err := s.loadSnap(ctx)
	if err != nil {
		s.log.Warn("alerts: cannot read Mattermost-compatible channel config", "err", err)
		return
	}
	var activeClusters []string
	matchedChannelIDs := map[string]string{}
	muteChannels := map[string][]string{}
	for _, cid := range linkedClusters {
		st, _ := s.settingsFromData(snap.Data, cid)
		if chs, cerr := s.channelsFromData(snap.Data, cid); cerr == nil {
			for _, ch := range chs {
				if ch.rec.Type != ChannelMattermost || !ch.isEnabledForDelivery(st) || !ch.mmBotReady() {
					continue
				}
				if tokHash != "" && tokenHash(ch.tok) != tokHash {
					continue
				}
				if ch.mmCfg.ChannelID != "" && ch.mmCfg.ChannelID == post.ChannelID {
					if _, matched := matchedChannelIDs[cid]; !matched {
						matchedChannelIDs[cid] = ch.rec.ID
						activeClusters = append(activeClusters, cid)
					}
					muteChannels[cid] = append(muteChannels[cid], ch.rec.ID)
				}
			}
		}
	}
	if len(activeClusters) == 0 {
		return
	}
	if s.mmImpostor(ctx, post.UserID, c.apiURL) {
		s.log.Warn("alerts: a message was ignored: its user is paired through another chat server", "mmUser", post.UserID)
		return
	}

	replyRoot := post.ID
	if post.RootID != "" {
		replyRoot = post.RootID
	}
	_, rpUser, rpText := mmReplyPostInfo(post)

	// Check if replying to a tracked bot answer thread or alert post.
	var (
		toBot         bool
		threadCluster string
		threadConv    string
		alertCluster  string
		alertHit      *mmAlertPost
	)
	if parent != "" {
		for _, cid := range activeClusters {
			rt, rerr := decode[runtime](snap.Data, clusterKey(cid, keyRuntime))
			if rerr != nil {
				continue
			}
			for _, th := range rt.MMThreads {
				if th.Message == parent {
					threadCluster, threadConv, toBot = cid, th.Conv, true
				}
			}
			for i := range rt.MMAlerts {
				if rt.MMAlerts[i].PostID == parent {
					cp := rt.MMAlerts[i]
					alertCluster, alertHit, toBot = cid, &cp, true
				}
			}
		}
		if !toBot && rpUser != "" && self.id != "" && rpUser == self.id {
			toBot = true
		}
	}

	// In a configured channel, a post is for the bot only when it @mentions
	// the bot or replies to a bot post.
	if !edited && !mentioned && !toBot {
		return
	}

	cmdSrc := text
	if mentioned {
		cmdSrc = stripped
	}
	cmd, rest := mmCommand(cmdSrc)
	if edited {
		switch cmd {
		case "pair", "link", "help", "start", "secret":
			return
		}
	}
	if cmd == "pair" {
		delErr := c.deletePost(ctx, post.ID)
		voided := false
		if rest != "" && s.privateAvailable() {
			if v, verr := s.voidPairCode(ctx, rest); verr == nil && v {
				voided = true
				s.o.Audit.Record(audit.Event{
					Time: s.now(), User: "mattermost", Action: audit.TelegramPair, Resource: "mattermost",
					Outcome: audit.Denied, Detail: fmt.Sprintf("channel=mattermost mm_user=%s group=%s reason=code_in_group", post.UserID, post.ChannelID),
				})
			}
		}
		msg := "🔐 **Pair in a direct message, not in this channel**\n"
		if voided {
			msg += "Everyone here could read that code, so k9w has cancelled it.\nGenerate a new one in k9w Profile and send `pair <code>` in a direct message to this bot."
		} else {
			msg += "Generate a code in k9w Profile and send `pair <code>` in a direct message to this bot."
		}
		if delErr != nil {
			msg += "\n⚠️ Could not delete your message automatically — please delete it and regenerate the code in k9w."
		}
		s.mmReplyWithLink(ctx, m, post.ChannelID, replyRoot, msg, pathProfileTelegram, "Open k9w Chat apps settings")
		return
	}

	var question, data, path string
	target := activeClusters[0]
	var conv string

	switch cmd {
	case "mute":
		if alertHit == nil || !slices.Contains(muteChannels[alertCluster], alertHit.ChannelID) {
			s.mmReply(ctx, m, post.ChannelID, replyRoot, "Reply to a recent firing or repeat alert to mute it.")
			return
		}
		_, d, _ := s.findDeliveryByID(snap.Data, []string{alertCluster}, alertHit.DeliveryID)
		_, acct, state, _ := s.checkPairedMMAccount(ctx, post.UserID)
		reply, _ := s.chatMute(ctx, alertCluster, d, strings.ToLower(rest), acct, state == pairOK, ChannelMattermost)
		s.mmReply(ctx, m, post.ChannelID, replyRoot, escapeMDText(reply, false))
		return
	case "help", "start":
		s.mmReply(ctx, m, post.ChannelID, replyRoot, formatMMChannelHelp(self.name, activeClusters))
		return
	case "secret":
		s.mmReply(ctx, m, post.ChannelID, replyRoot, "🔐 **Request Secrets in a direct message**\nSend `secret <namespace>/<name>` (or `secret <cluster> <namespace>/<name>`) in a direct message to this bot. Secret values are never sent to this channel; k9w sends a one-time link.")
		return
	case "new", "reset":
		q := strings.TrimSpace(rest)
		if len(activeClusters) > 1 {
			if head, tail, ok := strings.Cut(q, " "); ok && slices.Contains(activeClusters, head) {
				target, q = head, strings.TrimSpace(tail)
			} else if slices.Contains(activeClusters, q) {
				target, q = q, ""
			}
		}
		chID := matchedChannelIDs[target]
		if !edited {
			if err := mutate(ctx, s.o.Backend, clusterKey(target, keyRuntime), func(rt *runtime) error {
				return s.clearChannelActiveConv(rt, ChannelMattermost, chID)
			}); err != nil {
				s.log.Warn("alerts: cannot reset Mattermost-compatible conversation", "cluster", target, "err", err)
			}
		}
		if q == "" {
			if !edited {
				s.mmReply(ctx, m, post.ChannelID, replyRoot, "🔄 **Started a new conversation**\nCluster: `"+target+"`\nYour next question starts fresh.")
			}
			return
		}
		if _, isOTP := otpOf(q); edited && isOTP {
			return
		}
		s.enqueue(ctx, m, ask{
			channel: ChannelMattermost, channelID: chID, cluster: target, chat: post.ChannelID, replyTo: replyRoot,
			text: q, mmUserID: post.UserID, mmUsername: resolveSender(), botName: self.name, botHash: tokHash, source: post.question,
		})
		return
	case "ask":
		// "ask" as a reply to an alert post analyses that alert.
		if rest == "" && alertHit != nil {
			if alertHit.Kind == KindSecurityFinding {
				s.mmReply(ctx, m, post.ChannelID, replyRoot, "Open the security check in k9w to explain the finding.")
				return
			}
			target = alertCluster
			question, data = alertAnalysisPrompt(alertHit.Kind, alertHit.Items)
			path = alertHit.Path
		} else if rest != "" {
			// Check if rest matches a delivery ID in any linked cluster (replacement for Ask AI button).
			if cid, d, ok := s.findDeliveryByID(snap.Data, activeClusters, rest); ok {
				if d.Kind == KindSecurityFinding {
					s.mmReply(ctx, m, post.ChannelID, replyRoot, "Open the security check in k9w to explain the finding.")
					return
				}
				target = cid
				question, data = alertAnalysisPrompt(d.Kind, d.Items)
				path = d.Path
			} else {
				question = rest
			}
		} else {
			if !edited {
				s.mmReply(ctx, m, post.ChannelID, replyRoot, formatMMChannelHelp(self.name, activeClusters))
			}
			return
		}
	default:
		if mentioned {
			question = strings.TrimSpace(stripped)
		} else {
			question = text
		}
		if question == "" {
			if !edited {
				s.mmReply(ctx, m, post.ChannelID, replyRoot, formatMMChannelHelp(self.name, activeClusters))
			}
			return
		}
	}

	if _, isOTP := otpOf(strings.TrimSpace(question)); isOTP {
		if !edited {
			delErr := c.deletePost(ctx, post.ID)
			msg := "🔐 **Send codes in a direct message, not in this channel**\nWait for the next 6-digit authenticator code and send it in a direct message to this bot."
			if delErr != nil {
				msg += "\n⚠️ Could not delete your message automatically — please delete it and wait for the next code."
			}
			s.mmReply(ctx, m, post.ChannelID, replyRoot, msg)
		}
		return
	}

	if data == "" {
		switch {
		case threadConv != "":
			target, conv = threadCluster, threadConv
		case alertHit != nil:
			target = alertCluster
			data = alertData(alertHit.Kind, alertHit.Items)
			path = alertHit.Path
		case toBot && rpText != "":
			if tagged := alertClusterFromText(rpText); tagged != "" && slices.Contains(activeClusters, tagged) {
				target = tagged
			}
			data = clipRunes(rpText, 3000)
		default:
			if len(activeClusters) > 1 {
				if head, tail, ok := strings.Cut(strings.TrimSpace(question), " "); ok && strings.TrimSpace(tail) != "" && slices.Contains(activeClusters, head) {
					target, question = head, strings.TrimSpace(tail)
				}
			}
			if rt, rerr := decode[runtime](snap.Data, clusterKey(target, keyRuntime)); rerr == nil {
				conv = activeConvFor(rt, matchedChannelIDs[target], rt.MMActiveConv, rt.MMActiveAt, s.now())
			}
		}
	}

	// Tracked threads can also have a human root. Refresh it on an explicit
	// mention, leaving plain follow-ups and k9w alert analysis alone.
	if data == "" && parent != "" && alertHit == nil && (!toBot || (mentioned && threadConv != "")) {
		root, err := c.getPost(ctx, parent)
		// A gateway reply ID can point outside the channel the asker can see.
		if err == nil && root.ID == parent && root.ChannelID == post.ChannelID && root.DeleteAt == 0 && root.UserID != self.id {
			data = mmReplyData(root)
		}
	}

	s.enqueue(ctx, m, ask{
		channel: ChannelMattermost, channelID: matchedChannelIDs[target], cluster: target, chat: post.ChannelID, replyTo: replyRoot,
		conv: conv, text: question, data: data, path: path,
		mmUserID: post.UserID, mmUsername: resolveSender(), botName: self.name, botHash: tokHash, source: post.question,
	})
}

// A webhook alert may live entirely in props.attachments. Include only its
// readable content, never interactive actions or their integration payloads.
func mmReplyData(post mmPost) string {
	var lines []string
	add := func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			lines = append(lines, s)
		}
	}
	add(post.Message)
	attachments, _ := post.Props["attachments"].([]any)
	for _, raw := range attachments {
		a, _ := raw.(map[string]any)
		for _, key := range []string{"pretext", "title", "text"} {
			s, _ := a[key].(string)
			add(s)
		}
		fields, _ := a["fields"].([]any)
		for _, raw := range fields {
			field, _ := raw.(map[string]any)
			title, _ := field["title"].(string)
			switch value := field["value"].(type) {
			case string, float64, bool:
				if title != "" {
					title += ": "
				}
				add(title + fmt.Sprint(value))
			}
		}
	}
	return replyData(strings.Join(lines, "\n"))
}

func (s *Service) findDeliveryByID(data map[string][]byte, clusterIDs []string, id string) (string, Delivery, bool) {
	id = strings.TrimSpace(id)
	if id == "" || strings.ContainsAny(id, " \t\n") {
		return "", Delivery{}, false
	}
	for _, cid := range clusterIDs {
		rt, err := decode[runtime](data, clusterKey(cid, keyRuntime))
		if err != nil {
			continue
		}
		if i := slices.IndexFunc(rt.Deliveries, func(d Delivery) bool { return d.ID == id }); i >= 0 {
			return cid, rt.Deliveries[i], true
		}
	}
	return "", Delivery{}, false
}

func alertClusterFromText(text string) string {
	// Markdown alerts may have escaped \[cluster\].
	return alertCluster(strings.ReplaceAll(strings.ReplaceAll(text, `\[`, "["), `\]`, "]"))
}

// ---- Direct message flows ----

func (s *Service) checkPairedMMAccount(ctx context.Context, mmUserID string) (Pairing, AccountInfo, pairCheck, error) {
	if s.o.Auth == nil || !s.privateAvailable() {
		return Pairing{}, AccountInfo{}, pairUnavailable, nil
	}
	p, found, err := s.PairingByMM(ctx, mmUserID)
	if err != nil {
		return Pairing{}, AccountInfo{}, pairUnavailable, err
	}
	if !found {
		return Pairing{}, AccountInfo{}, pairNone, nil
	}
	acct, err := s.o.Auth.Account(ctx, p.Username)
	if err != nil {
		if errors.Is(err, ErrAccountInactive) {
			return p, AccountInfo{}, pairInactive, nil
		}
		return p, AccountInfo{}, pairUnavailable, err
	}
	if !matchesUserID(p.UserID, acct.ID) {
		return p, AccountInfo{}, pairInactive, nil
	}
	return p, acct, pairOK, nil
}

func (s *Service) mmWindowValid(ctx context.Context, p Pairing, acct AccountInfo) (AuthWindow, bool, error) {
	win, ok, err := s.GetMMAuthWindow(ctx, p.Username)
	if err != nil || !ok {
		return AuthWindow{}, false, err
	}
	if win.MMUserID != p.MMUserID || win.UserID != acct.ID || win.Epoch != acct.SessionEpoch ||
		!acct.TOTPEnabled || win.TOTPHash == "" || win.TOTPHash != acct.TOTPFingerprint {
		return AuthWindow{}, false, nil
	}
	return win, true, nil
}

// ValidateMMWindow checks that username is currently paired with mmUserID, has
// an active matching account, and has an open 30-minute window whose ID, epoch
// and TOTP fingerprint still match (for redeeming one-time Secret links).
func (s *Service) ValidateMMWindow(ctx context.Context, username, mmUserID, ticketUserID string, ticketEpoch uint64, ticketTOTPHash string) (AccountInfo, bool, error) {
	if s.o.Auth == nil || !s.privateAvailable() || mmUserID == "" {
		return AccountInfo{}, false, nil
	}
	p, found, err := s.PairingByMM(ctx, mmUserID)
	if err != nil {
		return AccountInfo{}, false, err
	}
	if !found || p.Username != username {
		return AccountInfo{}, false, nil
	}
	acct, err := s.o.Auth.Account(ctx, username)
	if err != nil {
		if errors.Is(err, ErrAccountInactive) {
			return AccountInfo{}, false, nil
		}
		return AccountInfo{}, false, err
	}
	if !matchesUserID(p.UserID, acct.ID) ||
		acct.ID != ticketUserID || acct.SessionEpoch != ticketEpoch ||
		!acct.TOTPEnabled || acct.TOTPFingerprint == "" || acct.TOTPFingerprint != ticketTOTPHash {
		return AccountInfo{}, false, nil
	}
	if _, ok, err := s.mmWindowValid(ctx, p, acct); err != nil || !ok {
		return AccountInfo{}, false, err
	}
	return acct, true, nil
}

func (s *Service) replyIfMMNotPaired(ctx context.Context, tokHash string, m messenger, channelID, userID string, state pairCheck, rateLimitUnpaired bool) bool {
	switch state {
	case pairOK:
		return true
	case pairNone:
		msg := s.mmWithLink(mmNotPairedText, pathProfileTelegram, "Open k9w Chat apps settings")
		if rateLimitUnpaired {
			s.mmNotLinked(ctx, tokHash, m, channelID, "", "dm:"+userID, msg)
		} else {
			s.mmReply(ctx, m, channelID, "", msg)
		}
	case pairInactive:
		s.mmReplyWithLink(ctx, m, channelID, "", mmAccountInactText, "", "Open k9w")
	default:
		s.mmReply(ctx, m, channelID, "", mmUnavailableText)
	}
	return false
}

func (s *Service) onMMDirectMessage(ctx context.Context, c *mmClient, m messenger, tokHash string, self mmBotSelf, post mmPost, resolveSender func() string, text string, clusterIDs []string) {
	otp, isOTP := otpOf(text)
	cmd, rest := mmCommand(text)
	if post.question.isEdit() {
		if isOTP {
			return
		}
		switch cmd {
		case "pair", "link", "help", "start", "new", "reset", "lock", "unpair", "secret":
			return
		}
	}
	if ok, first := s.mmDirect.allow(post.UserID, s.now()); !ok {
		if first {
			s.mmReply(ctx, m, post.ChannelID, "", fmt.Sprintf("⏳ **Rate limit reached**\nYou may send %d messages a minute. Try again shortly.", directPerMinute))
		}
		return
	}
	if isOTP {
		s.onMMDirectOTP(ctx, c, m, tokHash, post, otp, clusterIDs)
		return
	}
	switch cmd {
	case "pair":
		s.onMMDirectPair(ctx, c, m, tokHash, post, resolveSender, rest)
	case "link":
		botRef := "@bot"
		if self.name != "" {
			botRef = "@" + self.name
		}
		s.mmReply(ctx, m, post.ChannelID, "", "ℹ️ **Link from a channel**\nSend `"+botRef+" link <code>` inside the alert channel you want to link (not in a direct message).")
	case "help", "start":
		s.onMMDirectHelp(ctx, m, tokHash, post, clusterIDs)
	case "new", "reset":
		s.onMMDirectNew(ctx, m, tokHash, post)
	case "lock":
		s.onMMDirectLock(ctx, m, tokHash, post)
	case "unpair":
		s.onMMDirectUnpair(ctx, m, post)
	case "secret":
		s.onMMDirectSecret(ctx, m, tokHash, post, rest, clusterIDs)
	default:
		s.onMMDirectQuestion(ctx, m, tokHash, self, post, resolveSender, text, clusterIDs)
	}
}

func (s *Service) onMMDirectPair(ctx context.Context, c *mmClient, m messenger, tokHash string, post mmPost, resolveSender func() string, code string) {
	_ = c.deletePost(ctx, post.ID)
	if code == "" {
		href, _ := s.appPageURL(pathProfileTelegram)
		s.mmReply(ctx, m, post.ChannelID, "", formatMMPairSteps(href))
		return
	}
	if s.o.Auth == nil || !s.privateAvailable() {
		s.mmReply(ctx, m, post.ChannelID, "", mmUnavailableText)
		return
	}
	mmName := resolveSender()
	if u, uerr := c.getUser(ctx, post.UserID); uerr == nil && u.Username != "" {
		mmName = u.Username // sender_name may be a display name on some platforms
	}
	username, wait, err := s.claimMMPairCode(ctx, code, post.UserID, mmName, tokHash, c.apiURL)
	switch {
	case err == nil:
		s.o.Audit.Record(audit.Event{
			Time: s.now(), User: username, Action: audit.TelegramPair, Resource: "mattermost",
			Outcome: audit.Success, Detail: fmt.Sprintf("channel=mattermost mm_user=%s step=claimed", post.UserID),
		})
		s.mmReplyWithLink(ctx, m, post.ChannelID, "", "✅ **Code accepted**\n**Account:** `"+username+"`\nReturn to k9w Profile and confirm the pairing.", pathProfileTelegram, "Open k9w Chat apps settings")
	case errors.Is(err, ErrPrivateRateLimit):
		s.o.Audit.Record(audit.Event{
			Time: s.now(), User: "mattermost", Action: audit.TelegramPair, Resource: "mattermost",
			Outcome: audit.Denied, Detail: fmt.Sprintf("channel=mattermost mm_user=%s reason=rate_limited", post.UserID),
		})
		s.mmReply(ctx, m, post.ChannelID, "", fmt.Sprintf("⏳ **Too many wrong codes**\nTry again in %d min.", waitMinutes(wait)))
	case errors.Is(err, ErrAlreadyPaired):
		s.mmReply(ctx, m, post.ChannelID, "", "ℹ️ **Already paired**\nThis account is already paired with k9w.\nSend `unpair` first to pair a different account.")
	case errors.Is(err, ErrNoPendingPair):
		s.o.Audit.Record(audit.Event{
			Time: s.now(), User: "mattermost", Action: audit.TelegramPair, Resource: "mattermost",
			Outcome: audit.Denied, Detail: fmt.Sprintf("channel=mattermost mm_user=%s reason=invalid_code", post.UserID),
		})
		s.mmReplyWithLink(ctx, m, post.ChannelID, "", "⚠️ **Invalid pairing code**\nThat code is invalid or expired.\nGenerate a new code in k9w.", pathProfileTelegram, "Open k9w Chat apps settings")
	default:
		s.mmReply(ctx, m, post.ChannelID, "", mmUnavailableText)
	}
}

func (s *Service) onMMDirectHelp(ctx context.Context, m messenger, tokHash string, post mmPost, clusterIDs []string) {
	p, acct, state, _ := s.checkPairedMMAccount(ctx, post.UserID)
	if !s.replyIfMMNotPaired(ctx, tokHash, m, post.ChannelID, post.UserID, state, true) {
		return
	}
	win, ok, _ := s.mmWindowValid(ctx, p, acct)
	mins := 0
	if ok {
		mins = waitMinutes(win.ExpiresAt.Sub(s.now()))
	}
	s.mmReply(ctx, m, post.ChannelID, "", formatMMPrivateHelp(acct.Username, clusterIDs, ok, mins))
}

func (s *Service) onMMDirectNew(ctx context.Context, m messenger, tokHash string, post mmPost) {
	_, _, state, _ := s.checkPairedMMAccount(ctx, post.UserID)
	if !s.replyIfMMNotPaired(ctx, tokHash, m, post.ChannelID, post.UserID, state, true) {
		return
	}
	_ = s.ClearMMPrivateConv(ctx, post.UserID, tokHash)
	s.mmReply(ctx, m, post.ChannelID, "", "🔄 **Started a new private conversation**\nYour next question starts fresh.")
}

func (s *Service) onMMDirectLock(ctx context.Context, m messenger, tokHash string, post mmPost) {
	if !s.privateAvailable() {
		s.mmReply(ctx, m, post.ChannelID, "", mmUnavailableText)
		return
	}
	p, found, err := s.PairingByMM(ctx, post.UserID)
	if err != nil {
		s.mmReply(ctx, m, post.ChannelID, "", mmUnavailableText)
		return
	}
	if !found {
		s.mmNotLinked(ctx, tokHash, m, post.ChannelID, "", "dm:"+post.UserID, s.mmWithLink(mmNotPairedText, pathProfileTelegram, "Open k9w Chat apps settings"))
		return
	}
	if _, err := s.LockMMWindow(ctx, p.Username, post.UserID); err != nil {
		s.mmReply(ctx, m, post.ChannelID, "", mmUnavailableText)
		return
	}
	s.mmReply(ctx, m, post.ChannelID, "", "🔒 **Private session locked**\nSend a new 6-digit authenticator code next time to unlock.")
}

func (s *Service) onMMDirectUnpair(ctx context.Context, m messenger, post mmPost) {
	if !s.privateAvailable() {
		s.mmReply(ctx, m, post.ChannelID, "", mmUnavailableText)
		return
	}
	p, found, err := s.PairingByMM(ctx, post.UserID)
	if err != nil {
		s.mmReply(ctx, m, post.ChannelID, "", mmUnavailableText)
		return
	}
	if !found {
		s.mmReply(ctx, m, post.ChannelID, "", "ℹ️ **Not paired**\nThis chat account is not paired with k9w.")
		return
	}
	if _, _, err := s.UnpairMattermost(ctx, p.Username); err != nil {
		s.mmReply(ctx, m, post.ChannelID, "", mmUnavailableText)
		return
	}
	s.o.Audit.Record(audit.Event{
		Time: s.now(), User: p.Username, Action: audit.TelegramUnpair, Resource: "mattermost",
		Outcome: audit.Success, Detail: fmt.Sprintf("channel=mattermost mm_user=%s via=mattermost", post.UserID),
	})
	s.mmReply(ctx, m, post.ChannelID, "", "✅ **Unpaired**\nYour Mattermost-compatible account is no longer paired with k9w.\nAny open private window has ended.")
}

func (s *Service) onMMDirectSecret(ctx context.Context, m messenger, tokHash string, post mmPost, rest string, clusterIDs []string) {
	p, acct, state, _ := s.checkPairedMMAccount(ctx, post.UserID)
	if !s.replyIfMMNotPaired(ctx, tokHash, m, post.ChannelID, post.UserID, state, true) {
		return
	}
	cluster, ns, name, needCluster, ok := parseSecretArgs(rest, clusterIDs)
	if !ok {
		s.mmReply(ctx, m, post.ChannelID, "", formatMMSecretUsage(clusterIDs))
		return
	}
	if needCluster {
		s.mmReply(ctx, m, post.ChannelID, "", fmt.Sprintf("🔐 **Choose a cluster**\nClusters: `%s`\nSend `secret %s %s/%s`", strings.Join(clusterIDs, "`, `"), clusterIDs[0], ns, name))
		return
	}
	s.mmRequestSecret(ctx, m, tokHash, post.ChannelID, post.UserID, p, acct, cluster, ns, name, "")
}

// offerMMSecretAfterRefusal follows an assistant answer in a direct message
// that refused a named Secret: like Telegram's "View Secret privately" button,
// it starts the one-time link flow right away instead of asking the person to
// retype `secret <cluster> <namespace>/<name>`.
func (s *Service) offerMMSecretAfterRefusal(ctx context.Context, m messenger, q ask, ref SecretRef) {
	if !kube.ValidNamespace(ref.Namespace) || !kube.ValidName(ref.Name) || q.mmUserID == "" {
		return
	}
	p, acct, state, _ := s.checkPairedMMAccount(ctx, q.mmUserID)
	if state != pairOK {
		return
	}
	s.mmRequestSecret(ctx, m, q.botHash, q.chat, q.mmUserID, p, acct, q.cluster, ref.Namespace, ref.Name, "assistant")
}

// mmRequestSecret checks the cluster switch and TOTP, stores a Secret request,
// and sends the one-time link (window open) or asks for the TOTP code.
func (s *Service) mmRequestSecret(ctx context.Context, m messenger, tokHash, channelID, mmUserID string, p Pairing, acct AccountInfo, cluster, ns, name, via string) {
	post := mmPost{ChannelID: channelID, UserID: mmUserID}
	viaDetail := ""
	if via != "" {
		viaDetail = " via=" + via
	}
	st, err := s.Settings(ctx, cluster)
	if err != nil {
		s.mmReply(ctx, m, post.ChannelID, "", mmUnavailableText)
		return
	}
	if !st.PrivateSecrets {
		s.o.Audit.Record(audit.Event{
			Time: s.now(), User: acct.Username, Action: audit.TelegramSecretRequest, Resource: "v1/secrets",
			Namespace: ns, Name: name, Outcome: audit.Denied,
			Detail: fmt.Sprintf("channel=mattermost mm_user=%s cluster=%s reason=disabled", post.UserID, cluster),
		})
		s.mmReply(ctx, m, post.ChannelID, "", "ℹ️ **Private Secret viewing is off**\nCluster: `"+cluster+"`\nOpen k9w to view this Secret.")
		return
	}
	if !acct.TOTPEnabled {
		s.mmReplyWithLink(ctx, m, post.ChannelID, "", mmNoTOTPText, pathProfileSecurity, "Open k9w Security settings")
		return
	}
	req, err := s.CreateSecretRequest(ctx, SecretRequest{
		MMUserID:  post.UserID,
		BotHash:   tokHash,
		Cluster:   cluster,
		Namespace: ns,
		Name:      name,
	})
	if err != nil {
		s.mmReply(ctx, m, post.ChannelID, "", mmUnavailableText)
		return
	}
	s.o.Audit.Record(audit.Event{
		Time: s.now(), User: acct.Username, Action: audit.TelegramSecretRequest, Resource: "v1/secrets",
		Namespace: ns, Name: name, Outcome: audit.Success,
		Detail: fmt.Sprintf("channel=mattermost mm_user=%s cluster=%s%s", post.UserID, cluster, viaDetail),
	})
	if _, ok, werr := s.mmWindowValid(ctx, p, acct); werr != nil {
		s.mmReply(ctx, m, post.ChannelID, "", mmUnavailableText)
		return
	} else if ok {
		s.sendMMSecretLink(ctx, m, post.ChannelID, p, acct, req, "")
		return
	}
	if err := s.SetMMPendingRequest(ctx, p.MMUserID, tokHash, req.ID); err != nil {
		s.mmReply(ctx, m, post.ChannelID, "", mmUnavailableText)
		return
	}
	s.mmReply(ctx, m, post.ChannelID, "", "🔐 **Send your k9w authenticator code**\n6 digits (TOTP). It opens a private window for 30 min.\nSecret: `"+req.Namespace+"/"+req.Name+"` · cluster `"+req.Cluster+"`")
}

// sendMMSecretLink sends a one-time k9w link, or, with the cluster's own
// mmSecretsInChat switch on, the values in a post deleted after a minute.
// Telegram's secretsInChat never applies here.
func (s *Service) sendMMSecretLink(ctx context.Context, m messenger, channelID string, p Pairing, acct AccountInfo, req SecretRequest, prefix string) {
	st, err := s.Settings(ctx, req.Cluster)
	if err != nil {
		s.mmReply(ctx, m, channelID, "", prefix+mmUnavailableText)
		return
	}
	if !st.PrivateSecrets {
		s.mmReply(ctx, m, channelID, "", prefix+"ℹ️ **Private Secret viewing is off**\nCluster: `"+req.Cluster+"`\nOpen k9w to view this Secret.")
		return
	}
	ticket := SecretTicket{
		Username:  acct.Username,
		UserID:    acct.ID,
		MMUserID:  p.MMUserID,
		Epoch:     acct.SessionEpoch,
		TOTPHash:  acct.TOTPFingerprint,
		Cluster:   req.Cluster,
		Namespace: req.Namespace,
		Name:      req.Name,
	}
	if st.MMSecretsInChat {
		if mm, ok := m.(*mmMessenger); ok && s.sendMMSecretValues(ctx, mm, channelID, ticket, prefix) {
			return
		}
	}
	if s.secretURL("x") == "" {
		s.mmReply(ctx, m, channelID, "", prefix+"⚠️ **Cannot create one-time link**\nk9w has no public URL configured.\nOpen k9w directly to view this Secret.")
		return
	}
	token, _, err := s.CreateSecretTicket(ctx, ticket)
	if err != nil {
		s.mmReply(ctx, m, channelID, "", prefix+mmUnavailableText)
		return
	}
	link := s.secretURL(token)
	msg := prefix +
		"🔑 **One-time Secret link**\n" +
		"Secret: `" + req.Namespace + "/" + req.Name + "` · cluster `" + req.Cluster + "`\n" +
		"Valid for **60 seconds**, single use. Open the link and press **Show Secret**.\n" +
		"[Open Secret in k9w](" + escapeMDLinkURL(link) + ")"
	s.mmReply(ctx, m, channelID, "", msg)
}

func (s *Service) onMMDirectOTP(ctx context.Context, c *mmClient, m messenger, tokHash string, post mmPost, code string, clusterIDs []string) {
	_ = c.deletePost(ctx, post.ID)
	p, acct, state, _ := s.checkPairedMMAccount(ctx, post.UserID)
	if !s.replyIfMMNotPaired(ctx, tokHash, m, post.ChannelID, post.UserID, state, true) {
		return
	}
	if !acct.TOTPEnabled {
		s.mmReplyWithLink(ctx, m, post.ChannelID, "", mmNoTOTPText, pathProfileSecurity, "Open k9w Security settings")
		return
	}
	locked, wait, err := s.CheckOTPLock(ctx, acct.Username)
	if err != nil {
		s.mmReply(ctx, m, post.ChannelID, "", mmUnavailableText)
		return
	}
	if locked {
		s.o.Audit.Record(audit.Event{
			Time: s.now(), User: acct.Username, Action: audit.TelegramOTP, Resource: "mattermost",
			Outcome: audit.Denied, Detail: fmt.Sprintf("channel=mattermost mm_user=%s reason=locked", post.UserID),
		})
		s.mmReply(ctx, m, post.ChannelID, "", fmt.Sprintf("⏳ **Too many wrong codes**\nTry again in %d min.", waitMinutes(wait)))
		return
	}
	verified, err := s.o.Auth.VerifyTOTP(ctx, acct.Username, code)
	if err != nil {
		switch {
		case errors.Is(err, ErrTOTPNotEnrolled):
			s.mmReplyWithLink(ctx, m, post.ChannelID, "", mmNoTOTPText, pathProfileSecurity, "Open k9w Security settings")
		case errors.Is(err, ErrInvalidOTP):
			nowLocked, lockWait, _ := s.RecordOTPFail(ctx, acct.Username)
			s.o.Audit.Record(audit.Event{
				Time: s.now(), User: acct.Username, Action: audit.TelegramOTP, Resource: "mattermost",
				Outcome: audit.Denied, Detail: fmt.Sprintf("channel=mattermost mm_user=%s reason=wrong_code", post.UserID),
			})
			if nowLocked {
				s.mmReply(ctx, m, post.ChannelID, "", fmt.Sprintf("⏳ **Too many wrong codes**\nTry again in %d min.", waitMinutes(lockWait)))
				return
			}
			s.mmReply(ctx, m, post.ChannelID, "", "⚠️ **Wrong authenticator code**\nThat code is wrong or already used.\nTry the next 6-digit code from your authenticator app.")
		case errors.Is(err, ErrAccountInactive):
			s.o.Audit.Record(audit.Event{
				Time: s.now(), User: acct.Username, Action: audit.TelegramOTP, Resource: "mattermost",
				Outcome: audit.Denied, Detail: fmt.Sprintf("channel=mattermost mm_user=%s reason=inactive", post.UserID),
			})
			s.mmReplyWithLink(ctx, m, post.ChannelID, "", mmAccountInactText, "", "Open k9w")
		default:
			s.o.Audit.Record(audit.Event{
				Time: s.now(), User: acct.Username, Action: audit.TelegramOTP, Resource: "mattermost",
				Outcome: audit.Failure, Detail: fmt.Sprintf("channel=mattermost mm_user=%s", post.UserID),
			})
			s.mmReply(ctx, m, post.ChannelID, "", mmUnavailableText)
		}
		return
	}
	if _, err := s.OpenMMAuthWindow(ctx, AuthWindow{
		Username: verified.Username,
		UserID:   verified.ID,
		MMUserID: post.UserID,
		Epoch:    verified.SessionEpoch,
		TOTPHash: verified.TOTPFingerprint,
	}); err != nil {
		s.mmReply(ctx, m, post.ChannelID, "", mmUnavailableText)
		return
	}
	s.o.Audit.Record(audit.Event{
		Time: s.now(), User: verified.Username, Action: audit.TelegramOTP, Resource: "mattermost",
		Outcome: audit.Success, Detail: fmt.Sprintf("channel=mattermost mm_user=%s", post.UserID),
	})
	if req, hasPending, err := s.TakeMMPendingRequest(ctx, post.UserID, tokHash); err == nil && hasPending &&
		req.MMUserID == post.UserID && req.BotHash == tokHash && req.Cluster != "" && slices.Contains(clusterIDs, req.Cluster) {
		s.sendMMSecretLink(ctx, m, post.ChannelID, p, verified, req, "🔓 **Verified** — private window open for 30 min.\n\n")
		return
	}
	s.mmReply(ctx, m, post.ChannelID, "", "🔓 **Verified**\nPrivate window open for 30 min (fixed, not extended by use).\n\n• Ask a question or request a change\n• View a Secret via one-time link with `secret <namespace>/<name>`\n• Send `lock` to end early")
}

func (s *Service) onMMDirectQuestion(ctx context.Context, m messenger, tokHash string, self mmBotSelf, post mmPost, resolveSender func() string, text string, clusterIDs []string) {
	p, acct, state, _ := s.checkPairedMMAccount(ctx, post.UserID)
	if !s.replyIfMMNotPaired(ctx, tokHash, m, post.ChannelID, post.UserID, state, true) {
		return
	}
	if !acct.TOTPEnabled {
		s.mmReplyWithLink(ctx, m, post.ChannelID, "", mmNoTOTPText, pathProfileSecurity, "Open k9w Security settings")
		return
	}
	if _, ok, err := s.mmWindowValid(ctx, p, acct); err != nil {
		s.mmReply(ctx, m, post.ChannelID, "", mmUnavailableText)
		return
	} else if !ok {
		s.mmReply(ctx, m, post.ChannelID, "", mmPrivateLockedTxt)
		return
	}
	if len(clusterIDs) == 0 {
		s.mmReply(ctx, m, post.ChannelID, "", "ℹ️ **No active cluster**\nNo cluster is active on this bot right now.")
		return
	}
	pc, hasConv, _ := s.GetMMPrivateConv(ctx, post.UserID, tokHash)
	target := clusterIDs[0]
	question := text
	if len(clusterIDs) > 1 {
		if head, tail, ok := strings.Cut(text, " "); ok && strings.TrimSpace(tail) != "" && slices.Contains(clusterIDs, head) {
			target, question = head, strings.TrimSpace(tail)
		} else if hasConv && slices.Contains(clusterIDs, pc.Cluster) {
			target = pc.Cluster
		} else {
			s.mmReply(ctx, m, post.ChannelID, "", fmt.Sprintf("ℹ️ **Name the cluster first**\nClusters: `%s`\nExample: `%s why is api crashing?`", strings.Join(clusterIDs, "`, `"), clusterIDs[0]))
			return
		}
	}
	conv := ""
	if hasConv && pc.Cluster == target {
		conv = pc.Conv
	}
	replyRoot := post.ID
	if post.RootID != "" {
		replyRoot = post.RootID
	}
	s.enqueue(ctx, m, ask{
		channel: ChannelMattermost, cluster: target, chat: post.ChannelID, replyTo: replyRoot,
		conv: conv, text: question, mmUserID: post.UserID, mmUsername: resolveSender(),
		botName: self.name, botHash: tokHash, private: true, username: acct.Username, source: post.question,
	})
}

// ---- Mattermost-compatible help & usage text ----

func formatMMPairSteps(profileURL string) string {
	step1 := "1. Open **Profile > Chat apps** in k9w (`:chat`) and generate a one-time pairing code."
	if profileURL != "" {
		step1 = "1. Open [**Profile > Chat apps** in k9w](" + escapeMDLinkURL(profileURL) + ") (`:chat`) and generate a one-time pairing code."
	}
	return "🔐 **Pair your account with k9w**\n" +
		"This chat account is not paired yet.\n\n" +
		step1 + "\n" +
		"2. Send `pair <code>` here.\n" +
		"3. Return to k9w and confirm the pairing."
}

func formatMMSecretUsage(clusters []string) string {
	if len(clusters) > 1 {
		return "ℹ️ **Usage**\n`secret [cluster] <namespace>/<name>`"
	}
	return "ℹ️ **Usage**\n`secret <namespace>/<name>`"
}

func formatMMLinked(cluster, displayName, botName string) string {
	label := "`" + cluster + "`"
	if displayName != "" && displayName != cluster {
		label = "**" + escapeMDText(displayName, false) + "** (`" + cluster + "`)"
	}
	at := ""
	if botName != "" {
		at = "@" + botName + " "
	}
	return "✅ **Channel linked to k9w**\n" +
		"Cluster: " + label + " · alerts arrive here.\n\n" +
		"💬 **Ask a question**\n" +
		"`" + at + "why does pod api-1 keep restarting?`\n" +
		"Mention the bot or reply to any alert or answer to continue.\n\n" +
		"⌨️ **Commands**\n" +
		"• `" + at + "new` — start a fresh conversation\n" +
		"• `" + at + "help` — show available commands"
}

func formatMMChannelHelp(botName string, linkedClusters []string) string {
	cluster, pick := "", ""
	if n := len(linkedClusters); n > 1 {
		cluster = linkedClusters[n-1] + " "
		pick = "Name the cluster first: `" + strings.Join(linkedClusters, "`, `") + "`.\n"
	}
	at := ""
	if botName != "" {
		at = "@" + botName + " "
	}
	return "🤖 **k9w bot**\n\n" +
		"💬 **Ask a question**\n" +
		"`" + at + cluster + "why does pod api-1 keep restarting?`\n" +
		"`" + at + "ask <alert-id>` (or reply `ask` to an alert to analyse it)\n" +
		pick +
		"Reply to any post with `" + at + "ask …` to ask about it.\n" +
		"Mention the bot or reply to any alert or bot answer to continue the conversation.\n\n" +
		"⌨️ **Channel commands** (mention the bot or reply to a bot post)\n" +
		"• `" + at + "ask <question>` — ask the assistant\n" +
		"• `" + at + "ask <alert-id>` — analyse a recent alert\n" +
		"• `mute [1h|1d|resolved]` — reply to a firing alert to mute it\n" +
		"• `" + at + "new` — start a fresh conversation\n" +
		"• `" + at + "help` — show this message\n\n" +
		"🔐 **Direct message commands**\n" +
		"• `pair <code>` — pair your k9w account\n" +
		"• `secret " + cluster + "<namespace>/<name>` — get a one-time k9w Secret link\n" +
		"• 6-digit TOTP code — unlock a 30-min private window\n" +
		"• `new`, `lock`, `unpair`, `help`\n\n" +
		"*Read-only in this channel · " + escapeMDText(strings.Join(linkedClusters, ", "), false) + "*"
}

func formatMMPrivateHelp(username string, clusters []string, unlocked bool, minsLeft int) string {
	var b strings.Builder
	b.WriteString("🤖 **k9w private chat**\n")
	b.WriteString("👤 Account: `" + username + "`\n")
	if unlocked {
		fmt.Fprintf(&b, "🔓 Unlocked · %d min left\n\n", max(minsLeft, 1))
	} else {
		b.WriteString("🔒 Locked · send your 6-digit authenticator code (30 min window).\n\n")
	}
	cluster := ""
	if n := len(clusters); n > 1 {
		cluster = clusters[n-1] + " "
	}
	b.WriteString("💬 **Ask a question**\n" +
		"`" + cluster + "why does pod api-1 keep restarting?`\n\n" +
		"🛠 **Change something**\n" +
		"`" + cluster + "scale deployment api to 3 replicas`\n" +
		"You get a summary and k9w link to approve it there.\n\n" +
		"🔑 **See a Secret (one-time k9w link)**\n" +
		"`secret " + cluster + "my-namespace/my-secret`\n\n" +
		"⌨️ **Commands**\n" +
		"• `new` — start a new conversation\n" +
		"• `lock` — lock this chat now\n" +
		"• `unpair` — remove the pairing\n" +
		"• `help` — show this message")
	if len(clusters) > 0 {
		b.WriteString("\n\n*Cluster: " + escapeMDText(strings.Join(clusters, ", "), false) + "*")
	}
	return b.String()
}
