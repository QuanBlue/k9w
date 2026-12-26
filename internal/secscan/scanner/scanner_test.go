package scanner

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/secscan"
	"github.com/QuanBlue/k9w/internal/store"
)

const testScanReport = `{"SchemaVersion":2,"ArtifactType":"container_image","Metadata":{"ImageID":"ignore-config-id","RepoDigests":["docker.io/shop/gateway@sha256:eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"],"ImageConfig":{"created":"2026-12-01T10:00:00Z","config":{"Env":["SECRET=discard-me"]}}},"Results":[{"Vulnerabilities":[{"VulnerabilityID":"CVE-2026-1001","PkgName":"gateway","InstalledVersion":"1","FixedVersion":"2","Severity":"CRITICAL","CVSS":{"nvd":{"V3Score":9.8}},"Description":"discard-me"}]},{"Vulnerabilities":[{"VulnerabilityID":"CVE-2026-1002","PkgName":"shop","Severity":"MEDIUM"}]}]}`

func fakeTrivy(t *testing.T, calls string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "trivy")
	t.Setenv("SCANNER_TEST_CALLS", calls)
	body := `#!/bin/sh
set -eu
test "$1" = image
test "$2" = --image-src
test "$3" = remote
while [ "$1" != -- ]; do shift; done
shift
test "$#" = 1
printf "%s\n" "$1" >> "$SCANNER_TEST_CALLS"
case "$1" in
  */fail:1) echo 'registry credentials' >&2; exit 42 ;;
  */slow:1) exec sleep 5 ;;
  */empty:1) printf '%s' '{"SchemaVersion":2,"ArtifactType":"container_image"}'; exit ;;
  */malformed:1) printf '%s' '{"Results":[]}'; exit ;;
esac
printf '%s' '` + testScanReport + `'
`
	if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func testFeeds(t *testing.T, handler http.HandlerFunc) feedClient {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	return feedClient{server.Client(), server.URL + "/kev", server.URL + "/epss"}
}

func writeCSV(w http.ResponseWriter, csv string) {
	gz := gzip.NewWriter(w)
	_, _ = gz.Write([]byte(csv))
	_ = gz.Close()
}

type conflictingBackend struct {
	store.Backend
	saves int
}

func (b *conflictingBackend) Save(ctx context.Context, snapshot store.Snapshot, data map[string][]byte) error {
	b.saves++
	if b.saves == 1 {
		// k9w changes its image inventory while the scanner saves its results.
		if err := WriteImageList(ctx, b.Backend, map[string][]string{"auth": {"shop/new:1"}}); err != nil {
			return err
		}
	}
	return b.Backend.Save(ctx, snapshot, data)
}

func TestScannerUsesPinnedCacheAndSurvivesFailuresAndInventoryConflict(t *testing.T) {
	ctx := t.Context()
	base := store.NewMemoryBackend()
	recentDigest := "sha256:" + strings.Repeat("a", 64)
	expiredDigest := "sha256:" + strings.Repeat("b", 64)
	recent := "shop/auth@" + recentDigest
	expired := "shop/auth@" + expiredDigest
	refs := []string{
		recent, "shop/other@" + recentDigest, expired, "shop/fail:1", "shop/gateway:1", "shop/empty:1", "shop/slow:1",
	}
	if err := WriteImageList(ctx, base, map[string][]string{"shop": refs}); err != nil {
		t.Fatal(err)
	}
	_, err := secscan.UpdateImageDocument(ctx, base, func(doc *secscan.ImageDocument) {
		doc.Images["shop"] = append(doc.Images["shop"], "--input=/tmp/fake")
		now := time.Now().UTC()
		doc.Reports = map[string]secscan.StoredImageReport{
			recentDigest:  {ImageReport: secscan.ImageReport{Digest: recentDigest, Source: "scanner", Scanned: now.Add(-19 * time.Hour)}},
			expiredDigest: {ImageReport: secscan.ImageReport{Digest: expiredDigest, Source: "scanner", Scanned: now.Add(-21 * time.Hour)}},
			"unneeded:1":  {},
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	calls := filepath.Join(t.TempDir(), "calls")
	var logs bytes.Buffer
	opts := Options{
		TrivyPath: fakeTrivy(t, calls), CacheDir: t.TempDir(), ImageTimeout: 250 * time.Millisecond, RunTimeout: 5 * time.Second,
		Logger: slog.New(slog.NewTextHandler(&logs, nil)),
	}
	feeds := testFeeds(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/kev":
			fmt.Fprint(w, `{"vulnerabilities":[{"cveID":"CVE-2026-9000"},{"cveID":"CVE-2026-1001"},{"cveID":"CVE-2026-1001"}]}`)
		case "/epss":
			http.Redirect(w, r, "/epss-daily.csv.gz", http.StatusFound)
		case "/epss-daily.csv.gz":
			writeCSV(w, "#model_version=test\ncve,epss,percentile\nCVE-2026-1001,0.9,0.98\nCVE-2026-1002,0,0.01\nCVE-2026-9000,0.9,0.98\n")
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	b := &conflictingBackend{Backend: base}
	if err := run(ctx, b, opts, feeds); err != nil {
		t.Fatal(err)
	}
	out, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	executed := strings.Fields(string(out))
	want := []string{expired, "shop/empty:1", "shop/fail:1", "shop/gateway:1", "shop/slow:1"}
	slices.Sort(want)
	slices.Sort(executed)
	if !slices.Equal(executed, want) || strings.Contains(logs.String(), "registry credentials") ||
		!strings.Contains(logs.String(), "scanned=3 skipped=1 failed=2 remaining=0") {
		t.Fatalf("calls=%v logs=%s", executed, logs.String())
	}

	doc, err := secscan.LoadImageDocument(ctx, b)
	if err != nil || b.saves < 3 || !slices.Equal(doc.Images["auth"], []string{"shop/new:1"}) || len(doc.Reports) != 4 ||
		!slices.Equal(doc.KEV, []string{"CVE-2026-1001", "CVE-2026-9000"}) || len(doc.EPSS) != 2 || doc.EPSS["CVE-2026-1001"] != .9 {
		t.Fatalf("saves=%d doc=%+v err=%v", b.saves, doc, err)
	}
	reports, gaps, err := secscan.NewScannerImageSource(b).Images(ctx, "shop", refs)
	if err != nil || len(gaps) != 1 || gaps[0].Count != 2 || len(reports) != len(refs)-2 ||
		len(reports["shop/empty:1"].CVEs) != 0 {
		t.Fatalf("reports=%v gaps=%v err=%v", reports, gaps, err)
	}
	report := reports["shop/gateway:1"]
	if report.Built.IsZero() || report.Digest != "sha256:"+strings.Repeat("e", 64) || len(report.CVEs) != 2 {
		t.Fatalf("report=%+v", report)
	}
	cve := report.CVEs[0]
	if cve.Severity != secscan.Critical || cve.CVSS != 9.8 || cve.Fixed != "2" || cve.EPSS == nil || *cve.EPSS != .9 || !cve.KEV {
		t.Fatalf("CVE=%+v", cve)
	}
}

func TestScannerRunDeadlineKeepsPreviousResultAndFeeds(t *testing.T) {
	ctx := t.Context()
	b := store.NewMemoryBackend()
	var refs []string
	for _, name := range []string{"empty", "slow", "z"} {
		refs = append(refs, "shop/"+name+":1")
	}
	if err := WriteImageList(ctx, b, map[string][]string{"shop": refs}); err != nil {
		t.Fatal(err)
	}
	_, err := secscan.UpdateImageDocument(ctx, b, func(doc *secscan.ImageDocument) {
		doc.Reports = map[string]secscan.StoredImageReport{
			secscan.ImageKey(refs[1]): {ImageReport: secscan.ImageReport{Scanned: time.Now().Add(-time.Hour), Source: "scanner",
				CVEs: []secscan.CVE{{ID: "CVE-2026-1000"}}}},
		}
		doc.KEV = []string{"CVE-2026-1000"}
		doc.EPSS = map[string]float64{"CVE-2026-1000": .8}
	})
	if err != nil {
		t.Fatal(err)
	}
	feeds := testFeeds(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	calls := filepath.Join(t.TempDir(), "calls")
	opts := Options{TrivyPath: fakeTrivy(t, calls), ImageTimeout: 5 * time.Second, RunTimeout: time.Second}
	if err := run(ctx, b, opts, feeds); err != nil {
		t.Fatal(err)
	}
	out, err := os.ReadFile(calls)
	if err != nil || !slices.Equal(strings.Fields(string(out)), refs[:2]) {
		t.Fatalf("calls=%q err=%v", out, err)
	}
	results, gaps, err := secscan.NewScannerImageSource(b).Images(ctx, "shop", refs)
	if err != nil || len(gaps) != 1 || gaps[0].Count != 1 || len(results) != 2 {
		t.Fatalf("results=%v gaps=%v err=%v", results, gaps, err)
	}
	cve := results[refs[1]].CVEs[0]
	if !cve.KEV || cve.EPSS == nil || *cve.EPSS != .8 {
		t.Fatalf("lost previous feed data: %+v", cve)
	}
}

func TestScanImageValidationAndOutputLimit(t *testing.T) {
	calls := filepath.Join(t.TempDir(), "calls")
	opts := Options{TrivyPath: fakeTrivy(t, calls), ImageTimeout: time.Second}
	for _, ref := range []string{"--input=shop", "shop;echo", "shop:1\n--input", "https://registry.example/shop"} {
		if _, err := scanImage(t.Context(), opts, "", ref); err == nil || !strings.Contains(err.Error(), "invalid image reference") {
			t.Fatalf("ref %q: %v", ref, err)
		}
	}
	if _, err := os.Stat(calls); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Trivy was invoked for an invalid reference: %v", err)
	}
	if _, err := scanImage(t.Context(), opts, "", "shop/malformed:1"); err == nil {
		t.Fatal("accepted a non-image report")
	}
	var output trivyOutput
	if _, err := output.Write(make([]byte, maxTrivyOutput+1)); err == nil {
		t.Fatal("accepted oversized Trivy output")
	}
}

func TestDockerConfigUsesMountedAuths(t *testing.T) {
	dir := t.TempDir()
	for name, data := range map[string]string{
		"0000.json": `{"auths":{"shop.example":{"auth":"first"}},"credsStore":"ignore"}`,
		"0001.json": `{"auths":{"shop.example":{"auth":"second"},"auth.example":{"auth":"third"}}}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out, cleanup, err := dockerConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	file := filepath.Join(out, "config.json")
	data, err := os.ReadFile(file)
	if err != nil || string(data) != `{"auths":{"auth.example":{"auth":"third"},"shop.example":{"auth":"first"}}}` {
		t.Fatalf("merged Docker config = %s, err = %v", data, err)
	}
	fi, err := os.Stat(file)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("config mode = %v, err = %v", fi, err)
	}
	cleanup()
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary config survived cleanup: %v", err)
	}
	if _, _, err := dockerConfig(t.TempDir()); err == nil {
		t.Fatal("missing configs were accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, "0002.json"), []byte(`{"auths":null}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := dockerConfig(dir); err == nil {
		t.Fatal("invalid config was accepted")
	}
}

func TestWriteImageListPreservesOtherClusters(t *testing.T) {
	b := store.NewMemoryBackend()
	if err := WriteImageList(t.Context(), b, map[string][]string{"shop": {"shop"}, "gone": {"auth"}, "kept": {"gateway"}}); err != nil {
		t.Fatal(err)
	}
	if err := WriteImageList(t.Context(), b, map[string][]string{"shop": {"shop:2", "shop:1", "shop:2", "--input=shop"}, "gone": nil}); err != nil {
		t.Fatal(err)
	}
	doc, err := secscan.LoadImageDocument(t.Context(), b)
	if err != nil || len(doc.Images) != 2 || !slices.Equal(doc.Images["kept"], []string{"gateway"}) ||
		!slices.Equal(doc.Images["shop"], []string{"shop:1", "shop:2"}) {
		t.Fatalf("images=%v err=%v", doc.Images, err)
	}
}

func TestScannerCheckpointsAndSkipsEmptyInventory(t *testing.T) {
	ctx := t.Context()
	b := &conflictingBackend{Backend: store.NewMemoryBackend(), saves: 1}
	if err := Run(ctx, b, Options{TrivyPath: "unused", ImageTimeout: DefaultImageTimeout, RunTimeout: DefaultRunTimeout}); err != nil || b.saves != 1 {
		t.Fatalf("empty inventory: saves=%d err=%v", b.saves, err)
	}
	refs := make([]string, 0, checkpointSize+1)
	for n := range checkpointSize + 1 {
		refs = append(refs, fmt.Sprintf("shop/gateway:%d", n))
	}
	if err := WriteImageList(ctx, b.Backend, map[string][]string{"shop": refs}); err != nil {
		t.Fatal(err)
	}
	feeds := testFeeds(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	calls := filepath.Join(t.TempDir(), "calls")
	opts := Options{TrivyPath: fakeTrivy(t, calls), ImageTimeout: time.Second, RunTimeout: 5 * time.Second}
	if err := run(ctx, b, opts, feeds); err != nil {
		t.Fatal(err)
	}
	doc, err := secscan.LoadImageDocument(ctx, b)
	if err != nil || len(doc.Reports) != len(refs) || b.saves != 3 {
		t.Fatalf("reports=%d saves=%d err=%v", len(doc.Reports), b.saves, err)
	}
}
