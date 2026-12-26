package secscan

import (
	"slices"
	"time"
)

func expire(st *clusterState, now time.Time) {
	st.Resolved = slices.DeleteFunc(st.Resolved, func(r resolved) bool {
		return !r.At.Add(resolvedFor).After(now)
	})
	for i := range st.Resolved {
		clearAcceptance(&st.Resolved[i].Finding, now)
	}
	for i := range st.Report.Findings {
		clearAcceptance(&st.Report.Findings[i], now)
	}
}

func clearAcceptance(f *Finding, now time.Time) {
	if f.Accepted != nil && !f.Accepted.Until.After(now) {
		f.Accepted = nil
	}
}

// merge preserves observations during a coverage gap. A truncated result also
// cannot prove an omitted finding was fixed.
func merge(st *clusterState, result Result, now time.Time) []Finding {
	expire(st, now)
	previous := make(map[string]Finding, len(st.Report.Findings)+len(st.Resolved))
	for _, f := range st.Report.Findings {
		previous[f.ID] = f
	}
	for _, r := range st.Resolved {
		previous[r.Finding.ID] = r.Finding
	}
	found := make(map[string]bool, len(result.Findings))
	active := make([]Finding, 0, len(result.Findings))
	var critical []Finding
	for _, f := range result.Findings {
		if found[f.ID] {
			continue
		}
		found[f.ID] = true
		f.FirstSeen, f.LastSeen, f.Accepted = now, now, nil
		if old, ok := previous[f.ID]; ok {
			f.FirstSeen, f.Accepted = old.FirstSeen, old.Accepted
		} else if f.Severity == Critical {
			critical = append(critical, f)
		}
		active = append(active, f)
	}
	st.Resolved = slices.DeleteFunc(st.Resolved, func(r resolved) bool { return found[r.Finding.ID] })
	for _, old := range st.Report.Findings {
		if found[old.ID] {
			continue
		}
		answered := old.Endpoint != nil && result.Answered[endpointKey(old.Object.Namespace, old.Endpoint.Service, old.Endpoint.Port, old.Endpoint.Path)]
		if result.Truncated > 0 || !answered && slices.ContainsFunc(result.Gaps, func(g Gap) bool { return gapCovers(g, old) }) {
			active = append(active, old)
			continue
		}
		st.Resolved = append(st.Resolved, resolved{Finding: old, At: now})
	}
	slices.SortFunc(active, findingsOrder)
	st.Report.Findings = active
	st.Report.Truncated = result.Truncated
	st.CriticalTruncated = result.Truncated > 0 && !slices.ContainsFunc(result.Findings, func(f Finding) bool {
		return storedSeverityRank(f.Severity) < storedSeverityRank(Critical)
	})

	slices.SortFunc(st.Resolved, func(a, b resolved) int {
		return findingsOrder(a.Finding, b.Finding)
	})
	for len(st.Report.Findings)+len(st.Resolved) > MaxFindings {
		open, done := len(st.Report.Findings), len(st.Resolved)
		if done == 0 || open > 0 && storedSeverityRank(st.Report.Findings[open-1].Severity) < storedSeverityRank(st.Resolved[done-1].Finding.Severity) {
			st.CriticalTruncated = st.CriticalTruncated || st.Report.Findings[open-1].Severity == Critical
			st.Report.Findings = st.Report.Findings[:open-1]
		} else {
			st.CriticalTruncated = st.CriticalTruncated || st.Resolved[done-1].Finding.Severity == Critical
			st.Resolved = st.Resolved[:done-1]
		}
		st.Report.Truncated++
	}
	st.Report.Gaps, st.Report.Checked = result.Gaps, result.Checked
	st.Report.Error = ""
	st.Report.State = "ok"
	st.Report.Finished = &now
	st.Scanned = true
	return critical
}

func gapCovers(g Gap, f Finding) bool {
	if g.Category != "" && g.Category != f.Category {
		// The Pod list comes from endpoint inventory and also supplies image
		// usage and the objects for standalone Pod checks.
		if g.Category != CategoryEndpoint || g.Object == nil || g.Object.Kind != "Pod" || g.Object.Name != "" {
			return false
		}
		return (f.Category == CategoryImage || f.Object.Kind == "Pod") &&
			(g.Object.Namespace == "" || f.Object.Namespace == g.Object.Namespace ||
				f.Image != nil && slices.ContainsFunc(f.Image.UsedBy, func(r ObjectRef) bool { return r.Namespace == g.Object.Namespace }))
	}
	if g.Object == nil {
		return true
	}
	obj := *g.Object
	relevant := func(ref ObjectRef) bool {
		if obj.Kind == "Namespace" {
			return ref.Namespace == obj.Name
		}
		return (obj.Namespace == "" || ref.Namespace == obj.Namespace) &&
			(obj.Kind == "" || ref.Kind == obj.Kind) && (obj.Name == "" || ref.Name == obj.Name) &&
			(obj.Group == "" || ref.Group == "" || ref.Group == obj.Group)
	}
	if relevant(f.Object) || slices.ContainsFunc(f.Rotate, relevant) {
		return true
	}
	if f.Endpoint != nil {
		if relevant(ObjectRef{Kind: "Service", Namespace: f.Object.Namespace, Name: f.Endpoint.Service}) ||
			slices.ContainsFunc(f.Endpoint.Via, relevant) {
			return true
		}
		// Endpoint verification depends on the service-to-workload inventory.
		// A gap on a dependency without a persisted reference (for example an
		// EndpointSlice or gateway ConfigMap) keeps findings in its namespace.
		if obj.Kind == "EndpointSlice" || obj.Kind == "ConfigMap" || obj.Kind == "Pod" {
			return obj.Namespace == "" || obj.Namespace == f.Object.Namespace || slices.ContainsFunc(f.Endpoint.Via, func(r ObjectRef) bool {
				return r.Namespace == obj.Namespace
			})
		}
	}
	sameNamespace := obj.Namespace == "" || obj.Namespace == f.Object.Namespace
	if f.Rule == "no-network-policy" && obj.Kind == "NetworkPolicy" {
		return sameNamespace
	}
	if f.Rule == "strong-account-token" && (obj.Kind == "ServiceAccount" || obj.Kind == "RoleBinding" || obj.Kind == "ClusterRoleBinding") {
		return sameNamespace
	}
	if f.Category == CategoryAccess && (obj.Kind == "Role" || obj.Kind == "ClusterRole") {
		// Bindings do not retain a structured roleRef. An unread role can
		// affect bindings at cluster scope or in its own namespace.
		return sameNamespace
	}
	return f.Image != nil && (relevant(ObjectRef{Kind: "Image", Name: f.Image.Ref}) ||
		slices.ContainsFunc(f.Image.UsedBy, relevant))
}
