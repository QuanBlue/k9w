package backup

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"testing"
)

// withHeader encrypts a small body for testPass and lets edit change the
// header before it is written back (with its new length).
func withHeader(t *testing.T, edit func(h *header)) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := Encrypt(&buf, testPass(t, pass1))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("body")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	f := buf.Bytes()
	n := binary.BigEndian.Uint32(f[9:13])
	var h header
	if err := json.Unmarshal(f[13:13+n], &h); err != nil {
		t.Fatal(err)
	}
	edit(&h)
	hb, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	out := append([]byte(nil), f[:9]...)
	out = binary.BigEndian.AppendUint32(out, uint32(len(hb)))
	out = append(out, hb...)
	return append(out, f[13+n:]...)
}

// The same phrase, composed differently, opens the file.
func TestPassphraseIsNFC(t *testing.T) {
	composed, err := NewPassphrase("café au lait, s'il vous plaît")
	if err != nil {
		t.Fatal(err)
	}
	decomposed, err := NewPassphrase("café au lait, s'il vous plaît")
	if err != nil {
		t.Fatal(err)
	}
	composed.time, composed.memKiB = 1, minArgonMemKiB
	var buf bytes.Buffer
	w, err := Encrypt(&buf, composed)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("x"))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Decrypt(bytes.NewReader(buf.Bytes()), decomposed); err != nil {
		t.Fatalf("the decomposed phrase does not open it: %v", err)
	}
}

// A crafted header cannot make the reader derive with more memory or time
// than twice what this build writes, nor several times.
func TestHeaderCannotChooseCostlyDerivations(t *testing.T) {
	for name, edit := range map[string]func(h *header){
		"1 GiB":    func(h *header) { h.Recipients[0].MemoryKiB = 1 << 20 },
		"256 MiB":  func(h *header) { h.Recipients[0].MemoryKiB = 256 << 10 },
		"t=10":     func(h *header) { h.Recipients[0].Time = 10 },
		"16 lanes": func(h *header) { h.Recipients[0].Threads = 16 },
		"two passphrase stanzas": func(h *header) {
			s := h.Recipients[0]
			h.Recipients = append(h.Recipients, s)
		},
	} {
		_, err := Decrypt(bytes.NewReader(withHeader(t, edit)), testPass(t, pass1))
		if !errors.Is(err, ErrTampered) {
			t.Errorf("%s: %v, want ErrTampered", name, err)
		}
	}
	// What this build writes, within the bounds, still opens.
	f := withHeader(t, func(*header) {})
	if _, err := Decrypt(bytes.NewReader(f), testPass(t, pass1)); err != nil {
		t.Fatal(err)
	}
	if argonMemoryKiB > maxArgonMemKiB || argonTime > maxArgonTime || argonThreads > maxArgonThread {
		t.Fatal("this build writes parameters its reader refuses")
	}
}

// A new file refuses a passphrase of a few repeated characters; opening takes
// any of the minimum length (state-6).
func TestExportPassphraseIsNotTrivial(t *testing.T) {
	for _, p := range []string{"aaaaaaaaaaaaaaaa", "                ", "abababababababab", "AaAaAaAaAaAaAaAaBbCc"[:16]} {
		if _, err := NewExportPassphrase(p); !errors.Is(err, ErrTrivialPass) {
			t.Errorf("%q accepted: %v", p, err)
		}
		if _, err := NewPassphrase(p); err != nil {
			t.Errorf("%q cannot open a file: %v", p, err)
		}
	}
	if _, err := NewExportPassphrase("correct horse battery staple"); err != nil {
		t.Fatal(err)
	}
	if _, err := NewExportPassphrase("short"); !errors.Is(err, ErrWeakPass) {
		t.Fatal(err)
	}
}
