package backup

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"runtime"
	"strings"
	"testing"
)

// BIP 173's valid strings: the checksum and the conversion of the decoder.
func TestBech32Vectors(t *testing.T) {
	for _, s := range []string{
		"A12UEL5L",
		"a12uel5l",
		"abcdef1qpzry9x8gf2tvdw0s3jn54khce6mua7lmqqqxw",
		"11qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqc8247j",
		"split1checkupstagehandshakeupstreamerranterredcaperred2y9e3w",
	} {
		if _, _, err := bech32Decode(s); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
	for _, s := range []string{
		"A12UEL5l",        // mixed case
		"a12uel5m",        // checksum
		"pzry9x0s0muk",    // no separator
		"1pzry9x0s0muk",   // empty prefix
		"x1b4n0q5v",       // invalid character
		"de1lg7wt\xff",    // invalid character
		"a1qqqqqqqqqqqqq", // checksum
	} {
		if _, _, err := bech32Decode(s); err == nil {
			t.Errorf("%q: decoded", s)
		}
	}
	// A round trip of 32 bytes, as a key.
	data := bytes.Repeat([]byte{0xa5}, 32)
	s, err := bech32Encode("age", data)
	if err != nil {
		t.Fatal(err)
	}
	hrp, got, err := bech32Decode(s)
	if err != nil || hrp != "age" || !bytes.Equal(got, data) {
		t.Fatalf("round trip: %q %x %v", hrp, got, err)
	}
}

func TestKeyStrings(t *testing.T) {
	id, err := GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	s := id.String()
	if !strings.HasPrefix(s, "AGE-SECRET-KEY-1") || len(s) != 74 {
		t.Fatalf("identity %d characters, prefix %q", len(s), s[:16])
	}
	back, err := ParseIdentity(s)
	if err != nil || back.String() != s {
		t.Fatalf("identity round trip: %v", err)
	}
	r := id.Recipient().String()
	if !strings.HasPrefix(r, "age1") || len(r) != 62 {
		t.Fatalf("recipient %q", r)
	}
	pr, err := ParseRecipient(r)
	if err != nil || pr.String() != r {
		t.Fatalf("recipient round trip: %v", err)
	}
	// One kind is not the other.
	if _, err := ParseRecipient(s); err == nil {
		t.Error("an identity parsed as a recipient")
	}
	if _, err := ParseIdentity(r); err == nil {
		t.Error("a recipient parsed as an identity")
	}
	// An error never quotes the key.
	if _, err := ParseIdentity(s[:len(s)-1] + "q"); err == nil || strings.Contains(err.Error(), s[16:40]) {
		t.Errorf("bad checksum: %v", err)
	}
	rs, err := ParseRecipients(r + ", " + r + "\n" + id.Recipient().String())
	if err != nil || len(rs) != 1 {
		t.Fatalf("duplicates: %d %v", len(rs), err)
	}
}

// A mistyped secret key: the error does not say which character was wrong, so
// no part of the key is in it (the same error for every wrong character).
func TestParseIdentityErrorHoldsNoKeyCharacter(t *testing.T) {
	id, _ := GenerateIdentity()
	s := id.String()
	var first string
	// b, i and o are not in the bech32 alphabet; the key is in upper case.
	for _, c := range []string{"B", "I", "O"} {
		bad := s[:20] + c + s[21:]
		_, err := ParseIdentity(bad)
		if err == nil {
			t.Fatalf("%q accepted", c)
		}
		if strings.Contains(err.Error(), bad) || strings.Contains(err.Error(), "'") || strings.Contains(err.Error(), `"`) {
			t.Errorf("the error quotes the input: %v", err)
		}
		if first == "" {
			first = err.Error()
		} else if err.Error() != first {
			t.Errorf("the error depends on the character: %q and %q", first, err.Error())
		}
		// The decoder alone says nothing of the character either.
		if _, _, err := bech32Decode(bad); err == nil || strings.ContainsAny(err.Error(), "'\"") {
			t.Errorf("bech32Decode: %v", err)
		}
	}
	if first == "" || strings.Contains(first, s[:20]) {
		t.Errorf("error %q", first)
	}
}

func TestParseIdentities(t *testing.T) {
	a, _ := GenerateIdentity()
	b, _ := GenerateIdentity()
	file := "# created: 2026-12-02T02:00:00Z\n# public key: " + a.Recipient().String() + "\n" + a.String() + "\n\n" + b.String() + "\r\n"
	ids, err := ParseIdentities(strings.NewReader(file))
	if err != nil || len(ids) != 2 {
		t.Fatalf("%d %v", len(ids), err)
	}
	if _, err := ParseIdentities(strings.NewReader("# nothing\n")); err == nil {
		t.Error("an empty file is accepted")
	}
	_, err = ParseIdentities(strings.NewReader(a.String() + "\nsecret-looking garbage " + b.String()[:30] + "\n"))
	if err == nil || strings.Contains(err.Error(), "garbage") || strings.Contains(err.Error(), b.String()[16:30]) {
		t.Errorf("a bad line: %v", err)
	}
}

func sealX(t *testing.T, body []byte, rs ...Recipient) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := encrypt(&buf, 64, rs...)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func openX(file []byte, id Identity) ([]byte, error) {
	r, err := Decrypt(bytes.NewReader(file), id)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

// The reader opens every chunk into one buffer: what a read allocates does not
// grow with the number of chunks (a 64 MiB backup is 64 chunks of 1 MiB).
func TestDecryptReusesItsChunkBuffer(t *testing.T) {
	id, _ := GenerateIdentity()
	const chunk, chunks = 4096, 400
	var buf bytes.Buffer
	w, err := encrypt(&buf, chunk, id.Recipient())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(make([]byte, chunk*chunks)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := Decrypt(bytes.NewReader(buf.Bytes()), id)
	if err != nil {
		t.Fatal(err)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	n, err := io.Copy(io.Discard, r)
	runtime.ReadMemStats(&after)
	if err != nil || n != chunk*chunks {
		t.Fatal(n, err)
	}
	// A buffer per chunk would be 400 x 4 KiB = 1.6 MB.
	if got := after.TotalAlloc - before.TotalAlloc; got > 400<<10 {
		t.Fatalf("reading %d chunks of %d bytes allocated %d bytes: a buffer per chunk", chunks, chunk, got)
	}
}

func TestX25519RoundTrip(t *testing.T) {
	a, _ := GenerateIdentity()
	b, _ := GenerateIdentity()
	c, _ := GenerateIdentity()
	body := bytes.Repeat([]byte("k9w scheduled backup "), 50)

	file := sealX(t, body, a.Recipient(), b.Recipient())
	for name, id := range map[string]Identity{"first": a, "second": b, "list": Identities{c, b}} {
		got, err := openX(file, id)
		if err != nil || !bytes.Equal(got, body) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A key it was not encrypted to.
	if _, err := openX(file, c); !errors.Is(err, ErrNoMatch) {
		t.Errorf("wrong identity: %v", err)
	}
	// A passphrase does not open it.
	p, _ := NewPassphrase("correct horse battery staple")
	if _, err := openX(file, p); !errors.Is(err, ErrNoMatch) {
		t.Errorf("passphrase: %v", err)
	}
	// The safety backup of a restore goes to the keys that opened it.
	again := sealX(t, body, MultiRecipient(Identities{a}.Recipients()))
	if got, err := openX(again, a); err != nil || !bytes.Equal(got, body) {
		t.Errorf("multi recipient: %v", err)
	}
}

// header returns the header of a file and a function that writes a file with
// another header and the same body.
func headerX(t *testing.T, file []byte) (map[string]any, func(map[string]any) []byte) {
	t.Helper()
	n := binary.BigEndian.Uint32(file[9:13])
	var h map[string]any
	if err := json.Unmarshal(file[13:13+n], &h); err != nil {
		t.Fatal(err)
	}
	body := file[13+n:]
	return h, func(h map[string]any) []byte {
		hb, err := json.Marshal(h)
		if err != nil {
			t.Fatal(err)
		}
		out := append([]byte{}, file[:9]...)
		out = binary.BigEndian.AppendUint32(out, uint32(len(hb)))
		return append(append(out, hb...), body...)
	}
}

func TestX25519Tampered(t *testing.T) {
	a, _ := GenerateIdentity()
	b, _ := GenerateIdentity()
	file := sealX(t, []byte("state"), a.Recipient(), b.Recipient())
	stanzas := func(h map[string]any) []any { return h["recipients"].([]any) }

	cases := map[string]struct {
		edit func(h map[string]any)
		want error
	}{
		"share of another size": {func(h map[string]any) { stanzas(h)[0].(map[string]any)["share"] = "AAAA" }, ErrTampered},
		"key cut": {func(h map[string]any) {
			stanzas(h)[0].(map[string]any)["key"] = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
		}, ErrTampered},
		"passphrase field": {func(h map[string]any) { stanzas(h)[0].(map[string]any)["kdf"] = "argon2id" }, ErrTampered},
		"nonce field":      {func(h map[string]any) { stanzas(h)[0].(map[string]any)["nonce"] = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" }, ErrTampered},
		"unknown field": {func(h map[string]any) {
			stanzas(h)[0].(map[string]any)["extra"] = 1
		}, ErrTampered},
		"unknown type": {func(h map[string]any) { stanzas(h)[1].(map[string]any)["type"] = "scrypt" }, ErrTampered},
		"passphrase next to the keys": {func(h map[string]any) {
			h["recipients"] = append(stanzas(h), map[string]any{"type": "passphrase", "kdf": "argon2id", "salt": "AAAAAAAAAAAAAAAAAAAAAA==", "time": 1, "memoryKiB": 8192, "threads": 1, "nonce": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", "key": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"})
		}, ErrTampered},
		"too many": {func(h map[string]any) {
			s := stanzas(h)
			for len(s) <= maxRecipients {
				s = append(s, s[0])
			}
			h["recipients"] = s
		}, ErrTampered},
		// The other recipient's stanza changed: a still valid header for a,
		// but the header is the additional data of every chunk.
		"other stanza changed": {func(h map[string]any) {
			st := stanzas(h)[1].(map[string]any)
			k := []byte(st["key"].(string))
			k[3] = flip(k[3])
			st["key"] = string(k)
		}, ErrTampered},
		// a's own key changed: it no longer opens, which looks like another
		// recipient's (as in age).
		"own stanza changed": {func(h map[string]any) {
			st := stanzas(h)[0].(map[string]any)
			k := []byte(st["key"].(string))
			k[5] = flip(k[5])
			st["key"] = string(k)
		}, nil},
	}
	for name, c := range cases {
		h, rewrite := headerX(t, file)
		c.edit(h)
		_, err := openX(rewrite(h), a)
		switch {
		case c.want != nil && !errors.Is(err, c.want):
			t.Errorf("%s: %v, want %v", name, err, c.want)
		case c.want == nil && err == nil:
			t.Errorf("%s: opened", name)
		}
	}

	// Swapping a's share for an ephemeral key of its own making (small
	// order points give the zero point: refused).
	h, rewrite := headerX(t, file)
	stanzas(h)[0].(map[string]any)["share"] = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	if _, err := openX(rewrite(h), a); err == nil {
		t.Error("the zero share opened")
	}
}

func TestRecipientMix(t *testing.T) {
	a, _ := GenerateIdentity()
	p, _ := NewPassphrase("correct horse battery staple")
	var buf bytes.Buffer
	if _, err := encrypt(&buf, 64, a.Recipient(), p); err == nil {
		t.Error("a passphrase with a public key was written")
	}
	if _, err := encrypt(&buf, 64); err == nil {
		t.Error("a file without recipient was written")
	}
	many := make([]Recipient, maxRecipients+1)
	for i := range many {
		many[i] = a.Recipient()
	}
	if _, err := encrypt(&buf, 64, many...); err == nil {
		t.Error("too many recipients")
	}
}

// flip changes a base64 character into another valid one.
func flip(c byte) byte {
	if c == 'A' {
		return 'B'
	}
	return 'A'
}

func TestLowOrderRecipientRefused(t *testing.T) {
	// The all-zero point and the point of order 8 with u = 1.
	for _, u := range [][]byte{make([]byte, 32), append([]byte{1}, make([]byte, 31)...)} {
		s, err := bech32Encode(recipientHRP, u)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ParseRecipient(s); err == nil || !strings.Contains(err.Error(), "low order") {
			t.Errorf("%s: %v", s, err)
		}
	}
}

func TestTrackedNamesTheOpener(t *testing.T) {
	a, _ := GenerateIdentity()
	b, _ := GenerateIdentity()
	c, _ := GenerateIdentity()
	var buf bytes.Buffer
	w, err := Encrypt(&buf, b.Recipient(), c.Recipient())
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("x"))
	_ = w.Close()
	tr := Track(Identities{a, c})
	r, err := Decrypt(bytes.NewReader(buf.Bytes()), tr)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(r)
	if tr.Used() != c {
		t.Fatal("the opener is not c")
	}
}
