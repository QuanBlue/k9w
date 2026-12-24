package app

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/alerts"
	"github.com/QuanBlue/k9w/internal/backup"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// The backup rule of the alerts reads the scheduled backups of this server: a
// failed run is sent to the linked chat, and a state that cannot be read is a
// rule error.
func TestAlertsReadTheStateOfScheduledBackups(t *testing.T) {
	newBackupAlertsEnv := func(t *testing.T) (*env, *client, *tgStub, *bucketMem, *amFlakyStore) {
		id, err := backup.GenerateIdentity()
		if err != nil {
			t.Fatal(err)
		}
		tg, bk, state := newTGStub(t), &bucketMem{objects: map[string][]byte{}}, newAMFlakyStore()
		inst := seededInstallation(t)
		e := newEnvDeps(t, "", func(d *Deps) {
			d.TelegramAPI, d.AlertsTick = tg.srv.URL, 20*time.Millisecond
			d.ObjectBackupBucket, d.ObjectBackupState = bk, state
			d.ObjectBackupEnv = func() (*backup.Env, error) { return inst, nil }
		}, "--alerts", "--alerts-telegram-token-file="+scratchFile(t, botToken), "--alerts-telegram-poll-timeout=1s",
			"--backup-s3-endpoint=https://s3.example", "--backup-s3-bucket=bkt", "--backup-s3-credentials-dir=/unused",
			"--backup-recipients="+id.Recipient().String(), "--backup-schedule=0 0 1 1 *")
		root := adminClient(t, e)
		code, _ := root.post(defaultAlertsPath+"/link-code", `{}`).json()["code"].(string)
		tg.say("/link " + code)
		tg.waitFor(t, "Group linked to k9w")
		return e, root, tg, bk, state
	}

	t.Run("failed run", func(t *testing.T) {
		e, root, tg, bk, _ := newBackupAlertsEnv(t)
		sched := e.app.objBackup.sched
		// One run that succeeds, then one that fails.
		for _, fail := range []error{nil, errors.New("bucket is read-only")} {
			bk.mu.Lock()
			bk.putErr = fail
			bk.mu.Unlock()
			waitFor(t, "a free scheduler", func() bool { _, err := sched.RunNow(t.Context(), "root"); return err == nil })
			waitFor(t, "the run", func() bool {
				st, err := sched.Status(t.Context(), "", "")
				return err == nil && st.Running == nil && st.Last != nil && st.Last.OK == (fail == nil)
			})
		}
		e.clock.Advance(2 * time.Minute) // the next check is due
		waitFor(t, "the open alert", func() bool {
			open, _ := root.do(http.MethodGet, defaultAlertsPath, "").json()["open"].(float64)
			return open > 0
		})
		e.clock.Advance(2 * time.Minute)
		tg.waitFor(t, "bucket is read-only")
		tg.waitFor(t, "last backup failed at ")
	})
	t.Run("unreadable state", func(t *testing.T) {
		e, root, _, _, state := newBackupAlertsEnv(t)
		state.loadDown.Store(true)
		e.clock.Advance(2 * time.Minute)
		waitFor(t, "the rule error", func() bool {
			st, _ := root.do(http.MethodGet, defaultAlertsPath, "").json()["status"].(map[string]any)
			errs, _ := st["ruleErrors"].(map[string]any)
			msg, _ := errs[alerts.KindBackupFailed].(string)
			return msg != ""
		})
	})
}

// A mute button in the group chat works only for a paired account that may
// write the alert's namespace.
func TestChatMuteNeedsTheRightToWriteTheNamespace(t *testing.T) {
	tg := newTGButtonStub(t)
	pods := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			_, _ = io.WriteString(w, `{"gitVersion":"v1.34.0"}`)
		case "/api/v1/pods":
			_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"PodList","items":[{"metadata":{"name":"loop-pod","namespace":"app"},"status":{"containerStatuses":[{"name":"c","state":{"waiting":{"reason":"CrashLoopBackOff"}},"restartCount":4}]}}]}`)
		default:
			_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"List","items":[]}`)
		}
	}))
	t.Cleanup(pods.Close)
	token := scratchFile(t, botToken)
	e := newEnvDeps(t, "", func(d *Deps) {
		f, err := kube.NewImpersonatingFactory(&rest.Config{Host: pods.URL}, "test", config.DefaultGroups, 0)
		if err != nil {
			t.Fatal(err)
		}
		d.Factory = f
		d.TelegramAPI, d.AlertsTick = tg.srv.URL, 20*time.Millisecond
	}, "--alerts", "--alerts-telegram-token-file="+token, "--alerts-telegram-poll-timeout=1s")

	root := adminClient(t, e)
	code, _ := root.post(defaultAlertsPath+"/link-code", `{}`).json()["code"].(string)
	tg.say("/link " + code)
	tg.waitMsg(t, "Group linked to k9w")
	waitFor(t, "the finding", func() bool {
		open, _ := root.do(http.MethodGet, defaultAlertsPath, "").json()["open"].(float64)
		return open > 0
	})
	e.clock.Advance(2 * time.Minute)
	alert := tg.waitMsg(t, "loop-pod")
	var button tgButton
	for _, b := range alert.Buttons {
		if strings.HasPrefix(b.Data, "mute:1h:") {
			button = b
		}
	}
	if button.Data == "" {
		t.Fatalf("no mute button: %+v", alert)
	}
	tg.mu.Lock()
	messageID := 0
	for i, m := range tg.sent {
		if m.Text == alert.Text {
			messageID = i + 1
		}
	}
	tg.mu.Unlock()

	// The Telegram user of the button is 7.
	e.addUser("bob", "k9w:viewer")
	bob := e.client()
	secret, _ := bob.enroll("bob")
	pairUserForNotices(t, e, bob, secret, 7, "")
	press := func() {
		tg.mu.Lock()
		defer tg.mu.Unlock()
		tg.next++
		tg.updates = append(tg.updates, map[string]any{"update_id": tg.next, "callback_query": map[string]any{
			"id": strconv.FormatInt(tg.next, 10), "data": button.Data,
			"from":    map[string]any{"id": 7, "first_name": "Bob"},
			"message": map[string]any{"message_id": messageID, "chat": map[string]any{"id": -100, "type": "supergroup", "title": "Ops"}},
		}})
	}
	press()
	waitFor(t, "the refusal", func() bool { return strings.Contains(e.audit.String(), "reason=role") })
	if r := root.do(http.MethodGet, defaultAlertsPath+"/mutes", ""); strings.TrimSpace(string(r.body)) != "[]" {
		t.Fatalf("a viewer muted: %s", r.body)
	}

	e.update("bob", func(u *store.User) { u.Groups = []string{"k9w:editor"} })
	e.expire()
	press()
	tg.waitMsg(t, "muted 1h by @bob")
	if r := root.do(http.MethodGet, defaultAlertsPath+"/mutes", ""); !strings.Contains(string(r.body), "loop-pod") {
		t.Fatalf("not muted: %s", r.body)
	}
}
