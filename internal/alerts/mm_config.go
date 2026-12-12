package alerts

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/QuanBlue/k9w/internal/clusters"
)

// ErrConfigFromFile: the deployment gives this cluster's Mattermost-compatible
// URLs and channel ID, so the console cannot change or remove them.
var ErrConfigFromFile = errors.New("alerts: the Mattermost-compatible configuration comes from a file of the deployment")

const maxMMConfigFileBytes = 256 << 10

type mmFileDoc struct {
	APIURL   string                      `json:"apiUrl,omitempty"`
	WSURL    string                      `json:"wsUrl,omitempty"`
	Clusters map[string]mmFileClusterDoc `json:"clusters,omitempty"`
}

type mmFileClusterDoc struct {
	APIURL    string `json:"apiUrl,omitempty"`
	WSURL     string `json:"wsUrl,omitempty"`
	ChannelID string `json:"channelId,omitempty"`
	Delivery  string `json:"delivery,omitempty"`
}

type mmFileCluster struct {
	valid     bool
	apiURL    string
	wsURL     string
	channelID string
	delivery  string
	err       string
}

func readMMConfigBytes(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxMMConfigFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxMMConfigFileBytes {
		return nil, errors.New("config file exceeds 256 KiB")
	}
	return b, nil
}

func validateMMFileDelivery(raw string) (string, error) {
	d := strings.TrimSpace(raw)
	switch d {
	case "", ChannelTelegram, ChannelMattermost, ChannelBoth:
		return d, nil
	default:
		return "", invalidf("delivery must be telegram, mattermost or both")
	}
}

func trimMMInvalid(err error) string {
	return strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": ")
}

// mmFileSnapshot loads and caches the deployment Mattermost-compatible config
// file (Options.MMConfigFile). It re-reads whenever the file content changes on
// disk, mirroring how MMTokensDir picks up rotated files without a restart.
// Errors and invalid entries are logged once per content change (never tokens),
// and k9w always continues running.
func (s *Service) mmFileSnapshot() (map[string]mmFileCluster, int64) {
	if s.o.MMConfigFile == "" {
		return nil, 0
	}
	s.mmFileMu.Lock()
	defer s.mmFileMu.Unlock()

	raw, err := readMMConfigBytes(s.o.MMConfigFile)
	if err != nil {
		errKey := err.Error()
		if !s.mmFileInit || s.mmFileErr != errKey {
			s.log.Warn("alerts: cannot read Mattermost-compatible config file", "path", s.o.MMConfigFile, "err", err)
			s.mmFileInit = true
			s.mmFileErr = errKey
			s.mmFileHash = [32]byte{}
			if len(s.mmFileData) > 0 {
				s.mmFileData = nil
				s.mmFileGen++
			}
		}
		return nil, s.mmFileGen
	}
	sum := sha256.Sum256(raw)
	if s.mmFileInit && s.mmFileErr == "" && sum == s.mmFileHash {
		return s.mmFileData, s.mmFileGen
	}

	var doc mmFileDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		s.log.Warn("alerts: cannot parse Mattermost-compatible config file", "path", s.o.MMConfigFile)
		s.mmFileInit = true
		s.mmFileErr = ""
		s.mmFileHash = sum
		if len(s.mmFileData) > 0 {
			s.mmFileData = nil
			s.mmFileGen++
		}
		return nil, s.mmFileGen
	}

	if strings.TrimSpace(doc.APIURL) != "" {
		if _, err := validateMMAPIURL(doc.APIURL); err != nil {
			s.log.Warn("alerts: invalid default apiUrl in Mattermost-compatible config file", "err", trimMMInvalid(err))
		}
	}
	if strings.TrimSpace(doc.WSURL) != "" {
		if _, err := validateMMWSURL(doc.WSURL); err != nil {
			s.log.Warn("alerts: invalid default wsUrl in Mattermost-compatible config file", "err", trimMMInvalid(err))
		}
	}

	ids := make([]string, 0, len(doc.Clusters))
	for id := range doc.Clusters {
		ids = append(ids, id)
	}
	slices.Sort(ids)

	parsed := make(map[string]mmFileCluster, len(ids))
	for _, id := range ids {
		if id != clusters.DefaultID && clusters.ValidID(id) != nil {
			s.log.Warn("alerts: ignoring invalid cluster id in Mattermost-compatible config file", "cluster", clipRunes(id, 40))
			continue
		}
		c := doc.Clusters[id]
		rawAPI := strings.TrimSpace(c.APIURL)
		if rawAPI == "" {
			rawAPI = strings.TrimSpace(doc.APIURL)
		}
		rawWS := strings.TrimSpace(c.WSURL)
		if rawWS == "" {
			rawWS = strings.TrimSpace(doc.WSURL)
		}
		apiURL, verr := validateMMAPIURL(rawAPI)
		var wsURL, chanID, delivery string
		if verr == nil {
			wsURL, verr = validateMMWSURL(rawWS)
		}
		if verr == nil {
			chanID, verr = validateMMChannelID(c.ChannelID)
		}
		if verr == nil {
			delivery, verr = validateMMFileDelivery(c.Delivery)
		}
		if verr != nil {
			msg := trimMMInvalid(verr)
			s.log.Warn("alerts: invalid Mattermost-compatible config entry; cluster treated as not configured", "cluster", id, "err", msg)
			parsed[id] = mmFileCluster{valid: false, err: msg}
			continue
		}
		parsed[id] = mmFileCluster{
			valid:     true,
			apiURL:    apiURL,
			wsURL:     wsURL,
			channelID: chanID,
			delivery:  delivery,
		}
	}

	s.mmFileInit = true
	s.mmFileErr = ""
	s.mmFileHash = sum
	s.mmFileData = parsed
	s.mmFileGen++
	return s.mmFileData, s.mmFileGen
}

func (s *Service) mmFileCluster(cluster string) (mmFileCluster, int64, bool) {
	m, gen := s.mmFileSnapshot()
	if len(m) == 0 {
		return mmFileCluster{}, 0, false
	}
	fc, ok := m[cluster]
	return fc, gen, ok
}

func (s *Service) mmConfigFromFile(cluster string) bool {
	_, _, ok := s.mmFileCluster(cluster)
	return ok
}

// mmEffectiveConfig returns cluster's active Mattermost-compatible target config
// and its configSource ("file", "web", or ""). When cluster is present in
// MMConfigFile, the deployment entry wins over stored console config; an invalid
// file entry returns an empty config (treated as not configured) with configErr set.
func (s *Service) mmEffectiveConfig(data map[string][]byte, cluster string) (cfg mmConfig, cfgSrc string, configErr string, err error) {
	if fc, gen, ok := s.mmFileCluster(cluster); ok {
		if !fc.valid {
			return mmConfig{}, SourceFile, fc.err, nil
		}
		return mmConfig{
			APIURL:    fc.apiURL,
			WSURL:     fc.wsURL,
			ChannelID: fc.channelID,
			Gen:       gen,
		}, SourceFile, "", nil
	}
	cfg, err = decode[mmConfig](data, clusterKey(cluster, keyMM))
	if err != nil {
		return mmConfig{}, "", "", err
	}
	if cfg.APIURL != "" || cfg.ChannelID != "" {
		cfgSrc = SourceWeb
	}
	return cfg, cfgSrc, "", nil
}

// defaultDeliveryFromData resolves the default alert delivery channel when a
// cluster's saved settings never set delivery. Clusters configured in
// MMConfigFile use the file's delivery if set, else "both" when a Telegram
// token is also present, else "mattermost". All other clusters default to
// "telegram".
func (s *Service) defaultDeliveryFromData(data map[string][]byte, cluster string) string {
	fc, _, ok := s.mmFileCluster(cluster)
	if !ok || !fc.valid {
		return ChannelTelegram
	}
	if fc.delivery != "" {
		return fc.delivery
	}
	if tok, _, err := s.tokenFromData(data, cluster); err == nil && tok != "" {
		return ChannelBoth
	}
	return ChannelMattermost
}
