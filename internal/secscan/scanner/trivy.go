package scanner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/secscan"
)

const maxTrivyOutput = 24 << 20

type trivyOutput struct {
	buffer bytes.Buffer
}

func (b *trivyOutput) Write(p []byte) (int, error) {
	if len(p) > maxTrivyOutput-b.buffer.Len() {
		return 0, errors.New("output from Trivy exceeded the size limit")
	}
	return b.buffer.Write(p)
}

type trivyReport struct {
	SchemaVersion int
	ArtifactType  string
	Metadata      struct {
		RepoDigests []string
		ImageConfig struct {
			Created time.Time `json:"created"`
		}
	}
	Results []struct {
		Vulnerabilities []struct {
			ID        string `json:"VulnerabilityID"`
			Package   string `json:"PkgName"`
			Installed string `json:"InstalledVersion"`
			Fixed     string `json:"FixedVersion"`
			Severity  string
			CVSS      map[string]struct {
				V2Score, V3Score, V40Score float64
			}
		}
	}
}

func scanImage(ctx context.Context, opts Options, registryDir, ref string) (secscan.StoredImageReport, error) {
	normalized := config.NormalizeImageRef(ref)
	if normalized == "" {
		return secscan.StoredImageReport{}, errors.New("invalid image reference")
	}
	args := []string{"image", "--image-src", "remote", "--scanners", "vuln", "--format", "json",
		"--quiet", "--skip-version-check", "--disable-telemetry", "--parallel", "1",
		"--timeout", opts.ImageTimeout.String()}
	if opts.CacheDir != "" {
		args = append(args, "--cache-dir", opts.CacheDir)
	}
	args = append(args, "--", ref)
	cmd := exec.CommandContext(ctx, opts.TrivyPath, args...)
	cmd.WaitDelay = 2 * time.Second
	if registryDir != "" {
		cmd.Env = append(os.Environ(), "DOCKER_CONFIG="+registryDir)
	}
	var output trivyOutput
	cmd.Stdout = &output
	// Trivy stderr can contain registry details including auth URLs.
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return secscan.StoredImageReport{}, ctx.Err()
		}
		return secscan.StoredImageReport{}, fmt.Errorf("run Trivy: %w", err)
	}
	var report trivyReport
	if err := json.Unmarshal(output.buffer.Bytes(), &report); err != nil || report.SchemaVersion != 2 || report.ArtifactType != "container_image" {
		return secscan.StoredImageReport{}, errors.New("invalid image report from Trivy")
	}
	_, digest, pinned := strings.Cut(normalized, "@")
	if !pinned {
		repo := taggedRepository(normalized)
		for _, ref := range report.Metadata.RepoDigests {
			name, candidate, ok := strings.Cut(config.NormalizeImageRef(ref), "@")
			if ok && taggedRepository(name) == repo {
				digest = candidate
				break
			}
		}
	}
	result := secscan.StoredImageReport{ImageReport: secscan.ImageReport{
		Digest: digest, Source: "scanner", Scanned: time.Now().UTC(), Built: report.Metadata.ImageConfig.Created,
	}}
	for _, target := range report.Results {
		for _, v := range target.Vulnerabilities {
			var score float64
			for _, s := range v.CVSS {
				score = max(score, s.V2Score, s.V3Score, s.V40Score)
			}
			result.CVEs = append(result.CVEs, secscan.CVE{
				ID: v.ID, Package: v.Package, Installed: v.Installed, Fixed: v.Fixed,
				Severity: secscan.ImageSeverity(v.Severity), CVSS: score,
			})
		}
	}
	return result, nil
}

func taggedRepository(ref string) string {
	if colon := strings.LastIndexByte(ref, ':'); colon > strings.LastIndexByte(ref, '/') {
		return ref[:colon]
	}
	return ref
}

// dockerConfig assembles the mounted pull secrets in a private temporary
// directory. Only inline Docker auth entries are copied.
func dockerConfig(dir string) (string, func(), error) {
	noop := func() {}
	if dir == "" {
		return "", noop, nil
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return "", noop, err
	}
	if len(files) == 0 {
		return "", noop, errors.New("no mounted Docker configs found")
	}
	auths := make(map[string]json.RawMessage)
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			return "", noop, fmt.Errorf("read mounted Docker config: %w", err)
		}
		var cfg struct {
			Auths map[string]json.RawMessage `json:"auths"`
		}
		if err := json.Unmarshal(data, &cfg); err != nil || cfg.Auths == nil {
			return "", noop, errors.New("invalid mounted Docker config")
		}
		for registry, auth := range cfg.Auths {
			if _, exists := auths[registry]; !exists {
				auths[registry] = auth
			}
		}
	}
	data, err := json.Marshal(map[string]any{"auths": auths})
	if err != nil {
		return "", noop, err
	}
	out, err := os.MkdirTemp("", "k9w-docker-")
	if err != nil {
		return "", noop, err
	}
	cleanup := func() { _ = os.RemoveAll(out) }
	if err := os.WriteFile(filepath.Join(out, "config.json"), data, 0o600); err != nil {
		cleanup()
		return "", noop, err
	}
	return out, cleanup, nil
}
