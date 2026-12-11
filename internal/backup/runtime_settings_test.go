package backup

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/settings"
)

func partPlan(t *testing.T, pv *Preview, name string) (PartPlan, bool) {
	t.Helper()
	for _, p := range pv.Parts {
		if p.Name == name {
			return p, true
		}
	}
	return PartPlan{}, false
}

func TestRuntimeSettingsRoundTripAndCompatibility(t *testing.T) {
	ctx := context.Background()
	srcPayload := []byte(`{"version":1,"values":{"feature-exec":"false","read-only":"true","timezone":"UTC"}}`)
	dstPayload := []byte(`{"version":1,"values":{"read-only":"true","feature-ai":"false"}}`)

	t.Run("cluster mode round trip", func(t *testing.T) {
		src := clusterEnv("src-ns")
		seed(t, src, "a")
		put(t, src.Backends[PartRuntime], map[string][]byte{settings.FileName: srcPayload})

		file, _ := export(t, src, ExportOptions{})
		b := open(t, file)
		if got := b.Parts[PartRuntime][settings.FileName]; !bytes.Equal(got, srcPayload) {
			t.Fatalf("exported %s = %q, want %q", PartRuntime, got, srcPayload)
		}

		dst := clusterEnv("dst-ns")
		seed(t, dst, "b")
		put(t, dst.Backends[PartRuntime], map[string][]byte{settings.FileName: dstPayload})

		pv, err := MakePreview(ctx, b, dst, PreviewOptions{Version: "0.2.0"})
		if err != nil {
			t.Fatal(err)
		}
		if p, ok := partPlan(t, pv, PartRuntime); !ok || p.Action != "replace" {
			t.Fatalf("preview plan for %s = %+v (found=%v), want replace", PartRuntime, p, ok)
		}

		var s memSafety
		res, err := Restore(ctx, b, dst, restoreOpts(t, &s, nil))
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(res.Written, PartRuntime) {
			t.Fatalf("written = %v, want %s", res.Written, PartRuntime)
		}
		got := load(t, dst.Backends[PartRuntime])
		if !bytes.Equal(got[settings.FileName], srcPayload) {
			t.Fatalf("restored %s = %q, want %q", PartRuntime, got[settings.FileName], srcPayload)
		}
	})

	t.Run("bundle without runtime-settings keeps current cluster data", func(t *testing.T) {
		// Simulate an older k9w backup that did not include runtime-settings.
		entries := entriesOf(t, func(b *Bundle) {
			delete(b.Parts, PartRuntime)
		})
		b, err := Open(bytes.NewReader(rawArchive(t, entries...)), testPass(t, pass1))
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := b.Parts[PartRuntime]; ok {
			t.Fatalf("bundle unexpectedly contains %s", PartRuntime)
		}

		dst := clusterEnv("dst-ns")
		seed(t, dst, "b")
		put(t, dst.Backends[PartRuntime], map[string][]byte{settings.FileName: dstPayload})

		pv, err := MakePreview(ctx, b, dst, PreviewOptions{Version: "0.2.0"})
		if err != nil {
			t.Fatal(err)
		}
		if p, ok := partPlan(t, pv, PartRuntime); !ok || p.Action != "skip" {
			t.Fatalf("preview plan for %s = %+v (found=%v), want skip", PartRuntime, p, ok)
		}

		var s memSafety
		res, err := Restore(ctx, b, dst, restoreOpts(t, &s, nil))
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(res.Written, PartRuntime) {
			t.Fatalf("%s was written despite being absent from backup: %v", PartRuntime, res.Written)
		}
		if !slices.ContainsFunc(res.Skipped, func(s string) bool { return strings.HasPrefix(s, PartRuntime+":") }) {
			t.Fatalf("skipped = %v, want entry for %s", res.Skipped, PartRuntime)
		}
		got := load(t, dst.Backends[PartRuntime])
		if len(got) != 1 || !bytes.Equal(got[settings.FileName], dstPayload) {
			t.Fatalf("existing %s changed: got %q, want %q", PartRuntime, got[settings.FileName], dstPayload)
		}
	})

	t.Run("cluster backup restored into local mode skips runtime-settings", func(t *testing.T) {
		src := clusterEnv("src-ns")
		seed(t, src, "a")
		put(t, src.Backends[PartRuntime], map[string][]byte{settings.FileName: srcPayload})
		file, _ := export(t, src, ExportOptions{})
		b := open(t, file)

		dst := localEnv(t)
		seed(t, dst, "b")

		pv, err := MakePreview(ctx, b, dst, PreviewOptions{Version: "0.2.0"})
		if err != nil {
			t.Fatal(err)
		}
		if p, ok := partPlan(t, pv, PartRuntime); !ok || p.Action != "skip" {
			t.Fatalf("local preview plan for %s = %+v (found=%v), want skip", PartRuntime, p, ok)
		}

		var s memSafety
		res, err := Restore(ctx, b, dst, restoreOpts(t, &s, nil))
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(res.Written, PartRuntime) {
			t.Fatalf("%s should not be written in local mode: %v", PartRuntime, res.Written)
		}
		if !slices.ContainsFunc(res.Skipped, func(s string) bool { return strings.HasPrefix(s, PartRuntime+":") }) {
			t.Fatalf("skipped = %v, want %s", res.Skipped, PartRuntime)
		}
	})
}

func TestRuntimeSettingsVerifyErrors(t *testing.T) {
	t.Run("newer version", func(t *testing.T) {
		entries := entriesOf(t, func(b *Bundle) {
			b.Parts[PartRuntime] = map[string][]byte{
				settings.FileName: []byte(`{"version":99,"values":{"read-only":"true"}}`),
			}
			b.Manifest.K9WVersion = "9.0.0"
		})
		_, err := Open(bytes.NewReader(rawArchive(t, entries...)), testPass(t, pass1))
		if !errors.Is(err, ErrNewer) || !strings.Contains(err.Error(), "9.0.0") {
			t.Fatalf("err = %v, want ErrNewer naming 9.0.0", err)
		}
	})

	t.Run("unexpected key", func(t *testing.T) {
		entries := entriesOf(t, func(b *Bundle) {
			b.Parts[PartRuntime] = map[string][]byte{
				"unexpected.json": []byte(`{"version":1,"values":{}}`),
			}
		})
		_, err := Open(bytes.NewReader(rawArchive(t, entries...)), testPass(t, pass1))
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("err = %v, want ErrInvalid", err)
		}
	})

	t.Run("broken json", func(t *testing.T) {
		entries := entriesOf(t, func(b *Bundle) {
			b.Parts[PartRuntime] = map[string][]byte{
				settings.FileName: []byte(`{"version":1,`),
			}
		})
		_, err := Open(bytes.NewReader(rawArchive(t, entries...)), testPass(t, pass1))
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("err = %v, want ErrInvalid", err)
		}
	})
}
