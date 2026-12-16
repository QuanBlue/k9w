package backup

import (
	"context"
	"slices"
	"testing"

	"github.com/QuanBlue/k9w/internal/history"
	"github.com/QuanBlue/k9w/internal/rightsizing"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestBackupIncludesHistoryAndRightSizing(t *testing.T) {
	ctx := context.Background()
	src := clusterEnv("src-ns")
	seed(t, src, "a")
	keys, err := store.LoadOrCreateKeys(ctx, src.Backends[PartKeys])
	if err != nil {
		t.Fatal(err)
	}

	// 1. Enable "Record Secret history" switch in history-0 via history.Recorder.
	shards := make([]store.Backend, store.HistoryShards)
	for i := range shards {
		shards[i] = src.Backends[historyPrefix+itoa(i)]
	}
	rec := history.New(history.Options{Shards: shards, Key: keys.Conv})
	defer rec.Close()
	if err := rec.SetSecrets(ctx, true, "admin"); err != nil {
		t.Fatalf("SetSecrets: %v", err)
	}

	// 2. Write right-sizing samples into k9w-rightsizing.
	rsPayload := []byte(`{"version":1,"series":{"default/app/web":[[100,1,50,100,1024,2048,1]]}}`)
	put(t, src.Backends[PartRightSizing], map[string][]byte{rightsizing.DataKey: rsPayload})

	// 3. Export, Open, Preview, Restore into a fresh cluster env.
	file, _ := export(t, src, ExportOptions{})
	b := open(t, file)
	if _, ok := b.Parts[PartRightSizing]; !ok {
		t.Fatalf("backup missing %s", PartRightSizing)
	}
	if _, ok := b.Parts[historyPrefix+"0"]; !ok {
		t.Fatalf("backup missing %s0", historyPrefix)
	}

	dst := clusterEnv("dst-ns")
	seed(t, dst, "b")
	var s memSafety
	res, err := Restore(ctx, b, dst, restoreOpts(t, &s, nil))
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if !slices.Contains(res.Written, PartRightSizing) || !slices.Contains(res.Written, historyPrefix+"0") {
		t.Fatalf("expected rightsizing and history-0 in Written, got %v", res.Written)
	}

	// Verify restored Record Secret history switch opens with the restored keys.
	dstKeys, err := store.LoadOrCreateKeys(ctx, dst.Backends[PartKeys])
	if err != nil {
		t.Fatal(err)
	}
	dstShards := make([]store.Backend, store.HistoryShards)
	for i := range dstShards {
		dstShards[i] = dst.Backends[historyPrefix+itoa(i)]
	}
	recDst := history.New(history.Options{Shards: dstShards, Key: dstKeys.Conv})
	defer recDst.Close()
	st, err := recDst.Secrets(ctx)
	if err != nil || !st.Secrets {
		t.Fatalf("restored Record Secret history switch = %+v, err=%v, want true", st, err)
	}

	// Verify restored right-sizing data is valid and compressed for Secret storage.
	gotRS := load(t, dst.Backends[PartRightSizing])
	if err := rightsizing.Check(gotRS); err != nil || len(gotRS[rightsizing.DataKey]) == 0 {
		t.Fatalf("restored rightsizing check failed: len=%d err=%v", len(gotRS[rightsizing.DataKey]), err)
	}
}

func itoa(i int) string {
	return string(rune('0' + i))
}
