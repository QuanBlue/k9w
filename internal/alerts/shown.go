package alerts

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Secret values in the private chat (ADR 0021, amended): with the cluster's
// secretsInChat switch on, a verified person gets the values in a message that
// k9w deletes after a minute, instead of a one-time link. The message is noted
// in the sealed private record, so that a restart or another leader deletes it.

const (
	defaultShownFor = time.Minute
	// shownKeep: Telegram lets a bot delete its messages for 48 hours.
	shownKeep = 47 * time.Hour
	// maxShownUnits leaves room below Telegram's limit for the rest of the message.
	maxShownUnits = 3500
	maxShown      = 200
)

// RevealRefused is a refusal of k9w's gates, in words for the person.
type RevealRefused struct{ Reason string }

func (e *RevealRefused) Error() string { return "alerts: reveal refused: " + e.Reason }

// RevealFunc reads the Secret t names as the person t is bound to, through
// every check of a redeemed link, and audits it.
type RevealFunc func(ctx context.Context, t SecretTicket) (map[string][]byte, error)

// SetReveal gives the service the reader of Secrets; without one, links are sent.
func (s *Service) SetReveal(f RevealFunc) { s.reveal.Store(&f) }

type shownMessage struct {
	Bot      string    `json:"bot"`
	Chat     int64     `json:"c"`
	Message  int64     `json:"m"`
	DeleteAt time.Time `json:"at"`
	// MMPost is the post of a Mattermost-compatible direct message (Chat and
	// Message are then 0); Bot is that bot's token hash.
	MMPost string `json:"mp,omitempty"`
}

func (s *Service) shownFor() time.Duration {
	if s.o.ShownFor > 0 {
		return s.o.ShownFor
	}
	return defaultShownFor
}

func printable(b []byte) bool {
	return utf8.Valid(b) && !strings.ContainsFunc(string(b), func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'
	})
}

// formatSecret is the message; ok is false when the values do not fit in one.
func formatSecret(t SecretTicket, data map[string][]byte, keep time.Duration) (html string, ok bool) {
	var b strings.Builder
	// The header comes first: it is what a notification shows.
	fmt.Fprintf(&b, "🔑 <b>Secret</b> <code>%s</code>\nCluster: <code>%s</code>\n🗑 This message is deleted in %d seconds.\n",
		escape(t.Namespace+"/"+t.Name), escape(t.Cluster), int(keep.Seconds()))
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
			fmt.Fprintf(&b, "\n<b>%s</b>: (empty)\n", escape(k))
		case !printable(v):
			fmt.Fprintf(&b, "\n<b>%s</b>: binary, %d bytes; open k9w to read it\n", escape(k), len(v))
		default:
			fmt.Fprintf(&b, "\n<b>%s</b>\n<code>%s</code>\n", escape(k), escape(string(v)))
		}
		if units(b.String()) > maxShownUnits {
			return "", false
		}
	}
	return b.String(), true
}

// sendSecretValues shows the Secret in the private chat. done is false when a
// link has to be sent instead (too long for a message, or no reader here).
func (s *Service) sendSecretValues(ctx context.Context, c *client, tokHash string, chatID, replyTo int64, t SecretTicket, prefix string) (done bool) {
	f := s.reveal.Load()
	if f == nil || *f == nil {
		return false
	}
	data, err := (*f)(ctx, t)
	if err != nil {
		var rr *RevealRefused
		if errors.As(err, &rr) {
			s.reply(ctx, c, chatID, replyTo, prefix+"⚠️ <b>Could not show Secret</b>\n"+escape(rr.Reason))
			return true
		}
		s.log.Warn("alerts: cannot read a Secret for a private chat", "cluster", t.Cluster, "err", err)
		s.reply(ctx, c, chatID, replyTo, prefix+privateUnavailableHTML)
		return true
	}
	keep := s.shownFor()
	html, ok := formatSecret(t, data, keep)
	if !ok {
		return false
	}
	if prefix != "" {
		s.reply(ctx, c, chatID, 0, strings.TrimSpace(prefix))
	}
	id, err := c.sendAs(ctx, chatID, html, replyTo, nil, true)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("alerts: cannot send to a private chat", "cluster", t.Cluster, "err", err)
		}
		return true
	}
	m := shownMessage{Bot: tokHash, Chat: chatID, Message: id, DeleteAt: s.now().UTC().Add(keep)}
	if err := s.mutatePrivate(ctx, func(st *privateState, _ time.Time) error {
		if len(st.Shown) >= maxShown {
			return ErrPrivateFull
		}
		st.Shown = append(st.Shown, m)
		return nil
	}); err != nil {
		// Without the note a restart would leave the values in the chat: the
		// message goes now, the person asks again.
		s.log.Warn("alerts: cannot note a message to delete; deleting it now", "err", err)
		s.deleteShown(ctx, c, m)
		s.reply(ctx, c, chatID, replyTo, privateUnavailableHTML)
		return true
	}
	s.deleteShownLater(ctx, c, m)
	return true
}

// resumeShown takes over the messages a previous leader or process left.
func (s *Service) resumeShown(ctx context.Context, c *client, tokHash string) {
	if !s.privateAvailable() {
		return
	}
	st, err := s.readPrivate(ctx)
	if err != nil {
		s.log.Warn("alerts: cannot read the messages to delete", "err", err)
		return
	}
	for _, m := range st.Shown {
		if m.Bot == tokHash && m.MMPost == "" {
			s.deleteShownLater(ctx, c, m)
		}
	}
}

func (s *Service) deleteShownLater(ctx context.Context, c *client, m shownMessage) {
	wait := min(max(m.DeleteAt.Sub(s.now()), 0), s.shownFor())
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		s.deleteShown(ctx, c, m)
	}()
}

// deleteShown deletes the message, trying again while Telegram cannot be
// reached, and forgets it. When ctx ends first, the next leader goes on.
func (s *Service) deleteShown(ctx context.Context, c *client, m shownMessage) {
	for wait := time.Second; ; wait = min(wait*2, time.Minute) {
		err := c.removeMessage(ctx, m.Chat, m.Message)
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return
		}
		var ae *apiError
		if errors.As(err, &ae) && ae.Code == http.StatusBadRequest {
			// The person deleted it already, or Telegram refuses for good.
			if !strings.Contains(ae.Desc, "not found") {
				s.log.Warn("alerts: Telegram refused to delete a message with Secret values", "err", err)
				s.reply(ctx, c, m.Chat, m.Message, "⚠️ <b>Delete this message</b>\nI could not delete it automatically. Please delete it yourself.")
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
			return x.Bot == m.Bot && x.Chat == m.Chat && x.Message == m.Message
		})
		if len(st.Shown) == n {
			return errKeep
		}
		return nil
	}); err != nil && ctx.Err() == nil {
		s.log.Warn("alerts: cannot forget a deleted message", "err", err)
	}
}
