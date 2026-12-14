package alerts

import (
	"context"
	"crypto/sha256"
	"slices"
	"time"
)

const (
	questionEditWindow = 15 * time.Minute
	maxRecentQuestions = 500
	editedAnswerMarker = "✏️ Answer to your edited question\n\n"
)

type questionKey struct {
	channel, server, bot, chat, message string
}

// questionSource identifies a revision using the text before command parsing.
type questionSource struct {
	key       questionKey
	author    string
	textHash  [sha256.Size]byte
	createdAt time.Time
	edited    bool
	state     *questionState
	answering bool // set by the answer worker after checking permissions
}

func (q *questionSource) isEdit() bool { return q != nil && q.edited }

type questionState struct {
	createdAt time.Time
	private   bool
	latest    *questionSource
	started   bool
	cancel    context.CancelFunc

	// Only the answer worker reads and writes the IDs, including the progress post.
	answers []string
}

func (m *tgMessage) questionSource(botHash string) *questionSource {
	if m.From == nil || m.From.IsBot || m.From.ID == 0 || m.MessageID == 0 {
		return nil
	}
	q := &questionSource{
		key:      questionKey{channel: ChannelTelegram, bot: botHash, chat: formatTGID(m.Chat.ID), message: formatTGID(m.MessageID)},
		author:   formatTGID(m.From.ID),
		textHash: sha256.Sum256([]byte(m.Text)),
		edited:   m.edited,
	}
	if m.Date > 0 {
		q.createdAt = time.Unix(m.Date, 0)
	}
	return q
}

// editedQuestion checks eligibility before running the normal message parser.
// The original channel type is also needed when a post_edited event omits it.
func (s *Service) editedQuestion(q *questionSource) (private, ok bool) {
	if q == nil {
		return false, false
	}
	s.questionMu.Lock()
	defer s.questionMu.Unlock()
	if state := s.questionForEditLocked(q, s.now()); state != nil {
		return state.private, true
	}
	return false, false
}

func (s *Service) questionForEditLocked(q *questionSource, now time.Time) *questionState {
	state := s.questions[q.key]
	if state == nil || now.Sub(state.createdAt) > questionEditWindow || q.author != state.latest.author || q.textHash == state.latest.textHash {
		return nil
	}
	return state
}

// queueAsk publishes the new revision only after it has passed the usual rate
// limits and obtained a queue slot. A refused edit leaves the old work running.
func (s *Service) queueAsk(q ask) (handled bool) {
	s.questionMu.Lock()
	defer s.questionMu.Unlock()
	src, now := q.source, s.now()
	if src.isEdit() {
		src.state = s.questionForEditLocked(src, now)
		if src.state == nil || src.state.private != q.private {
			return true
		}
	} else if src != nil {
		if known := s.questions[src.key]; known != nil && now.Sub(known.createdAt) <= questionEditWindow {
			return true // An already queued post can be replayed after reconnecting.
		}
		created := src.createdAt
		if created.IsZero() || created.After(now) {
			created = now
		}
		if now.Sub(created) <= questionEditWindow {
			src.state = &questionState{createdAt: created, private: q.private}
		}
	}
	select {
	case s.asks <- q:
	default:
		return false
	}
	if src != nil && src.state != nil {
		state := src.state
		if !src.edited {
			if s.questions == nil {
				s.questions = make(map[questionKey]*questionState)
			}
			s.pruneQuestionsLocked(now)
			s.questions[src.key] = state
		}
		state.latest = src
		if state.cancel != nil {
			state.cancel()
			state.cancel = nil
		}
	}
	return true
}

func (s *Service) pruneQuestionsLocked(now time.Time) {
	var oldest questionKey
	var oldestAt time.Time
	for key, state := range s.questions {
		if now.Sub(state.createdAt) > questionEditWindow {
			delete(s.questions, key)
		} else if oldestAt.IsZero() || state.createdAt.Before(oldestAt) {
			oldest, oldestAt = key, state.createdAt
		}
	}
	if len(s.questions) >= maxRecentQuestions {
		delete(s.questions, oldest)
	}
}

// currentQuestion lets the answer worker skip superseded queue entries and
// suppress any final output from a cancelled assistant call.
func (s *Service) currentQuestion(src *questionSource) bool {
	if src == nil || src.state == nil {
		return true
	}
	s.questionMu.Lock()
	defer s.questionMu.Unlock()
	return src.state.latest == src
}

func (s *Service) startQuestion(src *questionSource, cancel context.CancelFunc) bool {
	if src == nil || src.state == nil {
		return true
	}
	s.questionMu.Lock()
	defer s.questionMu.Unlock()
	if src.state.latest != src {
		return false
	}
	src.state.started = true
	src.state.cancel = cancel
	src.answering = true
	return true
}

func (s *Service) finishQuestion(src *questionSource) {
	if src == nil || src.state == nil {
		return
	}
	s.questionMu.Lock()
	defer s.questionMu.Unlock()
	if src.state.latest == src {
		src.state.cancel = nil
		if !src.state.started && s.questions[src.key] == src.state {
			delete(s.questions, src.key)
		}
	}
}

func (q ask) previousAnswer() string {
	if q.source.isEdit() && q.source.state != nil && len(q.source.state.answers) > 0 {
		return q.source.state.answers[0]
	}
	return ""
}

func (q ask) rememberAnswer(ctx context.Context, m messenger, ids []string) {
	if q.source == nil || q.source.state == nil || len(ids) == 0 {
		return
	}
	old := q.source.state.answers
	q.source.state.answers = ids
	if len(old) == 0 {
		return
	}
	for _, id := range old[1:] {
		if !slices.Contains(ids, id) {
			m.Delete(ctx, q.chat, id)
		}
	}
}
