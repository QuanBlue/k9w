package app

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/metricsrc"
)

func TestMetricsSwitchesAnswerAStoreThatCannotBeRead(t *testing.T) {
	e := newClusterEnv(t)
	c := adminClient(t, e)
	down := errors.New("store away")
	setup := func() (*cov6Store, *metricsAPI, *audit.Recorder) {
		st, rec := newCov6Store(), &audit.Recorder{}
		return st, &metricsAPI{
			src: metricsrc.New(metricsrc.Options{Backend: st}), reg: e.app.Clusters, svc: e.app.Auth, audit: rec,
			now: time.Now, log: slog.New(slog.DiscardHandler), deployOn: true, deployTrafficOn: true,
		}, rec
	}
	type handler = func(http.ResponseWriter, *http.Request, auth.Session) error
	for name, tc := range map[string]struct {
		h    func(*metricsAPI) handler
		body string
	}{
		"right-sizing off":         {func(m *metricsAPI) handler { return m.putEnabled }, `{"enabled":false}`},
		"cluster right-sizing off": {func(m *metricsAPI) handler { return m.putClusterRightSizing }, `{"enabled":false}`},
		"traffic read":             {func(m *metricsAPI) handler { return m.getClusterTraffic }, ""},
		"traffic write":            {func(m *metricsAPI) handler { return m.putClusterTraffic }, `{"enabled":false}`},
	} {
		st, m, rec := setup()
		st.set(down, nil)
		r := edgeAdminCall(t, e, c, tc.h(m), "PUT", tc.body, "default")
		if r.status != 503 || r.code() != "unavailable" {
			t.Errorf("%s: %d %s", name, r.status, r.body)
		}
		if n := len(rec.Events()); n != 0 {
			t.Errorf("%s: %d audit lines for a change that never started", name, n)
		}
	}

	// The write of the traffic switch fails: audited as a failure.
	st, m, rec := setup()
	st.set(nil, down)
	expect(t, edgeAdminCall(t, e, c, m.putClusterTraffic, "PUT", `{"source":"obi"}`, "default"), 503, "unavailable")
	if ev := rec.Events(); len(ev) != 1 || ev[0].Action != audit.TrafficMapSwitch || ev[0].Outcome != audit.Failure {
		t.Fatalf("%+v", ev)
	}

	// The write goes through and the read back fails: no view is answered.
	st, m, _ = setup()
	st.afterSave = down
	expect(t, edgeAdminCall(t, e, c, m.putClusterTraffic, "PUT", `{"source":"obi"}`, "default"), 503, "unavailable")
	st.set(nil, nil)
	got, err := m.src.ClusterTrafficMapWithError(context.Background(), "default")
	if err != nil || got.Source != "obi" {
		t.Fatalf("not saved: %+v %v", got, err)
	}
}

func TestTrafficDetectionAnswersOnlyFixedMessages(t *testing.T) {
	leak := errors.New("Get https://user:pw@metrics.internal: refused")
	for _, c := range []struct {
		det  *TrafficDetection
		err  error
		want TrafficDetection
	}{
		{nil, context.Canceled, TrafficDetection{Error: "detection cancelled"}},
		// What was found before the probe failed is kept.
		{&TrafficDetection{OTel: true, Labels: true, Error: leak.Error()}, leak, TrafficDetection{OTel: true, Labels: true, Error: "metrics source could not be reached"}},
		{&TrafficDetection{OBI: true}, context.DeadlineExceeded, TrafficDetection{OBI: true, Error: "metrics source timed out"}},
	} {
		got := sanitizeTrafficDetection(c.det, c.err)
		if got == nil || *got != c.want {
			t.Errorf("%v: %+v", c.err, got)
		}
	}
	if got := sanitizeTrafficDetection(nil, nil); got != nil {
		t.Errorf("nothing detected: %+v", got)
	}
}
