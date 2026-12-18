package amingest

import (
	"context"
	"time"
)

// Status is what the admin console shows of the receiver of one cluster.
// The rates are those of this replica; the counts of alerts are shared.
type Status struct {
	Enabled bool   `json:"enabled"`
	Listen  string `json:"listen,omitempty"`
	Port    int    `json:"port,omitempty"`
	// ReceivedPerMinute counts the alerts accepted in the last minute.
	ReceivedPerMinute int `json:"receivedPerMinute"`
	// DroppedPerMinute counts the alerts dropped in the last minute, by reason.
	DroppedPerMinute map[string]int `json:"droppedPerMinute"`
	// DroppedTotal counts them since this replica started.
	DroppedTotal map[string]int64 `json:"droppedTotal"`
	// Active counts the active external alerts, Resolved those kept after their end.
	Active         int       `json:"active"`
	Resolved       int       `json:"resolved"`
	MaxActive      int       `json:"maxActive"`
	LastReceivedAt time.Time `json:"lastReceivedAt,omitzero"`
	LastError      string    `json:"lastError,omitempty"`
	LastErrorAt    time.Time `json:"lastErrorAt,omitzero"`
	// Tokens are the tokens of the cluster with their last use.
	Tokens []TokenView `json:"tokens"`
}

// Status returns the status of cluster. enabled says whether the listener runs.
func (s *Service) Status(ctx context.Context, cluster string, enabled bool) (Status, error) {
	toks, err := s.Tokens(ctx, cluster)
	if err != nil {
		return Status{}, err
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	st := Status{
		Enabled: enabled, Listen: s.listen, Port: Port(s.listen), MaxActive: s.maxActive,
		DroppedPerMinute: map[string]int{}, DroppedTotal: map[string]int64{}, Tokens: toks,
	}
	if st.Tokens == nil {
		st.Tokens = []TokenView{}
	}
	if c := s.clusters[cluster]; c != nil {
		st.ReceivedPerMinute = c.received.sum(now)
		for k, r := range c.dropped {
			if n := r.sum(now); n > 0 {
				st.DroppedPerMinute[k] = n
			}
		}
		for k, v := range c.droppedTotal {
			st.DroppedTotal[k] = v
		}
		for _, e := range c.view {
			if e.resolved(now) {
				st.Resolved++
			} else {
				st.Active++
			}
		}
		st.LastReceivedAt, st.LastError, st.LastErrorAt = c.lastReceived, c.lastErr, c.lastErrAt
	}
	return st, nil
}
