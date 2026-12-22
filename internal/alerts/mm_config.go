package alerts

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuanBlue/k9w/internal/clusters"
)

// ErrConfigFromFile: the deployment gives this cluster's alert target
// configuration, so the console cannot change or remove it.
var ErrConfigFromFile = errors.New("alerts: the alert target configuration comes from a file of the deployment")

const (
	maxAlertsConfigFileBytes = 256 << 10
	tgTitleRetryInterval     = 5 * time.Minute
)

type alertsFileDoc struct {
	Telegram   *tgFileSection `json:"telegram,omitempty"`
	Mattermost *mmFileSection `json:"mattermost,omitempty"`
}

type tgFileSection struct {
	Clusters map[string]tgFileClusterDoc `json:"clusters,omitempty"`
}

type tgFileClusterDoc struct {
	Name    string `json:"name,omitempty"`
	ChatID  *int64 `json:"chatId,omitempty"`
	Receive *bool  `json:"receive,omitempty"`
	// SendResolved, when set, decides the resolved messages of this channel.
	SendResolved *bool `json:"sendResolved,omitempty"`
}

type mmFileSection struct {
	Clusters map[string]mmFileClusterDoc `json:"clusters,omitempty"`
}

type mmFileClusterDoc struct {
	Name      string `json:"name,omitempty"`
	APIURL    string `json:"apiUrl,omitempty"`
	WSURL     string `json:"wsUrl,omitempty"`
	ChannelID string `json:"channelId,omitempty"`
	Delivery  string `json:"delivery,omitempty"`
	// SendResolved, when set, decides the resolved messages of this channel.
	SendResolved *bool `json:"sendResolved,omitempty"`
}

type tgFileCluster struct {
	hasChatID bool
	valid     bool
	name      string
	chatID    int64
	err       string
	// receiveSet: the file sets "receive"; receive false makes the primary
	// Telegram channel send-only.
	receiveSet bool
	receive    bool
	// sendResolved is nil unless the file sets it.
	sendResolved *bool
}

type mmFileCluster struct {
	hasConfig bool
	valid     bool
	name      string
	apiURL    string
	wsURL     string
	channelID string
	delivery  string
	err       string
	// sendResolved is nil unless the file sets it.
	sendResolved *bool
}

type tgTitleEntry struct {
	title   string
	triedAt time.Time
}

func readAlertsConfigBytes(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxAlertsConfigFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxAlertsConfigFileBytes {
		return nil, errors.New("config file exceeds 256 KiB")
	}
	return b, nil
}

func validateFileChannelName(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	for _, r := range raw {
		if unicode.IsControl(r) {
			return "", invalidf("channel name must not contain control characters")
		}
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if utf8.RuneCountInString(s) > 64 {
		return "", invalidf("channel name must be at most 64 characters")
	}
	return s, nil
}

func validateMMFileDelivery(raw string) (string, error) {
	d := strings.TrimSpace(raw)
	switch d {
	case "", ChannelTelegram, ChannelMattermost, ChannelBoth:
		return d, nil
	default:
		return "", invalidf("delivery must be empty, telegram, mattermost or both")
	}
}

func trimMMInvalid(err error) string {
	return strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": ")
}

// alertsFileSnapshot loads and caches the unified deployment alerts config file
// (Options.ConfigFile). It re-reads whenever the file content changes on disk,
// mirroring how TokensDir / MMTokensDir pick up rotated files without a restart.
// Errors and invalid entries are logged once per content change (never tokens),
// and k9w always continues running.
func (s *Service) alertsFileSnapshot() (map[string]tgFileCluster, map[string]mmFileCluster, int64) {
	if s.o.ConfigFile == "" {
		return nil, nil, 0
	}
	s.cfgFileMu.Lock()
	defer s.cfgFileMu.Unlock()

	raw, err := readAlertsConfigBytes(s.o.ConfigFile)
	if err != nil {
		errKey := err.Error()
		if !s.cfgFileInit || s.cfgFileErr != errKey {
			s.log.Warn("alerts: cannot read alerts config file", "path", s.o.ConfigFile, "err", err)
			s.cfgFileInit = true
			s.cfgFileErr = errKey
			s.cfgFileHash = [32]byte{}
			if len(s.tgFileData) > 0 || len(s.mmFileData) > 0 {
				s.tgFileData, s.mmFileData = nil, nil
				s.cfgFileGen++
			}
		}
		return nil, nil, s.cfgFileGen
	}
	sum := sha256.Sum256(raw)
	if s.cfgFileInit && s.cfgFileErr == "" && sum == s.cfgFileHash {
		return s.tgFileData, s.mmFileData, s.cfgFileGen
	}

	var doc alertsFileDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		s.log.Warn("alerts: cannot parse alerts config file", "path", s.o.ConfigFile)
		s.cfgFileInit = true
		s.cfgFileErr = ""
		s.cfgFileHash = sum
		if len(s.tgFileData) > 0 || len(s.mmFileData) > 0 {
			s.tgFileData, s.mmFileData = nil, nil
			s.cfgFileGen++
		}
		return nil, nil, s.cfgFileGen
	}

	var parsedTG map[string]tgFileCluster
	if doc.Telegram != nil && len(doc.Telegram.Clusters) > 0 {
		ids := make([]string, 0, len(doc.Telegram.Clusters))
		for id := range doc.Telegram.Clusters {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		parsedTG = make(map[string]tgFileCluster, len(ids))
		for _, id := range ids {
			if id != clusters.DefaultID && clusters.ValidID(id) != nil {
				s.log.Warn("alerts: ignoring invalid cluster id in Telegram alerts config file", "cluster", clipRunes(id, 40))
				continue
			}
			c := doc.Telegram.Clusters[id]
			name, nerr := validateFileChannelName(c.Name)
			if nerr != nil {
				s.log.Warn("alerts: ignoring invalid Telegram channel name in alerts config file", "cluster", id, "err", trimMMInvalid(nerr))
			}
			recvSet, recv := c.Receive != nil, c.Receive == nil || *c.Receive
			if c.ChatID == nil {
				if recvSet && !recv {
					s.log.Warn("alerts: Telegram channel in alerts config file has receive: false but no chatId; it cannot send alerts until a Chat ID is set", "cluster", id)
				}
				if name != "" || recvSet || c.SendResolved != nil {
					parsedTG[id] = tgFileCluster{name: name, receiveSet: recvSet, receive: recv, sendResolved: c.SendResolved}
				}
				continue
			}
			if *c.ChatID >= 0 {
				const msg = "Telegram chatId must be a negative group chat ID"
				s.log.Warn("alerts: invalid Telegram alerts config entry; cluster treated as not linked", "cluster", id, "err", msg)
				parsedTG[id] = tgFileCluster{hasChatID: true, valid: false, name: name, err: msg, receiveSet: recvSet, receive: recv, sendResolved: c.SendResolved}
				continue
			}
			parsedTG[id] = tgFileCluster{hasChatID: true, valid: true, name: name, chatID: *c.ChatID, receiveSet: recvSet, receive: recv, sendResolved: c.SendResolved}
		}
	}

	var parsedMM map[string]mmFileCluster
	if doc.Mattermost != nil && len(doc.Mattermost.Clusters) > 0 {
		ids := make([]string, 0, len(doc.Mattermost.Clusters))
		for id := range doc.Mattermost.Clusters {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		parsedMM = make(map[string]mmFileCluster, len(ids))
		for _, id := range ids {
			if id != clusters.DefaultID && clusters.ValidID(id) != nil {
				s.log.Warn("alerts: ignoring invalid cluster id in Mattermost-compatible alerts config file", "cluster", clipRunes(id, 40))
				continue
			}
			c := doc.Mattermost.Clusters[id]
			name, nerr := validateFileChannelName(c.Name)
			if nerr != nil {
				s.log.Warn("alerts: ignoring invalid Mattermost-compatible channel name in alerts config file", "cluster", id, "err", trimMMInvalid(nerr))
			}
			hasTarget := strings.TrimSpace(c.APIURL) != "" || strings.TrimSpace(c.WSURL) != "" ||
				strings.TrimSpace(c.ChannelID) != "" || strings.TrimSpace(c.Delivery) != ""
			if !hasTarget {
				if name != "" || c.SendResolved != nil {
					parsedMM[id] = mmFileCluster{name: name, sendResolved: c.SendResolved}
				}
				continue
			}
			apiURL, verr := validateMMAPIURL(c.APIURL)
			var wsURL, chanID, delivery string
			if verr == nil {
				wsURL, verr = validateMMWSURL(c.WSURL)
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
				parsedMM[id] = mmFileCluster{hasConfig: true, valid: false, name: name, err: msg, sendResolved: c.SendResolved}
				continue
			}
			parsedMM[id] = mmFileCluster{
				hasConfig: true,
				valid:     true,
				name:      name,
				apiURL:    apiURL,
				wsURL:     wsURL,
				channelID: chanID,
				delivery:  delivery,

				sendResolved: c.SendResolved,
			}
		}
	}

	s.cfgFileInit = true
	s.cfgFileErr = ""
	s.cfgFileHash = sum
	s.tgFileData = parsedTG
	s.mmFileData = parsedMM
	s.cfgFileGen++
	return s.tgFileData, s.mmFileData, s.cfgFileGen
}

func (s *Service) tgFileCluster(cluster string) (tgFileCluster, bool) {
	m, _, _ := s.alertsFileSnapshot()
	if len(m) == 0 {
		return tgFileCluster{}, false
	}
	fc, ok := m[cluster]
	return fc, ok
}

func (s *Service) tgLinkFromFile(cluster string) bool {
	fc, ok := s.tgFileCluster(cluster)
	return ok && fc.hasChatID
}

func (s *Service) tgFileName(cluster string) string {
	fc, ok := s.tgFileCluster(cluster)
	if !ok {
		return ""
	}
	return fc.name
}

func (s *Service) rememberTGChatTitle(chatID int64, title string) {
	title = strings.TrimSpace(title)
	if chatID == 0 || title == "" {
		return
	}
	s.tgTitleMu.Lock()
	if s.tgTitles == nil {
		s.tgTitles = map[int64]tgTitleEntry{}
	}
	s.tgTitles[chatID] = tgTitleEntry{title: clipRunes(title, 128), triedAt: s.now()}
	s.tgTitleMu.Unlock()
}

func (s *Service) cachedTGChatTitle(chatID int64) (string, bool) {
	s.tgTitleMu.Lock()
	defer s.tgTitleMu.Unlock()
	ent, ok := s.tgTitles[chatID]
	if !ok {
		return "", false
	}
	if ent.title != "" {
		return ent.title, true
	}
	// Recently tried and failed: avoid repeating getChat on every poll/view.
	return "", s.now().Sub(ent.triedAt) < tgTitleRetryInterval
}

// resolveTGChatTitle lazily fetches a deployment-configured Telegram group's
// title via getChat when available, falling back to the numeric chat ID.
func (s *Service) resolveTGChatTitle(ctx context.Context, cluster string, chatID int64) string {
	if title, done := s.cachedTGChatTitle(chatID); done {
		if title != "" {
			return title
		}
		return strconv.FormatInt(chatID, 10)
	}
	c, err := s.clientCtx(ctx, cluster)
	if err != nil {
		return strconv.FormatInt(chatID, 10)
	}
	callCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	ch, err := c.getChat(callCtx, chatID)
	s.tgTitleMu.Lock()
	if s.tgTitles == nil {
		s.tgTitles = map[int64]tgTitleEntry{}
	}
	if err == nil && strings.TrimSpace(ch.Title) != "" {
		title := clipRunes(strings.TrimSpace(ch.Title), 128)
		s.tgTitles[chatID] = tgTitleEntry{title: title, triedAt: s.now()}
		s.tgTitleMu.Unlock()
		return title
	}
	s.tgTitles[chatID] = tgTitleEntry{triedAt: s.now()}
	s.tgTitleMu.Unlock()
	return strconv.FormatInt(chatID, 10)
}

// tgEffectiveLink returns cluster's active Telegram group Link and its source
// ("file", "web", or ""). A chatId in ConfigFile wins over a console link while
// preserving any pending LinkCode on the stored Link for Mattermost linking.
func (s *Service) tgEffectiveLink(data map[string][]byte, cluster string) (l Link, linkSrc string, err error) {
	if s.channelsInitialized(data, cluster) {
		chs, cerr := s.channelsFromData(data, cluster)
		if cerr != nil {
			return Link{}, "", cerr
		}
		for _, ch := range chs {
			if ch.rec.Type == ChannelTelegram {
				return ch.link, ch.linkSrc, nil
			}
		}
		return Link{}, "", nil
	}
	stored, err := decode[Link](data, clusterKey(cluster, keyLink))
	if err != nil {
		return Link{}, "", err
	}
	if fc, ok := s.tgFileCluster(cluster); ok && fc.hasChatID {
		if !fc.valid {
			return Link{CodeHash: stored.CodeHash, CodeExpires: stored.CodeExpires, Tries: stored.Tries}, SourceFile, nil
		}
		title, _ := s.cachedTGChatTitle(fc.chatID)
		if title == "" {
			title = strconv.FormatInt(fc.chatID, 10)
		}
		return Link{
			ChatID:      fc.chatID,
			Title:       title,
			CodeHash:    stored.CodeHash,
			CodeExpires: stored.CodeExpires,
			Tries:       stored.Tries,
		}, SourceFile, nil
	}
	if stored.ChatID != 0 {
		linkSrc = SourceWeb
	}
	return stored, linkSrc, nil
}

func (s *Service) mmFileCluster(cluster string) (mmFileCluster, int64, bool) {
	_, m, gen := s.alertsFileSnapshot()
	if len(m) == 0 {
		return mmFileCluster{}, 0, false
	}
	fc, ok := m[cluster]
	return fc, gen, ok
}

func (s *Service) mmConfigFromFile(cluster string) bool {
	fc, _, ok := s.mmFileCluster(cluster)
	return ok && fc.hasConfig
}

func (s *Service) mmChannelFromFile(cluster string) bool {
	fc, _, ok := s.mmFileCluster(cluster)
	return ok && fc.hasConfig && (!fc.valid || fc.channelID != "")
}

func (s *Service) mmFileName(cluster string) string {
	fc, _, ok := s.mmFileCluster(cluster)
	if !ok {
		return ""
	}
	return fc.name
}

// channelFileSendResolved is the deployment's choice of resolved messages for a
// channel, nil when it leaves the channel to the cluster's switch.
func (s *Service) channelFileSendResolved(cluster, chID, chType string) *bool {
	switch {
	case chID != chType:
		// Only the primary channel of each type comes from the deployment.
	case chType == ChannelTelegram:
		if fc, ok := s.tgFileCluster(cluster); ok {
			return fc.sendResolved
		}
	case chType == ChannelMattermost:
		if fc, _, ok := s.mmFileCluster(cluster); ok {
			return fc.sendResolved
		}
	}
	return nil
}

func (s *Service) channelFileName(cluster, chID, chType string) string {
	switch chType {
	case ChannelTelegram:
		if chID == ChannelTelegram {
			return s.tgFileName(cluster)
		}
	case ChannelMattermost:
		if chID == ChannelMattermost {
			return s.mmFileName(cluster)
		}
	}
	return ""
}

// mmEffectiveConfig returns cluster's active Mattermost-compatible target config,
// its configSource (URL origin: "file", "web", or ""), and its channelSource
// (channelId origin: "file", "web", or ""). When ConfigFile lists cluster with
// an empty channelId, API/WS URLs come from the file while a channel linked via
// link-code in the store is still used.
func (s *Service) mmEffectiveConfig(data map[string][]byte, cluster string) (cfg mmConfig, cfgSrc, chanSrc, configErr string, err error) {
	if s.channelsInitialized(data, cluster) {
		chs, cerr := s.channelsFromData(data, cluster)
		if cerr != nil {
			return mmConfig{}, "", "", "", cerr
		}
		for _, ch := range chs {
			if ch.rec.Type == ChannelMattermost {
				return ch.mmCfg, ch.mmCfgSrc, ch.mmChanSrc, ch.mmCfgErr, nil
			}
		}
		return mmConfig{}, "", "", "", nil
	}
	if fc, gen, ok := s.mmFileCluster(cluster); ok && fc.hasConfig {
		if !fc.valid {
			return mmConfig{}, SourceFile, SourceFile, fc.err, nil
		}
		out := mmConfig{
			APIURL:    fc.apiURL,
			WSURL:     fc.wsURL,
			ChannelID: fc.channelID,
			Gen:       gen,
		}
		if fc.channelID != "" {
			return out, SourceFile, SourceFile, "", nil
		}
		// File set apiUrl without channelId: allow a console/link-code linked channel
		// only if it was bound to this same API URL (never cross-wire across servers).
		if stored, serr := decode[mmConfig](data, clusterKey(cluster, keyMM)); serr == nil && mmChannelBoundOK(stored, fc.apiURL) {
			out.ChannelID = stored.ChannelID
			out.ChannelName = stored.ChannelName
			out.LinkedAt = stored.LinkedAt
			out.LinkedBy = stored.LinkedBy
			out.Gen = gen + stored.Gen
			return out, SourceFile, SourceWeb, "", nil
		}
		return out, SourceFile, "", "", nil
	}
	cfg, err = decode[mmConfig](data, clusterKey(cluster, keyMM))
	if err != nil {
		return mmConfig{}, "", "", "", err
	}
	if cfg.ChannelID != "" && !mmChannelBoundOK(cfg, cfg.APIURL) {
		cfg.ChannelID = ""
		cfg.ChannelName = ""
		cfg.LinkedAt = time.Time{}
		cfg.LinkedBy = ""
	}
	if cfg.APIURL != "" || cfg.ChannelID != "" {
		cfgSrc = SourceWeb
	}
	if cfg.ChannelID != "" {
		chanSrc = SourceWeb
	}
	return cfg, cfgSrc, chanSrc, "", nil
}

// defaultDeliveryFromData returns the deployment's default delivery restriction
// when a cluster's saved settings never set delivery. Empty means automatic:
// alerts go to every configured channel (Telegram group and/or Mattermost channel).
func (s *Service) defaultDeliveryFromData(cluster string) string {
	if fc, _, ok := s.mmFileCluster(cluster); ok && fc.hasConfig && fc.valid && fc.delivery != "" {
		return fc.delivery
	}
	return ""
}
