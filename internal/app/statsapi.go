package app

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/events"
	"github.com/QuanBlue/k9w/internal/stats"
	"github.com/QuanBlue/k9w/internal/store"
)

// suspectedAttack is the audit line of a crossed security threshold.
func suspectedAttack(a stats.Alert) audit.Event {
	detail := fmt.Sprintf("signal=%s count=%d window=%dm", a.Signal, a.Count, int(a.Window/time.Minute))
	if a.Cluster != "" {
		detail += " cluster=" + a.Cluster
	}
	ev := audit.Event{User: a.User, Action: audit.SuspectedAttack, Resource: "security", Outcome: audit.Denied, Detail: detail}
	if ip, err := netip.ParseAddr(a.IP); err == nil {
		ev.SourceIP = ip
	}
	return ev
}

// statsAPI serves GET /api/admin/stats?range=24h|7d|30d (admin only, read
// only): the series, totals and top lists of the Statistics section.
type statsAPI struct {
	// read reads the audit log: the statistics of a cluster admin are counted
	// from its clusters' events. Nil: a cluster admin has none.
	read     auditRead
	now      func() time.Time
	c        *stats.Collector
	prices   stats.PriceFunc // nil without the assistant
	sessions func() int
	ai       bool

	// The statistics per user and the event log (userstatsapi.go).
	events *events.Log
	// level is the level of the question log.
	level    func() string
	accounts func(context.Context) ([]store.User, error)
	// role is the highest role of an account.
	role  func(store.User) string
	audit audit.Auditor
	svc   *auth.Service
	log   *slog.Logger
	// searches bounds the searches at a time, reads the audit lines of reads.
	searches, scopedSearches chan struct{}
	reads                    readAudits
}

func (a *statsAPI) mount(mux *http.ServeMux, svc *auth.Service) {
	mux.Handle("GET /api/admin/stats", svc.Scoped(false, a.get))
	a.mountUsers(mux, svc)
}

func (a *statsAPI) get(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	rng, loc, err := statsRange(r)
	if err != nil {
		return err
	}
	if sc := auth.ScopeOf(r); !sc.Super {
		return a.scoped(w, rng, loc, sc.Clusters)
	}
	n := 0
	if a.sessions != nil {
		n = a.sessions()
	}
	res, _ := a.c.SnapshotIn(r.Context(), rng, loc, a.prices, n)
	writeAuditJSON(w, struct {
		stats.Result
		AI bool `json:"ai"`
	}{res, a.ai})
	return nil
}

// statsRange reads range (7d when absent) and tz. The days of the series are
// the reader's: tz is the timezone the page shows times in (an IANA name), UTC
// when absent.
func statsRange(r *http.Request) (string, *time.Location, error) {
	rng := r.URL.Query().Get("range")
	if rng == "" {
		rng = "7d"
	}
	if !stats.ParseRange(rng) {
		return "", nil, &auth.Error{Status: http.StatusBadRequest, Code: "bad_request", Message: "range must be 24h, 7d or 30d"}
	}
	loc, err := stats.ParseLocation(r.URL.Query().Get("tz"))
	if err != nil {
		return "", nil, &auth.Error{Status: http.StatusBadRequest, Code: "bad_request", Message: err.Error()}
	}
	return rng, loc, nil
}

// scoped answers the statistics of a k9w cluster admin: counted from the audit
// events of its clusters (stats.FromEntries), without the assistant.
func (a *statsAPI) scoped(w http.ResponseWriter, rng string, loc *time.Location, clusters []string) error {
	now := time.Now()
	if a.now != nil {
		now = a.now()
	}
	var entries []audit.Entry
	if a.read != nil {
		var err error
		if entries, err = scopedEntries(a.read, clusters, stats.RangeStartIn(rng, now, loc)); err != nil {
			return &auth.Error{Status: http.StatusInternalServerError, Code: "audit_unavailable", Message: "cannot read the audit log"}
		}
	}
	res, err := stats.FromEntriesIn(entries, rng, now, loc)
	if err != nil {
		return &auth.Error{Status: http.StatusBadRequest, Code: "bad_request", Message: err.Error()}
	}
	writeAuditJSON(w, struct {
		stats.Result
		AI       bool     `json:"ai"`
		Clusters []string `json:"clusters"`
	}{res, false, clusters})
	return nil
}
