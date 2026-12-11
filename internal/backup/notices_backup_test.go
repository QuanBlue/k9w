package backup

import (
	"context"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/alerts"
)

func TestBackupRestorePreservesTelegramNoticesSwitchAndBot(t *testing.T) {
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
	bob, err := s.users.Get(ctx, "bob")
	if err != nil {
		t.Fatal(err)
	}
	code, _, err := alSrc.StartPairing(ctx, "bob", bob.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := alSrc.ClaimPairCodeWithBot(ctx, code, 777, "bob_tg", "Bob", "deadbeef01234567"); err != nil {
		t.Fatal(err)
	}
	if _, err := alSrc.ConfirmPairing(ctx, "bob", bob.ID, 777); err != nil {
		t.Fatal(err)
	}
	if _, changed, err := alSrc.SetSecurityNotices(ctx, "bob", bob.ID, false); err != nil || !changed {
		t.Fatalf("SetSecurityNotices(false): changed=%v err=%v", changed, err)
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
	st, err := alDst.GetPairingStatus(ctx, "bob", bob.ID)
	if err != nil || !st.Paired || st.Pairing == nil {
		t.Fatalf("restored pairing missing: %+v err=%v", st, err)
	}
	if !st.Pairing.MuteSecurity {
		t.Fatalf("restored MuteSecurity=false, want true: %+v", st.Pairing)
	}
	if st.Pairing.Bot != "deadbeef01234567" {
		t.Fatalf("restored Bot=%q, want deadbeef01234567", st.Pairing.Bot)
	}
}
