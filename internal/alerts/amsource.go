package alerts

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/prometheus/alertmanager/alert"
)

// The rule "alert source silent" (KindAlertSourceSilent): Prometheus and
// vmalert send their firing alerts again every minute or so, and a Watchdog
// alert always fires, so a cluster that received external alerts in the last
// day and then nothing for the threshold has probably lost its source. The
// leader keeps when the external alerts of a cluster last changed in the
// store (cluster.<id>.amsource of the engine store).

// sourceWindow is how far back a source must have sent to be expected.
const sourceWindow = 24 * time.Hour

// sourceState is the stored last time a cluster received external alerts.
type sourceState struct {
	Last time.Time `json:"last"`
}

// trackSource records the newest update of the external alerts of cluster.
func (s *Service) trackSource(ctx context.Context, cluster string, ext []*alert.Alert) {
	var newest time.Time
	for _, a := range ext {
		if a.UpdatedAt.After(newest) {
			newest = a.UpdatedAt
		}
	}
	if newest.IsZero() {
		return
	}
	err := s.mutateAM(ctx, clusterKey(cluster, keyAMSource), func(old []byte) ([]byte, error) {
		var st sourceState
		_ = json.Unmarshal(old, &st)
		if !newest.After(st.Last.Add(time.Minute)) {
			return nil, errKeep
		}
		st.Last = newest.UTC()
		return json.Marshal(st)
	})
	if err != nil {
		s.log.Warn("alerts: cannot record when external alerts were received", "cluster", cluster, "err", err)
	}
}

// sourceSilent is the finding of the rule for cluster at now, if any.
func (s *Service) sourceSilent(ctx context.Context, cluster string, r Rule, now time.Time) (*Finding, error) {
	raw, err := s.readAM(ctx, clusterKey(cluster, keyAMSource))
	if err != nil {
		return nil, err
	}
	var st sourceState
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &st); err != nil {
			return nil, err
		}
	}
	if st.Last.IsZero() {
		return nil, nil
	}
	quiet := now.Sub(st.Last)
	if quiet >= sourceWindow || quiet < time.Duration(r.Threshold)*time.Minute {
		return nil, nil
	}
	return &Finding{
		Kind: KindAlertSourceSilent, Name: "external alerts",
		Detail: fmt.Sprintf("nothing received for %d minutes (last at %s)", int(quiet.Minutes()), st.Last.UTC().Format("2006-01-02 15:04 UTC")),
	}, nil
}
