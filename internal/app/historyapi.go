package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/history"
)

// historyAPI serves /api/admin/history: the switch "Record Secret history", for
// k9w:super-admin. A change needs the two-factor step-up, applies at once
// without a restart and is audited as a settings change. It is kept in k9w's
// own state, so it can be changed in a cluster too.
type historyAPI struct {
	rec   func() *history.Recorder
	svc   *auth.Service
	audit audit.Auditor
	now   func() time.Time
	log   *slog.Logger
}

// secretsForbidden says why nothing is recorded although the switch is on.
const secretsForbidden = "k9w may not watch Secrets: set history.secrets=true in the chart (gives k9w read access to every Secret)"

// secretsWait bounds how long a change waits for the first answer of the watch.
const secretsWait = 3 * time.Second

type historyAdminView struct {
	// Available is false when the object history is off on this server.
	Available bool `json:"available"`
	Secrets   bool `json:"secrets"`
	// Status is "off", or the state of the watch of the Secrets: "starting",
	// "ok", "forbidden" or "unavailable".
	Status  string `json:"status"`
	Warning string `json:"warning,omitempty"`
}

func (h *historyAPI) mount(adm *http.ServeMux) {
	adm.Handle("GET /api/admin/history", h.svc.AdminOnly(false, h.get))
	adm.Handle("PUT /api/admin/history", h.svc.AdminOnly(true, h.put))
}

var errHistoryStore = &auth.Error{Status: http.StatusServiceUnavailable, Code: "unavailable", Message: "the setting of the object history cannot be read or written right now"}

func (h *historyAPI) view(ctx context.Context, rec *history.Recorder) (historyAdminView, error) {
	if rec == nil {
		return historyAdminView{Status: history.WatchOff}, nil
	}
	st, err := rec.Secrets(ctx)
	if err != nil {
		h.log.Warn("history: cannot read the setting", "err", err)
		return historyAdminView{}, errHistoryStore
	}
	v := historyAdminView{Available: true, Secrets: st.Secrets, Status: st.Status}
	if st.Status == history.WatchForbidden {
		v.Warning = secretsForbidden
	}
	return v, nil
}

func (h *historyAPI) get(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	v, err := h.view(r.Context(), h.rec())
	if err != nil {
		return err
	}
	writeSettingsJSON(w, http.StatusOK, v)
	return nil
}

func (h *historyAPI) put(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	var body struct {
		Secrets *bool `json:"secrets"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || body.Secrets == nil {
		return settingsErr(http.StatusBadRequest, "bad_request", `the body is {"secrets": true or false}`)
	}
	rec := h.rec()
	if rec == nil {
		return settingsErr(http.StatusConflict, "history_off", "object history is off on this server")
	}
	ev := audit.Event{
		Time: h.now(), User: sess.Username, SourceIP: h.svc.ClientIP(r), Action: audit.SettingsChange,
		Resource: "settings", Name: "history-secrets", Outcome: audit.Success, Detail: "history-secrets=" + strconv.FormatBool(*body.Secrets),
	}
	if err := rec.SetSecrets(r.Context(), *body.Secrets, sess.Username); err != nil {
		h.log.Warn("history: cannot store the setting", "err", err)
		ev.Outcome = audit.Failure
		h.audit.Record(ev)
		return errHistoryStore
	}
	h.audit.Record(ev)
	// Say at once when k9w turns out not to have the right.
	for end := time.Now().Add(secretsWait); rec.SecretsStatus() == history.WatchStarting && time.Now().Before(end); {
		select {
		case <-r.Context().Done():
			return nil
		case <-time.After(50 * time.Millisecond):
		}
	}
	return h.get(w, r, sess)
}
