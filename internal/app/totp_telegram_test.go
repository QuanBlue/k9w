package app

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/QuanBlue/k9w/internal/alerts"
	"github.com/QuanBlue/k9w/internal/clusters"
)

func TestTOTPChangeInvalidatesTelegramWindowAndTicket(t *testing.T) {
	e := newClusterEnv(t, "--feature-secret-reveal")
	e.addUser("alice", "k9w:editor")
	if _, err := e.app.Clusters.SetAccess(t.Context(), clusters.DefaultID, []clusters.AccessEntry{
		{Subject: clusters.SubjectGroup, Name: "k9w:super-admin", Role: clusters.RoleAdmin},
		{Subject: clusters.SubjectUser, Name: "alice", Role: clusters.RoleAdmin},
	}); err != nil {
		t.Fatal(err)
	}
	alice := e.client()
	alice.enroll("alice")

	acct, err := e.app.Auth.Account(t.Context(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	st, _ := e.app.alerts.Settings(t.Context(), clusters.DefaultID)
	st.PrivateSecrets = true
	_, _ = e.app.alerts.PutSettings(t.Context(), clusters.DefaultID, st)

	// Pair alice, open a 30-minute Telegram OTP window, and issue a pending Secret ticket.
	pairCode, _, err := e.app.alerts.StartPairing(t.Context(), "alice", acct.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.app.alerts.ClaimPairCode(t.Context(), pairCode, 701, "alice_tg", "Alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.alerts.ConfirmPairing(t.Context(), "alice", acct.ID, 701); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.alerts.OpenAuthWindow(t.Context(), alerts.AuthWindow{
		Username: "alice", UserID: acct.ID, TGUserID: 701, Epoch: acct.SessionEpoch, TOTPHash: acct.TOTPFingerprint,
	}); err != nil {
		t.Fatal(err)
	}
	tok, _, err := e.app.alerts.CreateSecretTicket(t.Context(), alerts.SecretTicket{
		Username: "alice", UserID: acct.ID, TGUserID: 701, Epoch: acct.SessionEpoch, TOTPHash: acct.TOTPFingerprint,
		Cluster: clusters.DefaultID, Namespace: "default", Name: "app-secret",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Sanity check: window is valid before TOTP replacement.
	if _, valid, err := e.app.alerts.ValidateWindow(t.Context(), "alice", 701, acct.ID, acct.SessionEpoch, acct.TOTPFingerprint); err != nil || !valid {
		t.Fatalf("window should be valid before TOTP change: valid=%v err=%v", valid, err)
	}

	// Replace alice's TOTP via the self-service routes.
	rb := alice.post("/api/auth/totp/change/begin", `{}`)
	if rb.status != http.StatusOK {
		t.Fatalf("begin: %d %s", rb.status, rb.body)
	}
	newSecret, _ := rb.json()["secret"].(string)
	pending, _ := rb.json()["pending"].(string)
	finBody, _ := json.Marshal(map[string]string{"pending": pending, "code": e.code(newSecret)})
	rf := alice.post("/api/auth/totp/change/finish", string(finBody))
	if rf.status != http.StatusOK {
		t.Fatalf("finish: %d %s", rf.status, rf.body)
	}

	// Window MUST now be invalid because both TOTPFingerprint and SessionEpoch changed.
	if _, valid, err := e.app.alerts.ValidateWindow(t.Context(), "alice", 701, acct.ID, acct.SessionEpoch, acct.TOTPFingerprint); err != nil || valid {
		t.Fatalf("window survived TOTP replacement: valid=%v err=%v", valid, err)
	}

	// Redeeming the pending Secret ticket MUST be refused with 403 window_invalid.
	rt := e.client().post("/api/auth/telegram-secret", `{"token":"`+tok+`"}`)
	expect(t, rt, http.StatusForbidden, "window_invalid")
}
