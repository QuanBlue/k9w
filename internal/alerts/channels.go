package alerts

import (
	"context"
	"crypto/subtle"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// Multi-channel per-cluster alert configuration:
// A cluster stores an ordered list of channels (Telegram and/or
// Mattermost-compatible) under cluster.<id>.channels. Existing single-channel
// data (cluster.<id>.token, .link, .mm, .mmtoken) is auto-loaded and migrated
// seamlessly on read/write.

const maxChannelsPerCluster = 16

var channelIDRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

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

	// Mattermost-compatible fields:
	MM          *mmConfig    `json:"mm,omitempty"`
	MMToken     *tokenRecord `json:"mmToken,omitempty"`
	CodeHash    string       `json:"codeHash,omitempty"`
	CodeExpires time.Time    `json:"codeExpires,omitzero"`
	Tries       int          `json:"tries,omitempty"`
}

// ChannelInput is one channel row submitted via PUT /api/admin/clusters/{id}/alerts/channels.
// Token is write-only: empty keeps the stored or deployment-file token on existing channels.
type ChannelInput struct {
	ID         string `json:"id,omitempty"`
	Name       string `json:"name,omitempty"`
	Type       string `json:"type"`
	Enabled    bool   `json:"enabled"`
	Token      string `json:"token,omitempty"`
	ClearToken bool   `json:"clearToken,omitempty"`
	APIURL     string `json:"apiUrl,omitempty"`
	WSURL      string `json:"wsUrl,omitempty"`
	ChannelID  string `json:"channelId,omitempty"`
}

// ChannelsInput is the request body for PUT /api/admin/clusters/{id}/alerts/channels.
type ChannelsInput struct {
	Channels []ChannelInput `json:"channels"`
}

// ChannelView is the public/admin representation of one cluster alert channel.
// It never contains plaintext tokens or link codes.
type ChannelView struct {
	ID       string `json:"id"`
	Name     string `json:"name,omitempty"`
	Type     string `json:"type"`
	Enabled  bool   `json:"enabled"`
	Source   string `json:"source,omitempty"`
	Storable bool   `json:"storable"`

	// Telegram fields:
	TokenSet     bool   `json:"tokenSet,omitempty"`
	TokenProblem string `json:"tokenProblem,omitempty"`
	TokenSource  string `json:"tokenSource,omitempty"`
	Linked       bool   `json:"linked,omitempty"`
	LinkSource   string `json:"linkSource,omitempty"`
	ChatTitle    string `json:"chatTitle,omitempty"`
	LinkedAt     string `json:"linkedAt,omitempty"`
	CodeExpires  string `json:"codeExpires,omitempty"`
	BotName      string `json:"botName,omitempty"`
	LastPoll     string `json:"lastPoll,omitempty"`
	LastError    string `json:"lastError,omitempty"`
	LastErrorAt  string `json:"lastErrorAt,omitempty"`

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
}

// ChannelSummary is the compact per-channel state included in Summary (GET /api/admin/alerts).
type ChannelSummary struct {
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	Type      string `json:"type"`
	Enabled   bool   `json:"enabled"`
	Ready     bool   `json:"ready"`
	BotName   string `json:"botName,omitempty"`
	State     string `json:"state,omitempty"`
	LastError string `json:"lastError,omitempty"`
}

// resolvedChannel is the in-memory view of a ChannelRecord with file overrides applied
// and tokens opened for runtime use (never serialized).
type resolvedChannel struct {
	rec           ChannelRecord
	tok           string
	tokSrc        string
	tokErr        error
	storable      bool
	link          Link
	linkSrc       string
	mmCfg         mmConfig
	mmCfgSrc      string
	mmChanSrc     string
	mmCfgErr      string
	fileManagedTG bool
	fileManagedMM bool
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
	return c.rec.Enabled && deliveryAllowsChannel(st.Delivery, c.rec.Type)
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
	return "Telegram"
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
	var records []ChannelRecord
	if cs.Initialized {
		records = make([]ChannelRecord, 0, len(cs.Channels))
		for _, c := range cs.Channels {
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
		_, tgFileLinkOK := s.tgFileCluster(cluster)
		hasTG := tgFileTokOK || tgFileLinkOK || len(tgTokRec.Sealed) > 0 || tgLink.ChatID != 0 || tgLink.CodeHash != "" ||
			st.Delivery == ChannelTelegram || st.Delivery == ChannelBoth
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
			if tgLink.ChatID != 0 || tgLink.Title != "" || tgLink.CodeHash != "" || !tgLink.LinkedAt.IsZero() {
				cp := tgLink
				rec.Link = &cp
			}
			records = append(records, rec)
		}

		mmTokRec, err := decode[tokenRecord](data, clusterKey(cluster, keyMMToken))
		if err != nil {
			return nil, false, err
		}
		mmCfg, err := decode[mmConfig](data, clusterKey(cluster, keyMM))
		if err != nil {
			return nil, false, err
		}
		mmFileTokOK := s.mmTokenFromFile(cluster)
		_, _, mmFileCfgOK := s.mmFileCluster(cluster)
		hasMM := mmFileTokOK || mmFileCfgOK || len(mmTokRec.Sealed) > 0 ||
			mmCfg.APIURL != "" || mmCfg.ChannelID != "" || !mmCfg.LinkedAt.IsZero() ||
			st.Delivery == ChannelMattermost || st.Delivery == ChannelBoth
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
			records = append(records, rec)
		}
	}

	// Ensure deployment-file channels are represented even if not yet persisted in channelStore.
	hasTGFile := s.tokenFromFile(cluster) || s.tgLinkFromFile(cluster)
	if hasTGFile && !slices.ContainsFunc(records, func(c ChannelRecord) bool { return c.ID == ChannelTelegram }) {
		records = slices.Insert(records, 0, ChannelRecord{
			ID:      ChannelTelegram,
			Name:    "Telegram",
			Type:    ChannelTelegram,
			Enabled: true,
		})
	}
	hasMMFile := s.mmTokenFromFile(cluster) || s.mmConfigFromFile(cluster)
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
	out := resolvedChannel{rec: rec}
	switch rec.Type {
	case ChannelTelegram:
		isPrimary := rec.ID == ChannelTelegram
		if isPrimary {
			if tok, ok, err := s.readFileToken(cluster); ok {
				out.tok, out.tokSrc, out.tokErr = tok, SourceFile, err
				out.fileManagedTG = true
			} else {
				out.tok, out.tokSrc, out.tokErr = s.openChannelTGToken(cluster, rec.ID, rec.Token)
			}
		} else {
			out.tok, out.tokSrc, out.tokErr = s.openChannelTGToken(cluster, rec.ID, rec.Token)
		}
		out.storable = out.tokSrc != SourceFile && len(s.o.TokenKey) > 0

		var storedLink Link
		if rec.Link != nil {
			storedLink = *rec.Link
		}
		if isPrimary {
			if fc, ok := s.tgFileCluster(cluster); ok {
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
		if storedLink.ChatID != 0 {
			out.linkSrc = SourceWeb
		}
		out.link = storedLink

	case ChannelMattermost:
		isPrimary := rec.ID == ChannelMattermost
		if isPrimary && s.mmTokenFromFile(cluster) {
			out.fileManagedMM = true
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
						out.mmCfg = cfg
						out.mmChanSrc = SourceFile
					} else {
						if storedCfg.ChannelID != "" {
							cfg.ChannelID = storedCfg.ChannelID
							cfg.ChannelName = storedCfg.ChannelName
							cfg.LinkedAt = storedCfg.LinkedAt
							cfg.LinkedBy = storedCfg.LinkedBy
							cfg.Gen = gen + storedCfg.Gen
							out.mmChanSrc = SourceWeb
						}
						out.mmCfg = cfg
					}
				}
				out.storable = out.tokSrc != SourceFile && out.mmCfgSrc != SourceFile && len(s.o.TokenKey) > 0
				return out
			}
		}
		out.mmCfg = storedCfg
		if storedCfg.APIURL != "" || storedCfg.ChannelID != "" {
			out.mmCfgSrc = SourceWeb
		}
		if storedCfg.ChannelID != "" {
			out.mmChanSrc = SourceWeb
		}
		out.storable = out.tokSrc != SourceFile && out.mmCfgSrc != SourceFile && len(s.o.TokenKey) > 0
	}
	return out
}

func (s *Service) channelsFromData(data map[string][]byte, cluster string) ([]resolvedChannel, error) {
	records, _, err := s.loadChannelRecords(data, cluster)
	if err != nil {
		return nil, err
	}
	out := make([]resolvedChannel, 0, len(records))
	for _, r := range records {
		out = append(out, s.resolveChannel(data, cluster, r))
	}
	return out, nil
}

// mutateChannels initializes cluster.<id>.channels from legacy keys if needed
// and applies fn to the stored ChannelRecord slice atomically.
func (s *Service) mutateChannels(ctx context.Context, cluster string, fn func([]ChannelRecord) ([]ChannelRecord, error)) error {
	return mutate(ctx, s.o.Backend, clusterKey(cluster, keyChannels), func(cs *channelStore) error {
		var cur []ChannelRecord
		if cs.Initialized {
			cur = make([]ChannelRecord, 0, len(cs.Channels))
			for _, c := range cs.Channels {
				cur = append(cur, cloneChannelRecord(c))
			}
		} else {
			snap, err := s.loadSnap(ctx)
			if err != nil {
				return err
			}
			cur, _, err = s.loadChannelRecords(snap.Data, cluster)
			if err != nil {
				return err
			}
		}
		next, err := fn(cur)
		if err != nil {
			return err
		}
		cs.Initialized = true
		cs.Channels = next
		return nil
	})
}

func (s *Service) channelViewFromResolved(data map[string][]byte, cluster string, clusterEnabled bool, ch resolvedChannel) ChannelView {
	cv := ChannelView{
		ID:       ch.rec.ID,
		Name:     ch.rec.Name,
		Type:     ch.rec.Type,
		Enabled:  ch.rec.Enabled,
		Storable: ch.storable,
	}
	switch ch.rec.Type {
	case ChannelTelegram:
		cv.LinkSource = ch.linkSrc
		cv.Source = ch.tokSrc
		if ch.tokErr != nil {
			cv.TokenProblem, cv.TokenSource = ch.tokErr.Error(), ch.tokSrc
		} else if _, cerr := newClient(s.o.APIBase, ch.tok, s.o.HTTPClient); cerr != nil {
			cv.TokenProblem, cv.TokenSource = cerr.Error(), ch.tokSrc
		} else {
			cv.TokenSet, cv.TokenSource = true, ch.tokSrc
			if bs, berr := decode[botState](data, botKey(tokenHash(ch.tok))); berr == nil {
				cv.BotName = bs.BotName
				if !bs.LastPoll.IsZero() {
					cv.LastPoll = bs.LastPoll.UTC().Format(time.RFC3339)
				}
				cv.LastError = bs.LastError
				if !bs.LastErrAt.IsZero() {
					cv.LastErrorAt = bs.LastErrAt.UTC().Format(time.RFC3339)
				}
			}
		}
		if ch.link.ChatID != 0 {
			cv.Linked = true
			cv.ChatTitle = ch.link.Title
			if !ch.link.LinkedAt.IsZero() {
				cv.LinkedAt = ch.link.LinkedAt.UTC().Format(time.RFC3339)
			}
		}
		if ch.link.CodeHash != "" && s.now().Before(ch.link.CodeExpires) {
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
		in     ChannelInput
		apiURL string
		wsURL  string
		chanID string
		tok    string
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
			prep = append(prep, prepared{in: c, tok: tok})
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

	now := s.now().UTC()
	actor := clipRunes(by, 64)

	err = s.mutateChannels(ctx, cluster, func(cur []ChannelRecord) ([]ChannelRecord, error) {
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
			if existed && prev.Type != p.in.Type {
				// Type changed on an existing id: clear previous type-specific data.
				prev = ChannelRecord{ID: id, Type: p.in.Type}
			}

			rec := ChannelRecord{
				ID:      id,
				Name:    clipRunes(strings.TrimSpace(p.in.Name), 64),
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
				if prev.Link != nil {
					cp := *prev.Link
					rec.Link = &cp
				}

			case ChannelMattermost:
				fileCfg := id == ChannelMattermost && s.mmConfigFromFile(cluster)
				fileChan := id == ChannelMattermost && s.mmChannelFromFile(cluster)
				fileTok := id == ChannelMattermost && s.mmTokenFromFile(cluster)
				if fileTok && (p.tok != "" || p.in.ClearToken) {
					return nil, ErrTokenFromFile
				}

				if p.in.ClearToken {
					rec.MMToken = nil
				} else if p.tok != "" {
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
					}
					rec.MM = &mmCfg
				} else {
					mmCfg := mmConfig{
						APIURL:    p.apiURL,
						WSURL:     p.wsURL,
						ChannelID: p.chanID,
						At:        now,
						By:        actor,
						Gen:       prevMM.Gen + 1,
					}
					if p.chanID != "" && p.chanID == prevMM.ChannelID {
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

		return next, nil
	})
	if err != nil {
		return err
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

func mapsCloneKeys(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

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
	var unlinkedTG bool
	var unlinkedMM bool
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
			unlinkedTG = true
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
				unlinkedMM = true
			}
		}
		cur[idx] = ch
		return cur, nil
	})
	if err != nil {
		return err
	}
	if unlinkedTG {
		s.forget(ctx, cluster)
	}
	if unlinkedMM {
		s.forgetMM(ctx, cluster)
	}
	s.Kick()
	return nil
}

// claimTGLinkCode attempts to claim code against any Telegram channel on cluster.
func (s *Service) claimTGLinkCode(ctx context.Context, cluster, code string, chat tgChat, by string, countWrong bool) (matchedChID string, prevChatID int64, ok bool, err error) {
	cluster, err = normCluster(cluster)
	if err != nil {
		return "", 0, false, err
	}
	now := s.now()
	h := hashCode(code)
	err = s.mutateChannels(ctx, cluster, func(cur []ChannelRecord) ([]ChannelRecord, error) {
		ok = false
		matchedChID = ""
		prevChatID = 0
		changed := false
		for i := range cur {
			ch := &cur[i]
			if ch.Type != ChannelTelegram || ch.Link == nil {
				continue
			}
			if ch.ID == ChannelTelegram && s.tgLinkFromFile(cluster) {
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
				matchedChID = ch.ID
				ok = true
				changed = true
				break
			}
			if countWrong {
				ch.Link.Tries++
				if ch.Link.Tries >= maxCodeTries {
					ch.Link.CodeHash = ""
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
		return "", 0, false, err
	}
	if ok && matchedChID == ChannelTelegram {
		// Keep legacy keyLink in sync when present so legacy readers see the update.
		_ = mutate(ctx, s.o.Backend, clusterKey(cluster, keyLink), func(l *Link) error {
			if l.ChatID == 0 && l.CodeHash == "" {
				return errKeep
			}
			*l = Link{ChatID: chat.ID, Title: clipRunes(chat.Title, 128), LinkedAt: now.UTC(), LinkedBy: by}
			return nil
		})
	}
	return matchedChID, prevChatID, ok, nil
}

// claimMMLinkCode attempts to claim code against any Mattermost-compatible channel on cluster.
func (s *Service) claimMMLinkCode(ctx context.Context, cluster, code, mmChannelID, chanName, by string, countWrong bool) (matchedChID, prevChanID string, ok bool, err error) {
	cluster, err = normCluster(cluster)
	if err != nil {
		return "", "", false, err
	}
	norm := strings.ReplaceAll(strings.TrimSpace(code), "-", "")
	now := s.now()
	h := hashCode(norm)
	err = s.mutateChannels(ctx, cluster, func(cur []ChannelRecord) ([]ChannelRecord, error) {
		ok = false
		matchedChID = ""
		prevChanID = ""
		changed := false
		for i := range cur {
			ch := &cur[i]
			if ch.Type != ChannelMattermost {
				continue
			}
			if ch.ID == ChannelMattermost && s.mmChannelFromFile(cluster) {
				continue
			}
			// Check per-channel code first, and also legacy cluster keyLink code when ID == "mattermost".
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
				ch.MM.LinkedAt = now.UTC()
				ch.MM.LinkedBy = by
				ch.MM.At = now.UTC()
				ch.MM.By = by
				ch.CodeHash, ch.CodeExpires, ch.Tries = "", time.Time{}, 0
				matchedChID = ch.ID
				ok = true
				changed = true
				break
			}
			if countWrong {
				ch.Tries++
				if ch.Tries >= maxCodeTries {
					ch.CodeHash = ""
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
		return "", "", false, err
	}
	if ok {
		return matchedChID, prevChanID, true, nil
	}
	// Fallback: legacy LinkCode stored on cluster.<id>.link (if unmigrated).
	claimed, uerr := s.useMMCode(ctx, cluster, code, countWrong)
	if uerr != nil || !claimed {
		return "", "", false, uerr
	}
	err = s.mutateChannels(ctx, cluster, func(cur []ChannelRecord) ([]ChannelRecord, error) {
		idx := slices.IndexFunc(cur, func(c ChannelRecord) bool { return c.Type == ChannelMattermost })
		if idx < 0 {
			return nil, errKeep
		}
		if cur[idx].MM == nil {
			cur[idx].MM = &mmConfig{}
		}
		prevChanID = cur[idx].MM.ChannelID
		cur[idx].MM.ChannelID = mmChannelID
		cur[idx].MM.ChannelName = chanName
		cur[idx].MM.LinkedAt = now.UTC()
		cur[idx].MM.LinkedBy = by
		cur[idx].MM.At = now.UTC()
		cur[idx].MM.By = by
		matchedChID = cur[idx].ID
		return cur, nil
	})
	if err != nil {
		return "", "", false, err
	}
	return matchedChID, prevChanID, matchedChID != "", nil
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
		if fc, _, ok := s.mmFileCluster(cluster); ok {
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
