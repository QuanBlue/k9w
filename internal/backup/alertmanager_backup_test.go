package backup

import (
	"context"
	"slices"
	"testing"
)

// The alertmanager part holds the per-cluster alert routing configuration
// and silences only; a restore keeps the receiver's tokens, external alerts,
// notification log and history of the installation it restores into.
func TestBackupAlertmanagerConfigAndSilencesOnly(t *testing.T) {
	ctx := context.Background()
	src := clusterEnv("src-ns")
	seed(t, src, "a")
	put(t, src.Backends[PartAlertmanager], map[string][]byte{
		"cluster.default.amconfig":  []byte(`{"yaml":"route: {receiver: r}\nreceivers: [{name: r}]\n","bindings":{}}`),
		"cluster.default.silences":  {},
		"cluster.default.nflog":     []byte("src-log"),
		"cluster.default.extalerts": []byte("src-ext"),
		"cluster.default.amtokens":  []byte("src-tokens"),
		"cluster.default.amhistory": []byte("src-history"),
	})
	file, _ := export(t, src, ExportOptions{})
	b := open(t, file)
	got := b.Parts[PartAlertmanager]
	keys := []string{}
	for k := range got {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if !slices.Equal(keys, []string{"cluster.default.amconfig", "cluster.default.silences"}) {
		t.Fatalf("exported keys: %v", keys)
	}

	dst := clusterEnv("dst-ns")
	seed(t, dst, "b")
	put(t, dst.Backends[PartAlertmanager], map[string][]byte{
		"cluster.prod.amconfig":    []byte(`{"yaml":"x"}`),
		"cluster.default.amtokens": []byte("dst-tokens"),
		"cluster.default.nflog":    []byte("dst-log"),
	})
	var s memSafety
	res, err := Restore(ctx, b, dst, restoreOpts(t, &s, nil))
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if !slices.Contains(res.Written, PartAlertmanager) {
		t.Fatalf("written: %v", res.Written)
	}
	after := load(t, dst.Backends[PartAlertmanager])
	if string(after["cluster.default.amtokens"]) != "dst-tokens" || string(after["cluster.default.nflog"]) != "dst-log" ||
		after["cluster.default.amconfig"] == nil || after["cluster.prod.amconfig"] != nil || after["cluster.default.extalerts"] != nil {
		t.Fatalf("restored: %q", after)
	}

	// A backup without the part (an older k9w) leaves the store as it is.
	delete(b.Parts, PartAlertmanager)
	if _, err := Restore(ctx, b, dst, restoreOpts(t, &s, nil)); err != nil {
		t.Fatal(err)
	}
	if again := load(t, dst.Backends[PartAlertmanager]); string(again["cluster.default.amtokens"]) != "dst-tokens" || again["cluster.default.amconfig"] == nil {
		t.Fatalf("after a backup without the part: %q", again)
	}
}
