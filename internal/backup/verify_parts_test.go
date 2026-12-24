package backup

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/rightsizing"
	"github.com/QuanBlue/k9w/internal/stats"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestVerifyNamesThePartThatIsDamagedOrNewer(t *testing.T) {
	ctx := context.Background()
	env := clusterEnv("ns")
	seed(t, env, "v")
	b, err := Collect(ctx, env, ExportOptions{Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	good := b.Parts
	// Conversations are chosen, so the event log and history belong here.
	b.Manifest.Conversations = true
	delete(good, historyPrefix+"3") // a shard that was never written
	junk := []byte("junk")
	// A record of a later k9w, sealed with the keys of this backup.
	ck := store.KeyOf(good[PartKeys], store.DataKeyConv)
	newer := func(purpose, aad string) []byte {
		var z bytes.Buffer
		w := gzip.NewWriter(&z)
		_, _ = w.Write([]byte(`{"version":99}`))
		_ = w.Close()
		m := hmac.New(sha256.New, ck)
		m.Write([]byte(purpose))
		raw, err := store.Seal(m.Sum(nil), []byte(aad), z.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	for _, c := range []struct {
		part   string
		data   map[string][]byte
		want   error
		saying string
	}{
		{PartAlertmanager, map[string][]byte{"cluster.c.silences": junk}, ErrInvalid, "alertmanager"},
		{PartRightSizing, map[string][]byte{rightsizing.DataKey: junk}, nil, "right-sizing"},
		{PartRightSizing, map[string][]byte{rightsizing.DataKey: []byte(`{"version":99}`)}, ErrNewer, "right-sizing"},
		{historyPrefix + "1", map[string][]byte{"history": junk}, store.ErrIntegrity, "history (shard 1)"},
		{historyPrefix + "1", map[string][]byte{"history": newer("k9w history seal", "k9w-history:1")}, ErrNewer, "history (shard 1)"},
		{eventsPrefix + "2", map[string][]byte{"x": junk}, store.ErrIntegrity, "event log (shard 2)"},
		{eventsPrefix + "2", map[string][]byte{"x": newer("k9w events seal", "k9w-events:2:x")}, ErrNewer, "event log (shard 2)"},
	} {
		parts := map[string]map[string][]byte{}
		for k, v := range good {
			parts[k] = v
		}
		parts[c.part] = c.data
		b.Parts = parts
		_, err := check(b)
		if err == nil || c.want != nil && !errors.Is(err, c.want) || !strings.Contains(err.Error(), c.saying) {
			t.Errorf("%s: %v", c.saying, err)
		}
	}
}

func TestEventLogNeedsItsKeyToBeChecked(t *testing.T) {
	err := checkEvents(0, map[string][]byte{"x": nil}, nil)
	if err == nil || !strings.Contains(err.Error(), "no key") {
		t.Fatal(err)
	}
}

func TestPrepareRefusesStatisticsItCannotCompact(t *testing.T) {
	env := clusterEnv("ns")
	for part, c := range map[string]struct{ key, saying string }{
		PartUserStats:   {stats.DataKey, "statistics per user"},
		PartRightSizing: {rightsizing.DataKey, "right-sizing"},
	} {
		b := &Bundle{Parts: map[string]map[string][]byte{part: {c.key: []byte("junk")}}}
		_, _, err := prepare(b, &Bundle{Parts: map[string]map[string][]byte{}}, env, time.Now())
		if err == nil || !strings.HasPrefix(err.Error(), c.saying) {
			t.Errorf("%s: %v", part, err)
		}
	}
}
