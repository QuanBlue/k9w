package kube

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestVolumeRowsCarryTheClaimNamespace(t *testing.T) {
	if q := tableQuery(PVsGVR); q.Get("includeObject") != "Object" {
		t.Fatalf("volumes are listed without their object: %v", q)
	}
	body := `{"kind":"Table","columnDefinitions":[{"name":"Name"}],"rows":[
		{"cells":["pv1"],"object":{"metadata":{"name":"pv1","uid":"u1"},"spec":{"claimRef":{"namespace":"k9w","name":"data"}}}},
		{"cells":["pv2"],"object":{"metadata":{"name":"pv2","uid":"u2"},"spec":{}}}]}`
	tb, err := decodeTable(json.NewDecoder(strings.NewReader(body)), PVsGVR)
	if err != nil {
		t.Fatal(err)
	}
	if len(tb.Rows) != 2 || tb.Rows[0].ClaimNamespace != "k9w" || tb.Rows[1].ClaimNamespace != "" || tb.Rows[0].Meta().Name != "pv1" {
		t.Fatalf("%+v", tb.Rows)
	}
	if ClaimNamespace(Object{"spec": map[string]any{"claimRef": map[string]any{"namespace": "x"}}}) != "x" || ClaimNamespace(Object{}) != "" {
		t.Fatal("ClaimNamespace")
	}
}
