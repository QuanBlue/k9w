package alerts

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

func newPrivateEnv(t *testing.T, key []byte) *env {
	t.Helper()
	if key == nil {
		key = bytes.Repeat([]byte{0x42}, store.KeySize)
	}
	return newEnv(t, func(o *Options) {
		o.TokenKey = key
	})
}

func TestPrivateCheckAcceptsAndRejectsKey(t *testing.T) {
	e := newPrivateEnv(t, nil)
	if _, _, err := e.s.StartPairing(t.Context(), "alice", "uid-1"); err != nil {
		t.Fatal(err)
	}
	snap, err := e.s.o.Backend.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := Check(snap.Data); err != nil {
		t.Fatalf("Check valid private key: %v", err)
	}
	if err := Check(map[string][]byte{keyPrivate: []byte("{")}); err == nil {
		t.Fatal("Check accepted corrupt private key")
	}
}

func TestPrivateNoTokenKey(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.TokenKey = nil })
	st, err := e.s.GetPairingStatus(t.Context(), "alice", "uid-1")
	if err != nil || st.Available {
		t.Fatalf("GetPairingStatus without key: %+v %v", st, err)
	}
	list, err := e.s.ListPairings(t.Context())
	if err != nil || len(list) != 0 {
		t.Fatalf("ListPairings without key: %+v %v", list, err)
	}
	if _, _, err := e.s.StartPairing(t.Context(), "alice", "uid-1"); !errors.Is(err, ErrNoTokenKey) {
		t.Fatalf("StartPairing without key: %v", err)
	}
	if _, err := e.s.readPrivate(t.Context()); !errors.Is(err, ErrNoTokenKey) {
		t.Fatalf("readPrivate without key: %v", err)
	}
	if _, err := e.s.openPrivateData(nil); !errors.Is(err, ErrNoTokenKey) {
		t.Fatalf("openPrivateData without key: %v", err)
	}
	// Invalid key length fails Seal -> ErrNoTokenKey.
	eBad := newPrivateEnv(t, []byte("short-key"))
	if _, _, err := eBad.s.StartPairing(t.Context(), "alice", "uid-1"); !errors.Is(err, ErrNoTokenKey) {
		t.Fatalf("StartPairing short key: %v", err)
	}
}

func TestPrivateTamperingRefusesNeverResets(t *testing.T) {
	ctx := t.Context()
	key1 := bytes.Repeat([]byte{0x11}, store.KeySize)
	key2 := bytes.Repeat([]byte{0x22}, store.KeySize)
	wrongAAD, _ := store.Seal(key1, tokenAAD("default"), []byte(`{}`))
	wrongKey, _ := store.Seal(key2, privateAAD, []byte(`{}`))
	badPlain, _ := store.Seal(key1, privateAAD, []byte(`not-json`))
	goodSealed, _ := store.Seal(key1, privateAAD, []byte(`{}`))
	flipped := append([]byte(nil), goodSealed...)
	flipped[len(flipped)-1] ^= 0xff

	marshal := func(r sealedRecord) []byte {
		b, _ := json.Marshal(r)
		return b
	}

	cases := []struct {
		name string
		raw  []byte
	}{
		{"corrupt_wrapper", []byte("{")},
		{"wrong_version", marshal(sealedRecord{V: 99, Sealed: goodSealed})},
		{"empty_sealed", marshal(sealedRecord{V: privateRecordVersion})},
		{"flipped_ciphertext", marshal(sealedRecord{V: privateRecordVersion, Sealed: flipped})},
		{"wrong_key", marshal(sealedRecord{V: privateRecordVersion, Sealed: wrongKey})},
		{"wrong_aad", marshal(sealedRecord{V: privateRecordVersion, Sealed: wrongAAD})},
		{"corrupt_plaintext", marshal(sealedRecord{V: privateRecordVersion, Sealed: badPlain})},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := store.NewMemoryBackend()
			snap, _ := b.Load(ctx)
			if err := b.Save(ctx, snap, map[string][]byte{keyPrivate: tc.raw}); err != nil {
				t.Fatal(err)
			}
			e := newEnv(t, func(o *Options) {
				o.Backend = b
				o.TokenKey = key1
			})
			if _, err := e.s.GetPairingStatus(ctx, "alice", "uid-1"); !errors.Is(err, ErrPrivateCorrupt) {
				t.Fatalf("GetPairingStatus: got %v, want ErrPrivateCorrupt", err)
			}
			if _, err := e.s.ListPairings(ctx); !errors.Is(err, ErrPrivateCorrupt) {
				t.Fatalf("ListPairings: got %v, want ErrPrivateCorrupt", err)
			}
			if _, _, err := e.s.StartPairing(ctx, "alice", "uid-1"); !errors.Is(err, ErrPrivateCorrupt) {
				t.Fatalf("StartPairing: got %v, want ErrPrivateCorrupt", err)
			}
			if _, err := e.s.ConsumeSecretTicket(ctx, "any"); !errors.Is(err, ErrPrivateCorrupt) {
				t.Fatalf("ConsumeSecretTicket: got %v, want ErrPrivateCorrupt", err)
			}
			// Verify the tampered record was NOT silently overwritten or cleared.
			after, _ := b.Load(ctx)
			if !bytes.Equal(after.Data[keyPrivate], tc.raw) {
				t.Fatal("tampered record was modified instead of failing closed")
			}
		})
	}
}

func TestPrivatePairingLifecycleAndSecurity(t *testing.T) {
	ctx := t.Context()
	e := newPrivateEnv(t, nil)

	// Empty list & status.
	if list, err := e.s.ListPairings(ctx); err != nil || len(list) != 0 {
		t.Fatalf("empty ListPairings: %+v %v", list, err)
	}
	if _, ok, err := e.s.PairingByTG(ctx, 100); err != nil || ok {
		t.Fatalf("empty PairingByTG: %v %v", ok, err)
	}
	// Cancel when no pending is a no-op.
	if err := e.s.CancelPairing(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	// Unpair when nothing exists is a no-op.
	if _, existed, err := e.s.Unpair(ctx, "alice"); err != nil || existed {
		t.Fatalf("unpair empty: %v %v", existed, err)
	}
	// Confirm with no pending fails.
	if _, err := e.s.ConfirmPairing(ctx, "alice", "uid-1", 0); !errors.Is(err, ErrNoPendingPair) {
		t.Fatalf("confirm none: %v", err)
	}

	// Start pairing: code has >= 50 random bits (12 base32 chars = 56 bits) and is never stored in clear.
	code, exp, err := e.s.StartPairing(ctx, "alice", "uid-1")
	if err != nil {
		t.Fatal(err)
	}
	if norm := normalizePairCode(code); len(norm) < 12 || exp.Sub(e.clock.now()) != pairCodeTTL {
		t.Fatalf("pair code %q norm=%q ttl=%v", code, norm, exp.Sub(e.clock.now()))
	}
	snap, _ := e.s.o.Backend.Load(ctx)
	if bytes.Contains(snap.Data[keyPrivate], []byte(code)) || bytes.Contains(snap.Data[keyPrivate], []byte(normalizePairCode(code))) {
		t.Fatal("pair code leaked into raw backend")
	}
	// Also verify decrypted plaintext stores SHA-256 only.
	var rec sealedRecord
	_ = json.Unmarshal(snap.Data[keyPrivate], &rec)
	plain, _ := store.Open(e.s.o.TokenKey, privateAAD, rec.Sealed)
	if bytes.Contains(plain, []byte(normalizePairCode(code))) {
		t.Fatal("pair code stored in plaintext inside sealed record")
	}

	// Status shows waiting pending pair; confirming before claim fails.
	st, err := e.s.GetPairingStatus(ctx, "alice", "uid-1")
	if err != nil || !st.Available || st.Paired || st.Pending == nil || st.Pending.Claimed {
		t.Fatalf("waiting status: %+v %v", st, err)
	}
	if _, err := e.s.ConfirmPairing(ctx, "alice", "uid-1", 0); !errors.Is(err, ErrPairNotClaimed) {
		t.Fatalf("confirm unclaimed: %v", err)
	}

	// Attacker claims code, but user does NOT confirm: attacker is never paired.
	attacker := tgUser{ID: 666, Username: "eve", FirstName: "Eve"}
	gotUser, _, err := e.s.ClaimPairCode(ctx, strings.ToLower(strings.ReplaceAll(code, "-", " ")), attacker.ID, attacker.Username, attacker.display())
	if err != nil || gotUser != "alice" {
		t.Fatalf("claim: %q %v", gotUser, err)
	}
	// Code is single-use: second claim with same code fails.
	if _, _, err := e.s.ClaimPairCode(ctx, code, 777, "", ""); !errors.Is(err, ErrNoPendingPair) {
		t.Fatalf("second claim: %v", err)
	}
	// Status shows attacker's Telegram info; attacker is NOT in Pairings.
	st, _ = e.s.GetPairingStatus(ctx, "alice", "uid-1")
	if st.Paired || st.Pending == nil || !st.Pending.Claimed || st.Pending.ClaimedTG != 666 || st.Pending.ClaimedTGUser != "eve" {
		t.Fatalf("claimed status: %+v", st)
	}
	if _, ok, _ := e.s.PairingByTG(ctx, 666); ok {
		t.Fatal("unconfirmed Telegram account is paired")
	}
	// Confirming with mismatched expectedTGUserID fails.
	if _, err := e.s.ConfirmPairing(ctx, "alice", "uid-1", 100); !errors.Is(err, ErrPairMismatch) {
		t.Fatalf("mismatch confirm: %v", err)
	}
	// User cancels the attacker's claim.
	if err := e.s.CancelPairing(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	st, _ = e.s.GetPairingStatus(ctx, "alice", "uid-1")
	if st.Pending != nil {
		t.Fatalf("pending survived cancel: %+v", st.Pending)
	}

	// Pair code expiry (10 minutes).
	codeExp, _, err := e.s.StartPairing(ctx, "alice", "uid-1")
	if err != nil {
		t.Fatal(err)
	}
	e.clock.add(10*time.Minute + time.Second)
	if _, _, err := e.s.ClaimPairCode(ctx, codeExp, 100, "", ""); !errors.Is(err, ErrNoPendingPair) {
		t.Fatalf("expired pair code: %v", err)
	}

	// Real pairing flow: start -> claim -> confirm.
	aliceTG := tgUser{ID: 100, Username: "alice_tg", FirstName: "Alice"}
	code2, _, err := e.s.StartPairing(ctx, "alice", "uid-1")
	if err != nil {
		t.Fatal(err)
	}
	if u, _, err := e.s.ClaimPairCode(ctx, code2, aliceTG.ID, aliceTG.Username, aliceTG.display()); err != nil || u != "alice" {
		t.Fatalf("claim alice: %q %v", u, err)
	}
	p, err := e.s.ConfirmPairing(ctx, "alice", "uid-1", 100)
	if err != nil || p.TGUserID != 100 || p.Username != "alice" || p.TGUsername != "alice_tg" {
		t.Fatalf("confirm alice: %+v %v", p, err)
	}
	// Already paired: cannot start or confirm again; same TG cannot claim another user's code.
	if _, _, err := e.s.StartPairing(ctx, "alice", "uid-1"); !errors.Is(err, ErrAlreadyPaired) {
		t.Fatalf("start while paired: %v", err)
	}
	if _, err := e.s.ConfirmPairing(ctx, "alice", "uid-1", 100); !errors.Is(err, ErrAlreadyPaired) {
		t.Fatalf("confirm while paired: %v", err)
	}
	codeBob, _, err := e.s.StartPairing(ctx, "bob", "uid-2")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.s.ClaimPairCode(ctx, codeBob, aliceTG.ID, aliceTG.Username, aliceTG.display()); !errors.Is(err, ErrAlreadyPaired) {
		t.Fatalf("already-paired TG claimed bob's code: %v", err)
	}
	// Race where two users claim same TG before either confirms: second confirm gets ErrAlreadyPaired.
	codeC1, _, _ := e.s.StartPairing(ctx, "carol", "uid-3")
	codeC2, _, _ := e.s.StartPairing(ctx, "dave", "uid-4")
	tgShared := tgUser{ID: 300, Username: "shared"}
	if _, _, err := e.s.ClaimPairCode(ctx, codeC1, tgShared.ID, tgShared.Username, tgShared.display()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.s.ClaimPairCode(ctx, codeC2, tgShared.ID, tgShared.Username, tgShared.display()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.ConfirmPairing(ctx, "carol", "uid-3", 300); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.ConfirmPairing(ctx, "dave", "uid-4", 300); !errors.Is(err, ErrAlreadyPaired) {
		t.Fatalf("second confirm same TG: %v", err)
	}

	// PairingByTG, GetPairingStatus, ListPairings.
	if got, ok, err := e.s.PairingByTG(ctx, 100); err != nil || !ok || got.Username != "alice" {
		t.Fatalf("PairingByTG: %+v %v %v", got, ok, err)
	}
	if st, err := e.s.GetPairingStatus(ctx, "alice", "uid-1"); err != nil || !st.Paired || st.Pairing.TGUserID != 100 {
		t.Fatalf("GetPairingStatus paired: %+v %v", st, err)
	}
	// Recreated account with different UID does not match old pairing.
	if st, err := e.s.GetPairingStatus(ctx, "alice", "uid-new"); err != nil || st.Paired {
		t.Fatalf("different UID matched pairing: %+v %v", st, err)
	}
	if list, err := e.s.ListPairings(ctx); err != nil || len(list) != 2 {
		t.Fatalf("ListPairings: %+v %v", list, err)
	}

	// Unpair clears pairing, window, tickets, requests, pending reqs, convs.
	_, _ = e.s.OpenAuthWindow(ctx, AuthWindow{Username: "alice", TGUserID: 100, UserID: "uid-1", Epoch: 1, TOTPHash: "h"})
	req, _ := e.s.CreateSecretRequest(ctx, SecretRequest{TGUserID: 100, BotHash: "b1", Cluster: "default", Namespace: "app", Name: "db"})
	_ = e.s.SetPendingRequest(ctx, 100, "b1", req.ID)
	_ = e.s.SetPrivateConv(ctx, 100, "b1", "default", "conv-1")
	tok, _, _ := e.s.CreateSecretTicket(ctx, SecretTicket{Username: "alice", TGUserID: 100, Cluster: "default", Namespace: "app", Name: "db"})

	removed, existed, err := e.s.Unpair(ctx, "alice")
	if err != nil || !existed || removed.TGUserID != 100 {
		t.Fatalf("Unpair: %+v %v %v", removed, existed, err)
	}
	if _, ok, _ := e.s.GetAuthWindow(ctx, "alice"); ok {
		t.Fatal("window survived unpair")
	}
	if _, err := e.s.ConsumeSecretTicket(ctx, tok); !errors.Is(err, ErrInvalidTicket) {
		t.Fatalf("ticket survived unpair: %v", err)
	}
	if _, ok, _ := e.s.GetSecretRequest(ctx, req.ID); ok {
		t.Fatal("request survived unpair")
	}
	if _, ok, _ := e.s.GetPrivateConv(ctx, 100, "b1"); ok {
		t.Fatal("private conv survived unpair")
	}
	// dropTGState(0) is a no-op (coverage).
	dropTGState(&privateState{}, 0)
}

func TestPrivatePairCodeRateLimit(t *testing.T) {
	ctx := t.Context()
	e := newPrivateEnv(t, nil)
	_, _, _ = e.s.StartPairing(ctx, "alice", "uid-1")
	guesser := tgUser{ID: 999, Username: "guesser"}

	for i := range failLimit - 1 {
		_, _, err := e.s.ClaimPairCode(ctx, "WRONG-CODE-0000", guesser.ID, guesser.Username, guesser.display())
		if !errors.Is(err, ErrNoPendingPair) {
			t.Fatalf("attempt %d: got %v, want ErrNoPendingPair", i+1, err)
		}
	}
	// 5th wrong attempt triggers 15-minute lock.
	_, retry, err := e.s.ClaimPairCode(ctx, "WRONG-CODE-0000", guesser.ID, guesser.Username, guesser.display())
	if !errors.Is(err, ErrPrivateRateLimit) || retry != failLockDuration {
		t.Fatalf("5th attempt: retry=%v err=%v", retry, err)
	}
	// 6th attempt immediately refused while locked.
	e.clock.add(5 * time.Minute)
	_, retry, err = e.s.ClaimPairCode(ctx, "WRONG-CODE-0000", guesser.ID, guesser.Username, guesser.display())
	if !errors.Is(err, ErrPrivateRateLimit) || retry != 10*time.Minute {
		t.Fatalf("while locked: retry=%v err=%v", retry, err)
	}
	// After 15 minutes from lock, can try again.
	e.clock.add(10*time.Minute + time.Second)
	_, _, err = e.s.ClaimPairCode(ctx, "WRONG-CODE-0000", guesser.ID, guesser.Username, guesser.display())
	if !errors.Is(err, ErrNoPendingPair) {
		t.Fatalf("after lock expired: %v", err)
	}
}

func TestPrivateOTPLimitWindowAndLock(t *testing.T) {
	ctx := t.Context()
	e := newPrivateEnv(t, nil)

	if locked, _, err := e.s.CheckOTPLock(ctx, "alice"); err != nil || locked {
		t.Fatalf("initial lock: %v %v", locked, err)
	}
	for i := range failLimit - 1 {
		locked, _, err := e.s.RecordOTPFail(ctx, "alice")
		if err != nil || locked {
			t.Fatalf("fail %d: %v %v", i+1, locked, err)
		}
	}
	// 5th wrong OTP locks for 15 minutes.
	locked, retry, err := e.s.RecordOTPFail(ctx, "alice")
	if err != nil || !locked || retry != failLockDuration {
		t.Fatalf("5th fail: %v %v %v", locked, retry, err)
	}
	if locked, retry, err := e.s.CheckOTPLock(ctx, "alice"); err != nil || !locked || retry != failLockDuration {
		t.Fatalf("CheckOTPLock: %v %v %v", locked, retry, err)
	}
	// Another RecordOTPFail while locked keeps lock without error.
	if locked, _, err := e.s.RecordOTPFail(ctx, "alice"); err != nil || !locked {
		t.Fatalf("RecordOTPFail while locked: %v %v", locked, err)
	}
	// Lock expires after 15 minutes.
	e.clock.add(15*time.Minute + time.Second)
	if locked, _, err := e.s.CheckOTPLock(ctx, "alice"); err != nil || locked {
		t.Fatalf("after expiry: %v %v", locked, err)
	}

	// Open window (fixed 30 min) clears fails and expires after 30m.
	_, _, _ = e.s.RecordOTPFail(ctx, "alice")
	w, err := e.s.OpenAuthWindow(ctx, AuthWindow{Username: "alice", TGUserID: 100, UserID: "uid-1", Epoch: 2, TOTPHash: "th"})
	if err != nil || w.ExpiresAt.Sub(w.OpenedAt) != authWindowTTL {
		t.Fatalf("OpenAuthWindow: %+v %v", w, err)
	}
	if got, ok, err := e.s.GetAuthWindow(ctx, "alice"); err != nil || !ok || got.Epoch != 2 {
		t.Fatalf("GetAuthWindow: %+v %v %v", got, ok, err)
	}
	// /lock clears window, tickets, pending reqs, convs.
	req, _ := e.s.CreateSecretRequest(ctx, SecretRequest{TGUserID: 100, BotHash: "b1", Cluster: "default", Namespace: "app", Name: "s"})
	_ = e.s.SetPendingRequest(ctx, 100, "b1", req.ID)
	_ = e.s.SetPrivateConv(ctx, 100, "b1", "default", "c1")
	tok, _, _ := e.s.CreateSecretTicket(ctx, SecretTicket{Username: "alice", TGUserID: 100, Cluster: "default", Namespace: "app", Name: "s"})

	had, err := e.s.LockWindow(ctx, "alice", 100)
	if err != nil || !had {
		t.Fatalf("LockWindow: %v %v", had, err)
	}
	// Second /lock is a no-op.
	had, err = e.s.LockWindow(ctx, "alice", 100)
	if err != nil || had {
		t.Fatalf("LockWindow second: %v %v", had, err)
	}
	if _, err := e.s.ConsumeSecretTicket(ctx, tok); !errors.Is(err, ErrInvalidTicket) {
		t.Fatalf("ticket survived lock: %v", err)
	}
	// Expiry after 30 minutes.
	_, _ = e.s.OpenAuthWindow(ctx, AuthWindow{Username: "alice", TGUserID: 100})
	e.clock.add(30*time.Minute + time.Second)
	if _, ok, err := e.s.GetAuthWindow(ctx, "alice"); err != nil || ok {
		t.Fatalf("window survived 30m: %v %v", ok, err)
	}
}

func TestPrivateRequestsAndPrivateConvs(t *testing.T) {
	ctx := t.Context()
	e := newPrivateEnv(t, nil)

	// Multi-cluster choice request.
	req, err := e.s.CreateSecretRequest(ctx, SecretRequest{
		TGUserID: 100, BotHash: "b1", Choices: []string{"default", "prod"}, Namespace: "app", Name: "db",
	})
	if err != nil || req.ID == "" {
		t.Fatalf("CreateSecretRequest: %+v %v", req, err)
	}
	// Wrong user, wrong bot, bad index all refused.
	if _, ok, _ := e.s.PickSecretRequestCluster(ctx, req.ID, 200, "b1", 0); ok {
		t.Fatal("wrong user picked cluster")
	}
	if _, ok, _ := e.s.PickSecretRequestCluster(ctx, req.ID, 100, "b2", 0); ok {
		t.Fatal("wrong bot picked cluster")
	}
	if _, ok, _ := e.s.PickSecretRequestCluster(ctx, req.ID, 100, "b1", 9); ok {
		t.Fatal("bad index picked cluster")
	}
	picked, ok, err := e.s.PickSecretRequestCluster(ctx, req.ID, 100, "b1", 1)
	if err != nil || !ok || picked.Cluster != "prod" {
		t.Fatalf("PickSecretRequestCluster: %+v %v %v", picked, ok, err)
	}
	// Cannot pick again.
	if _, ok, _ := e.s.PickSecretRequestCluster(ctx, req.ID, 100, "b1", 0); ok {
		t.Fatal("picked twice")
	}

	// Pending request set/take.
	if err := e.s.SetPendingRequest(ctx, 100, "b1", "missing"); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := e.s.TakePendingRequest(ctx, 100, "b1"); err != nil || ok {
		t.Fatalf("take empty pending: %v %v", ok, err)
	}
	if err := e.s.SetPendingRequest(ctx, 100, "b1", req.ID); err != nil {
		t.Fatal(err)
	}
	got, ok, err := e.s.TakePendingRequest(ctx, 100, "b1")
	if err != nil || !ok || got.ID != req.ID || got.Cluster != "prod" {
		t.Fatalf("TakePendingRequest: %+v %v %v", got, ok, err)
	}
	// Second take returns false.
	if _, ok, _ := e.s.TakePendingRequest(ctx, 100, "b1"); ok {
		t.Fatal("pending req taken twice")
	}
	// Request expires after 15 minutes; pending req pointing to it is pruned too.
	req2, _ := e.s.CreateSecretRequest(ctx, SecretRequest{TGUserID: 100, BotHash: "b1", Cluster: "prod", Namespace: "app", Name: "db2"})
	_ = e.s.SetPendingRequest(ctx, 100, "b1", req2.ID)
	e.clock.add(15*time.Minute + time.Second)
	if _, ok, err := e.s.GetSecretRequest(ctx, req.ID); err != nil || ok {
		t.Fatalf("request survived 15m: %v %v", ok, err)
	}
	if _, ok, err := e.s.TakePendingRequest(ctx, 100, "b1"); err != nil || ok {
		t.Fatalf("expired pending req survived prune: %v %v", ok, err)
	}

	// Private convs: set, get, clear, expiry.
	if err := e.s.ClearPrivateConv(ctx, 100, "b1"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.SetPrivateConv(ctx, 100, "b1", "prod", "conv-7"); err != nil {
		t.Fatal(err)
	}
	c, ok, err := e.s.GetPrivateConv(ctx, 100, "b1")
	if err != nil || !ok || c.Cluster != "prod" || c.Conv != "conv-7" {
		t.Fatalf("GetPrivateConv: %+v %v %v", c, ok, err)
	}
	if err := e.s.ClearPrivateConv(ctx, 100, "b1"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := e.s.GetPrivateConv(ctx, 100, "b1"); ok {
		t.Fatal("conv survived clear")
	}
	_ = e.s.SetPrivateConv(ctx, 100, "b1", "prod", "conv-8")
	e.clock.add(activeConvTTL + time.Second)
	if _, ok, _ := e.s.GetPrivateConv(ctx, 100, "b1"); ok {
		t.Fatal("conv survived TTL")
	}
}

func TestPrivateTicketExpiryAndConcurrentDoubleUse(t *testing.T) {
	ctx := t.Context()
	e := newPrivateEnv(t, nil)

	// Empty and unknown tokens fail identically.
	if _, err := e.s.ConsumeSecretTicket(ctx, ""); !errors.Is(err, ErrInvalidTicket) {
		t.Fatalf("empty token: %v", err)
	}
	if _, err := e.s.ConsumeSecretTicket(ctx, "unknown"); !errors.Is(err, ErrInvalidTicket) {
		t.Fatalf("unknown token: %v", err)
	}

	// 32 random bytes, SHA-256 only in store, 60s expiry.
	tok, exp, err := e.s.CreateSecretTicket(ctx, SecretTicket{
		Username: "alice", TGUserID: 100, Cluster: "default", Namespace: "app", Name: "db",
	})
	if err != nil {
		t.Fatal(err)
	}
	rawBytes, err := base64.RawURLEncoding.DecodeString(tok)
	if err != nil || len(rawBytes) != 32 || exp.Sub(e.clock.now()) != secretTicketTTL {
		t.Fatalf("ticket token len=%d ttl=%v err=%v", len(rawBytes), exp.Sub(e.clock.now()), err)
	}
	snap, _ := e.s.o.Backend.Load(ctx)
	var rec sealedRecord
	_ = json.Unmarshal(snap.Data[keyPrivate], &rec)
	plain, _ := store.Open(e.s.o.TokenKey, privateAAD, rec.Sealed)
	if bytes.Contains(snap.Data[keyPrivate], []byte(tok)) || bytes.Contains(plain, []byte(tok)) {
		t.Fatal("plaintext ticket token stored")
	}

	// Expiry after 60s.
	e.clock.add(61 * time.Second)
	if _, err := e.s.ConsumeSecretTicket(ctx, tok); !errors.Is(err, ErrInvalidTicket) {
		t.Fatalf("expired ticket consumed: %v", err)
	}

	// Concurrent double use: 12 goroutines race to redeem the exact same ticket.
	// Exactly ONE must succeed; all others must get ErrInvalidTicket.
	for round := range 5 {
		tok, _, err := e.s.CreateSecretTicket(ctx, SecretTicket{
			Username: "alice", TGUserID: 100, Cluster: "default", Namespace: "app", Name: fmt.Sprintf("db-%d", round),
		})
		if err != nil {
			t.Fatal(err)
		}
		const n = 12
		var wins atomic.Int32
		var invalid atomic.Int32
		var otherErr atomic.Int32
		start := make(chan struct{})
		var wg sync.WaitGroup
		for range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				got, err := e.s.ConsumeSecretTicket(ctx, tok)
				switch {
				case err == nil && got.Name == fmt.Sprintf("db-%d", round):
					wins.Add(1)
				case errors.Is(err, ErrInvalidTicket):
					invalid.Add(1)
				default:
					otherErr.Add(1)
				}
			}()
		}
		close(start)
		wg.Wait()
		if wins.Load() != 1 || invalid.Load() != n-1 || otherErr.Load() != 0 {
			t.Fatalf("round %d: wins=%d invalid=%d other=%d", round, wins.Load(), invalid.Load(), otherErr.Load())
		}
	}
}

// conflictBackend fails Save with ErrConflict until failSaves runs out.
type conflictBackend struct {
	inner     store.Backend
	loadErr   error
	nilData   bool
	failSaves int
}

func (c *conflictBackend) Load(ctx context.Context) (store.Snapshot, error) {
	if c.loadErr != nil {
		return store.Snapshot{}, c.loadErr
	}
	if c.nilData {
		snap, err := c.inner.Load(ctx)
		snap.Data = nil
		return snap, err
	}
	return c.inner.Load(ctx)
}

func (c *conflictBackend) Save(ctx context.Context, prev store.Snapshot, data map[string][]byte) error {
	if c.failSaves > 0 {
		c.failSaves--
		return store.ErrConflict
	}
	return c.inner.Save(ctx, prev, data)
}

func TestPrivateBoundsPruningAndErrors(t *testing.T) {
	ctx := t.Context()
	e := newPrivateEnv(t, nil)

	// Fill bounds directly via mutatePrivate and exercise every bound check & eviction.
	err := e.s.mutatePrivate(ctx, func(st *privateState, now time.Time) error {
		st.PendingPairs = make(map[string]PendingPair, maxPendingPairs)
		for i := range maxPendingPairs {
			st.PendingPairs[fmt.Sprintf("u%d", i)] = PendingPair{Username: fmt.Sprintf("u%d", i), CodeHash: "h", ExpiresAt: now.Add(time.Minute)}
		}
		st.Pairings = make(map[string]Pairing, maxPairings)
		for i := range maxPairings {
			st.Pairings[fmt.Sprintf("p%d", i)] = Pairing{Username: fmt.Sprintf("p%d", i), TGUserID: int64(i + 1), PairedAt: now}
		}
		st.PairFails = make(map[string]failCounter, maxFailCounters)
		st.OTPFails = make(map[string]failCounter, maxFailCounters)
		for i := range maxFailCounters {
			st.PairFails[strconv.Itoa(i+1)] = failCounter{Fails: []time.Time{now}}
			st.OTPFails[fmt.Sprintf("o%d", i)] = failCounter{Fails: []time.Time{now}}
		}
		st.Windows = make(map[string]AuthWindow, maxWindows)
		for i := range maxWindows {
			st.Windows[fmt.Sprintf("w%d", i)] = AuthWindow{Username: fmt.Sprintf("w%d", i), ExpiresAt: now.Add(time.Duration(i+1) * time.Second)}
		}
		st.Requests = make(map[string]SecretRequest, maxSecretRequests)
		for i := range maxSecretRequests {
			st.Requests[fmt.Sprintf("r%d", i)] = SecretRequest{ID: fmt.Sprintf("r%d", i), ExpiresAt: now.Add(time.Duration(i+1) * time.Second)}
		}
		st.Tickets = make(map[string]SecretTicket, maxSecretTickets)
		for i := range maxSecretTickets {
			st.Tickets[fmt.Sprintf("t%d", i)] = SecretTicket{TokenHash: fmt.Sprintf("t%d", i), ExpiresAt: now.Add(time.Duration(i+1) * time.Second)}
		}
		st.PrivateConvs = make(map[string]PrivateConv, maxPrivateConvs)
		for i := range maxPrivateConvs {
			st.PrivateConvs[fmt.Sprintf("c%d", i)] = PrivateConv{Conv: "c", ActiveAt: now.Add(time.Duration(i) * time.Millisecond)}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.s.StartPairing(ctx, "extra", "uid"); !errors.Is(err, ErrPrivateFull) {
		t.Fatalf("full pending pairs: %v", err)
	}
	if _, _, err := e.s.ClaimPairCode(ctx, "NOPE", 999999, "", ""); !errors.Is(err, ErrPrivateRateLimit) {
		t.Fatalf("full pair fails: %v", err)
	}
	if locked, _, err := e.s.RecordOTPFail(ctx, "extra-otp"); err != nil || !locked {
		t.Fatalf("full otp fails: %v %v", locked, err)
	}
	// Eviction of oldest on Windows, Requests, Tickets, PrivateConvs.
	if _, err := e.s.OpenAuthWindow(ctx, AuthWindow{Username: "w-new"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.CreateSecretRequest(ctx, SecretRequest{TGUserID: 1, BotHash: "b"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.s.CreateSecretTicket(ctx, SecretTicket{Username: "u"}); err != nil {
		t.Fatal(err)
	}
	if err := e.s.SetPrivateConv(ctx, 1, "b", "default", "new"); err != nil {
		t.Fatal(err)
	}
	// Full pairings bound on ConfirmPairing: replace one pending pair with claimed TG and confirm.
	_ = e.s.mutatePrivate(ctx, func(st *privateState, now time.Time) error {
		st.PendingPairs["new-user"] = PendingPair{Username: "new-user", ClaimedTG: 999999, ExpiresAt: now.Add(time.Minute)}
		return nil
	})
	if _, err := e.s.ConfirmPairing(ctx, "new-user", "", 999999); !errors.Is(err, ErrPrivateFull) {
		t.Fatalf("full pairings: %v", err)
	}

	// Backend errors: Load error, CAS conflict exhaustion, cancelled context.
	cb := &conflictBackend{inner: store.NewMemoryBackend(), loadErr: errors.New("boom")}
	eErr := newEnv(t, func(o *Options) {
		o.Backend = cb
		o.TokenKey = bytes.Repeat([]byte{0x33}, store.KeySize)
	})
	if _, err := eErr.s.GetPairingStatus(ctx, "a", ""); err == nil {
		t.Fatal("expected load error")
	}
	if _, _, err := eErr.s.PairingByTG(ctx, 1); err == nil {
		t.Fatal("expected PairingByTG load error")
	}
	if _, _, err := eErr.s.CheckOTPLock(ctx, "a"); err == nil {
		t.Fatal("expected CheckOTPLock load error")
	}
	if _, _, err := eErr.s.GetAuthWindow(ctx, "a"); err == nil {
		t.Fatal("expected GetAuthWindow load error")
	}
	if _, _, err := eErr.s.GetSecretRequest(ctx, "x"); err == nil {
		t.Fatal("expected GetSecretRequest load error")
	}
	if _, _, err := eErr.s.GetPrivateConv(ctx, 1, "b"); err == nil {
		t.Fatal("expected GetPrivateConv load error")
	}
	if _, _, err := eErr.s.ClaimPairCode(ctx, "x", 1, "", ""); err == nil {
		t.Fatal("expected ClaimPairCode load error")
	}
	if _, _, err := eErr.s.CreateSecretTicket(ctx, SecretTicket{}); err == nil {
		t.Fatal("expected CreateSecretTicket load error")
	}

	cb.loadErr = nil
	cb.nilData = true
	if _, _, err := eErr.s.StartPairing(ctx, "a", ""); err != nil {
		t.Fatalf("nilData StartPairing: %v", err)
	}
	cb.nilData = false
	cb.failSaves = store.CASAttempts + 1
	if _, _, err := eErr.s.StartPairing(ctx, "a", ""); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("expected conflict exhaustion: %v", err)
	}
	// Cancelled context on CAS backoff.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	cb.failSaves = 1
	if _, _, err := eErr.s.StartPairing(cctx, "a", ""); err == nil {
		t.Fatal("expected context cancel error")
	}
}
