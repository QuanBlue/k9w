package alerts

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

// Multi-channel per-cluster alert configuration:
// A cluster stores an ordered list of channels (Telegram and/or
// Mattermost-compatible) under cluster.<id>.channels. Existing single-channel
// data (cluster.<id>.token, .link, .mm, .mmtoken) is auto-loaded and migrated
// seamlessly on read/write.

const maxChannelsPerCluster = 16

var (
	channelIDRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
	tgChatIDRE  = regexp.MustCompile(`^-?[0-9]+$`)
)

// validateTGChatID parses an optional Telegram numeric chat ID for manual
// console linking. Empty clears an existing web link; non-empty must be a
// non-zero signed 64-bit integer (negative for groups/supergroups, positive
// allowed for a private chat with the bot).
func validateTGChatID(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, nil
	}
	if !tgChatIDRE.MatchString(s) {
		return 0, invalidf("Telegram chat ID must be a non-zero integer (e.g. -1001234567890)")
	}
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, invalidf("Telegram chat ID must fit a 64-bit integer")
	}
	if id == 0 {
		return 0, invalidf("Telegram chat ID must not be 0")
	}
	return id, nil
}

type channelStore struct {
	Initialized bool            `json:"initialized,omitempty"`
	Channels    []ChannelRecord `json:"channels,omitempty"`
}

// ChannelRecord is one persisted alert channel for a cluster.
// Secrets are stored only in sealed form (Token / MMToken) and never returned in API views.
type ChannelRecord struct {
	ID      string `json:"id"`
	Name    string `json:"name,omitempty"`
	Type    string `json:"type"` // "telegram" | "mattermost"
	Enabled bool   `json:"enabled"`

	// Telegram fields:
	Token *tokenRecord `json:"token,omitempty"`
	Link  *Link        `json:"link,omitempty"`
	// SendOnly is "Receive messages" off: k9w never reads this bot's updates
	// for the channel (no getUpdates), so another program may own them. Alerts
	// go to the channel's Chat ID only. Absent (false) keeps receiving.
	SendOnly bool `json:"sendOnly,omitempty"`

	// Mattermost-compatible fields:
	MM          *mmConfig    `json:"mm,omitempty"`
	MMToken     *tokenRecord `json:"mmToken,omitempty"`
	CodeHash    string       `json:"codeHash,omitempty"`
	CodeExpires time.Time    `json:"codeExpires,omitzero"`
	Tries       int          `json:"tries,omitempty"`
}

// ChannelInput is one channel row submitted via PUT /api/admin/clusters/{id}/alerts/channels.
// Token is write-only: empty keeps the stored or deployment-file token on existing channels.
// ChatID is optional for Telegram channels: nil keeps an existing link, empty string clears
// a web link, and a non-zero integer sets that channel's link directly.
type ChannelInput struct {
	ID         string  `json:"id,omitempty"`
	Name       string  `json:"name,omitempty"`
	Type       string  `json:"type"`
	Enabled    bool    `json:"enabled"`
	Token      string  `json:"token,omitempty"`
	ClearToken bool    `json:"clearToken,omitempty"`
	ChatID     *string `json:"chatId,omitempty"`
	// Receive is the Telegram "Receive messages" switch: nil keeps the stored
	// value (on for new channels); false makes the channel send-only, which
	// needs a Chat ID.
	Receive   *bool  `json:"receive,omitempty"`
	APIURL    string `json:"apiUrl,omitempty"`
	WSURL     string `json:"wsUrl,omitempty"`
	ChannelID string `json:"channelId,omitempty"`
}

// ChannelsInput is the request body for PUT /api/admin/clusters/{id}/alerts/channels.
type ChannelsInput struct {
	Channels []ChannelInput `json:"channels"`
}

// ChannelView is the public/admin representation of one cluster alert channel.
// It never contains plaintext tokens or link codes.
type ChannelView struct {
	ID         string `json:"id"`
	Name       string `json:"name,omitempty"`
	NameSource string `json:"nameSource,omitempty"`
	Type       string `json:"type"`
	Enabled    bool   `json:"enabled"`
	Source     string `json:"source,omitempty"`
	Storable   bool   `json:"storable"`

	// Telegram fields:
	TokenSet                bool   `json:"tokenSet,omitempty"`
	TokenProblem            string `json:"tokenProblem,omitempty"`
	TokenSource             string `json:"tokenSource,omitempty"`
	Linked                  bool   `json:"linked,omitempty"`
	LinkSource              string `json:"linkSource,omitempty"`
	ChatID                  string `json:"chatId,omitempty"`
	ChatTitle               string `json:"chatTitle,omitempty"`
	LinkedAt                string `json:"linkedAt,omitempty"`
	CodeExpires             string `json:"codeExpires,omitempty"`
	BotName                 string `json:"botName,omitempty"`
	CanReadAllGroupMessages *bool  `json:"canReadAllGroupMessages,omitempty"`
	LastPoll                string `json:"lastPoll,omitempty"`
	LastError               string `json:"lastError,omitempty"`
	LastErrorAt             string `json:"lastErrorAt,omitempty"`
	// Receive is set for Telegram channels: false means send-only (k9w never
	// reads this bot's messages for the channel). ReceiveSource is "file" when
	// the deployment sets it.
	Receive       *bool  `json:"receive,omitempty"`
	ReceiveSource string `json:"receiveSource,omitempty"`
	// SendResolved is set when the deployment decides the resolved messages of
	// this channel; it wins over the cluster's sendResolved setting.
	SendResolved *bool `json:"sendResolved,omitempty"`
	// MigratedTo is the new chat ID of a group whose chat ID comes from Helm
	// (linkSource "file") after Telegram moved it to a supergroup: k9w still
	// sends to the old ID until Helm is updated.
	MigratedTo string `json:"migratedTo,omitempty"`

	// Mattermost-compatible fields:
	Configured     bool   `json:"configured,omitempty"`
	ConfigSource   string `json:"configSource,omitempty"`
	ChannelSource  string `json:"channelSource,omitempty"`
	APIURL         string `json:"apiUrl,omitempty"`
	WSURL          string `json:"wsUrl,omitempty"`
	ChannelID      string `json:"channelId,omitempty"`
	ChannelName    string `json:"channelName,omitempty"`
	State          string `json:"state,omitempty"`
	LastConnect    string `json:"lastConnect,omitempty"`
	SuspendedUntil string `json:"suspendedUntil,omitempty"`
	// ShadowedFields lists console-stored fields on this primary channel that
	// are currently shadowed by Helm deployment values and would resurface if
	// those Helm values are removed.
	ShadowedFields []string `json:"shadowedFields,omitempty"`
}

// ChannelSummary is the compact per-channel state included in Summary (GET /api/admin/alerts).
type ChannelSummary struct {
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	Type      string `json:"type"`
	Enabled   bool   `json:"enabled"`
	Ready     bool   `json:"ready"`
	TokenSet  bool   `json:"tokenSet,omitempty"`
	BotName   string `json:"botName,omitempty"`
	State     string `json:"state,omitempty"`
	LastError string `json:"lastError,omitempty"`
}

// resolvedChannel is the in-memory view of a ChannelRecord with file overrides applied
// and tokens opened for runtime use (never serialized).
type resolvedChannel struct {
	rec            ChannelRecord
	nameSrc        string
	tok            string
	tokSrc         string
	tokErr         error
	storable       bool
	link           Link
	linkSrc        string
	sendOnly       bool
	sendOnlySrc    string
	mmCfg          mmConfig
	mmCfgSrc       string
	mmChanSrc      string
	mmCfgErr       string
	fileManagedTG  bool
	fileManagedMM  bool
	initialized    bool
	shadowedFields []string
	// sendResolved is the deployment's choice for this channel, or nil.
	sendResolved *bool
}

func isEmptyPrimaryTGStub(c ChannelRecord) bool {
	return c.ID == ChannelTelegram && c.Type == ChannelTelegram &&
		(c.Name == "" || c.Name == "Telegram") &&
		(c.Token == nil || len(c.Token.Sealed) == 0) &&
		(c.Link == nil || (c.Link.ChatID == 0 && c.Link.CodeHash == "")) &&
		!c.SendOnly
}

func isEmptyPrimaryMMStub(c ChannelRecord) bool {
	return c.ID == ChannelMattermost && c.Type == ChannelMattermost &&
		(c.Name == "" || c.Name == "Mattermost-compatible") &&
		(c.MMToken == nil || len(c.MMToken.Sealed) == 0) &&
		(c.MM == nil || (c.MM.APIURL == "" && c.MM.WSURL == "" && c.MM.ChannelID == "")) &&
		c.CodeHash == ""
}

func (s *Service) warnLegacyDeliveryOnce(cluster, delivery string) {
	if delivery == "" {
		return
	}
	s.cfgFileMu.Lock()
	if s.deliveryWarned == nil {
		s.deliveryWarned = map[string]bool{}
	}
	already := s.deliveryWarned[cluster]
	s.deliveryWarned[cluster] = true
	s.cfgFileMu.Unlock()
	if !already && s.log != nil {
		s.log.Warn("alerts: deployment mattermostCompatible.clusters.<id>.delivery is ignored because per-channel settings are initialized in k9w-alerts", "cluster", cluster, "delivery", delivery)
	}
}

func tokenAADForChannel(cluster, chID string) []byte {
	return []byte("k9w/alerts-token/v3\x00" + cluster + "\x00" + chID)
}

func mmTokenAADForChannel(cluster, chID string) []byte {
	return []byte("k9w-alerts-mm-token-v3:" + cluster + ":" + chID)
}

func cloneChannelRecord(c ChannelRecord) ChannelRecord {
	out := c
	if c.Token != nil {
		cp := *c.Token
		cp.Sealed = slices.Clone(c.Token.Sealed)
		out.Token = &cp
	}
	if c.Link != nil {
		cp := *c.Link
		out.Link = &cp
	}
	if c.MM != nil {
		cp := *c.MM
		out.MM = &cp
	}
	if c.MMToken != nil {
		cp := *c.MMToken
		cp.Sealed = slices.Clone(c.MMToken.Sealed)
		out.MMToken = &cp
	}
	return out
}

func deliveryAllowsChannel(delivery, chType string) bool {
	switch delivery {
	case "", ChannelBoth:
		return true
	case ChannelTelegram:
		return chType == ChannelTelegram
	case ChannelMattermost:
		return chType == ChannelMattermost
	default:
		return true
	}
}

func (c resolvedChannel) isEnabledForDelivery(st Settings) bool {
	if !c.rec.Enabled {
		return false
	}
	if c.initialized {
		return true
	}
	return deliveryAllowsChannel(st.Delivery, c.rec.Type)
}

func (c resolvedChannel) displayName() string {
	if n := strings.TrimSpace(c.rec.Name); n != "" {
		return n
	}
	if c.rec.Type == ChannelMattermost {
		if c.mmCfg.ChannelName != "" {
			return "#" + c.mmCfg.ChannelName
		}
		return "Mattermost-compatible"
	}
	if c.link.Title != "" {
		return c.link.Title
	}
	if c.link.ChatID != 0 {
		return strconv.FormatInt(c.link.ChatID, 10)
	}
	return "Telegram"
}

// receives reports whether k9w reads incoming messages for this Telegram
// channel (polls its bot, accepts link codes, commands and questions).
func (c resolvedChannel) receives() bool {
	return c.rec.Type == ChannelTelegram && !c.sendOnly
}

// recSendOnly is the effective send-only flag of a stored Telegram record:
// the deployment file wins for the primary channel.
func (s *Service) recSendOnly(cluster string, rec ChannelRecord) bool {
	if rec.Type != ChannelTelegram {
		return false
	}
	if rec.ID == ChannelTelegram {
		if fc, ok := s.tgFileCluster(cluster); ok && fc.receiveSet {
			return !fc.receive
		}
	}
	return rec.SendOnly
}

func (c resolvedChannel) mmBotReady() bool {
	return c.rec.Type == ChannelMattermost && c.mmCfgErr == "" && c.mmCfg.APIURL != "" && c.tokErr == nil && c.tok != ""
}

func (c resolvedChannel) mmAlertReady() bool {
	return c.mmBotReady() && c.mmCfg.ChannelID != ""
}

func (s *Service) openChannelTGToken(cluster, chID string, rec *tokenRecord) (string, string, error) {
	if len(s.o.TokenKey) == 0 {
		return "", "", errNoToken
	}
	if rec == nil || len(rec.Sealed) == 0 {
		return "", "", errNoToken
	}
	b, err := store.Open(s.o.TokenKey, tokenAADForChannel(cluster, chID), rec.Sealed)
	if err != nil && chID == ChannelTelegram {
		b, err = store.Open(s.o.TokenKey, tokenAAD(cluster), rec.Sealed)
		if err != nil && rec.V < tokenVersion && cluster == DefaultIDString() {
			b, err = store.Open(s.o.TokenKey, tokenAADLegacy, rec.Sealed)
		}
	}
	if err != nil {
		return "", SourceWeb, errors.New("the stored bot token cannot be read: set it again")
	}
	return string(b), SourceWeb, nil
}

func DefaultIDString() string { return "default" }

func (s *Service) openChannelMMToken(cluster, chID string, rec *tokenRecord) (string, string, error) {
	if len(s.o.TokenKey) == 0 {
		return "", "", errNoMMToken
	}
	if rec == nil || len(rec.Sealed) == 0 {
		return "", "", errNoMMToken
	}
	b, err := store.Open(s.o.TokenKey, mmTokenAADForChannel(cluster, chID), rec.Sealed)
	if err != nil && chID == ChannelMattermost {
		b, err = store.Open(s.o.TokenKey, mmTokenAAD(cluster), rec.Sealed)
	}
	if err != nil {
		return "", SourceWeb, errors.New("the stored Mattermost-compatible bot token cannot be read: set it again")
	}
	return string(b), SourceWeb, nil
}

// loadChannelRecords returns the stored ChannelRecord slice for cluster,
// auto-migrating legacy single-channel keys when cluster.<id>.channels has not
// been initialized yet, and injecting deployment-file channels when absent.
func (s *Service) loadChannelRecords(data map[string][]byte, cluster string) ([]ChannelRecord, bool, error) {
	cs, err := decode[channelStore](data, clusterKey(cluster, keyChannels))
	if err != nil {
		return nil, false, err
	}
	hasTGFile := s.tokenFromFile(cluster) || s.tgLinkFromFile(cluster)
	hasMMFile := s.mmTokenFromFile(cluster) || s.mmConfigFromFile(cluster)
	var records []ChannelRecord
	if cs.Initialized {
		if del := s.defaultDeliveryFromData(cluster); del != "" {
			s.warnLegacyDeliveryOnce(cluster, del)
		}
		records = make([]ChannelRecord, 0, len(cs.Channels))
		for _, c := range cs.Channels {
			// Prune ghost stubs left after a Helm-only primary channel was removed from Helm.
			if !hasTGFile && isEmptyPrimaryTGStub(c) {
				continue
			}
			if !hasMMFile && isEmptyPrimaryMMStub(c) {
				continue
			}
			records = append(records, cloneChannelRecord(c))
		}
	} else {
		// Auto-migrate legacy single-channel state without modifying the store.
		st, _ := s.settingsFromData(data, cluster)

		tgTokRec, err := decode[tokenRecord](data, clusterKey(cluster, keyToken))
		if err != nil {
			return nil, false, err
		}
		tgLink, err := decode[Link](data, clusterKey(cluster, keyLink))
		if err != nil {
			return nil, false, err
		}
		_, tgFileTokOK, _ := s.readFileToken(cluster)
		tgFileLinkOK := s.tgLinkFromFile(cluster)
		mmTokRec, err := decode[tokenRecord](data, clusterKey(cluster, keyMMToken))
		if err != nil {
			return nil, false, err
		}
		mmCfg, err := decode[mmConfig](data, clusterKey(cluster, keyMM))
		if err != nil {
			return nil, false, err
		}
		mmFileTokOK := s.mmTokenFromFile(cluster)
		mmFileCfgOK := s.mmConfigFromFile(cluster)
		hasMM := mmFileTokOK || mmFileCfgOK || len(mmTokRec.Sealed) > 0 ||
			mmCfg.APIURL != "" || mmCfg.ChannelID != "" || !mmCfg.LinkedAt.IsZero() ||
			st.Delivery == ChannelMattermost || st.Delivery == ChannelBoth
		hasTGCore := tgFileTokOK || tgFileLinkOK || len(tgTokRec.Sealed) > 0 ||
			tgLink.ChatID != 0 || tgLink.Title != "" || !tgLink.LinkedAt.IsZero() ||
			st.Delivery == ChannelTelegram || st.Delivery == ChannelBoth
		// Legacy Mattermost link codes were stored in cluster.<id>.link; only create
		// a Telegram channel for an orphan code when no Mattermost config exists.
		hasTG := hasTGCore || (!hasMM && tgLink.CodeHash != "")
		if hasTG {
			rec := ChannelRecord{
				ID:      ChannelTelegram,
				Name:    "Telegram",
				Type:    ChannelTelegram,
				Enabled: st.Delivery != ChannelMattermost,
			}
			if len(tgTokRec.Sealed) > 0 {
				cp := tgTokRec
				rec.Token = &cp
			}
			tgLinkCopy := tgLink
			if tgFileLinkOK {
				tgLinkCopy.CodeHash, tgLinkCopy.CodeExpires, tgLinkCopy.Tries = "", time.Time{}, 0
			}
			if tgLinkCopy.ChatID != 0 || tgLinkCopy.Title != "" || tgLinkCopy.CodeHash != "" || !tgLinkCopy.LinkedAt.IsZero() {
				rec.Link = &tgLinkCopy
			}
			records = append(records, rec)
		}

		if hasMM {
			rec := ChannelRecord{
				ID:      ChannelMattermost,
				Name:    "Mattermost-compatible",
				Type:    ChannelMattermost,
				Enabled: st.Delivery != ChannelTelegram,
			}
			if len(mmTokRec.Sealed) > 0 {
				cp := mmTokRec
				rec.MMToken = &cp
			}
			if mmCfg.APIURL != "" || mmCfg.WSURL != "" || mmCfg.ChannelID != "" || !mmCfg.LinkedAt.IsZero() || mmCfg.Gen != 0 {
				cp := mmCfg
				rec.MM = &cp
			}
			if tgLink.CodeHash != "" && !s.mmChannelFromFile(cluster) {
				rec.CodeHash = tgLink.CodeHash
				rec.CodeExpires = tgLink.CodeExpires
				rec.Tries = tgLink.Tries
			}
			records = append(records, rec)
		}
	}

	// Ensure deployment-file channels are represented even if not yet persisted in channelStore.
	if hasTGFile && !slices.ContainsFunc(records, func(c ChannelRecord) bool { return c.ID == ChannelTelegram }) {
		records = slices.Insert(records, 0, ChannelRecord{
			ID:      ChannelTelegram,
			Name:    "Telegram",
			Type:    ChannelTelegram,
			Enabled: true,
		})
	}
	if hasMMFile && !slices.ContainsFunc(records, func(c ChannelRecord) bool { return c.ID == ChannelMattermost }) {
		records = append(records, ChannelRecord{
			ID:      ChannelMattermost,
			Name:    "Mattermost-compatible",
			Type:    ChannelMattermost,
			Enabled: true,
		})
	}
	return records, cs.Initialized, nil
}

func (s *Service) resolveChannel(data map[string][]byte, cluster string, rec ChannelRecord) resolvedChannel {
	out := resolvedChannel{rec: rec, sendResolved: s.channelFileSendResolved(cluster, rec.ID, rec.Type)}
	switch rec.Type {
	case ChannelTelegram:
		isPrimary := rec.ID == ChannelTelegram
		if isPrimary {
			if tok, ok, err := s.readFileToken(cluster); ok {
				out.tok, out.tokSrc, out.tokErr = tok, SourceFile, err
				out.fileManagedTG = true
				if rec.Token != nil && len(rec.Token.Sealed) > 0 {
					out.shadowedFields = append(out.shadowedFields, "token")
				}
			} else {
				out.tok, out.tokSrc, out.tokErr = s.openChannelTGToken(cluster, rec.ID, rec.Token)
			}
		} else {
			out.tok, out.tokSrc, out.tokErr = s.openChannelTGToken(cluster, rec.ID, rec.Token)
		}
		out.storable = out.tokSrc != SourceFile && len(s.o.TokenKey) > 0
		out.sendOnly = rec.SendOnly

		var storedLink Link
		if rec.Link != nil {
			storedLink = *rec.Link
		}
		if isPrimary {
			if fc, ok := s.tgFileCluster(cluster); ok {
				if fc.receiveSet {
					out.sendOnly, out.sendOnlySrc = !fc.receive, SourceFile
					if rec.SendOnly != !fc.receive {
						out.shadowedFields = append(out.shadowedFields, "receive")
					}
				}
				if fc.name != "" {
					if rec.Name != "" && rec.Name != "Telegram" && rec.Name != fc.name {
						out.shadowedFields = append(out.shadowedFields, "name")
					}
					out.rec.Name = fc.name
					out.nameSrc = SourceFile
				}
				if fc.hasChatID {
					if storedLink.ChatID != 0 {
						out.shadowedFields = append(out.shadowedFields, "chatId")
					}
					out.fileManagedTG = true
					out.linkSrc = SourceFile
					if fc.valid {
						title, _ := s.cachedTGChatTitle(fc.chatID)
						if title == "" {
							title = strconv.FormatInt(fc.chatID, 10)
						}
						out.link = Link{
							ChatID:      fc.chatID,
							Title:       title,
							CodeHash:    storedLink.CodeHash,
							CodeExpires: storedLink.CodeExpires,
							Tries:       storedLink.Tries,
						}
					} else {
						out.link = Link{
							CodeHash:    storedLink.CodeHash,
							CodeExpires: storedLink.CodeExpires,
							Tries:       storedLink.Tries,
						}
					}
					return out
				}
			}
		}
		if storedLink.ChatID != 0 {
			out.linkSrc = SourceWeb
		}
		out.link = storedLink

	case ChannelMattermost:
		isPrimary := rec.ID == ChannelMattermost
		if isPrimary && s.mmTokenFromFile(cluster) {
			out.fileManagedMM = true
			if rec.MMToken != nil && len(rec.MMToken.Sealed) > 0 {
				out.shadowedFields = append(out.shadowedFields, "token")
			}
			tok, ok := s.mmDirToken(cluster)
			if !ok {
				out.tokSrc, out.tokErr = SourceFile, errNoMMToken
			} else {
				out.tok, out.tokSrc = tok, SourceFile
			}
		} else {
			out.tok, out.tokSrc, out.tokErr = s.openChannelMMToken(cluster, rec.ID, rec.MMToken)
		}

		var storedCfg mmConfig
		if rec.MM != nil {
			storedCfg = *rec.MM
		}
		if isPrimary {
			if fc, gen, ok := s.mmFileCluster(cluster); ok {
				if fc.name != "" {
					if rec.Name != "" && rec.Name != "Mattermost-compatible" && rec.Name != fc.name {
						out.shadowedFields = append(out.shadowedFields, "name")
					}
					out.rec.Name = fc.name
					out.nameSrc = SourceFile
				}
				if fc.hasConfig {
					if storedCfg.APIURL != "" {
						out.shadowedFields = append(out.shadowedFields, "apiUrl")
					}
					if storedCfg.WSURL != "" {
						out.shadowedFields = append(out.shadowedFields, "wsUrl")
					}
					out.fileManagedMM = true
					out.mmCfgSrc = SourceFile
					if !fc.valid {
						out.mmChanSrc = SourceFile
						out.mmCfgErr = fc.err
					} else {
						cfg := mmConfig{
							APIURL:    fc.apiURL,
							WSURL:     fc.wsURL,
							ChannelID: fc.channelID,
							Gen:       gen,
						}
						if fc.channelID != "" {
							if storedCfg.ChannelID != "" {
								out.shadowedFields = append(out.shadowedFields, "channelId")
							}
							out.mmCfg = cfg
							out.mmChanSrc = SourceFile
						} else {
							if mmChannelBoundOK(storedCfg, fc.apiURL) {
								cfg.ChannelID = storedCfg.ChannelID
								cfg.ChannelName = storedCfg.ChannelName
								cfg.LinkedAt = storedCfg.LinkedAt
								cfg.LinkedBy = storedCfg.LinkedBy
								cfg.Gen = gen + storedCfg.Gen
								out.mmChanSrc = SourceWeb
							} else if storedCfg.ChannelID != "" {
								// Console channelId was bound to a different API URL; do not cross-wire.
								out.shadowedFields = append(out.shadowedFields, "channelId")
							}
							out.mmCfg = cfg
						}
					}
					out.storable = out.tokSrc != SourceFile && len(s.o.TokenKey) > 0
					return out
				}
			}
		}
		if storedCfg.ChannelID != "" && !mmChannelBoundOK(storedCfg, storedCfg.APIURL) {
			// Channel was linked against a removed Helm apiUrl; never pair it with a stale console apiUrl.
			storedCfg.ChannelID = ""
			storedCfg.ChannelName = ""
			storedCfg.LinkedAt = time.Time{}
			storedCfg.LinkedBy = ""
		}
		out.mmCfg = storedCfg
		if storedCfg.APIURL != "" || storedCfg.ChannelID != "" {
			out.mmCfgSrc = SourceWeb
		}
		if storedCfg.ChannelID != "" {
			out.mmChanSrc = SourceWeb
		}
		out.storable = out.tokSrc != SourceFile && len(s.o.TokenKey) > 0
	}
	return out
}

func (s *Service) channelsInitialized(data map[string][]byte, cluster string) bool {
	cs, err := decode[channelStore](data, clusterKey(cluster, keyChannels))
	return err == nil && cs.Initialized
}

func (s *Service) channelsFromData(data map[string][]byte, cluster string) ([]resolvedChannel, error) {
	records, initialized, err := s.loadChannelRecords(data, cluster)
	if err != nil {
		return nil, err
	}
	out := make([]resolvedChannel, 0, len(records))
	for _, r := range records {
		rc := s.resolveChannel(data, cluster, r)
		rc.initialized = initialized
		out = append(out, rc)
	}
	return out, nil
}

// mutateChannels initializes cluster.<id>.channels from legacy keys if needed
// and applies fn to the stored ChannelRecord slice atomically.
func (s *Service) mutateChannels(ctx context.Context, cluster string, fn func([]ChannelRecord) ([]ChannelRecord, error)) error {
	return s.mutateChannelsWithData(ctx, cluster, func(_ map[string][]byte, cur []ChannelRecord) ([]ChannelRecord, error) {
		return fn(cur)
	})
}

func (s *Service) mutateChannelsWithData(ctx context.Context, cluster string, fn func(map[string][]byte, []ChannelRecord) ([]ChannelRecord, error)) error {
	ctx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	key := clusterKey(cluster, keyChannels)
	for attempt := range store.CASAttempts {
		if err := store.CASBackoff(ctx, attempt); err != nil {
			return err
		}
		snap, err := s.o.Backend.Load(ctx)
		if err != nil {
			return err
		}
		if err := checkSchema(snap.Data); err != nil {
			return err
		}
		var cs channelStore
		if raw, ok := snap.Data[key]; ok {
			if err := json.Unmarshal(raw, &cs); err != nil {
				return err
			}
		}
		// The same list the console shows: stored records plus the Helm-file
		// channels not persisted yet. Reading cs.Channels alone made a write to a
		// Helm-only channel (link code, unlink) fail with "unknown channel"
		// once another channel had initialized the store.
		cur, _, err := s.loadChannelRecords(snap.Data, cluster)
		if err != nil {
			return err
		}
		next, err := fn(snap.Data, cur)
		if err != nil {
			if errors.Is(err, errKeep) {
				return nil
			}
			return err
		}
		cs.Initialized = true
		cs.Channels = next
		out, err := json.Marshal(cs)
		if err != nil {
			return err
		}
		data := maps.Clone(snap.Data)
		if data == nil {
			data = map[string][]byte{}
		}
		data[key] = out
		data[keySchema] = []byte(strconv.Itoa(Schema))
		// Delete legacy single-channel keys in the same write once initialized so
		// deleted secrets/configs do not stay sealed or resurface via legacy readers.
		for _, suffix := range legacyChannelSuffixes {
			delete(data, clusterKey(cluster, suffix))
		}
		err = s.o.Backend.Save(ctx, snap, data)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		return err
	}
	return store.ErrConflict
}

// mutateLegacyOrChannels atomically applies chFn when cluster's channel list is
// already initialized (without writing legacy keys) or legacyFn before initialization.
func (s *Service) mutateLegacyOrChannels(
	ctx context.Context,
	cluster string,
	chFn func(data map[string][]byte, cur []ChannelRecord) ([]ChannelRecord, error),
	legacyFn func(data map[string][]byte) error,
) (wasInitialized bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	key := clusterKey(cluster, keyChannels)
	for attempt := range store.CASAttempts {
		if err := store.CASBackoff(ctx, attempt); err != nil {
			return false, err
		}
		snap, err := s.o.Backend.Load(ctx)
		if err != nil {
			return false, err
		}
		if err := checkSchema(snap.Data); err != nil {
			return false, err
		}
		var cs channelStore
		if raw, ok := snap.Data[key]; ok {
			if err := json.Unmarshal(raw, &cs); err != nil {
				return false, err
			}
		}
		data := maps.Clone(snap.Data)
		if data == nil {
			data = map[string][]byte{}
		}
		if cs.Initialized {
			cur := make([]ChannelRecord, 0, len(cs.Channels))
			for _, c := range cs.Channels {
				cur = append(cur, cloneChannelRecord(c))
			}
			next, merr := chFn(snap.Data, cur)
			if merr != nil {
				if errors.Is(merr, errKeep) {
					return true, nil
				}
				return true, merr
			}
			cs.Channels = next
			out, merr := json.Marshal(cs)
			if merr != nil {
				return true, merr
			}
			data[key] = out
			data[keySchema] = []byte(strconv.Itoa(Schema))
			for _, suffix := range legacyChannelSuffixes {
				delete(data, clusterKey(cluster, suffix))
			}
			err = s.o.Backend.Save(ctx, snap, data)
			if errors.Is(err, store.ErrConflict) {
				continue
			}
			return true, err
		}
		if merr := legacyFn(data); merr != nil {
			if errors.Is(merr, errKeep) {
				return false, nil
			}
			return false, merr
		}
		err = s.o.Backend.Save(ctx, snap, data)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		return false, err
	}
	return false, store.ErrConflict
}

func setStoredJSON(data map[string][]byte, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data[key] = b
	return nil
}

func (s *Service) channelViewFromResolved(data map[string][]byte, cluster string, clusterEnabled bool, ch resolvedChannel) ChannelView {
	cv := ChannelView{
		ID:             ch.rec.ID,
		Name:           ch.rec.Name,
		NameSource:     ch.nameSrc,
		Type:           ch.rec.Type,
		Enabled:        ch.rec.Enabled,
		Storable:       ch.storable,
		ShadowedFields: slices.Clone(ch.shadowedFields),
		SendResolved:   ch.sendResolved,
	}
	switch ch.rec.Type {
	case ChannelTelegram:
		cv.LinkSource = ch.linkSrc
		cv.Source = ch.tokSrc
		receive := !ch.sendOnly
		cv.Receive, cv.ReceiveSource = &receive, ch.sendOnlySrc
		if ch.tokErr != nil {
			cv.TokenProblem, cv.TokenSource = ch.tokErr.Error(), ch.tokSrc
		} else if _, cerr := newClient(s.o.APIBase, ch.tok, s.o.HTTPClient); cerr != nil {
			cv.TokenProblem, cv.TokenSource = cerr.Error(), ch.tokSrc
		} else {
			cv.TokenSet, cv.TokenSource = true, ch.tokSrc
			if bs, berr := decode[botState](data, botKey(tokenHash(ch.tok))); berr == nil {
				cv.BotName = bs.BotName
				if ch.linkSrc == SourceFile && ch.link.ChatID != 0 {
					if to := chatMovedTo(bs.Migrations, ch.link.ChatID); to != 0 {
						cv.MigratedTo = strconv.FormatInt(to, 10)
					}
				}
				// The poll status is about reading messages: a send-only
				// channel never polls, so an old poll error is not its own.
				if !ch.sendOnly {
					if bs.CanReadAllGroupMessages != nil {
						v := *bs.CanReadAllGroupMessages
						cv.CanReadAllGroupMessages = &v
					}
					if !bs.LastPoll.IsZero() {
						cv.LastPoll = bs.LastPoll.UTC().Format(time.RFC3339)
					}
					cv.LastError = bs.LastError
					if !bs.LastErrAt.IsZero() {
						cv.LastErrorAt = bs.LastErrAt.UTC().Format(time.RFC3339)
					}
				}
			}
		}
		if ch.link.ChatID != 0 {
			cv.Linked = true
			cv.ChatID = strconv.FormatInt(ch.link.ChatID, 10)
			cv.ChatTitle = ch.link.Title
			if !ch.link.LinkedAt.IsZero() {
				cv.LinkedAt = ch.link.LinkedAt.UTC().Format(time.RFC3339)
			}
		}
		if !ch.sendOnly && ch.link.CodeHash != "" && s.now().Before(ch.link.CodeExpires) {
			cv.CodeExpires = ch.link.CodeExpires.UTC().Format(time.RFC3339)
		}

	case ChannelMattermost:
		cv.Source = ch.tokSrc
		cv.TokenSource = ch.tokSrc
		cv.TokenSet = ch.tokErr == nil && ch.tok != ""
		cv.ConfigSource = ch.mmCfgSrc
		cv.ChannelSource = ch.mmChanSrc
		cv.APIURL = ch.mmCfg.APIURL
		cv.WSURL = ch.mmCfg.WSURL
		cv.ChannelID = ch.mmCfg.ChannelID
		cv.ChannelName = ch.mmCfg.ChannelName
		cv.State = MMStateOff
		if !ch.mmCfg.LinkedAt.IsZero() {
			cv.LinkedAt = ch.mmCfg.LinkedAt.UTC().Format(time.RFC3339)
		}
		if ch.rec.CodeHash != "" && s.now().Before(ch.rec.CodeExpires) {
			cv.CodeExpires = ch.rec.CodeExpires.UTC().Format(time.RFC3339)
		}
		if ch.mmCfgErr != "" {
			cv.State = MMStateError
			cv.LastError = ch.mmCfgErr
			return cv
		}
		if ch.mmCfg.APIURL != "" && ch.tokErr == nil && ch.tok != "" {
			cv.Configured = true
		}
		if !cv.Configured {
			if ch.tokErr != nil && !errors.Is(ch.tokErr, errNoMMToken) && (ch.mmCfg.APIURL != "" || ch.mmCfg.ChannelID != "" || ch.tokSrc == SourceFile) {
				cv.State = MMStateError
				cv.LastError = ch.tokErr.Error()
			}
			return cv
		}
		th := tokenHash(ch.tok)
		now := s.now().UTC()
		var suspUntil time.Time
		if bs, berr := decode[mmBotState](data, mmBotKey(th)); berr == nil {
			cv.BotName = bs.BotName
			if !bs.LastConnect.IsZero() {
				cv.LastConnect = bs.LastConnect.UTC().Format(time.RFC3339)
			}
			cv.LastError = bs.LastError
			if !bs.LastErrAt.IsZero() {
				cv.LastErrorAt = bs.LastErrAt.UTC().Format(time.RFC3339)
			}
			if now.Before(bs.SuspendedUntil) {
				suspUntil = bs.SuspendedUntil
			}
			if clusterEnabled && ch.rec.Enabled && bs.State != "" {
				cv.State = bs.State
			}
		}
		s.mmGateMu.Lock()
		g := s.mmGates[th]
		s.mmGateMu.Unlock()
		if g != nil {
			if susp, u := g.suspended(); susp && u.After(suspUntil) {
				suspUntil = u
			}
		}
		if !suspUntil.IsZero() {
			cv.SuspendedUntil = suspUntil.UTC().Format(time.RFC3339)
			if clusterEnabled && ch.rec.Enabled {
				cv.State = MMStateSuspended
			}
		}
		if !clusterEnabled || !ch.rec.Enabled {
			cv.State = MMStateOff
		} else if cv.State == MMStateSuspended && suspUntil.IsZero() {
			if cv.LastConnect != "" && cv.LastError == "" {
				cv.State = MMStateOK
			} else {
				cv.State = MMStateOff
			}
		}
	}
	return cv
}

func (s *Service) newChannelID(existing map[string]bool) string {
	for {
		id := "ch-" + randomText(6)
		if !existing[id] {
			return id
		}
	}
}

// SetChannels validates and stores the complete list of alert channels for cluster.
// Secrets remain write-only; omitting token preserves the existing channel's sealed/file token.
func (s *Service) SetChannels(ctx context.Context, cluster string, in ChannelsInput, by string) error {
	cluster, err := normCluster(cluster)
	if err != nil {
		return err
	}
	if len(in.Channels) > maxChannelsPerCluster {
		return invalidf("at most %d alert channels per cluster", maxChannelsPerCluster)
	}

	// Pre-validate URLs and syntax before acquiring CAS lock.
	type prepared struct {
		in        ChannelInput
		apiURL    string
		wsURL     string
		chanID    string
		tok       string
		chatIDSet bool
		chatID    int64
	}
	prep := make([]prepared, 0, len(in.Channels))
	seenIDs := map[string]bool{}
	for i, c := range in.Channels {
		id := strings.TrimSpace(c.ID)
		if id != "" {
			if !channelIDRE.MatchString(id) {
				return invalidf("channel %d: invalid channel id", i+1)
			}
			if seenIDs[id] {
				return invalidf("duplicate channel id %q", id)
			}
			seenIDs[id] = true
		}
		switch c.Type {
		case ChannelTelegram:
			tok := strings.TrimSpace(c.Token)
			if tok != "" {
				if !tokenRE.MatchString(tok) {
					return invalidf("the bot token does not look like a Telegram bot token (123456:ABC...)")
				}
			}
			var chatIDSet bool
			var chatID int64
			if c.ChatID != nil {
				if id == ChannelTelegram && s.tgLinkFromFile(cluster) {
					return ErrConfigFromFile
				}
				chatIDSet = true
				if strings.TrimSpace(*c.ChatID) != "" {
					chatID, err = validateTGChatID(*c.ChatID)
					if err != nil {
						return err
					}
				}
			}
			prep = append(prep, prepared{in: c, tok: tok, chatIDSet: chatIDSet, chatID: chatID})
		case ChannelMattermost:
			isFileCfg := id == ChannelMattermost && s.mmConfigFromFile(cluster)
			var apiURL, wsURL, chanID string
			if !isFileCfg {
				apiURL, err = validateMMAPIURL(c.APIURL)
				if err != nil {
					return err
				}
				wsURL, err = validateMMWSURL(c.WSURL)
				if err != nil {
					return err
				}
				if err := s.checkMMURLs(ctx, apiURL, wsURL); err != nil {
					return err
				}
				chanID, err = validateMMChannelID(c.ChannelID)
				if err != nil {
					return err
				}
			} else if !s.mmChannelFromFile(cluster) {
				chanID, err = validateMMChannelID(c.ChannelID)
				if err != nil {
					return err
				}
			}
			tok := strings.TrimSpace(c.Token)
			if tok != "" {
				if tok, err = validateMMToken(tok); err != nil {
					return err
				}
			}
			prep = append(prep, prepared{in: c, apiURL: apiURL, wsURL: wsURL, chanID: chanID, tok: tok})
		default:
			return invalidf("channel type must be telegram or mattermost")
		}
	}

	for _, p := range prep {
		if p.in.Type == ChannelTelegram && p.chatIDSet && p.chatID != 0 {
			if err := s.checkTGChatJoined(ctx, cluster, strings.TrimSpace(p.in.ID), p.tok, p.chatID); err != nil {
				return err
			}
		}
	}

	now := s.now().UTC()
	actor := clipRunes(by, 64)

	type forgetTarget struct {
		channelID     string
		otherSameType bool
		otherAny      bool
	}
	type manualLinkEvent struct {
		channelID string
		chatID    int64
		title     string
	}
	var toForget []forgetTarget
	var manualLinks []manualLinkEvent
	var manualUnlinks []string

	err = s.mutateChannels(ctx, cluster, func(cur []ChannelRecord) ([]ChannelRecord, error) {
		toForget = nil
		manualLinks = nil
		manualUnlinks = nil
		var toForgetIDs []string

		byID := make(map[string]ChannelRecord, len(cur))
		for _, c := range cur {
			byID[c.ID] = c
		}
		usedIDs := mapsCloneKeys(seenIDs)

		next := make([]ChannelRecord, 0, len(prep))
		keptIDs := map[string]bool{}

		for _, p := range prep {
			id := strings.TrimSpace(p.in.ID)
			if id == "" {
				id = s.newChannelID(usedIDs)
				usedIDs[id] = true
			}
			keptIDs[id] = true
			prev, existed := byID[id]
			if (id == ChannelTelegram && (s.tokenFromFile(cluster) || s.tgLinkFromFile(cluster)) && p.in.Type != ChannelTelegram) ||
				(id == ChannelMattermost && (s.mmTokenFromFile(cluster) || s.mmConfigFromFile(cluster)) && p.in.Type != ChannelMattermost) {
				return nil, ErrConfigFromFile
			}
			if existed && prev.Type != p.in.Type {
				// Type changed on an existing id: clear previous type-specific data.
				prev = ChannelRecord{ID: id, Type: p.in.Type}
			}

			fileName := s.channelFileName(cluster, id, p.in.Type)
			inName := strings.TrimSpace(p.in.Name)
			recName := clipRunes(inName, 64)
			if fileName != "" {
				if inName != "" && inName != fileName {
					return nil, ErrConfigFromFile
				}
				recName = prev.Name
			}

			rec := ChannelRecord{
				ID:      id,
				Name:    recName,
				Type:    p.in.Type,
				Enabled: p.in.Enabled,
			}

			switch p.in.Type {
			case ChannelTelegram:
				fileTok := id == ChannelTelegram && s.tokenFromFile(cluster)
				if fileTok && (p.tok != "" || p.in.ClearToken) {
					return nil, ErrTokenFromFile
				}
				if p.in.ClearToken {
					rec.Token = nil
				} else if p.tok != "" {
					if len(s.o.TokenKey) == 0 {
						return nil, ErrNoTokenKey
					}
					sealed, serr := store.Seal(s.o.TokenKey, tokenAADForChannel(cluster, id), []byte(p.tok))
					if serr != nil {
						return nil, errors.New("alerts: cannot seal the bot token")
					}
					rec.Token = &tokenRecord{V: tokenVersion, Sealed: sealed, At: now, By: actor}
				} else if prev.Token != nil {
					cp := *prev.Token
					cp.Sealed = slices.Clone(prev.Token.Sealed)
					rec.Token = &cp
				}
				fileLink := id == ChannelTelegram && s.tgLinkFromFile(cluster)
				if fileLink && p.chatIDSet {
					return nil, ErrConfigFromFile
				}
				rec.SendOnly = prev.SendOnly
				if fc, ok := s.tgFileCluster(cluster); ok && id == ChannelTelegram && fc.receiveSet {
					// The deployment sets the switch: keep the stored value, refuse a change.
					if p.in.Receive != nil && *p.in.Receive != fc.receive {
						return nil, ErrConfigFromFile
					}
				} else if p.in.Receive != nil {
					rec.SendOnly = !*p.in.Receive
				}
				switch {
				case !p.chatIDSet:
					if prev.Link != nil {
						cp := *prev.Link
						rec.Link = &cp
					}
				case p.chatID == 0:
					if prev.Link != nil && prev.Link.ChatID != 0 {
						rec.Link = nil
						toForgetIDs = append(toForgetIDs, id)
						manualUnlinks = append(manualUnlinks, id)
					} else if prev.Link != nil {
						cp := *prev.Link
						rec.Link = &cp
					}
				default:
					if prev.Link != nil && prev.Link.ChatID == p.chatID {
						cp := *prev.Link
						rec.Link = &cp
					} else {
						if prev.Link != nil && prev.Link.ChatID != 0 {
							toForgetIDs = append(toForgetIDs, id)
						}
						title, _ := s.cachedTGChatTitle(p.chatID)
						if title == "" {
							title = strconv.FormatInt(p.chatID, 10)
						}
						rec.Link = &Link{
							ChatID:   p.chatID,
							Title:    title,
							LinkedAt: now,
							LinkedBy: actor,
						}
						manualLinks = append(manualLinks, manualLinkEvent{
							channelID: id,
							chatID:    p.chatID,
							title:     title,
						})
					}
				}
				if s.recSendOnly(cluster, rec) {
					hasChat := rec.Link != nil && rec.Link.ChatID != 0
					if fileLink {
						fc, _ := s.tgFileCluster(cluster)
						hasChat = fc.valid && fc.chatID != 0
					}
					if !hasChat {
						return nil, invalidf("%s: a send-only channel (Receive messages off) needs a Chat ID, e.g. -1001234567890; k9w cannot link a group by code without reading messages", channelLabel(rec))
					}
					// A link code can never be claimed without reading messages.
					if rec.Link != nil {
						rec.Link.CodeHash, rec.Link.CodeExpires, rec.Link.Tries = "", time.Time{}, 0
					}
				}

			case ChannelMattermost:
				fileCfg := id == ChannelMattermost && s.mmConfigFromFile(cluster)
				fileChan := id == ChannelMattermost && s.mmChannelFromFile(cluster)
				fileTok := id == ChannelMattermost && s.mmTokenFromFile(cluster)
				if fileTok && (p.tok != "" || p.in.ClearToken) {
					return nil, ErrTokenFromFile
				}
				if p.in.ClearToken {
					return nil, invalidf("bot token is required")
				}

				if p.tok != "" {
					if len(s.o.TokenKey) == 0 {
						return nil, ErrNoTokenKey
					}
					sealed, serr := store.Seal(s.o.TokenKey, mmTokenAADForChannel(cluster, id), []byte(p.tok))
					if serr != nil {
						return nil, errors.New("alerts: cannot seal the Mattermost-compatible bot token")
					}
					rec.MMToken = &tokenRecord{V: mmTokenVersion, Sealed: sealed, At: now, By: actor}
				} else if prev.MMToken != nil {
					cp := *prev.MMToken
					cp.Sealed = slices.Clone(prev.MMToken.Sealed)
					rec.MMToken = &cp
				} else if !fileTok {
					return nil, invalidf("bot token is required")
				}

				var prevMM mmConfig
				if prev.MM != nil {
					prevMM = *prev.MM
				}
				if fileCfg {
					mmCfg := prevMM
					if !fileChan && p.chanID != prevMM.ChannelID {
						mmCfg.ChannelID = p.chanID
						mmCfg.ChannelName = ""
						mmCfg.LinkedAt = time.Time{}
						mmCfg.LinkedBy = ""
						mmCfg.Gen = prevMM.Gen + 1
						if p.chanID != "" {
							if fc, _, ok := s.mmFileCluster(cluster); ok {
								mmCfg.ChannelBoundURL = normMMURL(fc.apiURL)
							}
						} else {
							mmCfg.ChannelBoundURL = ""
						}
					}
					if mmCfg.APIURL == "" && mmCfg.WSURL == "" && mmCfg.ChannelID == "" && mmCfg.Gen == 0 {
						rec.MM = nil
					} else {
						rec.MM = &mmCfg
					}
				} else {
					mmCfg := mmConfig{
						APIURL:          p.apiURL,
						WSURL:           p.wsURL,
						ChannelID:       p.chanID,
						ChannelBoundURL: normMMURL(p.apiURL),
						At:              now,
						By:              actor,
						Gen:             prevMM.Gen + 1,
					}
					if p.chanID == "" {
						mmCfg.ChannelBoundURL = ""
					}
					if p.chanID != "" && p.chanID == prevMM.ChannelID && mmChannelBoundOK(prevMM, p.apiURL) {
						mmCfg.ChannelName = prevMM.ChannelName
						mmCfg.LinkedAt = prevMM.LinkedAt
						mmCfg.LinkedBy = prevMM.LinkedBy
					}
					rec.MM = &mmCfg
				}
				rec.CodeHash = prev.CodeHash
				rec.CodeExpires = prev.CodeExpires
				rec.Tries = prev.Tries
			}
			next = append(next, rec)
		}

		// Refuse removing a deployment-file-managed channel.
		if (s.tokenFromFile(cluster) || s.tgLinkFromFile(cluster)) && !keptIDs[ChannelTelegram] {
			return nil, ErrConfigFromFile
		}
		if (s.mmTokenFromFile(cluster) || s.mmConfigFromFile(cluster)) && !keptIDs[ChannelMattermost] {
			return nil, ErrConfigFromFile
		}

		for _, fid := range toForgetIDs {
			otherSameType, otherAny := s.linkedSiblingsInRecords(cluster, next, ChannelTelegram, fid)
			toForget = append(toForget, forgetTarget{
				channelID:     fid,
				otherSameType: otherSameType,
				otherAny:      otherAny,
			})
		}

		return next, nil
	})
	if err != nil {
		return err
	}

	for _, ft := range toForget {
		s.forgetChannel(ctx, cluster, ChannelTelegram, ft.channelID, ft.otherSameType, ft.otherAny)
	}
	for _, ml := range manualLinks {
		s.o.Audit.Record(audit.Event{
			Time: s.now(), User: actor, Action: audit.TelegramLink, Resource: "alerts",
			Name: auditName(ml.title), Outcome: audit.Success,
			Detail: fmt.Sprintf("cluster=%s channelId=%s group=%d manual chat id", cluster, ml.channelID, ml.chatID),
		})
	}
	for _, chID := range manualUnlinks {
		s.o.Audit.Record(audit.Event{
			Time: s.now(), User: actor, Action: audit.TelegramUnlink, Resource: "alerts",
			Name: auditName(cluster), Outcome: audit.Success,
			Detail: fmt.Sprintf("cluster=%s channelId=%s manual chat id", cluster, chID),
		})
	}

	// Clear legacy settings.Delivery if it was restricting delivery, since per-channel Enabled now controls it.
	_ = mutate(ctx, s.o.Backend, clusterKey(cluster, keySettings), func(st *Settings) error {
		if st.Delivery == "" {
			return errKeep
		}
		st.Delivery = ""
		return nil
	})
	s.Kick()
	return nil
}

// channelLabel names a channel in a validation message.
func channelLabel(rec ChannelRecord) string {
	if n := strings.TrimSpace(rec.Name); n != "" {
		return fmt.Sprintf("channel %q", n)
	}
	return fmt.Sprintf("channel %q", rec.ID)
}

func mapsCloneKeys(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// errSendOnlyLinkCode: a send-only Telegram channel never reads messages, so
// a /link code sent to its bot could not be seen.
var errSendOnlyLinkCode = invalidf("this channel only sends alerts (Receive messages is off): set its Chat ID instead of a link code")

// LinkCodeForChannel makes a one-time link code for a specific channel ID (if non-empty)
// or falls back to LinkCodeFor(cluster, channelType).
func (s *Service) LinkCodeForChannel(ctx context.Context, cluster, channelType, channelID string) (code string, expires time.Time, err error) {
	cluster, err = normCluster(cluster)
	if err != nil {
		return "", time.Time{}, err
	}
	channelID = strings.TrimSpace(channelID)
	channelType = strings.TrimSpace(channelType)
	if channelID == "" {
		return s.LinkCodeFor(ctx, cluster, channelType)
	}
	code = strings.ToUpper(randomText(5))
	expires = s.now().Add(codeTTL).UTC()
	h := hashCode(code)

	err = s.mutateChannels(ctx, cluster, func(cur []ChannelRecord) ([]ChannelRecord, error) {
		idx := slices.IndexFunc(cur, func(c ChannelRecord) bool { return c.ID == channelID })
		if idx < 0 {
			return nil, invalidf("unknown channel")
		}
		ch := cur[idx]
		switch ch.Type {
		case ChannelTelegram:
			if ch.ID == ChannelTelegram && s.tgLinkFromFile(cluster) {
				return nil, ErrConfigFromFile
			}
			if s.recSendOnly(cluster, ch) {
				return nil, errSendOnlyLinkCode
			}
			if ch.Link == nil {
				ch.Link = &Link{}
			}
			ch.Link.CodeHash, ch.Link.CodeExpires, ch.Link.Tries = h, expires, 0
		case ChannelMattermost:
			if ch.ID == ChannelMattermost && s.mmChannelFromFile(cluster) {
				return nil, ErrConfigFromFile
			}
			ch.CodeHash, ch.CodeExpires, ch.Tries = h, expires, 0
		default:
			return nil, invalidf("channel must be telegram or mattermost")
		}
		cur[idx] = ch
		return cur, nil
	})
	if err != nil {
		return "", time.Time{}, err
	}
	return code, expires, nil
}

func (s *Service) linkedSiblingsInRecords(cluster string, recs []ChannelRecord, chType, excludeID string) (otherSameType, otherAny bool) {
	for _, c := range recs {
		if c.ID == excludeID {
			continue
		}
		linked := false
		switch c.Type {
		case ChannelTelegram:
			if c.ID == ChannelTelegram && s.tgLinkFromFile(cluster) {
				fc, ok := s.tgFileCluster(cluster)
				linked = ok && fc.valid && fc.chatID != 0
			} else if c.Link != nil && c.Link.ChatID != 0 {
				linked = true
			}
		case ChannelMattermost:
			if c.ID == ChannelMattermost && s.mmChannelFromFile(cluster) {
				fc, _, ok := s.mmFileCluster(cluster)
				linked = ok && fc.valid && fc.channelID != ""
			} else if c.MM != nil && c.MM.ChannelID != "" {
				linked = true
			}
		}
		if !linked {
			continue
		}
		otherAny = true
		if c.Type == chType {
			otherSameType = true
		}
	}
	return otherSameType, otherAny
}

func clearCodeHashEverywhere(recs []ChannelRecord, hash string) {
	for i := range recs {
		if recs[i].Link != nil && subtle.ConstantTimeCompare([]byte(hash), []byte(recs[i].Link.CodeHash)) == 1 {
			recs[i].Link.CodeHash, recs[i].Link.CodeExpires, recs[i].Link.Tries = "", time.Time{}, 0
		}
		if recs[i].CodeHash != "" && subtle.ConstantTimeCompare([]byte(hash), []byte(recs[i].CodeHash)) == 1 {
			recs[i].CodeHash, recs[i].CodeExpires, recs[i].Tries = "", time.Time{}, 0
		}
	}
}

// UnlinkChannel unlinks a specific channel ID (or falls back to type-based unlink).
func (s *Service) UnlinkChannel(ctx context.Context, cluster, channelType, channelID string) error {
	cluster, err := normCluster(cluster)
	if err != nil {
		return err
	}
	channelID = strings.TrimSpace(channelID)
	if channelID == "" {
		if channelType == ChannelMattermost {
			return s.UnlinkMattermost(ctx, cluster)
		}
		return s.Unlink(ctx, cluster)
	}
	var unlinkedType string
	var otherSameType, otherAny bool
	err = s.mutateChannels(ctx, cluster, func(cur []ChannelRecord) ([]ChannelRecord, error) {
		idx := slices.IndexFunc(cur, func(c ChannelRecord) bool { return c.ID == channelID })
		if idx < 0 {
			return nil, invalidf("unknown channel")
		}
		ch := cur[idx]
		switch ch.Type {
		case ChannelTelegram:
			if ch.ID == ChannelTelegram && s.tgLinkFromFile(cluster) {
				return nil, ErrConfigFromFile
			}
			ch.Link = nil
			unlinkedType = ChannelTelegram
		case ChannelMattermost:
			if ch.ID == ChannelMattermost && s.mmChannelFromFile(cluster) {
				return nil, ErrConfigFromFile
			}
			if ch.MM != nil {
				if ch.MM.ChannelID == "" && ch.MM.ChannelName == "" && ch.MM.LinkedAt.IsZero() && ch.MM.LinkedBy == "" {
					return nil, errKeep
				}
				ch.MM.ChannelID = ""
				ch.MM.ChannelName = ""
				ch.MM.LinkedAt = time.Time{}
				ch.MM.LinkedBy = ""
				unlinkedType = ChannelMattermost
			}
		}
		cur[idx] = ch
		otherSameType, otherAny = s.linkedSiblingsInRecords(cluster, cur, ch.Type, ch.ID)
		return cur, nil
	})
	if err != nil {
		return err
	}
	if unlinkedType != "" {
		s.forgetChannel(ctx, cluster, unlinkedType, channelID, otherSameType, otherAny)
	}
	s.Kick()
	return nil
}

// claimTGLinkCode attempts to claim code against a Telegram channel on cluster
// whose resolved bot token matches botTokHash.
func (s *Service) claimTGLinkCode(ctx context.Context, cluster, botTokHash, code string, chat tgChat, by string, countWrong bool) (matchedChID string, prevChatID int64, otherSameType, otherAny, ok bool, err error) {
	cluster, err = normCluster(cluster)
	if err != nil {
		return "", 0, false, false, false, err
	}
	if botTokHash == "" {
		return "", 0, false, false, false, nil
	}
	now := s.now()
	h := hashCode(code)
	err = s.mutateChannelsWithData(ctx, cluster, func(data map[string][]byte, cur []ChannelRecord) ([]ChannelRecord, error) {
		ok = false
		matchedChID = ""
		prevChatID = 0
		otherSameType, otherAny = false, false
		changed := false
		for i := range cur {
			ch := &cur[i]
			if ch.Type != ChannelTelegram || ch.Link == nil {
				continue
			}
			if ch.ID == ChannelTelegram && s.tgLinkFromFile(cluster) {
				continue
			}
			rc := s.resolveChannel(data, cluster, *ch)
			if !rc.receives() || rc.tokErr != nil || rc.tok == "" || tokenHash(rc.tok) != botTokHash {
				continue
			}
			if ch.Link.CodeHash == "" || !now.Before(ch.Link.CodeExpires) {
				continue
			}
			if subtle.ConstantTimeCompare([]byte(h), []byte(ch.Link.CodeHash)) == 1 {
				prevChatID = ch.Link.ChatID
				ch.Link = &Link{
					ChatID:   chat.ID,
					Title:    clipRunes(chat.Title, 128),
					LinkedAt: now.UTC(),
					LinkedBy: by,
				}
				clearCodeHashEverywhere(cur, h)
				matchedChID = ch.ID
				otherSameType, otherAny = s.linkedSiblingsInRecords(cluster, cur, ChannelTelegram, ch.ID)
				ok = true
				changed = true
				break
			}
			if countWrong {
				ch.Link.Tries++
				if ch.Link.Tries >= maxCodeTries {
					locked := ch.Link.CodeHash
					ch.Link.CodeHash = ""
					clearCodeHashEverywhere(cur, locked)
				}
				changed = true
			}
		}
		if !changed {
			return nil, errKeep
		}
		return cur, nil
	})
	if err != nil {
		return "", 0, false, false, false, err
	}
	return matchedChID, prevChatID, otherSameType, otherAny, ok, nil
}

// claimMMLinkCode attempts to claim code against a Mattermost-compatible channel
// on cluster whose resolved bot token matches botTokHash.
func (s *Service) claimMMLinkCode(ctx context.Context, cluster, botTokHash, code, mmChannelID, chanName, by string, countWrong bool) (matchedChID, prevChanID string, otherSameType, otherAny, ok bool, err error) {
	cluster, err = normCluster(cluster)
	if err != nil {
		return "", "", false, false, false, err
	}
	if botTokHash == "" {
		return "", "", false, false, false, nil
	}
	norm := strings.ReplaceAll(strings.TrimSpace(code), "-", "")
	now := s.now()
	h := hashCode(norm)
	err = s.mutateChannelsWithData(ctx, cluster, func(data map[string][]byte, cur []ChannelRecord) ([]ChannelRecord, error) {
		ok = false
		matchedChID = ""
		prevChanID = ""
		otherSameType, otherAny = false, false
		changed := false
		for i := range cur {
			ch := &cur[i]
			if ch.Type != ChannelMattermost {
				continue
			}
			if ch.ID == ChannelMattermost && s.mmChannelFromFile(cluster) {
				continue
			}
			rc := s.resolveChannel(data, cluster, *ch)
			if rc.tokErr != nil || rc.tok == "" || tokenHash(rc.tok) != botTokHash {
				continue
			}
			if ch.CodeHash == "" || !now.Before(ch.CodeExpires) {
				continue
			}
			if subtle.ConstantTimeCompare([]byte(h), []byte(ch.CodeHash)) == 1 {
				if ch.MM == nil {
					ch.MM = &mmConfig{}
				}
				prevChanID = ch.MM.ChannelID
				ch.MM.ChannelID = mmChannelID
				ch.MM.ChannelName = chanName
				ch.MM.ChannelBoundURL = normMMURL(rc.mmCfg.APIURL)
				ch.MM.LinkedAt = now.UTC()
				ch.MM.LinkedBy = by
				ch.MM.At = now.UTC()
				ch.MM.By = by
				ch.CodeHash, ch.CodeExpires, ch.Tries = "", time.Time{}, 0
				clearCodeHashEverywhere(cur, h)
				matchedChID = ch.ID
				otherSameType, otherAny = s.linkedSiblingsInRecords(cluster, cur, ChannelMattermost, ch.ID)
				ok = true
				changed = true
				break
			}
			if countWrong {
				ch.Tries++
				if ch.Tries >= maxCodeTries {
					locked := ch.CodeHash
					ch.CodeHash = ""
					clearCodeHashEverywhere(cur, locked)
				}
				changed = true
			}
		}
		if !changed {
			return nil, errKeep
		}
		return cur, nil
	})
	if err != nil {
		return "", "", false, false, false, err
	}
	return matchedChID, prevChanID, otherSameType, otherAny, ok, nil
}

// TestClusterChannelToken checks a specific channel's stored Telegram bot token (or the first TG channel if channelID == "").
func (s *Service) TestClusterChannelToken(ctx context.Context, cluster, channelID string) (TokenTestResult, error) {
	cluster, err := normCluster(cluster)
	if err != nil {
		return TokenTestResult{}, err
	}
	if channelID == "" {
		return s.TestClusterToken(ctx, cluster)
	}
	snap, err := s.loadSnap(ctx)
	if err != nil {
		return TokenTestResult{}, err
	}
	chs, err := s.channelsFromData(snap.Data, cluster)
	if err != nil {
		return TokenTestResult{}, err
	}
	for _, ch := range chs {
		if ch.rec.ID == channelID && ch.rec.Type == ChannelTelegram {
			if ch.tokErr != nil {
				if errors.Is(ch.tokErr, errNoToken) {
					return TokenTestResult{Error: errNoToken.Error()}, nil
				}
				return TokenTestResult{}, ch.tokErr
			}
			return s.testResolvedToken(ctx, ch.tok)
		}
	}
	return TokenTestResult{Error: errNoToken.Error()}, nil
}

// TestMattermostFor tests a saved or candidate Mattermost-compatible configuration
// for alertChannelID (when non-empty, empty fields fall back to that specific channel's saved config/token).
func (s *Service) TestMattermostFor(ctx context.Context, cluster, alertChannelID string, in MMConfigInput) (MMTestResult, error) {
	if strings.TrimSpace(alertChannelID) == "" {
		return s.TestMattermost(ctx, cluster, in)
	}
	cluster, err := normCluster(cluster)
	if err != nil {
		return MMTestResult{}, err
	}
	apiIn := strings.TrimSpace(in.APIURL)
	wsIn := strings.TrimSpace(in.WSURL)
	chanIn := strings.TrimSpace(in.ChannelID)
	tokIn := strings.TrimSpace(in.Token)
	useSaved := apiIn == ""

	if alertChannelID == ChannelMattermost {
		if fc, _, ok := s.mmFileCluster(cluster); ok && fc.hasConfig {
			if !fc.valid {
				return MMTestResult{}, invalidf("%s", fc.err)
			}
			apiIn = fc.apiURL
			wsIn = fc.wsURL
			if fc.channelID != "" {
				chanIn = fc.channelID
				useSaved = false
			}
			if s.mmTokenFromFile(cluster) {
				tokIn = ""
			}
		}
	}
	if useSaved || tokIn == "" {
		snap, lerr := s.loadSnap(ctx)
		if lerr != nil {
			return MMTestResult{}, lerr
		}
		chs, cerr := s.channelsFromData(snap.Data, cluster)
		if cerr != nil {
			return MMTestResult{}, cerr
		}
		for _, ch := range chs {
			if ch.rec.ID == alertChannelID && ch.rec.Type == ChannelMattermost {
				if useSaved {
					if apiIn == "" {
						apiIn = ch.mmCfg.APIURL
					}
					if wsIn == "" {
						wsIn = ch.mmCfg.WSURL
					}
					if chanIn == "" {
						chanIn = ch.mmCfg.ChannelID
					}
				}
				if tokIn == "" && ch.tokErr == nil {
					tokIn = ch.tok
				}
				break
			}
		}
	}
	apiURL, err := validateMMAPIURL(apiIn)
	if err != nil {
		return MMTestResult{}, err
	}
	wsURL, err := validateMMWSURL(wsIn)
	if err != nil {
		return MMTestResult{}, err
	}
	if err := s.checkMMURLs(ctx, apiURL, wsURL); err != nil {
		return MMTestResult{}, err
	}
	chanID, err := validateMMChannelID(chanIn)
	if err != nil {
		return MMTestResult{}, err
	}
	tok, err := validateMMToken(tokIn)
	if err != nil {
		return MMTestResult{}, err
	}
	gate := s.mmGateFor(tokenHash(tok))
	c, err := newMMClientWithPolicy(apiURL, wsURL, tok, s.mmHTTP, s.mmWSHTTP, s.mmNetPolicy(), gate)
	if err != nil {
		return MMTestResult{}, err
	}
	callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	start := time.Now()
	me, err := c.getMe(callCtx)
	if err != nil {
		return MMTestResult{Error: c.scrub(err.Error())}, nil
	}
	if chanID == "" {
		return MMTestResult{
			OK:      true,
			BotName: me.Username,
			Took:    time.Since(start),
		}, nil
	}
	ch, err := c.getChannel(callCtx, chanID)
	if err != nil {
		return MMTestResult{BotName: me.Username, Error: c.scrub(err.Error())}, nil
	}
	return MMTestResult{
		OK:          true,
		BotName:     me.Username,
		ChannelName: ch.title(),
		Took:        time.Since(start),
	}, nil
}

func (s *Service) mmClientForChannel(data map[string][]byte, ch resolvedChannel) (*mmClient, string, string, error) {
	if ch.tokErr != nil {
		return nil, "", "", ch.tokErr
	}
	if ch.mmCfgErr != "" {
		return nil, "", "", errors.New(ch.mmCfgErr)
	}
	if ch.mmCfg.APIURL == "" {
		return nil, "", "", ErrNotLinked
	}
	th := tokenHash(ch.tok)
	gate := s.mmGateFor(th)
	var botID string
	if bs, berr := decode[mmBotState](data, mmBotKey(th)); berr == nil {
		gate.seedSuspension(bs.SuspendedUntil)
		botID = bs.BotID
	}
	c, err := newMMClientWithPolicy(ch.mmCfg.APIURL, ch.mmCfg.WSURL, ch.tok, s.mmHTTP, s.mmWSHTTP, s.mmNetPolicy(), gate)
	if err != nil {
		return nil, "", "", err
	}
	if s.o.MMWSPing > 0 {
		c.pingInt = s.o.MMWSPing
	}
	return c, th, botID, nil
}

// ClearShadowedChannelFields deletes console-stored fields on a primary alert
// channel that are currently shadowed by Helm deployment values (or bound to a
// mismatched Mattermost apiUrl), preventing stale console values from
// resurfacing when Helm values are later removed.
func (s *Service) ClearShadowedChannelFields(ctx context.Context, cluster, channelID string) error {
	cluster, err := normCluster(cluster)
	if err != nil {
		return err
	}
	channelID = strings.TrimSpace(channelID)
	if channelID != ChannelTelegram && channelID != ChannelMattermost {
		return invalidf("only primary channels (%s, %s) can have shadowed fields", ChannelTelegram, ChannelMattermost)
	}
	err = s.mutateChannels(ctx, cluster, func(cur []ChannelRecord) ([]ChannelRecord, error) {
		changed := false
		out := make([]ChannelRecord, 0, len(cur))
		for _, rec := range cur {
			if rec.ID != channelID {
				out = append(out, rec)
				continue
			}
			switch rec.Type {
			case ChannelTelegram:
				if s.tokenFromFile(cluster) && rec.Token != nil {
					rec.Token = nil
					changed = true
				}
				if fc, ok := s.tgFileCluster(cluster); ok {
					if fc.name != "" && rec.Name != "" && rec.Name != "Telegram" {
						rec.Name = ""
						changed = true
					}
					if fc.receiveSet && rec.SendOnly != !fc.receive {
						rec.SendOnly = false
						changed = true
					}
					if fc.hasChatID && rec.Link != nil && rec.Link.ChatID != 0 {
						rec.Link = nil
						changed = true
					}
				}
				if rec.Enabled && (s.tokenFromFile(cluster) || s.tgLinkFromFile(cluster)) && isEmptyPrimaryTGStub(rec) {
					changed = true
					continue
				}
			case ChannelMattermost:
				if s.mmTokenFromFile(cluster) && rec.MMToken != nil {
					rec.MMToken = nil
					changed = true
				}
				if fc, _, ok := s.mmFileCluster(cluster); ok {
					if fc.name != "" && rec.Name != "" && rec.Name != "Mattermost-compatible" {
						rec.Name = ""
						changed = true
					}
					if fc.hasConfig && rec.MM != nil {
						if rec.MM.APIURL != "" {
							rec.MM.APIURL = ""
							changed = true
						}
						if rec.MM.WSURL != "" {
							rec.MM.WSURL = ""
							changed = true
						}
						if fc.channelID != "" && rec.MM.ChannelID != "" {
							rec.MM.ChannelID = ""
							rec.MM.ChannelName = ""
							rec.MM.ChannelBoundURL = ""
							rec.MM.LinkedAt = time.Time{}
							rec.MM.LinkedBy = ""
							changed = true
						} else if fc.channelID == "" && rec.MM.ChannelID != "" && !mmChannelBoundOK(*rec.MM, fc.apiURL) {
							rec.MM.ChannelID = ""
							rec.MM.ChannelName = ""
							rec.MM.ChannelBoundURL = ""
							rec.MM.LinkedAt = time.Time{}
							rec.MM.LinkedBy = ""
							changed = true
						}
						if rec.MM.APIURL == "" && rec.MM.WSURL == "" && rec.MM.ChannelID == "" {
							rec.MM = nil
						}
					}
				}
				if rec.Enabled && (s.mmTokenFromFile(cluster) || s.mmConfigFromFile(cluster)) && isEmptyPrimaryMMStub(rec) {
					changed = true
					continue
				}
			}
			out = append(out, rec)
		}
		if !changed {
			return nil, errKeep
		}
		return out, nil
	})
	if err != nil {
		return err
	}
	s.Kick()
	return nil
}
