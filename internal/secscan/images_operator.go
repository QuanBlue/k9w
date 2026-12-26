package secscan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/config"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

const vulnerabilityReportsPath = "/apis/aquasecurity.github.io/v1alpha1/vulnerabilityreports"

type operatorImageSource struct {
	reader Reader
}

// NewTrivyOperatorSource reads Trivy Operator reports from one cluster.
func NewTrivyOperatorSource(reader Reader) ImageSource {
	return operatorImageSource{reader: reader}
}

func (s operatorImageSource) Images(ctx context.Context, _ string, refs []string) (map[string]ImageReport, []Gap, error) {
	reports, gaps, err := s.read(ctx, refs)
	results, coverage := imageCoverage(refs, reports, time.Now())
	return results, append(gaps, coverage...), err
}

type operatorPage struct {
	Metadata struct {
		Continue string `json:"continue"`
	} `json:"metadata"`
	Items []struct {
		Report *operatorReport `json:"report"`
	} `json:"items"`
}

type operatorReport struct {
	Registry struct {
		Server string `json:"server"`
	} `json:"registry"`
	Artifact struct {
		Repository string `json:"repository"`
		Tag        string `json:"tag"`
		Digest     string `json:"digest"`
	} `json:"artifact"`
	UpdateTimestamp time.Time `json:"updateTimestamp"`
	Vulnerabilities []struct {
		ID        string  `json:"vulnerabilityID"`
		Package   string  `json:"resource"`
		Installed string  `json:"installedVersion"`
		Fixed     string  `json:"fixedVersion"`
		Severity  string  `json:"severity"`
		Score     float64 `json:"score"`
	} `json:"vulnerabilities"`
}

type operatorMatch struct {
	report StoredImageReport
	exact  bool
}

func (s operatorImageSource) read(ctx context.Context, refs []string) (map[string]StoredImageReport, []Gap, error) {
	if len(refs) == 0 || s.reader == nil {
		return nil, nil, nil
	}
	byDigest, byTag := make(map[string][]string), make(map[string][]string)
	for _, ref := range refs {
		repoTag, digest, _ := strings.Cut(config.NormalizeImageRef(ref), "@")
		if digest != "" {
			byDigest[digest] = append(byDigest[digest], ref)
		}
		// A digest-only reference has no tag to fall back to.
		if strings.LastIndexByte(repoTag, ':') > strings.LastIndexByte(repoTag, '/') {
			byTag[repoTag] = append(byTag[repoTag], ref)
		}
	}
	matches := make(map[string]operatorMatch)
	query := url.Values{"limit": {"20"}}
	var gaps []Gap
	var readErr error
	for {
		if err := ctx.Err(); err != nil {
			readErr = err
			break
		}
		body, err := s.reader.Get(ctx, vulnerabilityReportsPath, query)
		if err != nil {
			switch {
			case apierrors.IsForbidden(err):
				gaps = append(gaps, operatorGap("image_operator_forbidden", "Trivy Operator reports are forbidden"))
			case apierrors.IsNotFound(err):
				gaps = append(gaps, operatorGap("image_operator_unavailable", "Trivy Operator reports are unavailable"))
			default:
				readErr = fmt.Errorf("read Trivy Operator reports: %w", err)
			}
			break
		}
		var page operatorPage
		if err := json.Unmarshal(body, &page); err != nil {
			readErr = fmt.Errorf("decode Trivy Operator reports: %w", err)
			break
		}
		for _, item := range page.Items {
			if item.Report != nil && item.Report.Vulnerabilities != nil {
				item.Report.match(matches, byDigest, byTag)
			}
		}
		next := page.Metadata.Continue
		if next == "" {
			break
		}
		if next == query.Get("continue") {
			readErr = errors.New("continuation token repeated by Trivy Operator")
			break
		}
		query.Set("continue", next)
	}
	out := make(map[string]StoredImageReport, len(matches))
	for ref, match := range matches {
		out[ref] = match.report
	}
	return out, gaps, readErr
}

func (r *operatorReport) match(matches map[string]operatorMatch, byDigest, byTag map[string][]string) {
	digest := r.Artifact.Digest
	name := r.Artifact.Repository
	if r.Registry.Server != "" {
		name = r.Registry.Server + "/" + name
	}
	if r.Artifact.Tag != "" {
		name += ":" + r.Artifact.Tag
	}
	var tagMatches []string
	if r.Artifact.Tag != "" {
		tagMatches = byTag[config.NormalizeImageRef(name)]
	}
	var projected *StoredImageReport
	for _, refs := range [][]string{byDigest[digest], tagMatches} {
		for _, ref := range refs {
			_, wantedDigest, _ := strings.Cut(ref, "@")
			exact := digest != "" && digest == wantedDigest
			if wantedDigest != "" && digest != "" && !exact {
				continue
			}
			old, exists := matches[ref]
			if exists && (old.exact == exact && !r.UpdateTimestamp.After(old.report.Scanned) || old.exact && !exact) {
				continue
			}
			if projected == nil {
				projected = &StoredImageReport{ImageReport: ImageReport{Source: "trivy-operator", Digest: digest, Scanned: r.UpdateTimestamp}}
				for _, v := range r.Vulnerabilities {
					projected.CVEs = append(projected.CVEs, CVE{
						ID: v.ID, Package: v.Package, Installed: v.Installed, Fixed: v.Fixed,
						Severity: ImageSeverity(v.Severity), CVSS: v.Score,
					})
				}
			}
			matches[ref] = operatorMatch{report: *projected, exact: exact}
		}
	}
}

// Source availability is scoped to the API resource. An image successfully
// checked by the scanner can resolve a finding even without this resource.
func operatorGap(code, message string) Gap {
	gap := imageGap(code, message, 0)
	gap.Object = &ObjectRef{Group: "aquasecurity.github.io", Kind: "VulnerabilityReport"}
	return gap
}
