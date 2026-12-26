package secscan

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

type scannerImageSource struct {
	backend store.Backend
}

// NewScannerImageSource reads the scanner document from the given backend.
func NewScannerImageSource(backend store.Backend) ImageSource {
	return scannerImageSource{backend: backend}
}

func (s scannerImageSource) Images(ctx context.Context, _ string, refs []string) (map[string]ImageReport, []Gap, error) {
	doc, err := s.read(ctx, refs)
	reports, gaps := imageCoverage(refs, doc.match(refs), time.Now())
	enrichImages(reports, doc)
	return reports, gaps, err
}

func (s scannerImageSource) read(ctx context.Context, refs []string) (ImageDocument, error) {
	if s.backend == nil || len(refs) == 0 {
		return ImageDocument{}, nil
	}
	doc, err := LoadImageDocument(ctx, s.backend)
	if errors.Is(err, store.ErrNotFound) {
		return ImageDocument{}, nil
	}
	return doc, err
}

func (doc ImageDocument) match(refs []string) map[string]StoredImageReport {
	byDigest := make(map[string]StoredImageReport)
	for _, report := range doc.Reports {
		if report.Digest != "" && report.Error == "" && report.Scanned.After(byDigest[report.Digest].Scanned) {
			byDigest[report.Digest] = report
		}
	}
	matches := make(map[string]StoredImageReport)
	for _, ref := range refs {
		key := ImageKey(ref)
		report, ok := doc.Reports[key]
		if match, exists := byDigest[key]; exists && (!ok || report.Error != "" || match.Scanned.After(report.Scanned)) {
			report, ok = match, true
		}
		if ok && key != "" {
			matches[ref] = report
		}
	}
	return matches
}

type combinedImageSource struct {
	operator operatorImageSource
	scanner  scannerImageSource
}

// NewCombinedImageSource prefers fresh Trivy Operator reports for this cluster,
// falls back to scanner reports, and enriches both from the scanner document.
func NewCombinedImageSource(reader Reader, backend store.Backend) ImageSource {
	return combinedImageSource{operatorImageSource{reader}, scannerImageSource{backend}}
}

func (s combinedImageSource) Images(ctx context.Context, _ string, refs []string) (map[string]ImageReport, []Gap, error) {
	now := time.Now()
	operator, gaps, err := s.operator.read(ctx, refs)
	if err != nil {
		gaps = append(gaps, operatorGap("image_operator_read", "Trivy Operator reports could not be read"))
	}
	doc, err := s.scanner.read(ctx, refs)
	if err != nil {
		gap := imageGap("image_scanner_read", "Scanner results could not be read", 0)
		gap.Object = &ObjectRef{Kind: "Secret", Name: store.SecurityImagesSecretName}
		gaps = append(gaps, gap)
	}
	if err := ctx.Err(); err != nil {
		return nil, gaps, err
	}

	scanned := doc.match(refs)
	if operator == nil {
		operator = scanned
	} else {
		for ref, report := range scanned {
			current, exists := operator[ref]
			if !exists || !freshImage(current, now) && freshImage(report, now) {
				operator[ref] = report
			}
		}
	}
	reports, coverage := imageCoverage(refs, operator, now)
	enrichImages(reports, doc)
	return reports, append(gaps, coverage...), nil
}

func freshImage(report StoredImageReport, now time.Time) bool {
	return report.Error == "" && !report.Scanned.IsZero() && !report.Scanned.Before(now.Add(-7*24*time.Hour))
}

func imageCoverage(refs []string, reports map[string]StoredImageReport, now time.Time) (map[string]ImageReport, []Gap) {
	results := make(map[string]ImageReport)
	var missing, stale, omitted int
	seen := make(map[string]struct{})
	for _, ref := range refs {
		if _, ok := seen[ref]; ok {
			continue
		}
		seen[ref] = struct{}{}
		r, ok := reports[ref]
		switch {
		case !ok || r.Error != "":
			missing++
		case !freshImage(r, now):
			stale++
		default:
			omitted += r.Omitted
			if r.Omitted == 0 || len(r.CVEs) > 0 {
				results[ref] = r.ImageReport
			}
		}
	}
	var gaps []Gap
	if missing > 0 {
		gaps = append(gaps, imageGap("image_not_scanned", "Image not scanned", missing))
	}
	if stale > 0 {
		gaps = append(gaps, imageGap("image_scan_stale", "Image scan is older than 7 days or has no scan time", stale))
	}
	if omitted > 0 {
		gaps = append(gaps, imageGap("image_scan_truncated", fmt.Sprintf("%d vulnerability records were omitted to fit the scanner Secret", omitted), omitted))
	}
	return results, gaps
}

func imageGap(code, message string, count int) Gap {
	return Gap{Category: CategoryImage, Code: code, Text: message, Count: count}
}

func enrichImages(reports map[string]ImageReport, doc ImageDocument) {
	kev := make(map[string]struct{}, len(doc.KEV))
	for _, id := range doc.KEV {
		kev[id] = struct{}{}
	}
	for ref, report := range reports {
		// Matches of the same report may share the original slice.
		report.CVEs = slices.Clone(report.CVEs)
		for i := range report.CVEs {
			cve := &report.CVEs[i]
			_, cve.KEV = kev[cve.ID]
			if score, ok := doc.EPSS[cve.ID]; ok {
				cve.EPSS = &score
			}
		}
		reports[ref] = report
	}
}
