package secscan

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/store"
)

const (
	imageDocumentKey     = "images.json.gz"
	imageDocumentVersion = 1
	maxImageDocumentGzip = 900 << 10
	maxImageDocumentJSON = 32 << 20
)

// ImageDocument is the shared state of k9w and the scanner in SecurityImagesSecretName.
type ImageDocument struct {
	Version int                          `json:"version"`
	Images  map[string][]string          `json:"images,omitempty"`
	Reports map[string]StoredImageReport `json:"reports,omitempty"`
	KEV     []string                     `json:"kev,omitempty"`
	EPSS    map[string]float64           `json:"epss,omitempty"`
}

// StoredImageReport records any omissions necessary to fit the Secret alongside
// the image inventory.
type StoredImageReport struct {
	ImageReport
	Omitted int `json:"omitted,omitempty"`
}

// ImageKey identifies an image by digest if pinned, or by canonical repository
// and tag. It returns an empty key for an invalid image reference.
func ImageKey(ref string) string {
	normalized := config.NormalizeImageRef(ref)
	if _, digest, ok := strings.Cut(normalized, "@"); ok {
		return digest
	}
	return normalized
}

// LoadImageDocument reads the versioned scanner document.
func LoadImageDocument(ctx context.Context, backend store.Backend) (ImageDocument, error) {
	snapshot, err := backend.Load(ctx)
	if err != nil {
		return ImageDocument{}, err
	}
	return decodeImageDocument(snapshot.Data[imageDocumentKey])
}

func decodeImageDocument(data []byte) (ImageDocument, error) {
	doc := ImageDocument{Version: imageDocumentVersion}
	if len(data) == 0 {
		return doc, nil
	}
	if len(data) >= maxImageDocumentGzip {
		return ImageDocument{}, errors.New("image document exceeds compressed size limit")
	}
	r, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return ImageDocument{}, fmt.Errorf("read image document: %w", err)
	}
	defer r.Close()
	raw, err := io.ReadAll(io.LimitReader(r, maxImageDocumentJSON+1))
	if err != nil {
		return ImageDocument{}, fmt.Errorf("read image document: %w", err)
	}
	if len(raw) > maxImageDocumentJSON {
		return ImageDocument{}, errors.New("image document exceeds decoded size limit")
	}
	doc = ImageDocument{}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return ImageDocument{}, fmt.Errorf("decode image document: %w", err)
	}
	if doc.Version != imageDocumentVersion {
		return ImageDocument{}, fmt.Errorf("unsupported image document version %d", doc.Version)
	}
	return doc, nil
}

// UpdateImageDocument applies an update using compare-and-swap and reports the
// number of additional vulnerability records omitted to fit the Secret. The
// update may be applied again, to a newer document, on conflict.
func UpdateImageDocument(ctx context.Context, backend store.Backend, update func(*ImageDocument)) (int, error) {
	for attempt := range store.CASAttempts {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if err := store.CASBackoff(ctx, attempt); err != nil {
			return 0, err
		}
		base, err := backend.Load(ctx)
		if err != nil {
			return 0, err
		}
		doc, err := decodeImageDocument(base.Data[imageDocumentKey])
		if err != nil {
			return 0, err
		}
		update(&doc)
		encoded, omitted, err := fitImageDocument(ctx, doc)
		if err != nil {
			return 0, err
		}
		data := make(map[string][]byte, len(base.Data)+1)
		maps.Copy(data, base.Data)
		data[imageDocumentKey] = encoded
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if err := backend.Save(ctx, base, data); !errors.Is(err, store.ErrConflict) {
			return omitted, err
		}
	}
	return 0, store.ErrConflict
}

func fitImageDocument(ctx context.Context, doc ImageDocument) ([]byte, int, error) {
	full, err := compressImageDocument(doc)
	if err != nil || full != nil {
		return full, 0, err
	}
	// Work in stable severity order across every image. Try the full document
	// first, since the search costs several compressions for a large inventory.
	type entry struct {
		key string
		cve CVE
	}
	var ordered []entry
	for _, key := range slices.Sorted(maps.Keys(doc.Reports)) {
		for _, cve := range doc.Reports[key].CVEs {
			ordered = append(ordered, entry{key, cve})
		}
	}
	slices.SortStableFunc(ordered, func(a, b entry) int {
		return severityRank(b.cve.Severity) - severityRank(a.cve.Severity)
	})
	trimmed := doc
	trimmed.Reports = maps.Clone(doc.Reports)
	low, high := 0, len(ordered)
	var best []byte
	kept := 0
	for low <= high {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		mid := low + (high-low)/2
		for key, report := range doc.Reports {
			report.Omitted += len(report.CVEs)
			report.CVEs = nil
			trimmed.Reports[key] = report
		}
		for _, e := range ordered[:mid] {
			report := trimmed.Reports[e.key]
			report.CVEs = append(report.CVEs, e.cve)
			report.Omitted--
			trimmed.Reports[e.key] = report
		}
		encoded, err := compressImageDocument(trimmed)
		if err != nil {
			return nil, 0, err
		}
		if encoded == nil {
			high = mid - 1
		} else {
			best, kept = encoded, mid
			low = mid + 1
		}
	}
	if best == nil {
		return nil, 0, errors.New("image inventory, report metadata and KEV feed exceed Secret size limit")
	}
	return best, len(ordered) - kept, nil
}

func compressImageDocument(doc ImageDocument) ([]byte, error) {
	if len(doc.EPSS) > 0 {
		scores := make(map[string]float64)
		for _, report := range doc.Reports {
			for _, cve := range report.CVEs {
				if score, ok := doc.EPSS[cve.ID]; ok {
					scores[cve.ID] = score
				}
			}
		}
		doc.EPSS = scores
	}
	raw, err := json.Marshal(doc)
	if err != nil || len(raw) > maxImageDocumentJSON {
		return nil, err
	}
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := w.Write(raw); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	if buf.Len() >= maxImageDocumentGzip {
		return nil, nil
	}
	return buf.Bytes(), nil
}

func severityRank(severity Severity) int {
	switch severity {
	case Critical:
		return 4
	case High:
		return 3
	case Medium:
		return 2
	default:
		return 1
	}
}

// ImageSeverity translates Trivy's severity labels to the security check scale.
func ImageSeverity(label string) Severity {
	switch strings.ToUpper(label) {
	case "CRITICAL":
		return Critical
	case "HIGH":
		return High
	case "MEDIUM":
		return Medium
	default:
		return Low
	}
}
