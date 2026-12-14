package alerts

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Secret values in a Mattermost-compatible direct message (mmSecretsInChat,
// off by default): like Telegram's secretsInChat, but the owner of the bot
// account can still read the deleted post in the server's message log, so it
// is a switch of its own. The post is noted in the sealed private record, so a
// restart or another leader deletes it.

// maxMMShownChars keeps the post well below the smallest post size (4000).
const maxMMShownChars = 3500

// formatMMSecret is the post; ok is false when the values do not fit in one
// post or cannot be shown safely in a code block.
func formatMMSecret(t SecretTicket, data map[string][]byte, keep time.Duration) (md string, ok bool) {
	var b strings.Builder
	fmt.Fprintf(&b, "🔑 **Secret** `%s` · cluster `%s`\n🗑 This message is deleted in %d seconds.\n",
		t.Namespace+"/"+t.Name, t.Cluster, int(keep.Seconds()))
	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if len(keys) == 0 {
		b.WriteString("\nIt has no values.")
	}
	for _, k := range keys {
		v := data[k]
		switch {
		case len(v) == 0:
			fmt.Fprintf(&b, "\n**%s**: (empty)\n", k)
		case !printable(v):
			fmt.Fprintf(&b, "\n**%s**: binary, %d bytes; open k9w to read it\n", k, len(v))
		case strings.Contains(string(v), "```"):
			return "", false
		default:
			fmt.Fprintf(&b, "\n**%s**\n```\n%s\n```\n", k, strings.TrimRight(string(v), "\n"))
		}
		if utf8.RuneCountInString(b.String()) > maxMMShownChars {
			return "", false
		}
	}
	return b.String(), true
}

// sendMMSecretValues shows the Secret in the direct message. done is false
// when a link has to be sent instead.
func (s *Service) sendMMSecretValues(ctx context.Context, m *mmMessenger, channelID string, t SecretTicket, prefix string) (done bool) {
	f := s.reveal.Load()
	if f == nil || *f == nil {
		return false
	}
	data, err := (*f)(ctx, t)
	if err != nil {
		var rr *RevealRefused
		if errors.As(err, &rr) {
			s.mmReply(ctx, m, channelID, "", prefix+"⚠️ **Could not show Secret**\n"+rr.Reason)
			return true
		}
		s.log.Warn("alerts: cannot read a Secret for a direct message", "cluster", t.Cluster, "err", err)
		s.mmReply(ctx, m, channelID, "", prefix+mmUnavailableText)
		return true
	}
	keep := s.shownFor()
	md, ok := formatMMSecret(t, data, keep)
	if !ok {
		return false
	}
	if prefix != "" {
		s.mmReply(ctx, m, channelID, "", strings.TrimSpace(prefix))
	}
	post, err := m.c.createPost(ctx, channelID, md, "", nil)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("alerts: cannot send Secret values to a direct message", "cluster", t.Cluster, "err", err)
			s.mmReply(ctx, m, channelID, "", deliveryFailedNoteForErr(m, err))
		}
		return true
	}
	sm := shownMessage{Bot: tokenHash(m.c.token), MMPost: post.ID, DeleteAt: s.now().UTC().Add(keep)}
	if err := s.mutatePrivate(ctx, func(st *privateState, _ time.Time) error {
		if len(st.Shown) >= maxShown {
			return ErrPrivateFull
		}
		st.Shown = append(st.Shown, sm)
		return nil
	}); err != nil {
		s.log.Warn("alerts: cannot note a post to delete; deleting it now", "err", err)
		s.deleteMMShown(ctx, m.c, sm)
		s.mmReply(ctx, m, channelID, "", mmUnavailableText)
		return true
	}
	s.deleteMMShownLater(ctx, m.c, sm)
	return true
}

// resumeMMShown takes over the posts a previous leader or process left.
func (s *Service) resumeMMShown(ctx context.Context, c *mmClient, tokHash string) {
	if !s.privateAvailable() {
		return
	}
	st, err := s.readPrivate(ctx)
	if err != nil {
		s.log.Warn("alerts: cannot read the messages to delete", "err", err)
		return
	}
	for _, m := range st.Shown {
		if m.Bot == tokHash && m.MMPost != "" {
			s.deleteMMShownLater(ctx, c, m)
		}
	}
}

func (s *Service) deleteMMShownLater(ctx context.Context, c *mmClient, m shownMessage) {
	wait := min(max(m.DeleteAt.Sub(s.now()), 0), s.shownFor())
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		s.deleteMMShown(ctx, c, m)
	}()
}

// deleteMMShown deletes the post, trying again while the server cannot be
// reached, and forgets it. When ctx ends first, the next leader goes on.
func (s *Service) deleteMMShown(ctx context.Context, c *mmClient, m shownMessage) {
	for wait := time.Second; ; wait = min(wait*2, time.Minute) {
		err := c.deletePost(ctx, m.MMPost)
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return
		}
		var me *mmError
		if errors.As(err, &me) && (me.Status == http.StatusNotFound || me.Status == http.StatusForbidden || me.Status == http.StatusBadRequest) {
			if me.Status != http.StatusNotFound {
				s.log.Warn("alerts: chat server refused to delete a post with Secret values", "err", err)
			}
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
	if err := s.mutatePrivate(ctx, func(st *privateState, _ time.Time) error {
		n := len(st.Shown)
		st.Shown = slices.DeleteFunc(st.Shown, func(x shownMessage) bool {
			return x.Bot == m.Bot && x.MMPost == m.MMPost && x.MMPost != ""
		})
		if len(st.Shown) == n {
			return errKeep
		}
		return nil
	}); err != nil && ctx.Err() == nil {
		s.log.Warn("alerts: cannot forget a deleted post", "err", err)
	}
}
