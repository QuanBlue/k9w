package alerts

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestAlertAnalysisMetricsHints(t *testing.T) {
	cases := []struct {
		kind     string
		wantHint bool
		wantAll  []string
	}{
		{KindOOM, true, []string{"if query_metrics is offered", "pod_memory", "pod_oom_kills"}},
		{KindCrashLoop, true, []string{"if query_metrics is offered", "pod_restarts", "pod_memory", "pod_cpu"}},
		{KindNodeNotReady, true, []string{"if query_metrics is offered", "node_cpu", "node_memory", "node_disk"}},
		{KindPVCUsage, true, []string{"if query_metrics is offered", "pvc_usage"}},
		{KindDiskFillForecast, true, []string{"if query_metrics is offered", "pvc_usage", "node_disk"}},
		{KindPodFailed, false, nil},
		{KindCertExpiry, false, nil},
		{KindSecurity, false, nil},
	}

	checkQuestion := func(t *testing.T, label, q string, wantHint bool, wantAll []string) {
		t.Helper()
		low := strings.ToLower(q)
		if !wantHint {
			if strings.Contains(low, "query_metrics") {
				t.Errorf("%s: unexpected metrics hint in question %q", label, q)
			}
			return
		}
		for _, sub := range wantAll {
			if !strings.Contains(low, sub) {
				t.Errorf("%s: question %q missing %q", label, q, sub)
			}
		}
	}

	// Telegram ask:<id> callback path.
	t.Run("telegram_callback", func(t *testing.T) {
		e := newEnv(t, nil)
		e.linkGroup(t)
		for i, tc := range cases {
			id := "tg-" + tc.kind
			if err := mutate(t.Context(), e.s.o.Backend, clusterKey(primaryID, keyRuntime), func(rt *runtime) error {
				rt.Deliveries = append(rt.Deliveries, Delivery{
					ID: id, Kind: tc.kind, State: "firing", Count: 1,
					Items: []string{"web/app-1"}, Path: "ns/web/pods", Result: "sent",
				})
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			e.clock.add(time.Minute)
			e.deliver(t, tgUpdate{
				UpdateID: int64(100 + i),
				Callback: &tgCallback{
					ID: "cb-" + id, From: tgUser{ID: 7, FirstName: "Bo"}, Data: "ask:" + id,
					Message: &tgMessage{MessageID: int64(50 + i), Chat: tgChat{ID: groupID, Type: "supergroup"}},
				},
			})
			e.ai.mu.Lock()
			if len(e.ai.questions) != i+1 {
				count := len(e.ai.questions)
				e.ai.mu.Unlock()
				t.Fatalf("telegram/%s: got %d questions, want %d", tc.kind, count, i+1)
			}
			got := e.ai.questions[len(e.ai.questions)-1]
			e.ai.mu.Unlock()
			checkQuestion(t, "telegram/"+tc.kind, got.Text, tc.wantHint, tc.wantAll)
		}
	})

	// Mattermost reply "ask" and "@bot ask <id>" paths.
	t.Run("mattermost", func(t *testing.T) {
		e, fm, _ := newMMEnv(t, nil)
		ctx := t.Context()
		if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{
			APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID, Token: testMMToken,
		}, "root"); err != nil {
			t.Fatal(err)
		}
		st := DefaultSettings()
		st.Delivery = ChannelMattermost
		if _, err := e.s.PutSettings(ctx, primaryID, st); err != nil {
			t.Fatal(err)
		}
		e.s.Start()
		defer e.s.Close()
		waitFor(t, "MM WebSocket connected", func() bool {
			v, err := e.s.View(ctx, primaryID)
			return err == nil && v.Mattermost.State == MMStateOK && v.Mattermost.BotName == "k9w_mm_bot"
		})
		e.ai.askFn = func(_ context.Context, _ Question) Answer { return Answer{Conv: "c-1", Text: "ok"} }
		wantCount := 0
		for i, tc := range cases {
			dlvID := "mm-" + tc.kind
			postID := "alert-post-" + tc.kind
			if err := mutate(ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime), func(rt *runtime) error {
				rt.Deliveries = append(rt.Deliveries, Delivery{
					ID: dlvID, Kind: tc.kind, State: "firing", Count: 1,
					Items: []string{"web/app-1"}, Path: "ns/web/pods", Result: "sent",
				})
				rt.MMAlerts = append(rt.MMAlerts, mmAlertPost{
					PostID: postID, DeliveryID: dlvID, Kind: tc.kind,
					Items: []string{"web/app-1"}, Path: "ns/web/pods",
				})
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			// 1. Reply "ask" to alert post.
			e.clock.add(2 * time.Minute)
			wantCount++
			fm.pushPostedString("O", "@alice_mm", mmPost{
				ID: "reply-" + tc.kind, ChannelID: testMMChanID, UserID: testMMUserID,
				RootID: postID, Message: "ask",
			})
			waitFor(t, "mm reply ask "+tc.kind, func() bool { return aiQuestions(e.ai) >= wantCount })
			e.ai.mu.Lock()
			qReply := e.ai.questions[len(e.ai.questions)-1]
			e.ai.mu.Unlock()
			checkQuestion(t, "mm-reply/"+tc.kind, qReply.Text, tc.wantHint, tc.wantAll)

			// 2. "@bot ask <id>".
			e.clock.add(2 * time.Minute)
			wantCount++
			fm.pushPostedString("O", "@alice_mm", mmPost{
				ID: "byid-" + tc.kind + "-" + string(rune('a'+i)), ChannelID: testMMChanID, UserID: testMMUserID,
				Message: "@k9w_mm_bot ask " + dlvID,
			})
			waitFor(t, "mm ask id "+tc.kind, func() bool { return aiQuestions(e.ai) >= wantCount })
			e.ai.mu.Lock()
			qID := e.ai.questions[len(e.ai.questions)-1]
			e.ai.mu.Unlock()
			checkQuestion(t, "mm-id/"+tc.kind, qID.Text, tc.wantHint, tc.wantAll)
		}
	})
}
