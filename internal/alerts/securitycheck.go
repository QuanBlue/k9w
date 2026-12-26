package alerts

import (
	"context"
	"encoding/json"
	"fmt"
)

// helmSecurityFinding is the deployment's rule override, when present.
func (s *Service) helmSecurityFinding(cluster string) (Rule, bool) {
	if s.o.ConfigFile == "" {
		return Rule{}, false
	}
	raw, err := readAlertsConfigBytes(s.o.ConfigFile)
	if err != nil {
		return Rule{}, false
	}
	var doc struct {
		Alertmanager struct {
			Clusters map[string]struct {
				Rules map[string]Rule `json:"rules"`
			} `json:"clusters"`
		} `json:"alertmanager"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return Rule{}, false
	}
	r, ok := doc.Alertmanager.Clusters[cluster].Rules[KindSecurityFinding]
	return r, ok
}

func (s *Service) securityFindingsOn(cluster string) bool {
	return s.o.SecurityCheckOn != nil && s.o.SecurityCheckOn(cluster)
}

// NotifySecuritySummary sends the initial check's count after applying the
// rule's namespace filters and the chat protection rules.
func (s *Service) NotifySecuritySummary(ctx context.Context, cluster string, findings []Event) {
	if !s.securityFindingsOn(cluster) {
		return
	}
	st, err := s.Settings(ctx, cluster)
	if err != nil {
		return
	}
	rule := st.Rules[KindSecurityFinding]
	if !rule.Enabled {
		return
	}
	var count int
	for _, e := range findings {
		if rule.matches(e.Namespace) && (e.Namespace == "" || s.o.Hidden == nil || !s.o.Hidden(cluster, e.Namespace, e.Name)) {
			count++
		}
	}
	if count > 0 {
		s.Notify(cluster, Event{Kind: KindSecurityFinding, Name: "Initial security check", Detail: fmt.Sprintf("%d critical findings", count)})
	}
}
