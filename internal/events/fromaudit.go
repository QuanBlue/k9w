package events

import (
	"strings"

	"github.com/QuanBlue/k9w/internal/audit"
)

// Audited is an auditor that passes every event to next and hands the refusals
// among them to sink (nil: next as it is). What the assistant refused and what
// a role refused over HTTP is recorded where it happens, with more detail than
// the audit line has, and so is left out here: one refusal, one record.
func Audited(next audit.Auditor, sink Sink) audit.Auditor {
	if sink == nil {
		return next
	}
	return audited{next, sink}
}

type audited struct {
	next audit.Auditor
	sink Sink
}

func (a audited) Record(e audit.Event) {
	a.next.Record(e)
	if ev, ok := fromAudit(e); ok {
		a.sink.Add(ev)
	}
}

// fromAudit is the record of an audit event that is a refusal. Sign-in events
// carry nothing typed: the audit log leaves the user of an unknown name empty,
// and the record says UnknownUser.
func fromAudit(e audit.Event) (Event, bool) {
	ev := Event{Time: e.Time, User: e.User, Channel: ChannelWeb, Reason: e.Action.String(), Outcome: e.Outcome.String()}
	object := func() {
		ev.Resource, ev.Namespace, ev.Name, ev.Verb = e.Resource, e.Namespace, e.Name, e.Verb
		ev.Cluster = e.Cluster
		if ev.Cluster == "" {
			ev.Cluster = detail(e.Detail, "cluster")
		}
	}
	switch e.Action {
	case audit.Login, audit.PasswordChange:
		ev.Type = TypeFailedLogin
		if e.Outcome != audit.Failure {
			return Event{}, false
		}
	case audit.TOTPVerify, audit.RecoveryCode, audit.StepUp, audit.TOTPEnroll, audit.WebAuthnLogin:
		ev.Type = TypeFailedTOTP
		if e.Outcome != audit.Failure {
			return Event{}, false
		}
	case audit.Lockout, audit.LoginCap:
		ev.Type = TypeLockout
	case audit.LoginRefused:
		// A line that counts many has no user and no address; "busy" is the
		// server's own limit.
		if detail(e.Detail, "suppressed") != "" || detail(e.Detail, "reason") == "busy" {
			return Event{}, false
		}
		ev.Type = TypeLockout
	case audit.TelegramOTP: // a code sent to the bot
		switch detail(e.Detail, "reason") {
		case "wrong_code":
			ev.Type = TypeFailedTOTP
		case "locked":
			ev.Type = TypeLockout
		default:
			return Event{}, false
		}
	case audit.ProtectedNamespaceDenied:
		ev.Type = TypeProtected
		object()
	case audit.FeatureDenied:
		if e.Resource == "users" {
			return Event{}, false // the answer is admin_required, recorded as forbidden
		}
		ev.Type = TypeFeatureDenied
		object()
		if e.Verb != "" {
			ev.Resource = strings.TrimSuffix(ev.Resource, "/"+e.Verb)
		}
	case audit.SuspectedAttack:
		// The other signals sum up refusals that have their own records.
		if detail(e.Detail, "signal") != "mass_destructive" {
			return Event{}, false
		}
		ev.Type, ev.Reason = TypeMassDestructive, "threshold"
		ev.Cluster = detail(e.Detail, "cluster")
	default:
		return Event{}, false
	}
	if e.SourceIP.IsValid() {
		ev.IP = e.SourceIP.String()
	}
	if ev.User == "" {
		ev.User = UnknownUser
	}
	if id := detail(e.Detail, "tg_user"); id != "" {
		ev.Channel, ev.Sender = ChannelTelegram, id
	} else if id := detail(e.Detail, "mm_user"); id != "" {
		ev.Channel, ev.Sender = ChannelMattermost, id
	}
	return ev, true
}

// detail is the value of key in the "key=value" words of an audit detail.
func detail(s, key string) string {
	for _, f := range strings.Fields(s) {
		if v, ok := strings.CutPrefix(f, key+"="); ok {
			return v
		}
	}
	return ""
}
