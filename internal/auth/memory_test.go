package auth

import (
	"runtime"
	"testing"
)

// With the production parameters each argon2 run allocates 64 MiB. The work
// area must be collected before the next run, or two are resident and the
// process does not fit the chart's 192 MiB pod limit.
func TestArgon2WorkAreaCollected(t *testing.T) {
	if testing.Short() {
		t.Skip("allocates 64 MiB")
	}
	h, err := HashPassword(testPassword, DefaultPasswordParams)
	if err != nil {
		t.Fatal(err)
	}
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	if m.HeapAlloc > 32<<20 {
		t.Fatalf("heap %d MiB after HashPassword", m.HeapAlloc>>20)
	}
	if ok, _, err := verifyPassword(h, testPassword); !ok || err != nil {
		t.Fatal("verify failed")
	}
	runtime.ReadMemStats(&m)
	if m.HeapAlloc > 32<<20 {
		t.Fatalf("heap %d MiB after verifyPassword", m.HeapAlloc>>20)
	}
}
