package app

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/events"
	"github.com/QuanBlue/k9w/internal/stats"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestStatsClockAndReservedNames(t *testing.T) {
	before := time.Now()
	if got := (&statsAPI{}).clock(); got.Before(before) || got.After(time.Now()) {
		t.Fatalf("clock %v", got)
	}
	// The bucket of the other accounts keeps its kind even if an account has that name.
	if got := userKind(stats.Other, map[string]store.User{stats.Other: {}}); got != stats.KindOther {
		t.Fatalf("kind %q", got)
	}
}

// The requests of a cluster admin (no scope is a super-admin's) answer a typed
// error when the accounts or the audit log cannot be read.
func TestClusterAdminStatsWhenSomethingCannotBeRead(t *testing.T) {
	accounts := func(context.Context) ([]store.User, error) { return nil, nil }
	noAccounts := func(context.Context) ([]store.User, error) { return nil, errors.New("away") }
	empty := auditRead(func(audit.Query) ([]audit.Entry, bool, error) { return nil, false, nil })
	broken := auditRead(func(audit.Query) ([]audit.Entry, bool, error) { return nil, false, errors.New("disk") })
	once := func() auditRead {
		n := 0
		return func(audit.Query) ([]audit.Entry, bool, error) {
			if n++; n > 1 {
				return nil, false, errors.New("disk")
			}
			return nil, false, nil
		}
	}
	api := func(read auditRead, acc func(context.Context) ([]store.User, error)) *statsAPI {
		return &statsAPI{read: read, accounts: acc, log: slog.New(slog.DiscardHandler), level: func() string { return events.LevelRefused },
			scopedSearches: make(chan struct{}, 1)}
	}
	type handler = func(http.ResponseWriter, *http.Request, auth.Session) error
	users := func(a *statsAPI) handler { return a.users }
	user := func(a *statsAPI) handler { return a.user }
	list := func(a *statsAPI) handler { return a.listEvents }
	for name, c := range map[string]struct {
		a    *statsAPI
		h    func(*statsAPI) handler
		want *auth.Error
		code string
	}{
		"users: accounts":           {api(empty, noAccounts), users, nil, "unavailable"},
		"users: audit":              {api(broken, accounts), users, errAuditRead, ""},
		"user: accounts":            {api(empty, noAccounts), user, nil, "unavailable"},
		"user: audit":               {api(broken, accounts), user, errAuditRead, ""},
		"user: audit of the month":  {api(once(), accounts), user, errAuditRead, ""},
		"events: audit":             {api(broken, accounts), list, errAuditRead, ""},
		"events: accounts":          {api(empty, noAccounts), list, nil, "unavailable"},
		"user: nothing there to do": {api(empty, accounts), user, errNoStatsUser, ""},
	} {
		r := httptest.NewRequest(http.MethodGet, "/x", nil)
		r.SetPathValue("user", "alice")
		err := c.h(c.a)(httptest.NewRecorder(), r, auth.Session{Username: "pat"})
		var ae *auth.Error
		if !errors.As(err, &ae) || (c.want != nil && ae != c.want) || (c.code != "" && ae.Code != c.code) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestClusterAdminEventsAreBoundedByTheQuery(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	if list, more, err := (&statsAPI{}).scopedEvents(events.Query{}, []string{"prod"}); list != nil || more || err != nil {
		t.Fatalf("without an audit log: %v %v %v", list, more, err)
	}
	line := func(age time.Duration, name string) audit.Entry {
		return audit.Entry{Time: now.Add(-age).Format(time.RFC3339Nano), User: "alice", Action: audit.ObjectDelete.String(), Outcome: audit.Denied.String(), Name: name}
	}
	all := []audit.Entry{line(time.Minute, "newest"), line(time.Hour, "middle"), line(3*time.Hour, "oldest")}
	var asked audit.Query
	a := &statsAPI{now: func() time.Time { return now }, read: func(q audit.Query) ([]audit.Entry, bool, error) {
		asked = q
		return all, false, nil
	}}
	before := now.Add(-time.Minute)
	list, _, err := a.scopedEvents(events.Query{After: now.Add(-2 * time.Hour).UnixMilli(), Before: before.UnixMilli()}, []string{"prod"})
	if err != nil {
		t.Fatal(err)
	}
	if !asked.Before.Equal(before) {
		t.Errorf("asked before %v", asked.Before)
	}
	names := map[string]bool{}
	for _, e := range list {
		names[e.Name] = true
	}
	if !names["middle"] || names["oldest"] || names["newest"] {
		t.Fatalf("%v", names)
	}
}
