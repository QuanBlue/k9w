package secscan

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"slices"
	"strings"
	"time"
)

func newFinding(rule string, category Category, severity Severity, exposure Exposure, ref ObjectRef, detail string, now time.Time) Finding {
	hash := sha256.Sum256([]byte(rule + "\x00" + objectKey(ref) + "\x00" + detail))
	return Finding{ID: hex.EncodeToString(hash[:16]), Rule: rule, Category: category, Severity: severity, Exposure: exposure, Object: ref, LastSeen: now}
}

func severityRank(s Severity) int {
	switch s {
	case Critical:
		return 4
	case High:
		return 3
	case Medium:
		return 2
	case Low:
		return 1
	}
	return 0
}

func exposureRank(e Exposure) int {
	switch e {
	case ExposurePublic:
		return 3
	case ExposurePossible:
		return 2
	case ExposureCluster:
		return 1
	}
	return 0
}

func moreExposed(a, b Exposure) Exposure {
	if exposureRank(a) > exposureRank(b) {
		return a
	}
	return b
}

func endpointSeverity(rule string, e Exposure, confirmed bool) Severity {
	if e == ExposurePublic && confirmed {
		return Critical
	}
	switch rule {
	case "actuator-env", "actuator-heapdump", "actuator-gateway-routes":
		return High
	}
	if e == ExposurePublic {
		return High
	}
	return Medium
}

func configSeverity(s Severity, e Exposure) Severity {
	if e != ExposurePublic {
		return s
	}
	switch s {
	case Low:
		return Medium
	case Medium:
		return High
	}
	return High
}

func imageSeverity(c CVE, e Exposure) Severity {
	if e == ExposurePublic {
		if c.KEV || (c.EPSS != nil && *c.EPSS >= .5) {
			return Critical
		}
		return c.Severity
	}
	if c.KEV {
		return High
	}
	switch c.Severity {
	case Critical:
		return High
	case High:
		return Medium
	default:
		return Low
	}
}

func cveCompare(a, b CVE) int {
	if a.KEV != b.KEV {
		if a.KEV {
			return -1
		}
		return 1
	}
	epss := func(v *float64) float64 {
		if v != nil {
			return *v
		}
		return -1
	}
	return cmp.Or(cmp.Compare(epss(b.EPSS), epss(a.EPSS)),
		cmp.Compare(severityRank(b.Severity), severityRank(a.Severity)),
		strings.Compare(a.ID, b.ID), strings.Compare(a.Package, b.Package), strings.Compare(a.Installed, b.Installed))
}

// ImageFindings combines scanner reports and image-reference checks into at
// most one finding for each image in use. Built dates over a year old are flagged.
func ImageFindings(refsInUse map[string][]ObjectRef, reports map[string]ImageReport, exposure map[ObjectRef]Exposure, now time.Time) []Finding {
	var findings []Finding
	for _, ref := range slices.Sorted(maps.Keys(refsInUse)) {
		usedBy := slices.Clone(refsInUse[ref])
		sortObjects(usedBy)
		usedBy = slices.Compact(usedBy)
		e := ExposureNone
		for _, owner := range usedBy {
			e = moreExposed(exposure[owner], e)
		}
		report, ok := reports[ref]
		scanned := ok && report.Error == ""
		im := &Image{Ref: ref, UsedBy: usedBy}
		rule, title, severity := "", "", Low
		var evidence []string
		if scanned {
			im.Digest, im.Source, im.Scanned = report.Digest, report.Source, report.Scanned
			im.Counts = make(map[string]int)
			if len(report.CVEs) > 0 {
				rule, title = "image-vulnerabilities", "Image has known vulnerabilities"
				cves := slices.Clone(report.CVEs)
				for _, c := range cves {
					im.Counts[string(c.Severity)]++
					if c.Fixed != "" {
						im.Fixable++
					}
					if s := imageSeverity(c, e); severityRank(s) > severityRank(severity) {
						severity = s
					}
				}
				slices.SortFunc(cves, cveCompare)
				im.CVEs = slices.Clone(cves[:min(len(cves), MaxCVEs)])
			}
			if !now.IsZero() && !report.Built.IsZero() && report.Built.Before(now.AddDate(-1, 0, 0)) {
				evidence = append(evidence, "The image was built more than a year ago.")
				if rule == "" {
					rule, title = "image-age", "Image build is over a year old"
				}
			}
		}
		if _, digest, found := strings.Cut(ref, "@"); !found || digest == "" {
			evidence = append(evidence, "The workload image reference has no digest.")
			tail := ref[strings.LastIndexByte(ref, '/')+1:]
			_, tag, tagged := strings.Cut(tail, ":")
			if !tagged || tag == "latest" {
				evidence = append(evidence, "The workload uses the mutable latest tag.")
				if rule == "" {
					rule, title = "image-mutable-tag", "Image uses the mutable latest tag"
				}
			}
			if rule == "" {
				rule, title = "image-unpinned", "Image reference has no digest"
			}
		}
		if rule == "" {
			continue
		}
		f := newFinding(rule, CategoryImage, severity, e, ObjectRef{Kind: "Image", Name: ref}, "", now)
		f.Confirmed = scanned && rule == "image-vulnerabilities"
		f.Title, f.Image, f.Evidence = title, im, evidence
		findings = append(findings, f)
	}
	return findings
}

func sortFindings(findings []Finding) {
	slices.SortFunc(findings, func(a, b Finding) int {
		return cmp.Or(cmp.Compare(severityRank(b.Severity), severityRank(a.Severity)),
			cmp.Compare(exposureRank(b.Exposure), exposureRank(a.Exposure)),
			strings.Compare(a.ID, b.ID))
	})
}
