package backup

import (
	"context"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/alerts"
	"github.com/QuanBlue/k9w/internal/clusters"
)

func TestBackupRestorePreservesMattermostConfigTokenAndDualPairing(t *testing.T) {
	ctx := context.Background()
	src := localEnv(t)
	s := seed(t, src, "a")

	alSrc, err := alerts.New(alerts.Options{
		Backend:  src.Backends[PartAlerts],
		TokenKey: s.keys.AI,
		Now:      func() time.Time { return t0 },
	})
	if err != nil {
		t.Fatal(err)
	}
	const (
		chanID = "a1b2c3d4e5f6g7h8i9j0k1l2m3"
		mmTok  = "mm-backup-secret-token-value-1234"
		mmUID  = "usrid000000000000000000001"
	)
	if err := alSrc.SetMattermost(ctx, clusters.DefaultID, alerts.MMConfigInput{
		APIURL:    "https://chat.example.com",
		WSURL:     "wss://ws.example.com/api/v4/websocket",
		ChannelID: chanID,
		Token:     mmTok,
	}, "root"); err != nil {
		t.Fatalf("SetMattermost: %v", err)
	}
	st := alerts.DefaultSettings()
	st.Delivery = alerts.ChannelBoth
	if _, err := alSrc.PutSettings(ctx, clusters.DefaultID, st); err != nil {
		t.Fatalf("PutSettings: %v", err)
	}
	bob, err := s.users.Get(ctx, "bob")
	if err != nil {
		t.Fatal(err)
	}
	code, _, err := alSrc.StartPairing(ctx, "bob", bob.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := alSrc.ClaimMMPairCode(ctx, code, mmUID, "bob_mm", "aabbccdd11223344"); err != nil {
		t.Fatal(err)
	}
	if _, err := alSrc.ConfirmMMPairing(ctx, "bob", bob.ID, mmUID); err != nil {
		t.Fatal(err)
	}

	raw, _ := export(t, src, ExportOptions{})
	bundle := open(t, raw)

	dst := localEnv(t)
	_ = seed(t, dst, "b")
	var safety memSafety
	if _, err := Restore(ctx, bundle, dst, restoreOpts(t, &safety, &recAudit{})); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	_, restoredKeys, _ := restoredUsers(t, dst)
	alDst, err := alerts.New(alerts.Options{
		Backend:  dst.Backends[PartAlerts],
		TokenKey: restoredKeys.AI,
		Now:      func() time.Time { return t0.Add(time.Hour) },
	})
	if err != nil {
		t.Fatal(err)
	}
	v, err := alDst.View(ctx, clusters.DefaultID)
	if err != nil {
		t.Fatalf("restored View: %v", err)
	}
	if !v.Mattermost.Configured || v.Mattermost.Source != alerts.SourceWeb ||
		v.Mattermost.APIURL != "https://chat.example.com" || v.Mattermost.ChannelID != chanID ||
		v.Settings.Delivery != alerts.ChannelBoth {
		t.Fatalf("restored MM view: %+v settings=%+v", v.Mattermost, v.Settings)
	}
	ps, err := alDst.GetPairingStatus(ctx, "bob", bob.ID)
	if err != nil || !ps.Mattermost.Paired || ps.Mattermost.UserID != mmUID || ps.Mattermost.Username != "bob_mm" {
		t.Fatalf("restored MM pairing: %+v err=%v", ps, err)
	}
}
