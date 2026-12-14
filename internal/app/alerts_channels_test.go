package app

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/clusters"
)

func TestClusterAlertChannelsAPIMultiAndPermissions(t *testing.T) {
	tg, mm, prov := newTGStub(t), newMMAppStub(t), &groupProvider{}
	logs := &syncBuffer{}
	e := newEnvDeps(t, "", func(d *Deps) {
		d.TelegramAPI, d.AlertsTick = tg.srv.URL, 20*time.Millisecond
		d.Logger = debugLogger(logs)
		d.AIConfig = &ai.Config{Providers: []ai.ProviderConfig{{ID: "local", Type: "openai", BaseURL: "http://ollama:11434/v1", AllowInsecure: true, Models: []ai.ModelConfig{{ID: "qwen"}}}}}
		d.AIProvider = func(*ai.ProviderConfig) (ai.Provider, error) { return prov, nil }
	}, "--feature-ai", "--alerts", "--alerts-telegram-poll-timeout=1s")
	var bodies []string
	keep := func(r resp) resp { bodies = append(bodies, string(r.body)); return r }

	e.addUser("root", "k9w:super-admin")
	e.addUser("cadmin", "k9w:viewer")
	if _, err := e.app.Clusters.SetAccess(t.Context(), clusters.DefaultID, []clusters.AccessEntry{
		{Subject: clusters.SubjectGroup, Name: "k9w:super-admin", Role: clusters.RoleAdmin},
		{Subject: clusters.SubjectUser, Name: "cadmin", Role: clusters.RoleClusterAdmin},
	}); err != nil {
		t.Fatal(err)
	}
	root := e.client()
	root.enroll("root")
	cadmin := e.client()
	cadmin.enroll("cadmin")

	payload := `{
		"channels": [
			{"id": "tg-1", "name": "Ops TG", "type": "telegram", "enabled": true, "token": "` + botToken + `"},
			{"id": "tg-2", "name": "Sec TG", "type": "telegram", "enabled": true, "token": "` + botToken2 + `"},
			{"id": "mm-1", "name": "Ops MM", "type": "mattermost", "enabled": true, "apiUrl": "` + mm.srv.URL + `", "wsUrl": "` + mm.wsURL() + `", "token": "` + appMMToken + `", "channelId": "` + appMMChanID + `"}
		]
	}`
	// Cluster-admin cannot modify channels (super-admin only).
	expect(t, keep(cadmin.do(http.MethodPut, defaultAlertsPath+"/channels", payload)), http.StatusForbidden, "admin_required")

	r := keep(root.do(http.MethodPut, defaultAlertsPath+"/channels", payload))
	if r.status != http.StatusOK {
		t.Fatalf("PUT channels: %d %s", r.status, r.body)
	}
	v := r.json()
	chans, _ := v["channels"].([]any)
	if len(chans) != 3 {
		t.Fatalf("expected 3 channels in View, got %d: %s", len(chans), r.body)
	}

	// Overview includes per-channel summaries.
	ov := keep(root.do(http.MethodGet, alertsOverviewPath, ""))
	if ov.status != http.StatusOK {
		t.Fatalf("GET overview: %d %s", ov.status, ov.body)
	}
	ovClusters, _ := ov.json()["clusters"].([]any)
	if len(ovClusters) == 0 {
		t.Fatalf("missing clusters in overview: %s", ov.body)
	}
	ovDefault := ovClusters[0].(map[string]any)
	ovChans, _ := ovDefault["channels"].([]any)
	if len(ovChans) != 3 {
		t.Fatalf("expected 3 channel summaries in overview, got %d: %s", len(ovChans), ov.body)
	}

	// Test saved tokens per channel without resending the secret.
	r = keep(root.post(defaultAlertsPath+"/token/test", `{"channelId":"tg-2"}`))
	if r.status != http.StatusOK || r.json()["botName"] != "k9w_bot" {
		t.Fatalf("token/test tg-2: %d %s", r.status, r.body)
	}
	r = keep(root.post(defaultAlertsPath+"/mattermost/test", `{"alertChannelId":"mm-1","apiUrl":"`+mm.srv.URL+`","channelId":"`+appMMChanID+`"}`))
	if r.status != http.StatusOK || r.json()["ok"] != true || r.json()["botName"] != "k9w_mm_bot" {
		t.Fatalf("mattermost/test mm-1: %d %s", r.status, r.body)
	}

	waitLinked := func(idx int) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			r := root.do(http.MethodGet, defaultAlertsPath, "")
			ch := r.json()["channels"].([]any)[idx].(map[string]any)
			if ch["linked"] == true {
				return
			}
		}
		t.Fatalf("timed out waiting for channel %d to link", idx)
	}

	// Link both Telegram channels via ?channelId=...
	lc1 := keep(root.post(defaultAlertsPath+"/link-code?channelId=tg-1", `{}`))
	if lc1.status != http.StatusOK || lc1.json()["code"] == "" {
		t.Fatalf("link-code tg-1: %d %s", lc1.status, lc1.body)
	}
	tg.sayOn(botToken, -100111, "/link "+lc1.json()["code"].(string))
	waitLinked(0)

	lc2 := keep(root.post(defaultAlertsPath+"/link-code?channelId=tg-2", `{}`))
	if lc2.status != http.StatusOK || lc2.json()["code"] == "" {
		t.Fatalf("link-code tg-2: %d %s", lc2.status, lc2.body)
	}
	tg.sayOn(botToken2, -100222, "/link "+lc2.json()["code"].(string))
	waitLinked(1)

	// Cluster-admin view omits codeExpires on every channel in channels[].
	cv := keep(cadmin.do(http.MethodGet, defaultAlertsPath, ""))
	if cv.status != http.StatusOK {
		t.Fatalf("cadmin GET view: %d %s", cv.status, cv.body)
	}
	for _, rawCh := range cv.json()["channels"].([]any) {
		ch := rawCh.(map[string]any)
		if _, has := ch["codeExpires"]; has {
			t.Fatalf("codeExpires exposed to cluster-admin on channel %v", ch["id"])
		}
	}

	tgSentCount := func() int {
		tg.mu.Lock()
		defer tg.mu.Unlock()
		return len(tg.sent)
	}

	// POST .../test sends to all enabled channels (2 TG + 1 MM).
	beforeSent := tgSentCount()
	expect(t, keep(root.post(defaultAlertsPath+"/test", `{}`)), http.StatusNoContent, "")
	mm.waitPost(t, "k9w test message")
	afterSent := tgSentCount()
	if afterSent-beforeSent != 2 {
		t.Fatalf("expected 2 TG test messages alongside MM, got %d new messages", afterSent-beforeSent)
	}

	// Targeted POST .../test with {"channelId":"mm-1"} only posts to Mattermost.
	beforeTG2 := tgSentCount()
	expect(t, keep(root.post(defaultAlertsPath+"/test", `{"channelId":"mm-1"}`)), http.StatusNoContent, "")
	mm.waitPost(t, "k9w test message")
	if tgSentCount() != beforeTG2 {
		t.Fatalf("expected targeted mm-1 test not to send TG messages")
	}

	// Unlink tg-2 leaves tg-1 linked.
	expect(t, keep(root.do(http.MethodDelete, defaultAlertsPath+"/link?channelId=tg-2", "")), http.StatusNoContent, "")
	afterUnlink := keep(root.do(http.MethodGet, defaultAlertsPath, "")).json()["channels"].([]any)
	if afterUnlink[0].(map[string]any)["linked"] != true || afterUnlink[1].(map[string]any)["linked"] == true {
		t.Fatalf("expected tg-1 still linked and tg-2 unlinked: %v", afterUnlink)
	}

	// Invalid type "both" returns 400.
	expect(t, keep(root.do(http.MethodPut, defaultAlertsPath+"/channels", `{"channels":[{"type":"both","enabled":true}]}`)), http.StatusBadRequest, "invalid_settings")

	// Secrets must never appear in HTTP responses or server logs.
	rawLogs, _ := json.Marshal(logs.String())
	for _, b := range append(bodies, string(rawLogs)) {
		for _, secret := range []string{botToken, botToken2, appMMToken} {
			if strings.Contains(b, secret) {
				t.Fatalf("secret %q leaked in HTTP response or logs: %s", secret, b)
			}
		}
	}
}

func TestClusterAlertChannelsManualTelegramChatID(t *testing.T) {
	tg, prov := newTGStub(t), &groupProvider{}
	e := newEnvDeps(t, "", func(d *Deps) {
		d.TelegramAPI, d.AlertsTick = tg.srv.URL, 20*time.Millisecond
		d.AIConfig = &ai.Config{Providers: []ai.ProviderConfig{{ID: "local", Type: "openai", BaseURL: "http://ollama:11434/v1", AllowInsecure: true, Models: []ai.ModelConfig{{ID: "qwen"}}}}}
		d.AIProvider = func(*ai.ProviderConfig) (ai.Provider, error) { return prov, nil }
	}, "--feature-ai", "--alerts", "--alerts-telegram-poll-timeout=1s")

	e.addUser("root", "k9w:super-admin")
	e.addUser("cadmin", "k9w:viewer")
	if _, err := e.app.Clusters.SetAccess(t.Context(), clusters.DefaultID, []clusters.AccessEntry{
		{Subject: clusters.SubjectGroup, Name: "k9w:super-admin", Role: clusters.RoleAdmin},
		{Subject: clusters.SubjectUser, Name: "cadmin", Role: clusters.RoleClusterAdmin},
	}); err != nil {
		t.Fatal(err)
	}
	root := e.client()
	root.enroll("root")
	cadmin := e.client()
	cadmin.enroll("cadmin")

	setPayload := `{"channels":[{"id":"tg-1","name":"Manual TG","type":"telegram","enabled":true,"token":"` + botToken + `","chatId":"-1001234567890"}]}`

	// Cluster-admin cannot set a Telegram chat ID (super-admin only).
	expect(t, cadmin.do(http.MethodPut, defaultAlertsPath+"/channels", setPayload), http.StatusForbidden, "admin_required")

	// Super-admin sets a manual chat ID via PUT .../channels.
	r := root.do(http.MethodPut, defaultAlertsPath+"/channels", setPayload)
	if r.status != http.StatusOK {
		t.Fatalf("PUT channels manual chatId: %d %s", r.status, r.body)
	}
	v := r.json()
	ch := v["channels"].([]any)[0].(map[string]any)
	if ch["linked"] != true || ch["linkSource"] != "web" || ch["chatId"] != "-1001234567890" || ch["chatTitle"] != "-1001234567890" {
		t.Fatalf("unexpected channel view: %v", ch)
	}
	if v["linked"] != true || v["chatId"] != "-1001234567890" {
		t.Fatalf("unexpected top-level view: linked=%v chatId=%v", v["linked"], v["chatId"])
	}

	// Audit log contains telegram_link with "manual chat id".
	logged := e.audit.String()
	if !strings.Contains(logged, `"action":"telegram_link"`) || !strings.Contains(logged, "manual chat id") {
		t.Fatalf("expected telegram_link audit with manual chat id, got %s", logged)
	}

	// Invalid chat IDs return 400 invalid_settings.
	for _, bad := range []string{"0", "not-a-number", "9223372036854775808"} {
		body := `{"channels":[{"id":"tg-1","type":"telegram","enabled":true,"chatId":"` + bad + `"}]}`
		expect(t, root.do(http.MethodPut, defaultAlertsPath+"/channels", body), http.StatusBadRequest, "invalid_settings")
	}

	// Clearing chatId ("") unlinks the web-linked channel.
	r = root.do(http.MethodPut, defaultAlertsPath+"/channels", `{"channels":[{"id":"tg-1","name":"Manual TG","type":"telegram","enabled":true,"chatId":""}]}`)
	if r.status != http.StatusOK {
		t.Fatalf("PUT channels clear chatId: %d %s", r.status, r.body)
	}
	chCleared := r.json()["channels"].([]any)[0].(map[string]any)
	if chCleared["linked"] == true || chCleared["chatId"] != nil {
		t.Fatalf("expected unlinked channel after empty chatId, got %v", chCleared)
	}

	// Deployment-file chatId refuses PUT chatId with 409 config_from_file, while allowing updates with chatId omitted.
	cfgFile := filepath.Join(t.TempDir(), "alerts-config.json")
	cfgBytes, _ := json.Marshal(map[string]any{
		"telegram": map[string]any{
			"clusters": map[string]any{
				clusters.DefaultID: map[string]any{"chatId": int64(-100777888999)},
			},
		},
	})
	if err := os.WriteFile(cfgFile, cfgBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	eFile := newEnvDeps(t, "", func(d *Deps) {
		d.TelegramAPI, d.AlertsTick = tg.srv.URL, 20*time.Millisecond
	}, "--alerts", "--alerts-config="+cfgFile, "--alerts-telegram-poll-timeout=1s")
	eFile.addUser("root", "k9w:super-admin")
	fRoot := eFile.client()
	fRoot.enroll("root")

	expect(t, fRoot.do(http.MethodPut, defaultAlertsPath+"/channels", `{"channels":[{"id":"telegram","type":"telegram","enabled":true,"chatId":"-100999"}]}`), http.StatusConflict, "config_from_file")
	expect(t, fRoot.do(http.MethodPut, defaultAlertsPath+"/channels", `{"channels":[{"id":"telegram","type":"telegram","enabled":true,"chatId":""}]}`), http.StatusConflict, "config_from_file")
	rOK := fRoot.do(http.MethodPut, defaultAlertsPath+"/channels", `{"channels":[{"id":"telegram","name":"Helm TG","type":"telegram","enabled":true}]}`)
	if rOK.status != http.StatusOK {
		t.Fatalf("PUT file-managed channel without chatId: %d %s", rOK.status, rOK.body)
	}
	chFile := rOK.json()["channels"].([]any)[0].(map[string]any)
	if chFile["linkSource"] != "file" || chFile["chatId"] != "-100777888999" {
		t.Fatalf("unexpected file-managed channel view: %v", chFile)
	}

	// Deployment-file display name exposes nameSource="file", refuses console rename with 409 config_from_file,
	// and allows updates when name is omitted or matches the deployment name.
	cfgNamed := filepath.Join(t.TempDir(), "alerts-named.json")
	namedBytes, _ := json.Marshal(map[string]any{
		"telegram": map[string]any{
			"clusters": map[string]any{
				clusters.DefaultID: map[string]any{"name": "Ops Telegram", "chatId": int64(-100777888999)},
			},
		},
	})
	if err := os.WriteFile(cfgNamed, namedBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	eNamed := newEnvDeps(t, "", func(d *Deps) {
		d.TelegramAPI, d.AlertsTick = tg.srv.URL, 20*time.Millisecond
	}, "--alerts", "--alerts-config="+cfgNamed, "--alerts-telegram-poll-timeout=1s")
	eNamed.addUser("root", "k9w:super-admin")
	nRoot := eNamed.client()
	nRoot.enroll("root")

	rView := nRoot.do(http.MethodGet, defaultAlertsPath, "")
	if rView.status != http.StatusOK {
		t.Fatalf("GET alerts named: %d %s", rView.status, rView.body)
	}
	chNamed := rView.json()["channels"].([]any)[0].(map[string]any)
	if chNamed["name"] != "Ops Telegram" || chNamed["nameSource"] != "file" {
		t.Fatalf("expected deployment name & nameSource=file, got %v", chNamed)
	}
	expect(t, nRoot.do(http.MethodPut, defaultAlertsPath+"/channels", `{"channels":[{"id":"telegram","name":"Console Rename","type":"telegram","enabled":true}]}`), http.StatusConflict, "config_from_file")
	rToggle := nRoot.do(http.MethodPut, defaultAlertsPath+"/channels", `{"channels":[{"id":"telegram","type":"telegram","enabled":false}]}`)
	if rToggle.status != http.StatusOK {
		t.Fatalf("PUT file-named channel omitting name: %d %s", rToggle.status, rToggle.body)
	}
	chToggled := rToggle.json()["channels"].([]any)[0].(map[string]any)
	if chToggled["name"] != "Ops Telegram" || chToggled["nameSource"] != "file" || chToggled["enabled"] != false {
		t.Fatalf("unexpected channel after toggle: %v", chToggled)
	}
}
