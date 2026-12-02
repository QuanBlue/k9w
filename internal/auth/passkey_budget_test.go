package auth

import (
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/store"
)

// All accounts share one Secret: a passkey that would take the records past
// store.UsersBudget is refused with a clear message, before anything is written.
func TestPasskeyRefusedWhenAccountRecordsAreFull(t *testing.T) {
	h := newOptionalHarness(t, nil)
	h.addUser("ann", viewer, false)
	// room leaves that many bytes under the budget with a record of padding.
	room := func(left int) {
		t.Helper()
		_ = h.users.Delete(t.Context(), "padding")
		size, err := store.UsersSize(t.Context(), h.users)
		if err != nil {
			t.Fatal(err)
		}
		// The padding record's own JSON and name take about 400 bytes.
		pad := store.UsersBudget - size - left - 400
		if err := h.users.Create(t.Context(), store.User{Username: "padding", PasswordHash: "x", Disabled: true, Groups: []string{strings.Repeat("g", pad)}}); err != nil {
			t.Fatal(err)
		}
		if got, _ := store.UsersSize(t.Context(), h.users); store.UsersBudget-got < left-300 || store.UsersBudget-got > left+300 {
			t.Fatalf("room %d, wanted about %d", store.UsersBudget-got, left)
		}
	}

	// Room for passkeys: registered.
	room(64 << 10)
	b := h.browser()
	ok(t, b.login("ann", testPassword))
	ok(t, b.register(newSoftKey(t), "first", testPassword))
	ok(t, firstOf(b.me())) // the new session's CSRF token
	if n := len(h.user("ann").Passkeys); n != 1 {
		t.Fatalf("%d passkeys", n)
	}

	// Less room than a passkey needs: refused, and nothing changes.
	room(500)
	before := h.user("ann")
	rr := b.register(newSoftKey(t), "second", "")
	expect(t, rr, 409, "passkey_storage_full")
	if !strings.Contains(rr.Body.String(), "no more passkeys") {
		t.Fatalf("message: %s", rr.Body)
	}
	if after := h.user("ann"); len(after.Passkeys) != 1 || after.SessionEpoch != before.SessionEpoch {
		t.Fatalf("a refused registration changed the account: %+v", after)
	}

	// Room again: it works.
	room(64 << 10)
	ok(t, b.register(newSoftKey(t), "third", ""))
	if n := len(h.user("ann").Passkeys); n != 2 {
		t.Fatalf("%d passkeys", n)
	}
}
