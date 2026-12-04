package store

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/integrity"
)

// userV1 is the record as releases before passkeys read and wrote it.
type userV1 struct {
	Username           string   `json:"username"`
	ID                 string   `json:"id,omitempty"`
	PasswordHash       string   `json:"passwordHash"`
	Groups             []string `json:"groups"`
	TOTP               TOTP     `json:"totp"`
	RecoveryCodeHashes []string `json:"recoveryCodeHashes"`
	SessionEpoch       uint64   `json:"sessionEpoch"`
	Disabled           bool     `json:"disabled"`
	MustChangePassword bool     `json:"mustChangePassword,omitempty"`
	Ver                uint64   `json:"ver,omitempty"`
	MAC                string   `json:"mac,omitempty"`
}

var testIntegrityKey = func() []byte {
	key := make([]byte, KeySize)
	for i := range key {
		key[i] = byte(i + 1)
	}
	return key
}()

// verifiesAsV1 reports whether an older release would accept the stored record.
func verifiesAsV1(t *testing.T, raw []byte) bool {
	t.Helper()
	var u userV1
	if err := json.Unmarshal(raw, &u); err != nil {
		t.Fatal(err)
	}
	sig := u.MAC
	u.MAC = ""
	return integrity.Verify(testIntegrityKey, userDomain(u.Username), u, sig) == nil
}

func rawRecord(t *testing.T, b Backend, name string) []byte {
	t.Helper()
	snap, err := b.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return snap.Data[name]
}

// A users file written before passkeys loads unchanged, keeps its format until
// an account gets a passkey, and takes the old format again when the last one
// goes.
func TestPasskeyRecordMigration(t *testing.T) {
	ctx := context.Background()
	old := userV1{Username: "ann", ID: "id1", PasswordHash: "h", Groups: []string{"k9w:super-admin"},
		TOTP: TOTP{Enabled: true, SecretEnc: "v1:sealed", LastStep: 5}, RecoveryCodeHashes: []string{"r"}, SessionEpoch: 2, Ver: 3}
	sig, err := integrity.Sign(testIntegrityKey, userDomain("ann"), old)
	if err != nil {
		t.Fatal(err)
	}
	old.MAC = sig
	raw, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "users.json")
	b := NewFileBackend(path)
	snap, err := b.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Save(ctx, snap, map[string][]byte{"ann": raw}); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)

	var bad []string
	s := signedStore(t, b, false, &bad)
	u, err := s.Get(ctx, "ann")
	if err != nil || u.Disabled || u.Schema != 0 || len(u.Passkeys) != 0 || !u.HasSecondFactor() || u.TOTP.LastStep != 5 || len(bad) != 0 {
		t.Fatalf("old record: %+v %v %v", u, err, bad)
	}
	// Reading rewrites nothing.
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatal("a read changed the file")
	}
	// A write without passkeys stays in the old format.
	if _, err := s.Update(ctx, "ann", func(u *User) error { u.SessionEpoch++; return nil }); err != nil {
		t.Fatal(err)
	}
	if r := rawRecord(t, b, "ann"); !verifiesAsV1(t, r) || strings.Contains(string(r), "schema") || strings.Contains(string(r), "passkeys") {
		t.Fatalf("not the old format: %s", r)
	}

	key := Passkey{ID: "abc", Data: "v1:sealed"}
	if _, err := s.Update(ctx, "ann", func(u *User) error {
		u.Passkeys = append(u.Passkeys, key)
		u.Schema = 99 // the store decides the version, not the caller
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	u, err = s.Get(ctx, "ann")
	if err != nil || u.Disabled || u.Schema != UserSchemaPasskeys || !slices.Equal(u.Passkeys, []Passkey{key}) || len(bad) != 0 {
		t.Fatalf("with a passkey: %+v %v %v", u, err, bad)
	}
	// An older release refuses the record rather than reading it in part.
	if verifiesAsV1(t, rawRecord(t, b, "ann")) {
		t.Fatal("an older release would accept the record and drop the passkeys")
	}
	// A clone does not share the list.
	c := u.Clone()
	c.Passkeys[0].ID = "changed"
	if u.Passkeys[0].ID != "abc" {
		t.Fatal("Clone shares passkeys")
	}

	if _, err := s.Update(ctx, "ann", func(u *User) error { u.Passkeys = u.Passkeys[:0]; return nil }); err != nil {
		t.Fatal(err)
	}
	if r := rawRecord(t, b, "ann"); !verifiesAsV1(t, r) {
		t.Fatalf("not the old format again: %s", r)
	}
}

// The passkeys are under the MAC: adding, changing or removing one outside k9w
// disables the account.
func TestTamperedPasskeysAreRefused(t *testing.T) {
	ctx := context.Background()
	for name, change := range map[string]func(m map[string]any){
		"added": func(m map[string]any) {
			m["passkeys"] = append(m["passkeys"].([]any), map[string]any{"id": "evil", "data": "v1:x"})
		},
		"changed": func(m map[string]any) { m["passkeys"].([]any)[0].(map[string]any)["data"] = "v1:other" },
		"removed": func(m map[string]any) { delete(m, "passkeys"); delete(m, "schema") },
	} {
		t.Run(name, func(t *testing.T) {
			b := NewMemoryBackend()
			var bad []string
			s := signedStore(t, b, false, &bad)
			if err := s.Create(ctx, User{Username: "ann", PasswordHash: "h", Passkeys: []Passkey{{ID: "abc", Data: "v1:sealed"}}}); err != nil {
				t.Fatal(err)
			}
			edit(t, b, "ann", change)
			u, err := s.Get(ctx, "ann")
			if err != nil || !u.Disabled || len(u.Passkeys) != 0 || !slices.Equal(bad, []string{"ann"}) {
				t.Fatalf("%+v %v %v", u, err, bad)
			}
		})
	}
}

// A record of a format newer than this build knows is refused even with a
// valid MAC, and never written back.
func TestNewerRecordFormatIsRefused(t *testing.T) {
	ctx := context.Background()
	for _, signed := range []bool{true, false} {
		b := NewMemoryBackend()
		var bad []string
		s := NewUserStore(b)
		if signed {
			s = signedStore(t, b, false, &bad)
		}
		rec := User{Username: "ann", PasswordHash: "h", Groups: []string{"k9w:super-admin"}, Ver: 1, Schema: UserSchemaLatest + 1}
		sig, err := integrity.Sign(testIntegrityKey, userDomain("ann"), rec)
		if err != nil {
			t.Fatal(err)
		}
		rec.MAC = sig
		raw, _ := json.Marshal(rec)
		snap, _ := b.Load(ctx)
		if err := b.Save(ctx, snap, map[string][]byte{"ann": raw}); err != nil {
			t.Fatal(err)
		}
		u, err := s.Get(ctx, "ann")
		if err != nil || !u.Disabled || len(u.Groups) != 0 {
			t.Fatalf("signed %v: %+v %v", signed, u, err)
		}
		if signed && !slices.Equal(bad, []string{"ann"}) {
			t.Fatalf("violations %v", bad)
		}
		if _, err := s.Update(ctx, "ann", func(*User) error { return nil }); !errors.Is(err, ErrIntegrity) {
			t.Fatalf("signed %v: update %v", signed, err)
		}
		if string(rawRecord(t, b, "ann")) != string(raw) {
			t.Fatal("the record was rewritten")
		}
	}
}
