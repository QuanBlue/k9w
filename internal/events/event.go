// Package events keeps what k9w refused, and the questions behind it, per
// user: who, when, from where, on which object and why. The audit log has no
// free text and, in a cluster, lives in the memory of one replica; these
// records are central, sealed and bounded (docs/plans/user-statistics.md).
package events

import "time"

// Types of a record.
const (
	TypeAIBlocked       = "ai_blocked"       // the guard refused a message; Reason is its category
	TypeAIPolicy        = "ai_policy"        // policy refused a proposal or a read of the assistant
	TypeAILeak          = "ai_leak"          // an answer was held back
	TypeAIRefused       = "ai_refused"       // the provider reported a refusal
	TypeAIQuestion      = "ai_question"      // an ordinary question; only at LevelAll
	TypeForbidden       = "forbidden"        // a role of k9w's or of the cluster
	TypeProtected       = "protected"        // a protected namespace
	TypeFeatureDenied   = "feature_denied"   // a feature that is off
	TypeRateLimited     = "rate_limited"     // a limit
	TypeFailedLogin     = "failed_login"     // a wrong password
	TypeFailedTOTP      = "failed_2fa"       // a wrong second factor
	TypeLockout         = "lockout"          // a sign-in refused by a limit
	TypeAbnormal        = "abnormal"         // CSRF, origin, session, body; Reason is the kind of internal/stats
	TypeMassDestructive = "mass_destructive" // many deletes in a short time
)

// TypeRefusals in a Query is every type but TypeAIQuestion.
const TypeRefusals = "refusals"

// Channels a request comes from.
const (
	ChannelWeb        = "web"
	ChannelTelegram   = "telegram"
	ChannelMattermost = "mattermost"
)

// Levels of the question log.
const (
	LevelOff     = "off"
	LevelRefused = "refused"
	LevelAll     = "all"
)

// UnknownUser holds the events without a known account. The name typed at a
// failed sign-in is never recorded for one: people type passwords there.
const UnknownUser = "unknown"

// MaxQuestion bounds a stored question, in runes.
const MaxQuestion = 2000

// Event is one record. The store sets ID and Count.
type Event struct {
	ID        string
	Time      time.Time
	User      string // the k9w account, a chat identity, or UnknownUser
	IP        string
	Channel   string
	Sender    string // the chat user's ID, for a message from a chat
	Type      string
	Reason    string
	Cluster   string
	Namespace string
	Resource  string
	Name      string
	Verb      string
	Question  string // redacted and truncated by the store
	Hash      string // matches hash= of the audit line
	Model     string
	TokensIn  int64
	TokensOut int64
	Duration  time.Duration
	Outcome   string
	Count     int // identical refusals within a minute
}

// Sink takes events. Add never blocks and never fails the caller.
type Sink interface {
	Add(Event)
}
