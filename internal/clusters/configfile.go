package clusters

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"sigs.k8s.io/yaml"
)

const maxClustersConfigBytes = 1 << 20

// FileConfig is the declarative multi-cluster YAML configuration (--clusters-config).
type FileConfig struct {
	Clusters []FileCluster `json:"clusters"`
}

// FileCluster declares one remote cluster in --clusters-config. Credentials may
// be given inline or read from files (*File); inline values and file paths for
// the same field exclude each other.
type FileCluster struct {
	ID             string        `json:"id"`
	DisplayName    string        `json:"displayName,omitempty"`
	Label          string        `json:"label,omitempty"`
	Color          string        `json:"color,omitempty"`
	Kubeconfig     string        `json:"kubeconfig,omitempty"`
	KubeconfigFile string        `json:"kubeconfigFile,omitempty"`
	Context        string        `json:"context,omitempty"`
	Server         string        `json:"server,omitempty"`
	CAData         string        `json:"caData,omitempty"`
	CAFile         string        `json:"caFile,omitempty"`
	Token          string        `json:"token,omitempty"`
	TokenFile      string        `json:"tokenFile,omitempty"`
	ClientCert     string        `json:"clientCert,omitempty"`
	ClientCertFile string        `json:"clientCertFile,omitempty"`
	ClientKey      string        `json:"clientKey,omitempty"`
	ClientKeyFile  string        `json:"clientKeyFile,omitempty"`
	Insecure       bool          `json:"insecure,omitempty"`
	Access         []AccessEntry `json:"access,omitempty"`
}

// StaticCluster is a validated remote cluster loaded from --clusters-config.
type StaticCluster struct {
	Stored Stored
	Look   Look
}

// LoadConfigFile reads and validates the YAML or JSON file at path.
func LoadConfigFile(path string, allowedGroups []string) ([]StaticCluster, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("clusters config: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("clusters config %s: %w", path, err)
	}
	data, err := readConfigLimited(f, maxClustersConfigBytes)
	if err != nil {
		return nil, fmt.Errorf("clusters config %s: %w", path, err)
	}
	return ParseConfig(data, allowedGroups, info.ModTime().UTC())
}

// ParseConfig parses and validates declarative clusters config bytes. modTime is
// recorded as CreatedAt and UpdatedAt on each entry.
func ParseConfig(data []byte, allowedGroups []string, modTime time.Time) ([]StaticCluster, error) {
	var cfg FileConfig
	if err := yaml.UnmarshalStrict(data, &cfg); err != nil {
		return nil, fmt.Errorf("clusters config: %w", err)
	}
	out := make([]StaticCluster, 0, len(cfg.Clusters))
	seenIDs := make(map[string]bool, len(cfg.Clusters))
	seenNames := make(map[string]string, len(cfg.Clusters))
	for i, fc := range cfg.Clusters {
		if err := ValidID(fc.ID); err != nil {
			return nil, fmt.Errorf("clusters[%d]: %w", i, err)
		}
		if seenIDs[fc.ID] {
			return nil, fmt.Errorf("clusters[%d]: duplicate cluster id %q", i, fc.ID)
		}
		seenIDs[fc.ID] = true

		displayName, err := cleanDisplayName(fc.DisplayName, fc.ID)
		if err != nil {
			return nil, fmt.Errorf("clusters[%d] (%s): %w", i, fc.ID, err)
		}
		lowerName := strings.ToLower(displayName)
		if other, exists := seenNames[lowerName]; exists {
			return nil, fmt.Errorf("clusters[%d] (%s): displayName conflicts with cluster %q", i, fc.ID, other)
		}
		seenNames[lowerName] = fc.ID

		look, err := cleanLook(Look{Label: fc.Label, Color: fc.Color})
		if err != nil {
			return nil, fmt.Errorf("clusters[%d] (%s): %w", i, fc.ID, err)
		}

		kc, err := resolveFieldOrFile(fc.Kubeconfig, fc.KubeconfigFile, "kubeconfig", "kubeconfigFile", maxKubeconfigBytes, true)
		if err != nil {
			return nil, fmt.Errorf("clusters[%d] (%s): %w", i, fc.ID, err)
		}
		ca, err := resolveFieldOrFile(fc.CAData, fc.CAFile, "caData", "caFile", maxCADataBytes, true)
		if err != nil {
			return nil, fmt.Errorf("clusters[%d] (%s): %w", i, fc.ID, err)
		}
		tok, err := resolveFieldOrFile(fc.Token, fc.TokenFile, "token", "tokenFile", maxTokenBytes, true)
		if err != nil {
			return nil, fmt.Errorf("clusters[%d] (%s): %w", i, fc.ID, err)
		}
		cert, err := resolveFieldOrFile(fc.ClientCert, fc.ClientCertFile, "clientCert", "clientCertFile", maxClientCertBytes, true)
		if err != nil {
			return nil, fmt.Errorf("clusters[%d] (%s): %w", i, fc.ID, err)
		}
		key, err := resolveFieldOrFile(fc.ClientKey, fc.ClientKeyFile, "clientKey", "clientKeyFile", maxClientKeyBytes, true)
		if err != nil {
			return nil, fmt.Errorf("clusters[%d] (%s): %w", i, fc.ID, err)
		}

		insecure := fc.Insecure
		spec := Spec{
			ID:          fc.ID,
			DisplayName: displayName,
			Kubeconfig:  kc,
			Context:     fc.Context,
			Server:      fc.Server,
			CAData:      ca,
			Token:       tok,
			ClientCert:  cert,
			ClientKey:   key,
			Insecure:    &insecure,
		}
		creds, err := resolve(spec, nil)
		if err != nil {
			return nil, fmt.Errorf("clusters[%d] (%s): %w", i, fc.ID, err)
		}

		access, err := CleanAccess(fc.Access, allowedGroups)
		if err != nil {
			return nil, fmt.Errorf("clusters[%d] (%s): %w", i, fc.ID, err)
		}

		out = append(out, StaticCluster{
			Stored: Stored{
				ID:          fc.ID,
				DisplayName: displayName,
				Access:      access,
				RBACApplied: AppliedBaseline,
				CreatedAt:   modTime,
				UpdatedAt:   modTime,
				Creds:       creds,
			},
			Look: look,
		})
	}
	return out, nil
}

func resolveFieldOrFile(inline, filePath, field, fileField string, maxBytes int, trim bool) (string, error) {
	if inline != "" && filePath != "" {
		return "", invalid(field, "give either %s or %s, not both", field, fileField)
	}
	if filePath == "" {
		return inline, nil
	}
	f, err := os.Open(filePath)
	if err != nil {
		return "", invalid(fileField, "cannot open %s: %v", filePath, err)
	}
	defer f.Close()
	b, err := readConfigLimited(f, int64(maxBytes))
	if err != nil {
		return "", invalid(fileField, "cannot read %s: %v", filePath, err)
	}
	v := string(b)
	if trim {
		v = strings.TrimSpace(v)
	}
	if v == "" {
		return "", invalid(fileField, "%s is empty", filePath)
	}
	return v, nil
}

func readConfigLimited(r io.Reader, max int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("larger than %d bytes", max)
	}
	return b, nil
}
