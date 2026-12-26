package server

import (
	"context"
	"encoding/json"
	"net/netip"
	"slices"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/secscan"
)

type securityAssistant struct {
	s  *Server
	ai *ai.Service
}

func (a securityAssistant) Turn(ctx context.Context, id kube.Identity, ip netip.Addr, msg json.RawMessage, emit func(ai.Event) bool) {
	a.ai.TurnWithFinding(ctx, id, ip, msg, func(ctx context.Context, id kube.Identity, finding string) (json.RawMessage, string) {
		return a.s.securityFinding(ctx, id, ip, finding)
	}, emit)
}

func (s *Server) securityFinding(ctx context.Context, id kube.Identity, ip netip.Addr, finding string) (json.RawMessage, string) {
	cluster := securityClusterID(id.Cluster)
	ev := audit.Event{User: id.Username, Account: id.Username, SourceIP: ip, Action: audit.SecurityRead,
		Resource: "security", Name: cluster, Cluster: cluster, Outcome: audit.Denied, Detail: clusterDetail("via=ai findings=0", cluster)}
	defer func() { s.record(ev) }()

	if !s.canReadSecurity(id, cluster) {
		return nil, "forbidden"
	}
	res, err := s.clusters.Resolve(id)
	if err != nil || !id.Dev && !kube.IsSuperAdmin(id.AccountGroups()) && !res.Grant.ClusterAdmin {
		return nil, "forbidden"
	}
	if !s.securityCheckOnFor(ctx, cluster, true) {
		return nil, "feature_disabled"
	}
	v, err := s.visibleSecurityReport(ctx, res.Identity)
	if err != nil {
		ev.Outcome = audit.Failure
		return nil, "unavailable"
	}
	i := slices.IndexFunc(v.Findings, func(f secscan.Finding) bool { return f.ID == finding })
	if i < 0 {
		return nil, "not_found"
	}
	raw, err := json.Marshal(securityFindingData(v.Findings[i], v.Advice))
	if err != nil {
		ev.Outcome = audit.Failure
		return nil, "unavailable"
	}
	ev.Outcome = audit.Success
	ev.Detail = clusterDetail("via=ai findings=1", cluster)
	return raw, ""
}

type securityAIData struct {
	Finding secscan.Finding `json:"finding"`
	Advice  *secscan.Advice `json:"advice,omitempty"`
}

func securityFindingData(f secscan.Finding, rules map[string]secscan.Advice) securityAIData {
	f.Accepted = nil
	var advice *secscan.Advice
	if a, ok := rules[f.Rule]; ok {
		advice = &a
	}
	return securityAIData{Finding: f, Advice: advice}
}
