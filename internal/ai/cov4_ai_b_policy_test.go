package ai

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
)

func TestC4AIB_PolicyGVRServiceAccountToken(t *testing.T) {
	if why := policyGVR(kube.GVR{Version: "v1", Resource: "serviceaccounts/token"}); !strings.Contains(why, "ServiceAccount tokens") {
		t.Errorf("%q", why)
	}
}

func TestC4AIB_PolicyDocsSkipsBlankAndBrokenParts(t *testing.T) {
	docs, ok := policyDocs("a: 1\n---\n\n---\nb: 2\n---\n: : :\n  - [\n")
	if ok || len(docs) != 2 || docs[0]["a"] == nil || docs[1]["b"] == nil {
		t.Errorf("%v %v", docs, ok)
	}
	// Anything that is not a mapping is no document.
	if docs, ok := policyDocs("- 1\n- 2\n"); !ok || len(docs) != 0 {
		t.Errorf("list: %v %v", docs, ok)
	}
}

func TestC4AIB_PolicyNumbersAndPaths(t *testing.T) {
	if cleanHostPath("") != "(no path)" || cleanHostPath("  ") != "(no path)" || cleanHostPath("//var/./log/") != "/var/log" {
		t.Errorf("cleanHostPath: %q %q", cleanHostPath(""), cleanHostPath("//var/./log/"))
	}
	for v, want := range map[string]bool{"0": true, "1000": false} {
		if got := isRootGroup([]any{json.Number("5"), json.Number(v)}); got != want {
			t.Errorf("isRootGroup list with %s: %v", v, got)
		}
	}
	if isRootGroup([]any{json.Number("5"), json.Number("7")}) {
		t.Error("a list without group 0 is not root")
	}
	for _, c := range []struct {
		v    any
		want float64
		ok   bool
	}{
		{json.Number("3"), 3, true}, {json.Number("x"), 0, false}, {float64(2.5), 2.5, true},
		{int(4), 4, true}, {int32(5), 5, true}, {int64(6), 6, true}, {"7", 0, false}, {nil, 0, false},
	} {
		if got, ok := numVal(c.v); got != c.want || ok != c.ok {
			t.Errorf("numVal(%#v) = %v %v", c.v, got, ok)
		}
	}
}

func TestC4AIB_ShapeRisksRarerFields(t *testing.T) {
	risks := map[string]int{}
	shapeRisks(map[string]any{
		"volumes":      []any{map[string]any{"local": map[string]any{"path": "//mnt/./disk"}}},
		"procMount":    "Unmasked",
		"nodeSelector": map[string]any{"node-role.kubernetes.io/control-plane": "", "disk": "ssd"},
	}, risks)
	for _, want := range []string{"a local volume (/mnt/disk)", "procMount: Unmasked", "a nodeSelector for control-plane nodes"} {
		if risks[want] != 1 {
			t.Errorf("risk %q missing: %v", want, risks)
		}
	}
	// A local volume without a path is no risk; a nodeSelector without the label neither.
	none := map[string]int{}
	shapeRisks(map[string]any{"local": map[string]any{}, "procMount": "Default", "nodeSelector": map[string]any{"disk": "ssd"}}, none)
	if len(none) != 0 {
		t.Errorf("%v", none)
	}
}

func TestC4AIB_PolicyCodeOther(t *testing.T) {
	if got := policyCode("something nobody listed"); got != "other" {
		t.Errorf("%q", got)
	}
	if got := policyCode("rolling back adds something nobody listed"); got != "helm_other" {
		t.Errorf("%q", got)
	}
}

// ---- policy_sa.go ----

func c4aibPod(containers ...any) map[string]any {
	return map[string]any{"spec": map[string]any{"containers": containers}}
}

func TestC4AIB_CodeChange(t *testing.T) {
	ctr := func(image string) map[string]any { return map[string]any{"name": "app", "image": image} }
	live := c4aibPod(ctr("a:1"))
	withVolumes := c4aibPod(ctr("a:1"))
	withVolumes["spec"].(map[string]any)["volumes"] = []any{map[string]any{"name": "v"}}
	if !codeChange(live, withVolumes) {
		t.Error("a new volume is a code change")
	}
	// An entry of the list that is not a container is skipped.
	if codeChange(live, c4aibPod("junk", ctr("a:1"))) {
		t.Error("a stray entry is no change")
	}
	if !codeChange(live, c4aibPod("junk", ctr("a:2"))) {
		t.Error("a new image is a change")
	}
	// An object without pods has no code to change.
	if codeChange(map[string]any{"kind": "ConfigMap"}, live) {
		t.Error("no pod spec, no change")
	}
}

func TestC4AIB_PolicySARightsWithoutTokens(t *testing.T) {
	mk := func(image string, mount bool) map[string]any {
		p := c4aibPod(map[string]any{"name": "app", "image": image})
		p["spec"].(map[string]any)["automountServiceAccountToken"] = mount
		return p
	}
	rd := &fakeReader{listTable: func(context.Context, kube.GVR, string, kube.Selectors, string) (*kube.Table, error) {
		t.Error("the bindings are not read when no token is mounted")
		return nil, errNoFake
	}}
	if got := policySARights(context.Background(), rd, "ns", mk("a:1", false), mk("a:2", false)); got != "" {
		t.Errorf("no token before or after: %q", got)
	}
}

func TestC4AIB_SABindingReads(t *testing.T) {
	ctx := context.Background()
	cases := map[string]struct {
		list func(context.Context, kube.GVR, string, kube.Selectors, string) (*kube.Table, error)
		want error
	}{
		"endless pages": {func(context.Context, kube.GVR, string, kube.Selectors, string) (*kube.Table, error) {
			t := table([]string{"Name", "ServiceAccounts"}, []any{"b", "other/x"})
			t.Metadata.Continue = "more"
			return t, nil
		}, errTooManyBindings},
		"nil table": {func(context.Context, kube.GVR, string, kube.Selectors, string) (*kube.Table, error) { return nil, nil }, errTooManyBindings},
		"no subject columns": {func(context.Context, kube.GVR, string, kube.Selectors, string) (*kube.Table, error) {
			return table([]string{"Name"}, []any{"b"}), nil
		}, errNoBindingColumns},
	}
	for name, c := range cases {
		got, err := saBinding(ctx, &fakeReader{listTable: c.list}, "ns", "sa")
		if got != "" || !errors.Is(err, c.want) {
			t.Errorf("%s: %q %v", name, got, err)
		}
		if err == nil || err.Error() == "" {
			t.Errorf("%s: the error has no text", name)
		}
	}
}

func TestC4AIB_BindsSAWithMissingColumnsAndOddCells(t *testing.T) {
	row := table([]string{"Name", "ServiceAccounts"}, []any{"b", "ns/sa"}, []any{"c", 5}).Rows
	col := map[string]int{"serviceaccounts": 1}
	if !bindsSA(row[0], col, "ns", "sa", false) {
		t.Error("the subject is the account")
	}
	// A cell that is not a string reads as empty, and absent columns are ignored.
	if bindsSA(row[1], col, "ns", "sa", false) {
		t.Error("an odd cell binds nothing")
	}
	if cellStr(row[0], -1) != "" || cellStr(row[0], 9) != "" || cellStr(row[1], 1) != "" || cellStr(row[0], 1) != "ns/sa" {
		t.Error("cellStr")
	}
}
