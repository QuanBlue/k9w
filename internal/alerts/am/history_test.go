package am

import (
	"bytes"
	"compress/gzip"
	"testing"
	"time"
)

func gz(t *testing.T, s string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	if _, err := w.Write([]byte(s)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestDecodeHistoryRefusesDamagedValues(t *testing.T) {
	good := gz(t, `[]`)
	for name, raw := range map[string][]byte{
		"not gzip":  []byte("plain"),
		"truncated": good[:len(good)-4],
		"not json":  gz(t, "nope"),
	} {
		if _, err := DecodeHistory(raw); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestAppendHistoryStartsAgainOverAnUnreadableValue(t *testing.T) {
	raw, err := AppendHistory([]byte("plain"), []Record{{At: t0, Fingerprint: "f", Event: EventFired}}, t0)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeHistory(raw)
	if err != nil || len(got) != 1 || got[0].Sequence != 1 || got[0].Event != EventFired {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestAppendHistoryReportsATimeItCannotStore(t *testing.T) {
	far := time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	if raw, err := AppendHistory(nil, []Record{{At: far}}, t0); err == nil || raw != nil {
		t.Fatalf("raw %d bytes, err %v", len(raw), err)
	}
}
