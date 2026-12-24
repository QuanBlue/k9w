package history

import (
	"bytes"
	"compress/gzip"
	"errors"
	"testing"

	"github.com/QuanBlue/k9w/internal/store"
)

func TestCheckShard(t *testing.T) {
	conv := bytes.Repeat([]byte("k"), store.KeySize)
	key := derive(conv, "k9w history seal")
	doc := func(sealKey []byte, body string) []byte {
		var out bytes.Buffer
		w := gzip.NewWriter(&out)
		_, _ = w.Write([]byte(body))
		_ = w.Close()
		if sealKey == nil {
			return out.Bytes()
		}
		raw, err := store.Seal(sealKey, aad(0), out.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	setting := func(sealKey []byte, body string) []byte {
		if sealKey == nil {
			return []byte(body)
		}
		raw, err := store.Seal(sealKey, settingsAAD, []byte(body))
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	for _, c := range []struct {
		name  string
		shard int
		data  map[string][]byte
		key   []byte
		ok    bool
	}{
		{"nothing stored", 0, nil, conv, true},
		{"sealed", 0, map[string][]byte{dataKey: doc(key, `{"version":1}`), settingsKey: setting(key, `{}`)}, conv, true},
		{"not sealed", 0, map[string][]byte{dataKey: doc(nil, `{"version":1}`), settingsKey: setting(nil, `{}`)}, nil, true},
		{"setting of another shard is not read", 1, map[string][]byte{settingsKey: []byte("junk")}, conv, true},
		{"history under other keys", 1, map[string][]byte{dataKey: doc(key, `{}`)}, conv, false},
		{"history damaged", 0, map[string][]byte{dataKey: []byte("junk")}, nil, false},
		{"setting under other keys", 0, map[string][]byte{settingsKey: []byte("junk")}, conv, false},
		{"setting damaged", 0, map[string][]byte{settingsKey: []byte("junk")}, nil, false},
	} {
		if err := CheckShard(c.shard, c.data, c.key); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	err := CheckShard(0, map[string][]byte{dataKey: doc(key, `{"version":99}`)}, conv)
	if !errors.Is(err, store.ErrNewerSchema) {
		t.Error(err)
	}
}
