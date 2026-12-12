package stats

import (
	"fmt"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
)

// UserPoint is one step (hour or day) of a signed-in user's own activity statistics.
type UserPoint struct {
	T             int64 `json:"t"`
	LoginsOK      int   `json:"loginsOk"`
	LoginsFailed  int   `json:"loginsFailed"`
	Writes        int   `json:"writes"`
	SecretReveals int   `json:"secretReveals"`
	Execs         int   `json:"execs"`
	PortForwards  int   `json:"portForwards"`
	AIQuestions   int   `json:"aiQuestions"`
}

// UserTotals are the caller's own counts across the selected range.
type UserTotals struct {
	LoginsOK      int `json:"loginsOk"`
	LoginsFailed  int `json:"loginsFailed"`
	Writes        int `json:"writes"`
	SecretReveals int `json:"secretReveals"`
	Execs         int `json:"execs"`
	PortForwards  int `json:"portForwards"`
	AIQuestions   int `json:"aiQuestions"`
	Refused       int `json:"refused"`
}

// UserResult is what GET /api/auth/stats returns for the signed-in account.
type UserResult struct {
	Range     string      `json:"range"`
	Step      string      `json:"step"` // "hour" or "day"
	From      int64       `json:"from"`
	To        int64       `json:"to"`
	Now       int64       `json:"now"`
	Points    []UserPoint `json:"points"`
	Totals    UserTotals  `json:"totals"`
	Writes    []Count     `json:"writes"`
	Source    string      `json:"source,omitempty"`
	Since     string      `json:"since,omitempty"`
	Truncated bool        `json:"truncated,omitempty"`
}

// userWriteActions are audited workload and cluster mutations counted under Writes.
var userWriteActions = map[string]bool{
	audit.ObjectApply.String():     true,
	audit.ObjectDelete.String():    true,
	audit.ObjectScale.String():     true,
	audit.ObjectRestart.String():   true,
	audit.ObjectRestore.String():   true,
	audit.NodeCordon.String():      true,
	audit.NodeUncordon.String():    true,
	audit.NodeDrain.String():       true,
	audit.RolloutUndo.String():     true,
	audit.SetImage.String():        true,
	audit.ObjectResources.String(): true,
	audit.CronJobTrigger.String():  true,
	audit.CronJobSuspend.String():  true,
	audit.CronJobResume.String():   true,
	audit.HelmRollback.String():    true,
	audit.HelmUninstall.String():   true,
}

// FromUserEntries aggregates audit entries performed by user for range rng
// ending at now. Entries by any other user, outside the range, or with invalid
// timestamps are ignored.
func FromUserEntries(entries []audit.Entry, user, rng string, now time.Time) (UserResult, error) {
	spec, ok := ranges[rng]
	if !ok {
		return UserResult{}, fmt.Errorf("range: want 24h, 7d or 30d")
	}
	stepSec := int64(spec.step / time.Second)
	end := now.UTC().Truncate(spec.step).Unix()
	first := end - int64(spec.n-1)*stepSec

	pts := make([]UserPoint, spec.n)
	for i := range pts {
		pts[i].T = first + int64(i)*stepSec
	}
	res := UserResult{
		Range:  rng,
		Step:   spec.name,
		From:   first,
		To:     end + stepSec,
		Now:    now.Unix(),
		Points: pts,
		Writes: []Count{},
	}
	if user == "" {
		return res, nil
	}
	writeKinds := map[string]int{}
	for _, e := range entries {
		if e.User != user {
			continue
		}
		t, err := time.Parse(time.RFC3339Nano, e.Time)
		if err != nil || t.After(now) {
			continue
		}
		ts := t.UTC().Unix()
		pt := ts - ((ts%stepSec)+stepSec)%stepSec
		if pt < first || pt > end {
			continue
		}
		p := &res.Points[(pt-first)/stepSec]
		switch e.Action {
		case audit.Login.String():
			if e.Outcome == audit.Success.String() {
				p.LoginsOK++
				res.Totals.LoginsOK++
			} else {
				p.LoginsFailed++
				res.Totals.LoginsFailed++
			}
		case audit.TOTPVerify.String(), audit.WebAuthnLogin.String(), audit.RecoveryCode.String():
			if e.Outcome != audit.Success.String() {
				p.LoginsFailed++
				res.Totals.LoginsFailed++
			}
		default:
			if e.Outcome == audit.Denied.String() {
				res.Totals.Refused++
				continue
			}
			switch {
			case userWriteActions[e.Action]:
				// Node drain logs a "start ..." line with outcome=unknown before completion; skip it so one drain counts once.
				if e.Action == audit.NodeDrain.String() && e.Outcome == audit.Unknown.String() && strings.HasPrefix(e.Detail, "start ") {
					continue
				}
				p.Writes++
				res.Totals.Writes++
				writeKinds[e.Action]++
			case e.Action == audit.SecretReveal.String():
				p.SecretReveals++
				res.Totals.SecretReveals++
			case e.Action == audit.ExecStart.String(), e.Action == audit.DebugStart.String():
				p.Execs++
				res.Totals.Execs++
			case e.Action == audit.PortForward.String():
				if !strings.HasPrefix(e.Detail, "op=stop") {
					p.PortForwards++
					res.Totals.PortForwards++
				}
			case e.Action == audit.AITurn.String():
				p.AIQuestions++
				res.Totals.AIQuestions++
			}
		}
	}
	if len(writeKinds) > 0 {
		res.Writes = counts(writeKinds, len(writeKinds))
	}
	return res, nil
}
