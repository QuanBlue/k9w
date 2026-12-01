package app

import (
	"net/http"

	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/stats"
)

// statsAPI serves GET /api/admin/stats?range=24h|7d|30d (admin only, read
// only): the series, totals and top lists of the Statistics section.
type statsAPI struct {
	c        *stats.Collector
	prices   stats.PriceFunc // nil without the assistant
	sessions func() int
	ai       bool
}

func (a *statsAPI) mount(mux *http.ServeMux, svc *auth.Service) {
	mux.Handle("GET /api/admin/stats", svc.AdminOnly(false, a.get))
}

func (a *statsAPI) get(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	rng := r.URL.Query().Get("range")
	if rng == "" {
		rng = "7d"
	}
	if !stats.ParseRange(rng) {
		return &auth.Error{Status: http.StatusBadRequest, Code: "bad_request", Message: "range must be 24h, 7d or 30d"}
	}
	n := 0
	if a.sessions != nil {
		n = a.sessions()
	}
	res, err := a.c.Snapshot(r.Context(), rng, a.prices, n)
	if err != nil {
		return &auth.Error{Status: http.StatusBadRequest, Code: "bad_request", Message: err.Error()}
	}
	writeAuditJSON(w, struct {
		stats.Result
		AI bool `json:"ai"`
	}{res, a.ai})
	return nil
}
