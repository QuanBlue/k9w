package backup

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"errors"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// craftedArchive is a tar as writeArchive lays it out, with the given parts
// (raw JSON) listed in the manifest with their right digests.
func craftedArchive(t *testing.T, parts map[string][]byte) []byte {
	t.Helper()
	m := Manifest{Schema: SchemaVersion, Mode: ModeCluster, Created: t0}
	var names []string
	for name := range parts {
		names = append(names, name)
	}
	for _, name := range names {
		m.Parts = append(m.Parts, PartInfo{Name: name, Schema: 1, EntryDigest: digest(parts[name])})
	}
	mb, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	add := func(name string, body []byte) {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(body)), ModTime: t0, Typeflag: tar.TypeReg, Format: tar.FormatPAX}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	add(manifestEntry, mb)
	for _, name := range names {
		add(partDir+name+".json", parts[name])
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// manyKeys is a JSON object of distinct short keys with empty values, at most
// size bytes: what decodes to the most memory per encoded byte.
func manyKeys(size int) []byte {
	var b bytes.Buffer
	b.Grow(size)
	b.WriteByte('{')
	for i := 0; ; i++ {
		k := strconv.FormatInt(int64(i), 36)
		if b.Len()+len(k)+7 > size {
			break
		}
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`"` + k + `":""`)
	}
	b.WriteByte('}')
	return b.Bytes()
}

// A 64 MiB archive of parts made of short keys is refused while it decodes,
// within a fixed memory budget (run-3 F5: it decoded to about 349 MiB of live
// heap, 1 GiB allocated, before any content check).
func TestCraftedPartsAreRefusedWithBoundedMemory(t *testing.T) {
	parts := map[string][]byte{}
	for _, name := range []string{PartKeys, PartUsers, PartAI, PartClusters} {
		parts[name] = manyKeys(maxEntry - 4096)
	}
	file := craftedArchive(t, parts)
	if len(file) > 64<<20 {
		t.Fatalf("the archive is %d bytes, more than a bucket object", len(file))
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := readArchive(bytes.NewReader(file))
	runtime.ReadMemStats(&after)
	// What the decoding allocated in all, garbage included: the budget
	// (64 MiB) with room for the map's growth and the decoder's tokens
	// (about 120 MiB measured; 1 GiB before the budget).
	const limit = 256 << 20
	if got := after.TotalAlloc - before.TotalAlloc; got > limit {
		t.Fatalf("reading allocated %d MiB, more than %d MiB", got>>20, limit>>20)
	}
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "decode to more than") {
		t.Fatalf("got %v, want the decoded size refused", err)
	}
}

// A part this build does not know is refused when the manifest is read,
// before its entry is decoded.
func TestUnknownPartRefusedBeforeDecoding(t *testing.T) {
	file := craftedArchive(t, map[string][]byte{"bogus": []byte(`{"a":"","b":""}`)})
	_, err := readArchive(bytes.NewReader(file))
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), `unknown part "bogus"`) {
		t.Fatalf("got %v", err)
	}
}

// The streaming decoder reads what json.Unmarshal read: values in base64,
// null for a part or a value, white space around; and refuses a key twice,
// trailing data and a wrong digest.
func TestDecodePart(t *testing.T) {
	ok := map[string]string{
		`{"a":"aGk=","b":null}`: "a=hi b=",
		` null `:                "",
		"{}\n":                  "",
	}
	for in, want := range ok {
		budget := maxDecoded
		d, err := decodePart("x", strings.NewReader(in), &budget)
		if err != nil {
			t.Fatalf("%q: %v", in, err)
		}
		var got []string
		for _, k := range []string{"a", "b"} {
			if v, ok := d[k]; ok {
				got = append(got, k+"="+string(v))
			}
		}
		if strings.Join(got, " ") != want {
			t.Fatalf("%q: got %v", in, got)
		}
	}
	for _, in := range []string{`{"a":"","a":""}`, `{"a":""} {}`, `{"a":1}`, `["a"]`, `{"a":""`, ``} {
		budget := maxDecoded
		if _, err := decodePart("x", strings.NewReader(in), &budget); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%q: got %v", in, err)
		}
	}
	file := craftedArchive(t, map[string][]byte{PartUsers: []byte(`{"a":""}`)})
	bad := bytes.Replace(file, []byte(`{"a":""}`), []byte(`{"b":""}`), 1)
	if _, err := readArchive(bytes.NewReader(bad)); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("changed part: %v", err)
	}
}
