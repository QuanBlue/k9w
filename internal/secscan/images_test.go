package secscan

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

type imageReaderFunc func(context.Context, string, url.Values) ([]byte, error)

func (f imageReaderFunc) Get(ctx context.Context, path string, values url.Values) ([]byte, error) {
	return f(ctx, path, values)
}

func TestCombinedImageSources(t *testing.T) {
	ctx := t.Context()
	now := time.Now().UTC()
	digest := "sha256:" + strings.Repeat("a", 64)
	otherDigest := "sha256:" + strings.Repeat("b", 64)
	buildReport := func(repo, tag, digest string, scanned time.Time, id string) string {
		return fmt.Sprintf(`{"report":{"registry":{"server":"index.docker.io"},"artifact":{"repository":%q,"tag":%q,"digest":%q},"updateTimestamp":%q,"vulnerabilities":[{"vulnerabilityID":%q,"resource":"shop","installedVersion":"1","fixedVersion":"2","severity":"HIGH","score":7.8,"description":"ignore this"}]}}`,
			repo, tag, digest, scanned.Format(time.RFC3339), id)
	}
	const operatorCVE = "CVE-2026-1001"
	pinned := "shop/gateway:edge@" + digest
	calls := 0
	read := imageReaderFunc(func(_ context.Context, path string, values url.Values) ([]byte, error) {
		calls++
		if path != vulnerabilityReportsPath || values.Get("limit") != "20" {
			t.Fatalf("operator request = %s %v", path, values)
		}
		switch values.Get("continue") {
		case "":
			newerWrongDigest := buildReport("shop/gateway", "edge", otherDigest, now, "CVE-2026-9999")
			stale := buildReport("shop/stale", "1", "", now.Add(-8*24*time.Hour), operatorCVE)
			first := buildReport("library/shop", "latest", "", now.Add(-time.Hour), "CVE-2026-1009")
			return []byte(`{"metadata":{"continue":"opaque/+"},"items":[` + newerWrongDigest + "," + stale + "," + first + ",{}]}"), nil
		case "opaque/+":
			wantedDigest := buildReport("other/gateway", "older-tag", digest, now.Add(-time.Hour), operatorCVE)
			newer := buildReport("library/shop", "latest", "", now, operatorCVE)
			return []byte(`{"items":[` + wantedDigest + "," + newer + "]}"), nil
		default:
			t.Fatalf("unexpected continuation %v", values)
			return nil, nil
		}
	})
	backend := store.NewMemoryBackend()
	_, err := UpdateImageDocument(ctx, backend, func(d *ImageDocument) {
		d.Reports = map[string]StoredImageReport{
			ImageKey(pinned): {ImageReport: ImageReport{Source: "scanner", Scanned: now, Digest: digest,
				CVEs: []CVE{{ID: operatorCVE, Severity: High}}}},
			ImageKey("shop/stale:1"): {ImageReport: ImageReport{Source: "scanner", Scanned: now}},
			ImageKey("shop/old:1"):   {ImageReport: ImageReport{Source: "scanner", Scanned: now.Add(-8 * 24 * time.Hour)}},
			ImageKey("shop/trimmed"): {ImageReport: ImageReport{Source: "scanner", Scanned: now}, Omitted: 8},
			ImageKey("shop/failed"):  {ImageReport: ImageReport{Source: "scanner", Scanned: now, Error: "scan failed"}},
		}
		d.KEV = []string{operatorCVE}
		d.EPSS = map[string]float64{operatorCVE: .64}
	})
	if err != nil {
		t.Fatal(err)
	}
	refs := []string{pinned, "shop", "shop/stale:1", "shop/old:1", "shop/missing", "shop/missing", "shop/trimmed", "shop/failed"}
	results, gaps, err := NewCombinedImageSource(read, backend).Images(ctx, "default", refs)
	if err != nil || calls != 2 || len(results) != 3 || len(gaps) != 3 {
		t.Fatalf("got %d calls, reports %v, gaps %v, err %v", calls, results, gaps, err)
	}
	for _, ref := range []string{pinned, "shop"} {
		got := results[ref]
		if got.Source != "trivy-operator" || len(got.CVEs) != 1 {
			t.Fatalf("%s = %+v", ref, got)
		}
		cve := got.CVEs[0]
		if cve.ID != operatorCVE || cve.Package != "shop" || cve.Installed != "1" || cve.Fixed != "2" ||
			cve.Severity != High || cve.CVSS != 7.8 || !cve.KEV || cve.EPSS == nil || *cve.EPSS != .64 {
			t.Fatalf("%s CVE = %+v", ref, cve)
		}
	}
	if results[pinned].Digest != digest || results["shop/stale:1"].Source != "scanner" {
		t.Fatalf("digest or fresh fallback missing: %+v", results)
	}
	for i, want := range []struct {
		code  string
		count int
	}{{"image_not_scanned", 2}, {"image_scan_stale", 1}, {"image_scan_truncated", 8}} {
		if gaps[i].Category != CategoryImage || gaps[i].Code != want.code || gaps[i].Count != want.count {
			t.Errorf("unexpected gap %d: %+v", i, gaps[i])
		}
	}
}

func TestOperatorSourceUnavailableAndMalformedPages(t *testing.T) {
	resource := schema.GroupResource{Group: "aquasecurity.github.io", Resource: "vulnerabilityreports"}
	for _, tc := range []struct {
		name, body, code string
		err              error
		wantErr          bool
	}{
		{name: "forbidden", code: "image_operator_forbidden", err: apierrors.NewForbidden(resource, "", errors.New("forbidden"))},
		{name: "missing CRD", code: "image_operator_unavailable", err: apierrors.NewNotFound(resource, "")},
		{name: "unexpected", err: errors.New("unreachable"), wantErr: true},
		{name: "malformed", body: "{", wantErr: true},
		{name: "repeated token", body: `{"metadata":{"continue":"repeat"}}`, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			read := imageReaderFunc(func(context.Context, string, url.Values) ([]byte, error) {
				return []byte(tc.body), tc.err
			})
			results, gaps, err := NewTrivyOperatorSource(read).Images(t.Context(), "default", []string{"shop"})
			if len(results) != 0 || len(gaps) == 0 || gaps[len(gaps)-1].Code != "image_not_scanned" ||
				(err != nil) != tc.wantErr || tc.code != "" && (len(gaps) != 2 || gaps[0].Code != tc.code || gaps[0].Object == nil || gaps[0].Object.Kind != "VulnerabilityReport") {
				t.Fatalf("results=%v gaps=%v err=%v", results, gaps, err)
			}
		})
	}
}

func TestCombinedImageSourceReadErrors(t *testing.T) {
	read := imageReaderFunc(func(context.Context, string, url.Values) ([]byte, error) {
		return nil, errors.New("API unreachable")
	})
	backend := testBackend{Backend: store.NewMemoryBackend(), loadErr: errors.New("store unreachable")}
	_, gaps, err := NewCombinedImageSource(read, backend).Images(t.Context(), "default", []string{"shop"})
	if err != nil || len(gaps) != 3 || gaps[0].Code != "image_operator_read" || gaps[1].Code != "image_scanner_read" {
		t.Fatalf("gaps=%v err=%v", gaps, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := NewCombinedImageSource(read, backend).Images(ctx, "default", []string{"shop"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	backend.loadErr = store.ErrNotFound
	_, gaps, err = NewScannerImageSource(backend).Images(t.Context(), "default", []string{"shop"})
	if err != nil || len(gaps) != 1 || gaps[0].Code != "image_not_scanned" {
		t.Fatalf("missing Secret: gaps=%v err=%v", gaps, err)
	}
}

type testBackend struct {
	store.Backend
	loadErr  error
	conflict func(context.Context) error
}

func (b testBackend) Load(ctx context.Context) (store.Snapshot, error) {
	if b.loadErr != nil {
		return store.Snapshot{}, b.loadErr
	}
	return b.Backend.Load(ctx)
}

func (b testBackend) Save(ctx context.Context, snapshot store.Snapshot, data map[string][]byte) error {
	if b.conflict != nil {
		if err := b.conflict(ctx); err != nil {
			return err
		}
	}
	return b.Backend.Save(ctx, snapshot, data)
}

func TestImageDocumentCompareAndSwap(t *testing.T) {
	ctx := t.Context()
	base := store.NewMemoryBackend()
	digest := "sha256:" + strings.Repeat("a", 64)
	now := time.Now()
	writes := 0
	backend := testBackend{Backend: base, conflict: func(ctx context.Context) error {
		writes++
		if writes > 1 {
			return nil
		}
		_, err := UpdateImageDocument(ctx, base, func(doc *ImageDocument) {
			doc.Reports = map[string]StoredImageReport{ImageKey("shop:1"): {ImageReport: ImageReport{
				Digest: digest, Source: "scanner", Scanned: now, CVEs: []CVE{{ID: "CVE-2026-1001"}},
			}}}
			doc.EPSS = map[string]float64{"CVE-2026-1001": 0, "CVE-2026-2000": .9}
		})
		return err
	}}
	if _, err := UpdateImageDocument(ctx, backend, func(doc *ImageDocument) {
		doc.Images = map[string][]string{"shop": {"shop:1", "shop:2"}}
	}); err != nil {
		t.Fatal(err)
	}
	doc, err := LoadImageDocument(ctx, base)
	if err != nil || writes != 2 || doc.Version != 1 || !slices.Equal(doc.Images["shop"], []string{"shop:1", "shop:2"}) ||
		len(doc.Images) != 1 || len(doc.EPSS) != 1 {
		t.Fatalf("writes=%d doc=%+v err=%v", writes, doc, err)
	}
	ref := "mirror.example/gateway@" + digest
	results, gaps, err := NewScannerImageSource(base).Images(ctx, "shop", []string{ref})
	if err != nil || len(gaps) != 0 || len(results[ref].CVEs) != 1 || results[ref].CVEs[0].EPSS == nil || *results[ref].CVEs[0].EPSS != 0 {
		t.Fatalf("results=%v gaps=%v err=%v", results, gaps, err)
	}
}

func TestImageDocumentFitsBySeverity(t *testing.T) {
	ctx := t.Context()
	b := store.NewMemoryBackend()
	rng := rand.New(rand.NewPCG(1, 2))
	const lowCount = 1800
	cves := make([]CVE, 0, lowCount+2)
	for range lowCount {
		pkg := make([]byte, 600)
		for j := range pkg {
			pkg[j] = byte(rng.Uint32())
		}
		cves = append(cves, CVE{ID: "CVE-2026-1002", Package: hex.EncodeToString(pkg), Severity: Low})
	}
	high := CVE{ID: "CVE-2026-1001", Package: "shop", Severity: High}
	critical := CVE{ID: "CVE-2026-1000", Package: "gateway", Severity: Critical}
	omitted, err := UpdateImageDocument(ctx, b, func(doc *ImageDocument) {
		doc.Reports = map[string]StoredImageReport{
			"shop": {ImageReport: ImageReport{CVEs: append(cves, high)}},
			"auth": {ImageReport: ImageReport{CVEs: []CVE{critical}}},
		}
	})
	if err != nil || omitted == 0 || omitted > lowCount {
		t.Fatalf("omitted=%d err=%v", omitted, err)
	}
	snap, err := b.Load(ctx)
	if err != nil || len(snap.Data[imageDocumentKey]) >= maxImageDocumentGzip {
		t.Fatalf("size=%d err=%v", len(snap.Data[imageDocumentKey]), err)
	}
	doc, err := LoadImageDocument(ctx, b)
	if err != nil || doc.Reports["shop"].Omitted != omitted || doc.Reports["shop"].CVEs[0] != high ||
		doc.Reports["auth"].CVEs[0] != critical {
		t.Fatalf("trimmed results do not preserve severity order: %v", err)
	}
}

func TestImageDocumentRefusesCorruptAndUnknownVersions(t *testing.T) {
	ctx := t.Context()
	for _, data := range [][]byte{[]byte("not gzip"), make([]byte, maxImageDocumentGzip), func() []byte {
		body, err := compressImageDocument(ImageDocument{Version: 2})
		if err != nil {
			t.Fatal(err)
		}
		return body
	}()} {
		b := store.NewMemoryBackend()
		snap, _ := b.Load(ctx)
		if err := b.Save(ctx, snap, map[string][]byte{imageDocumentKey: data}); err != nil {
			t.Fatal(err)
		}
		if _, err := UpdateImageDocument(ctx, b, func(*ImageDocument) {}); err == nil {
			t.Fatal("expected image document write to fail")
		}
		after, _ := b.Load(ctx)
		if !slices.Equal(data, after.Data[imageDocumentKey]) {
			t.Fatal("corrupt image document was replaced")
		}
	}
}

func TestOperatorZeroVulnerabilitiesIsAResult(t *testing.T) {
	read := imageReaderFunc(func(context.Context, string, url.Values) ([]byte, error) {
		return json.Marshal(map[string]any{"items": []map[string]any{
			{"report": map[string]any{"artifact": map[string]string{"repository": "shop", "tag": "latest"},
				"updateTimestamp": time.Now().UTC(), "vulnerabilities": []CVE{}}},
			{"report": map[string]any{"artifact": map[string]string{"repository": "auth", "tag": "latest"},
				"updateTimestamp": time.Now().UTC()}},
		}})
	})
	results, gaps, err := NewTrivyOperatorSource(read).Images(t.Context(), "default", []string{"shop", "auth"})
	if err != nil || len(results) != 1 || results["shop"].Source != "trivy-operator" || len(results["shop"].CVEs) != 0 ||
		len(gaps) != 1 || gaps[0].Count != 1 || gaps[0].Code != "image_not_scanned" {
		t.Fatalf("results=%v gaps=%v err=%v", results, gaps, err)
	}
}
