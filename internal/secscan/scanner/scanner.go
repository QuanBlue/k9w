// Package scanner runs the optional image scanner job.
package scanner

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/secscan"
	"github.com/QuanBlue/k9w/internal/store"
)

const (
	DefaultImageTimeout = 3 * time.Minute
	DefaultRunTimeout   = 25 * time.Minute
	rescanAfter         = 20 * time.Hour
	checkpointSize      = 8
)

// Options configures the scanner job.
type Options struct {
	TrivyPath         string
	CacheDir          string
	RegistryConfigDir string
	ImageTimeout      time.Duration
	RunTimeout        time.Duration
	Logger            *slog.Logger
}

// WriteImageList replaces the image inventory of each supplied cluster. An
// empty list removes that cluster's inventory. It preserves other clusters and
// merges with scanner updates, including on a concurrent Secret write.
func WriteImageList(ctx context.Context, backend store.Backend, clusters map[string][]string) error {
	_, err := secscan.UpdateImageDocument(ctx, backend, func(doc *secscan.ImageDocument) {
		if doc.Images == nil {
			doc.Images = make(map[string][]string)
		}
		for cluster, refs := range clusters {
			var valid []string
			for _, ref := range refs {
				if secscan.ImageKey(ref) != "" {
					valid = append(valid, ref)
				}
			}
			slices.Sort(valid)
			if len(valid) == 0 {
				delete(doc.Images, cluster)
			} else {
				doc.Images[cluster] = slices.Compact(valid)
			}
		}
	})
	return err
}

// Run scans the images in the shared backend and refreshes the public feeds.
func Run(ctx context.Context, backend store.Backend, opts Options) error {
	return run(ctx, backend, opts, publicFeeds())
}

func run(ctx context.Context, backend store.Backend, opts Options, feeds feedClient) error {
	if opts.TrivyPath == "" {
		return errors.New("path to the Trivy executable is required")
	}
	if opts.ImageTimeout <= 0 || opts.RunTimeout <= 0 {
		return errors.New("image and run timeouts must be positive")
	}
	log := opts.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	ctx, cancel := context.WithTimeout(ctx, opts.RunTimeout)
	defer cancel()
	doc, err := secscan.LoadImageDocument(ctx, backend)
	if err != nil {
		return err
	}
	images := imageInventory(doc)
	if len(images) == 0 {
		log.Info("no images in the scanner inventory")
		return nil
	}
	registryDir, cleanup, err := dockerConfig(opts.RegistryConfigDir)
	if err != nil {
		return err
	}
	defer cleanup()

	runDeadline, _ := ctx.Deadline()
	// Save completed work and refresh the feeds even if Trivy reaches its
	// own part of the run's deadline.
	reserve := min(45*time.Second, time.Until(runDeadline)/4)
	scanCtx, stop := context.WithDeadline(ctx, runDeadline.Add(-reserve))
	defer stop()
	recent := recentDigests(doc, time.Now())
	pending := make(map[string]secscan.StoredImageReport)
	var scanned, skipped, failed, omitted int
	save := func(update func(*secscan.ImageDocument)) error {
		dropped, err := secscan.UpdateImageDocument(ctx, backend, update)
		if err != nil {
			return err
		}
		omitted += dropped
		return nil
	}
	for _, key := range slices.Sorted(maps.Keys(images)) {
		if scanCtx.Err() != nil {
			break
		}
		ref := images[key]
		if report, ok := recent[key]; ok && strings.Contains(ref, "@") {
			skipped++
			// The cached digest may have originally been scanned under a tag.
			pending[key] = report
		} else {
			imageCtx, stopImage := context.WithTimeout(scanCtx, opts.ImageTimeout)
			report, err := scanImage(imageCtx, opts, registryDir, ref)
			stopImage()
			if err != nil {
				failed++
				log.Warn("image scan failed", "image", ref, "error", err)
				continue
			}
			scanned++
			pending[key] = report
			if report.Digest != "" {
				recent[report.Digest] = report
			}
		}
		if len(pending) == checkpointSize {
			if err := save(func(doc *secscan.ImageDocument) { mergeReports(doc, pending) }); err != nil {
				return err
			}
			clear(pending)
			doc, err := secscan.LoadImageDocument(ctx, backend)
			if err != nil {
				return err
			}
			recent = recentDigests(doc, time.Now())
		}
	}
	stop()
	if err := save(func(doc *secscan.ImageDocument) { mergeReports(doc, pending) }); err != nil {
		return err
	}
	doc, err = secscan.LoadImageDocument(ctx, backend)
	if err != nil {
		return err
	}
	kev, kevErr := feeds.readKEV(ctx)
	if kevErr != nil {
		log.Warn("CISA KEV refresh failed", "error", kevErr)
	}
	epss, epssErr := feeds.readEPSS(ctx, seenCVEs(doc))
	if epssErr != nil {
		log.Warn("FIRST EPSS refresh failed", "error", epssErr)
	}
	if kevErr == nil || epssErr == nil {
		err = save(func(doc *secscan.ImageDocument) {
			if kevErr == nil {
				doc.KEV = kev
			}
			if epssErr == nil {
				doc.EPSS = epss
			}
		})
	}
	log.Info("image scanner finished", "scanned", scanned, "skipped", skipped,
		"failed", failed, "remaining", len(images)-scanned-skipped-failed, "vulnerabilitiesOmitted", omitted)
	return errors.Join(err, ctx.Err())
}

func imageInventory(doc secscan.ImageDocument) map[string]string {
	images := make(map[string]string)
	for _, refs := range doc.Images {
		for _, ref := range refs {
			key := secscan.ImageKey(ref)
			if old, ok := images[key]; key != "" && (!ok || ref < old) {
				images[key] = ref
			}
		}
	}
	return images
}

func recentDigests(doc secscan.ImageDocument, now time.Time) map[string]secscan.StoredImageReport {
	recent := make(map[string]secscan.StoredImageReport)
	for _, report := range doc.Reports {
		if report.Digest != "" && report.Error == "" && report.Scanned.After(now.Add(-rescanAfter)) &&
			report.Scanned.After(recent[report.Digest].Scanned) {
			recent[report.Digest] = report
		}
	}
	return recent
}

func mergeReports(doc *secscan.ImageDocument, updates map[string]secscan.StoredImageReport) {
	active := imageInventory(*doc)
	maps.DeleteFunc(doc.Reports, func(key string, _ secscan.StoredImageReport) bool {
		_, wanted := active[key]
		return !wanted
	})
	if doc.Reports == nil {
		doc.Reports = make(map[string]secscan.StoredImageReport)
	}
	for key, report := range updates {
		if _, wanted := active[key]; wanted && report.Scanned.After(doc.Reports[key].Scanned) {
			doc.Reports[key] = report
		}
	}
}

func seenCVEs(doc secscan.ImageDocument) map[string]struct{} {
	ids := make(map[string]struct{})
	for _, report := range doc.Reports {
		for _, cve := range report.CVEs {
			ids[cve.ID] = struct{}{}
		}
	}
	return ids
}
