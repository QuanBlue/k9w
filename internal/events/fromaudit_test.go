package events

import (
	"net/netip"
	"testing"

	"github.com/QuanBlue/k9w/internal/audit"
)

type rec struct{ evs []Event }

func (r *rec) Add(e Event) { r.evs = append(r.evs, e) }

func TestAuditedRefusals(t *testing.T) {
	ip := netip.MustParseAddr("192.0.2.7")
	for name, tc := range map[string]struct {
		in   audit.Event
		want Event // Type "" when nothing is recorded
	}{
		"a wrong password": {audit.Event{User: "alice", Action: audit.Login, Outcome: audit.Failure},
			Event{User: "alice", Type: TypeFailedLogin, Reason: "login", Outcome: "failure"}},
		"a name nobody has": {audit.Event{Action: audit.Login, Outcome: audit.Failure},
			Event{User: UnknownUser, Type: TypeFailedLogin, Reason: "login", Outcome: "failure"}},
		"a sign-in":         {audit.Event{User: "alice", Action: audit.Login, Outcome: audit.Success}, Event{}},
		"a wrong code":      {audit.Event{User: "alice", Action: audit.TOTPVerify, Outcome: audit.Failure}, Event{User: "alice", Type: TypeFailedTOTP, Reason: "totp_verify", Outcome: "failure"}},
		"a lockout":         {audit.Event{User: "alice", Action: audit.Lockout, Outcome: audit.Denied, Detail: "scope=name wait=30s"}, Event{User: "alice", Type: TypeLockout, Reason: "lockout", Outcome: "denied"}},
		"a refused sign-in": {audit.Event{Action: audit.LoginRefused, Outcome: audit.Denied, Detail: "action=login reason=wait"}, Event{User: UnknownUser, Type: TypeLockout, Reason: "login_refused", Outcome: "denied"}},
		"a busy server":     {audit.Event{Action: audit.LoginRefused, Outcome: audit.Denied, Detail: "action=login reason=busy"}, Event{}},
		"a line for many":   {audit.Event{Action: audit.LoginRefused, Outcome: audit.Denied, Detail: "suppressed=12"}, Event{}},
		"a wrong code in chat": {audit.Event{User: "alice", Action: audit.TelegramOTP, Outcome: audit.Denied, Detail: "tg_user=7 reason=wrong_code"},
			Event{User: "alice", Channel: ChannelTelegram, Sender: "7", Type: TypeFailedTOTP, Reason: "telegram_otp", Outcome: "denied"}},
		"a locked code in the other chat": {audit.Event{User: "alice", Action: audit.TelegramOTP, Outcome: audit.Denied, Detail: "channel=mattermost mm_user=u1 reason=locked"},
			Event{User: "alice", Channel: ChannelMattermost, Sender: "u1", Type: TypeLockout, Reason: "telegram_otp", Outcome: "denied"}},
		"a protected namespace": {audit.Event{User: "bob", Action: audit.ProtectedNamespaceDenied, Outcome: audit.Denied, Resource: "v1/pods", Namespace: "vault", Name: "db", Verb: "delete", Cluster: "prod"},
			Event{User: "bob", Type: TypeProtected, Reason: "protected_namespace_denied", Outcome: "denied", Resource: "v1/pods", Namespace: "vault", Name: "db", Verb: "delete", Cluster: "prod"}},
		"a feature that is off": {audit.Event{User: "bob", Action: audit.FeatureDenied, Outcome: audit.Denied, Resource: "v1/secrets/reveal", Namespace: "a", Name: "db", Verb: "reveal", Detail: "cluster=prod"},
			Event{User: "bob", Type: TypeFeatureDenied, Reason: "feature_denied", Outcome: "denied", Resource: "v1/secrets", Namespace: "a", Name: "db", Verb: "reveal", Cluster: "prod"}},
		"an admin route":         {audit.Event{User: "bob", Action: audit.FeatureDenied, Outcome: audit.Denied, Resource: "users", Name: "x"}, Event{}},
		"many deletes":           {audit.Event{User: "bob", Action: audit.SuspectedAttack, Outcome: audit.Denied, Detail: "signal=mass_destructive count=20 window=5m cluster=prod"}, Event{User: "bob", Type: TypeMassDestructive, Reason: "threshold", Outcome: "denied", Cluster: "prod"}},
		"another signal":         {audit.Event{User: "bob", Action: audit.SuspectedAttack, Outcome: audit.Denied, Detail: "signal=user_overreach count=20 window=5m"}, Event{}},
		"the assistant's guard":  {audit.Event{User: "bob", Action: audit.AIBlocked, Outcome: audit.Denied, Detail: "category=abuse hash=00"}, Event{}},
		"the assistant's policy": {audit.Event{User: "bob", Action: audit.AIPolicyRefused, Outcome: audit.Denied}, Event{}},
		"a refused delete":       {audit.Event{User: "bob", Action: audit.ObjectDelete, Outcome: audit.Denied}, Event{}},
	} {
		var next audit.Recorder
		r := &rec{}
		tc.in.SourceIP = ip
		Audited(&next, r).Record(tc.in)
		if len(next.Events()) != 1 {
			t.Errorf("%s: the audit log did not get it", name)
		}
		if tc.want.Type == "" {
			if len(r.evs) != 0 {
				t.Errorf("%s: %+v", name, r.evs)
			}
			continue
		}
		tc.want.IP = ip.String()
		if tc.want.Channel == "" {
			tc.want.Channel = ChannelWeb
		}
		if len(r.evs) != 1 || r.evs[0] != tc.want {
			t.Errorf("%s:\n got %+v\nwant %+v", name, r.evs, tc.want)
		}
	}
	var next audit.Recorder
	Audited(&next, nil).Record(audit.Event{Action: audit.Login, Outcome: audit.Failure})
	if len(next.Events()) != 1 {
		t.Error("nil sink")
	}
}

func TestSuccessesAreNotRecorded(t *testing.T) {
	for _, e := range []audit.Event{
		{Action: audit.TOTPVerify, Outcome: audit.Success},
		{Action: audit.TelegramOTP},
	} {
		if ev, ok := fromAudit(e); ok {
			t.Errorf("%v: %+v", e.Action, ev)
		}
	}
}
