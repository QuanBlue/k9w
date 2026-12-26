package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/secscan"
)

func TestSecurityReportHidesProtectedNamespaces(t *testing.T) {
	shop := secscan.ObjectRef{Kind: "Deployment", Name: "gateway", Namespace: "shop"}
	vault := secscan.ObjectRef{Kind: "Deployment", Name: "private", Namespace: "vault"}
	v := secscan.Report{
		Findings: []secscan.Finding{
			{ID: "aa", Rule: "kept", Object: shop, Evidence: []string{"vault/private"},
				Endpoint: &secscan.Endpoint{Via: []secscan.ObjectRef{shop, vault}, Path: "/vault", PublicPath: "/vault"},
				Rotate:   []secscan.ObjectRef{vault}, Image: &secscan.Image{UsedBy: []secscan.ObjectRef{shop, vault}}},
			{ID: "bb", Rule: "hidden", Object: vault},
		},
		Resolved: []secscan.Finding{{ID: "cc", Object: vault}},
		Checked:  map[string]int{"services": 8}, Truncated: 11,
		Gaps: []secscan.Gap{
			{Category: secscan.CategoryEndpoint, Object: &vault},
			{Category: secscan.CategoryImage, Object: &shop, Count: 21},
			{Category: secscan.CategoryEndpoint, Object: &secscan.ObjectRef{Kind: "Namespace", Name: "vault"}},
		},
		Advice: map[string]secscan.Advice{"kept": {Rule: "kept"}, "hidden": {Rule: "hidden"}},
	}
	got := filterSecurityReport(v, func(ns, _ string) bool { return ns == "vault" })
	if len(got.Findings) != 1 || len(got.Resolved) != 0 || len(got.Gaps) != 1 || len(got.Advice) != 1 ||
		len(got.Checked) != 0 || got.Truncated != 0 || got.Gaps[0].Count != 0 ||
		len(got.Findings[0].Endpoint.Via) != 1 || len(got.Findings[0].Image.UsedBy) != 1 || len(got.Findings[0].Rotate) != 0 {
		t.Fatalf("filtered report: %+v", got)
	}
	raw, err := json.Marshal(got)
	if err != nil || strings.Contains(string(raw), "vault") || strings.Contains(string(raw), "private") {
		t.Fatalf("namespace leaked in report: %s, %v", raw, err)
	}
	if len(v.Findings[0].Endpoint.Via) != 2 || len(v.Findings[0].Image.UsedBy) != 2 || len(v.Findings[0].Rotate) != 1 {
		t.Fatal("rights filter modified original data")
	}
}
