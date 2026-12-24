package alerts

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/QuanBlue/k9w/internal/volstats"
)

type fakeVolumes map[string]volstats.Usage

func (v fakeVolumes) Acquire() func() { return func() {} }
func (v fakeVolumes) Snapshot() (map[string]volstats.Usage, <-chan struct{}) {
	return v, nil
}

func crashPod(ns, name string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app"}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{
			Name: "app", RestartCount: 9,
			State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
		}}},
	}
}

func certPEM(t *testing.T, end time.Time) []byte {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "x"}, NotBefore: end.Add(-90 * 24 * time.Hour), NotAfter: end}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func TestCollect(t *testing.T) {
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) metav1.Time { return metav1.NewTime(now.Add(-d)) }
	oom := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "a", Name: "oom"}, Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{
		Name: "db", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
		LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled", FinishedAt: ago(10 * time.Minute), ExitCode: 137}},
	}}}}
	failed := func(name string, since time.Duration) *corev1.Pod {
		return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "a", Name: name}, Status: corev1.PodStatus{Phase: corev1.PodFailed, Reason: "Evicted",
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionFalse, LastTransitionTime: ago(since)}}}}
	}
	node := func(name string, ready corev1.ConditionStatus, since time.Duration) *corev1.Node {
		return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: ready, LastTransitionTime: ago(since)}}}}
	}
	tls := func(name string, end time.Time) *corev1.Secret {
		return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "a", Name: name}, Type: corev1.SecretTypeTLS, Data: map[string][]byte{"tls.crt": certPEM(t, end), "tls.key": []byte("PRIVATE")}}
	}
	cs := fake.NewClientset(
		crashPod("a", "loop"), crashPod("skipped", "loop"), oom, failed("old", time.Hour), failed("fresh", time.Minute),
		node("down", corev1.ConditionUnknown, time.Hour), node("blip", corev1.ConditionFalse, time.Minute), node("ok", corev1.ConditionTrue, time.Hour),
		tls("soon", now.Add(48*time.Hour)), tls("later", now.Add(90*24*time.Hour)),
	)
	st := DefaultSettings()
	for _, k := range []string{KindPVCUsage, KindCertExpiry} {
		r := st.Rules[k]
		r.Enabled = true
		st.Rules[k] = r
	}
	r := st.Rules[KindCrashLoop]
	r.Exclude = []string{"skipped"}
	st.Rules[KindCrashLoop] = r
	vols := fakeVolumes{"a/full": {Used: 95, Capacity: 100}, "a/half": {Used: 50, Capacity: 100}}
	okBackup := func(context.Context) (BackupStatus, error) {
		return BackupStatus{Configured: true, Scheduled: true, LastOKAt: now.Add(-time.Hour)}, nil
	}
	found, bad := checker{cluster: primaryID, cs: cs, volumes: vols, backupStatus: okBackup, now: now}.collect(t.Context(), st)
	if len(bad) != 0 {
		t.Fatalf("failed: %v", bad)
	}
	var got []string
	for _, f := range found {
		got = append(got, f.key())
		if strings.Contains(f.Detail, "PRIVATE") {
			t.Fatal("a Secret value in a finding")
		}
	}
	want := "crashloop|a|loop podfailed|a|old oomkilled|a|oom nodenotready||down pvcusage|a|full certexpiry|a|soon"
	if s := strings.Join(got, " "); s != want {
		t.Fatalf("found %s\nwant  %s", s, want)
	}

	cs.PrependReactor("list", "pods", func(k8stesting.Action) (bool, k8sruntime.Object, error) { return true, nil, errors.New("boom") })
	_, bad = checker{cluster: primaryID, cs: cs, now: now}.collect(t.Context(), st)
	if bad[KindCrashLoop] == "" || bad[KindOOM] == "" || bad[KindPVCUsage] == "" || bad[KindNodeNotReady] != "" {
		t.Fatalf("failed: %v", bad)
	}
	// Remote cluster without volumes reports the primary-only message.
	_, badRemote := checker{cluster: "prod", cs: cs, now: now}.collect(t.Context(), st)
	if !strings.Contains(badRemote[KindPVCUsage], "primary cluster") {
		t.Fatalf("remote pvc: %v", badRemote)
	}
}

func TestGroupingRepeatResolved(t *testing.T) {
	cs := fake.NewClientset(crashPod("a", "one"), crashPod("k9w-system", "own"))
	e := newEnv(t, func(o *Options) {
		o.Client = func(string) (kubernetes.Interface, error) { return cs, nil }
		o.Hidden = func(_, ns, _ string) bool { return ns == "k9w-system" }
	})
	e.linkGroup(t)
	st := DefaultSettings()
	run := func() {
		e.s.check(t.Context(), primaryID, st)
		e.s.flush(t.Context(), primaryID, st, groupID)
	}
	run()
	if n := len(e.tg.messages()); n != 0 {
		t.Fatalf("sent before the window: %d", n)
	}
	e.clock.add(time.Minute)
	if _, err := cs.CoreV1().Pods("a").Create(t.Context(), crashPod("a", "two"), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	run()
	e.clock.add(61 * time.Second)
	run()
	m := e.tg.messages()
	if len(m) != 1 || !strings.Contains(m[0].Text, "🔴 <b>[default] Crash loop</b> · <code>2</code>") || !strings.Contains(m[0].Text, "<b>a/one</b></a>") || !strings.Contains(m[0].Text, "<b>a/two</b></a>") || !strings.Contains(m[0].Text, "<code>9 restarts</code>") || !strings.Contains(m[0].Text, `<i>default · <a href="https://k9w.example.com/">k9w.example.com</a></i>`) || strings.Contains(m[0].Text, "own") {
		t.Fatalf("grouped: %+v", m)
	}
	if len(m[0].Buttons) != 5 || !strings.HasPrefix(m[0].Buttons[0].Data, "ask:") || m[0].Buttons[1].URL != "https://k9w.example.com/ns/a/pods?filter=one%7Ctwo" {
		t.Fatalf("buttons: %+v", m[0].Buttons)
	}

	// "Ask AI" starts an analysis of that alert, as the group identity.
	e.deliver(t, tgUpdate{UpdateID: nextUID(), Callback: &tgCallback{ID: "cb", From: tgUser{ID: 3, FirstName: "Bo"}, Data: m[0].Buttons[0].Data,
		Message: &tgMessage{MessageID: 1001, Chat: tgChat{ID: groupID}}}})
	if len(e.ai.questions) != 1 || e.ai.questions[0].Cluster != primaryID || !strings.Contains(e.ai.questions[0].Data, "a/one") || e.ai.questions[0].Identity.Role != RoleViewer || len(e.tg.callbacks) != 1 {
		t.Fatalf("ask ai: %+v %v", e.ai.questions, e.tg.callbacks)
	}
	// The answer opens what the alert is about.
	if ans := last(t, e); len(ans.Buttons) != 2 || ans.Buttons[0].URL != "https://k9w.example.com/ns/a/pods?filter=one%7Ctwo" {
		t.Fatalf("answer buttons: %+v", ans.Buttons)
	}
	// From another chat the button does nothing.
	e.deliver(t, tgUpdate{UpdateID: nextUID(), Callback: &tgCallback{ID: "cb2", From: tgUser{ID: 3}, Data: m[0].Buttons[0].Data,
		Message: &tgMessage{MessageID: 1, Chat: tgChat{ID: -9}}}})
	if len(e.ai.questions) != 1 || e.tg.callbacks[1] != notLinkedText {
		t.Fatalf("foreign button: %v", e.tg.callbacks)
	}

	before := len(e.tg.messages())
	e.clock.add(3 * time.Hour)
	run()
	if len(e.tg.messages()) != before {
		t.Fatal("repeated too early")
	}
	e.clock.add(time.Hour + time.Minute)
	run()
	if m := last(t, e); !strings.Contains(m.Text, "Still open") || !strings.Contains(m.Text, "[default]") {
		t.Fatalf("repeat: %+v", m)
	}

	for _, p := range []string{"one", "two"} {
		if err := cs.CoreV1().Pods("a").Delete(t.Context(), p, metav1.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	before = len(e.tg.messages())
	run()
	if len(e.tg.messages()) != before {
		t.Fatal("resolved at once: a looping pod is briefly well")
	}
	// The resolution goes out with the group's next flush, group_interval
	// after the repeat.
	e.clock.add(groupInterval)
	run()
	if m := last(t, e); !strings.Contains(m.Text, "✅ <b>[default] Resolved: Crash loop</b> · <code>2</code>") || !strings.Contains(m.Text, "<b>a/one</b></a>") || len(m.Buttons) != 1 {
		t.Fatalf("resolved: %+v", m)
	}
	v, _ := e.s.View(t.Context(), primaryID)
	if v.Open != 0 || len(v.Deliveries) != 3 || v.Deliveries[0].State != "resolved" || v.Deliveries[2].State != "firing" {
		t.Fatalf("log: %+v", v.Deliveries)
	}
}

func TestPerClusterEngineIsolationAndMessageLabeling(t *testing.T) {
	csDefault := fake.NewClientset(crashPod("a", "def-pod"))
	csProd := fake.NewClientset(crashPod("b", "prod-pod"))
	e := webEnv(t, func(o *Options) {
		o.Now = nil // reset to test clock below
		o.Clusters = func() []ClusterInfo {
			return []ClusterInfo{
				{ID: primaryID, DisplayName: "Primary", Primary: true},
				{ID: "prod", DisplayName: "Production"},
			}
		}
		o.Client = func(cluster string) (kubernetes.Interface, error) {
			if cluster == "prod" {
				return csProd, nil
			}
			return csDefault, nil
		}
	})
	e.s.now = e.clock.now
	ctx := t.Context()
	if err := e.s.SetToken(ctx, primaryID, testToken, "root"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.SetToken(ctx, "prod", testToken2, "root"); err != nil {
		t.Fatal(err)
	}
	e.linkClusterGroup(t, primaryID, groupID, "Default Ops")
	e.linkClusterGroup(t, "prod", groupID2, "Prod Ops")

	st := DefaultSettings()
	e.s.check(ctx, primaryID, st)
	e.s.check(ctx, "prod", st)
	e.clock.add(3 * time.Minute)
	e.s.flush(ctx, primaryID, st, groupID)
	e.s.flush(ctx, "prod", st, groupID2)

	msgs := e.tg.messages()
	if len(msgs) != 2 {
		t.Fatalf("expected 2 isolated messages, got %+v", msgs)
	}
	if msgs[0].Chat != groupID || !strings.Contains(msgs[0].Text, "[default]") || !strings.Contains(msgs[0].Text, "def-pod") || strings.Contains(msgs[0].Text, "prod-pod") {
		t.Fatalf("default msg: %+v", msgs[0])
	}
	if msgs[1].Chat != groupID2 || !strings.Contains(msgs[1].Text, "[prod]") || !strings.Contains(msgs[1].Text, "prod-pod") || strings.Contains(msgs[1].Text, "def-pod") || !strings.Contains(msgs[1].Buttons[1].URL, "/c/prod/") {
		t.Fatalf("prod msg: %+v", msgs[1])
	}
}

func TestEventsAndHourlyLimit(t *testing.T) {
	e := newEnv(t, nil)
	e.linkGroup(t)
	st := DefaultSettings()
	st.MaxPerHour = 1
	// A fake security event, as the audit log gives one for suspected_attack.
	collect := func(name string) {
		t.Helper()
		e.s.Notify(primaryID, Event{Name: name, Detail: "signal=x"})
		ev := <-e.s.events
		if err := mutate(t.Context(), e.s.o.Backend, clusterKey(primaryID, keyRuntime), func(rt *runtime) error { rt.Inbox = append(rt.Inbox, ev.event); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	collect("credential guessing user eve")
	e.s.flush(t.Context(), primaryID, st, groupID)
	e.clock.add(3 * time.Minute)
	e.s.flush(t.Context(), primaryID, st, groupID)
	if m := e.tg.messages(); len(m) != 1 || !strings.Contains(m[0].Text, "Suspected attack") || !strings.Contains(m[0].Text, "eve") {
		t.Fatalf("event: %+v", m)
	}
	collect("ip probing")
	// A new alert in a group that flushed waits for group_interval.
	e.clock.add(groupInterval)
	for range 3 {
		e.s.flush(t.Context(), primaryID, st, groupID)
	}
	v, _ := e.s.View(t.Context(), primaryID)
	if len(e.tg.messages()) != 1 || len(v.Deliveries) != 2 || v.Deliveries[0].Result != "held" {
		t.Fatalf("limit: %+v", v.Deliveries)
	}
	e.clock.add(time.Hour)
	e.s.flush(t.Context(), primaryID, st, groupID)
	if len(e.tg.messages()) != 2 {
		t.Fatal("held alert not sent later")
	}
	// An event is told once.
	e.clock.add(24 * time.Hour)
	e.s.flush(t.Context(), primaryID, st, groupID)
	if len(e.tg.messages()) != 2 {
		t.Fatal("event repeated")
	}
}

func TestSettingsValidation(t *testing.T) {
	for name, change := range map[string]func(*Settings){
		"unknown rule":  func(s *Settings) { s.Rules["x"] = Rule{} },
		"threshold":     func(s *Settings) { s.Rules[KindPVCUsage] = Rule{Threshold: 101} },
		"namespace":     func(s *Settings) { s.Identity.Namespaces = []string{"Not A Name"} },
		"cluster admin": func(s *Settings) { s.Identity.Role = "cluster-admin" },
		"super admin":   func(s *Settings) { s.Identity.Role = "super-admin" },
		"repeat":        func(s *Settings) { s.RepeatHours = 1000 },
	} {
		s := DefaultSettings()
		change(&s)
		if _, err := s.Validate(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if id := (GroupIdentity{Role: "super-admin"}).Kube(); id.Groups[0] != "k9w:viewer" || id.Member == nil || id.Username != "_telegram" {
		t.Fatalf("identity: %+v", id)
	}
	if id := (GroupIdentity{Role: RoleEditor}).KubeFor("prod"); id.Groups[0] != "k9w:editor" || id.Username != "_telegram-prod" {
		t.Fatalf("remote identity: %+v", id)
	}
}

func TestInClusterInstallSourceFooterAcrossTelegramAndMattermost(t *testing.T) {
	cs := fake.NewClientset(crashPod("app", "api-0"))
	for _, tc := range []struct {
		pubURL string
		wantTG string
		wantMM string
	}{
		{
			"https://k9w-a.example.com/",
			`<i>in-cluster (default) · <a href="https://k9w-a.example.com/">k9w-a.example.com</a></i>`,
			"*in-cluster (default) · [k9w-a.example.com](https://k9w-a.example.com/)*",
		},
		{
			"https://k9w-b.example.com:8443/k9w/",
			`<i>in-cluster (default) · <a href="https://k9w-b.example.com:8443/k9w/">k9w-b.example.com:8443/k9w</a></i>`,
			"*in-cluster (default) · [k9w-b.example.com:8443/k9w](https://k9w-b.example.com:8443/k9w/)*",
		},
		{"", "<i>in-cluster (default)</i>", "*in-cluster (default)*"},
	} {
		e, fm, _ := newMMEnv(t, func(o *Options) {
			o.PublicURL = tc.pubURL
			o.Clusters = func() []ClusterInfo {
				return []ClusterInfo{{ID: primaryID, DisplayName: "in-cluster", Primary: true}}
			}
			o.Client = func(string) (kubernetes.Interface, error) { return cs, nil }
		})
		ctx := t.Context()
		e.linkGroup(t)
		if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID, Token: testMMToken}, "root"); err != nil {
			t.Fatal(err)
		}
		st := DefaultSettings()
		st.Delivery = ChannelBoth
		if _, err := e.s.PutSettings(ctx, primaryID, st); err != nil {
			t.Fatal(err)
		}

		// Test message includes the source footer on both channels.
		if err := e.s.SendTest(ctx, primaryID); err != nil {
			t.Fatalf("SendTest(%q): %v", tc.pubURL, err)
		}
		if tg := last(t, e); !strings.Contains(tg.Text, tc.wantTG) {
			t.Fatalf("Telegram test footer for %q:\ngot:  %s\nwant: %s", tc.pubURL, tg.Text, tc.wantTG)
		}
		if posts := fm.allPosts(); len(posts) == 0 || !strings.Contains(posts[len(posts)-1].Message, tc.wantMM) {
			t.Fatalf("Mattermost test footer for %q: %+v", tc.pubURL, posts)
		}

		// Fired alert includes the source footer on both channels.
		e.s.check(ctx, primaryID, st)
		e.clock.add(3 * time.Minute)
		e.s.flush(ctx, primaryID, st, 0)
		if tg := last(t, e); !strings.Contains(tg.Text, tc.wantTG) {
			t.Fatalf("Telegram alert footer for %q:\ngot:  %s\nwant: %s", tc.pubURL, tg.Text, tc.wantTG)
		}
		if posts := fm.allPosts(); len(posts) < 2 || !strings.Contains(posts[len(posts)-1].Message, tc.wantMM) {
			t.Fatalf("Mattermost alert footer for %q: %+v", tc.pubURL, posts)
		}
	}
}

func TestRemoteClusterFooterLinksToInstallation(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.PublicURL = "https://monitoring.example.com/k9w/" })
	rt := &runtime{Open: map[string]*Open{
		"one": {Kind: KindCrashLoop, Namespace: "app", Name: "one", FirstSeen: e.clock.now().Add(-time.Hour)},
		"two": {Kind: KindCrashLoop, Namespace: "app", Name: "two", FirstSeen: e.clock.now().Add(-time.Hour)},
	}}
	msgs := e.s.due("prod", rt, DefaultSettings())
	if len(msgs) != 1 {
		t.Fatalf("expected one alert, got %d", len(msgs))
	}
	m := msgs[0]
	for _, publicURL := range []string{m.publicURL, ""} {
		// Also exercise the fallback for messages with only the cluster base.
		m.publicURL = publicURL
		h := m.html()
		if !strings.Contains(h, `href="https://monitoring.example.com/k9w/c/prod/ns/app/pods/one/describe"`) ||
			!strings.HasSuffix(h, `<i>prod · <a href="https://monitoring.example.com/k9w/">monitoring.example.com/k9w</a></i>`) {
			t.Fatalf("Telegram alert with PublicURL %q: %s", publicURL, h)
		}
		if md := HTMLToMarkdown(h); !strings.HasSuffix(md, "*prod · [monitoring.example.com/k9w](https://monitoring.example.com/k9w/)*") {
			t.Fatalf("Mattermost alert with PublicURL %q: %s", publicURL, md)
		}
	}
}
