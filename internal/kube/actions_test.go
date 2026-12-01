package kube

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"
)

func parsed(t *testing.T, s string) Object {
	t.Helper()
	o, err := decodeObject(strings.NewReader(s))
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func TestManualJobName(t *testing.T) {
	re := regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?-manual-[a-z0-9]{5}$`)
	for _, cj := range []string{"nightly", strings.Repeat("a", 52), strings.Repeat("a", 49) + "-bcdefgh", strings.Repeat("x", 200)} {
		n := ManualJobName(cj)
		if len(n) > 63 || !re.MatchString(n) || strings.Contains(n, "--manual") {
			t.Errorf("%q -> %q (%d)", cj, n, len(n))
		}
	}
	if first, second := ManualJobName("a"), ManualJobName("a"); first == second {
		t.Error("the suffix is not random:", first)
	}
}

func TestManualJobNeedsATemplate(t *testing.T) {
	if _, err := ManualJob(parsed(t, `{"metadata":{"name":"c","uid":"u"},"spec":{}}`), "j"); err == nil {
		t.Fatal("a CronJob without a job template was accepted")
	}
}

func TestValidImage(t *testing.T) {
	for _, ok := range []string{"nginx", "registry.example.com:5000/a/b:1.2", "busybox@sha256:" + strings.Repeat("a", 64), strings.Repeat("a", 512)} {
		if !ValidImage(ok) {
			t.Errorf("refused %q", ok)
		}
	}
	for _, bad := range []string{"", " ", "a b", "a\n", "a\tb", "ngïnx", "a\x00", strings.Repeat("a", 513)} {
		if ValidImage(bad) {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestPlanDrain(t *testing.T) {
	pod := func(name, owner, phase, extra string) Object {
		refs := ""
		if owner != "" {
			refs = `,"ownerReferences":[{"kind":"` + owner + `","name":"o","controller":true}]`
		}
		return parsed(t, `{"metadata":{"name":"`+name+`","namespace":"ns","uid":"u-`+name+`"`+refs+extra+`},"spec":{"volumes":[]},"status":{"phase":"`+phase+`"}}`)
	}
	withDir := func(o Object) Object {
		o["spec"] = map[string]any{"volumes": []any{map[string]any{"name": "v", "emptyDir": map[string]any{}}}}
		return o
	}
	pods := []Object{
		pod("a-managed", "ReplicaSet", "Running", ""),
		pod("b-daemon", "DaemonSet", "Running", ""),
		pod("c-mirror", "Node", "Running", `,"annotations":{"kubernetes.io/config.mirror":"1"}`),
		pod("d-bare", "", "Running", ""),
		withDir(pod("e-dir", "ReplicaSet", "Running", "")),
		withDir(pod("f-done", "", "Succeeded", "")),
		withDir(pod("g-both", "", "Running", "")),
	}
	got := func(o DrainOptions) string {
		var s []string
		for _, p := range PlanDrain(pods, o) {
			s = append(s, p.Name+"="+p.Action)
		}
		return strings.Join(s, " ")
	}
	if g, want := got(DrainOptions{IgnoreDaemonSets: true}), "a-managed=evict b-daemon=skip c-mirror=skip d-bare=refuse e-dir=refuse f-done=evict g-both=refuse"; g != want {
		t.Errorf("defaults: %s", g)
	}
	if g, want := got(DrainOptions{Force: true, DeleteEmptyDirData: true}), "a-managed=evict b-daemon=refuse c-mirror=skip d-bare=evict e-dir=evict f-done=evict g-both=evict"; g != want {
		t.Errorf("force, delete data, DaemonSets not ignored: %s", g)
	}
	p := PlanDrain(pods, DrainOptions{IgnoreDaemonSets: true})
	if p[0].Owner != "ReplicaSet/o" || p[0].UID != "u-a-managed" || !strings.Contains(p[6].Reason, "force") || !strings.Contains(p[6].Reason, "emptyDir") {
		t.Errorf("plan %+v", p)
	}
}

func TestUndoChoosesRevision(t *testing.T) {
	tmpl := func(img string) map[string]any {
		return map[string]any{"spec": map[string]any{"containers": []any{map[string]any{"name": "m", "image": img}}}}
	}
	rev := func(n int64, img string, current bool) Revision {
		return Revision{Revision: n, Current: current, template: tmpl(img), patch: map[string]any{"spec": map[string]any{"template": tmpl(img)}}}
	}
	h := &History{
		GVR:       GVR{Group: "apps", Version: "v1", Resource: "daemonsets"},
		Workload:  Object{"spec": map[string]any{"template": tmpl("c")}},
		Revisions: []Revision{rev(3, "c", true), rev(2, "b", false), rev(1, "a", false)},
	}
	to, ct, patch, err := h.Undo(0)
	if err != nil || to != 2 || ct != strategicPatch || !json.Valid(patch) || !strings.Contains(string(patch), `"b"`) {
		t.Fatalf("previous: %d %s %s %v", to, ct, patch, err)
	}
	if to, _, _, err := h.Undo(1); err != nil || to != 1 {
		t.Fatalf("chosen: %d %v", to, err)
	}
	if _, _, _, err := h.Undo(3); !errors.Is(err, ErrSameTemplate) {
		t.Fatalf("current: %v", err)
	}
	if _, _, _, err := h.Undo(9); !errors.Is(err, ErrNoRevision) {
		t.Fatalf("missing: %v", err)
	}
	h.Revisions = h.Revisions[:1]
	if _, _, _, err := h.Undo(0); !errors.Is(err, ErrNoPrevious) {
		t.Fatalf("only one: %v", err)
	}
}
