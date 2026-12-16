package alerts

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/netguard"
	"github.com/QuanBlue/k9w/internal/store"
)

// Per-cluster Mattermost-compatible configuration, sealed tokens, shared
// per-token-hash rate limiters and status views (ADR 0026).

const mmTokenVersion = 1

var errNoMMToken = errors.New("no Mattermost-compatible bot token configured")

// mmTokenAAD binds a sealed Mattermost-compatible bot token to its cluster ID,
// separate from Telegram's AAD.
func mmTokenAAD(cluster string) []byte {
	return []byte("k9w-alerts-mm-token:" + cluster)
}

// mmConfig stores one cluster's Mattermost-compatible channel target (never the token).
type mmConfig struct {
	APIURL      string    `json:"apiUrl,omitempty"`
	WSURL       string    `json:"wsUrl,omitempty"`
	ChannelID   string    `json:"channelId,omitempty"`
	ChannelName string    `json:"channelName,omitempty"`
	// ChannelBoundURL is the normalized APIURL that ChannelID was linked against,
	// preventing split-source cross-wiring when Helm changes apiUrl.
	ChannelBoundURL string    `json:"channelBoundUrl,omitempty"`
	LinkedAt        time.Time `json:"linkedAt,omitzero"`
	LinkedBy        string    `json:"linkedBy,omitempty"`
	At              time.Time `json:"at,omitzero"`
	By              string    `json:"by,omitempty"`
	// Gen increments on every save so re-saving after a 401 restarts the WS loop.
	Gen int64 `json:"gen,omitempty"`
}

func normMMURL(raw string) string {
	return strings.ToLower(strings.TrimRight(strings.TrimSpace(raw), "/"))
}

// mmChannelBoundOK reports whether stored.ChannelID is bound to effectiveAPIURL.
func mmChannelBoundOK(stored mmConfig, effectiveAPIURL string) bool {
	if stored.ChannelID == "" {
		return false
	}
	eff := normMMURL(effectiveAPIURL)
	if eff == "" {
		return false
	}
	bound := normMMURL(stored.ChannelBoundURL)
	if bound == "" {
		bound = normMMURL(stored.APIURL)
	}
	if bound == "" {
		// Legacy console channel linked against a file API URL before binding existed.
		return true
	}
	return bound == eff
}

// mmBotState is the shared WebSocket and suspension state of one Mattermost-compatible
// bot token (keyed by "mmbot.<hash>").
type mmBotState struct {
	Replica        string               `json:"replica,omitempty"`
	BotID          string               `json:"botId,omitempty"`
	BotName        string               `json:"botName,omitempty"`
	State          string               `json:"state,omitempty"`
	LastConnect    time.Time            `json:"lastConnect,omitzero"`
	LastError      string               `json:"lastError,omitempty"`
	LastErrAt      time.Time            `json:"lastErrorAt,omitzero"`
	SuspendedUntil time.Time            `json:"suspendedUntil,omitzero"`
	NotLinked      map[string]time.Time `json:"notLinked,omitempty"`
}

// MMConfigInput is the admin request to configure or test a cluster's
// Mattermost-compatible channel. Token is never returned or logged.
type MMConfigInput struct {
	APIURL    string `json:"apiUrl"`
	WSURL     string `json:"wsUrl,omitempty"`
	ChannelID string `json:"channelId,omitempty"`
	Token     string `json:"token,omitempty"`
}

// MMTestResult is the outcome of testing Mattermost-compatible connectivity
// (GET /api/v4/users/me and GET /api/v4/channels/{id}); posts nothing.
type MMTestResult struct {
	OK          bool          `json:"ok"`
	BotName     string        `json:"botName,omitempty"`
	ChannelName string        `json:"channelName,omitempty"`
	Took        time.Duration `json:"-"`
	Error       string        `json:"error,omitempty"`
}

// MMView is the Mattermost-compatible status shown in GET /api/admin/clusters/{id}/alerts.
// It never carries the bot token.
type MMView struct {
	Configured     bool   `json:"configured"`
	Source         string `json:"source,omitempty"`
	ConfigSource   string `json:"configSource,omitempty"`
	ChannelSource  string `json:"channelSource,omitempty"`
	Storable       bool   `json:"storable"`
	APIURL         string `json:"apiUrl,omitempty"`
	WSURL          string `json:"wsUrl,omitempty"`
	ChannelID      string `json:"channelId,omitempty"`
	ChannelName    string `json:"channelName,omitempty"`
	LinkedAt       string `json:"linkedAt,omitempty"`
	BotName        string `json:"botName,omitempty"`
	State          string `json:"state"`
	LastConnect    string `json:"lastConnect,omitempty"`
	LastError      string `json:"lastError,omitempty"`
	LastErrorAt    string `json:"lastErrorAt,omitempty"`
	SuspendedUntil string `json:"suspendedUntil,omitempty"`
}

// mmDirectLimiter bounds direct messages per Mattermost user ID.
type mmDirectLimiter struct {
	mu    sync.Mutex
	start time.Time
	n     map[string]int
}

func (l *mmDirectLimiter) allow(userID string, now time.Time) (ok, first bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.n == nil || now.Sub(l.start) >= time.Minute {
		l.start, l.n = now, map[string]int{}
	}
	l.n[userID]++
	if l.n[userID] <= directPerMinute {
		return true, false
	}
	return false, l.n[userID] == directPerMinute+1
}

func (s *Service) mmEditInterval() time.Duration {
	if s.o.MMEditInterval > 0 {
		return s.o.MMEditInterval
	}
	return defaultMMEditInterval
}

func (s *Service) mmGateFor(tokHash string) *mmTokenGate {
	s.mmGateMu.Lock()
	defer s.mmGateMu.Unlock()
	if s.mmGates == nil {
		s.mmGates = map[string]*mmTokenGate{}
	}
	g := s.mmGates[tokHash]
	if g == nil {
		th := tokHash
		g = newMMTokenGate(mmGateLimits{
			ReqsPerMin:  s.o.MMReqsPerMin,
			Burst:       s.o.MMBurst,
			PostsPerMin: s.o.MMPostsPerMin,
			SuspendFor:  s.o.MMSuspendFor,
			Now:         s.now,
			OnSuspend: func(until time.Time) {
				s.recordMMSuspension(th, until)
			},
		})
		s.mmGates[tokHash] = g
	}
	return g
}

func (s *Service) recordMMSuspension(tokHash string, until time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
	defer cancel()
	_ = mutate(ctx, s.o.Backend, mmBotKey(tokHash), func(bs *mmBotState) error {
		bs.Replica = s.o.Replica
		bs.State = MMStateSuspended
		if until.After(bs.SuspendedUntil) {
			bs.SuspendedUntil = until.UTC()
		}
		bs.LastError = "mattermost: bot suspended until " + bs.SuspendedUntil.UTC().Format(time.RFC3339)
		bs.LastErrAt = s.now().UTC()
		return nil
	})
}

func (s *Service) mmDirToken(cluster string) (string, bool) {
	if s.o.MMTokensDir == "" {
		return "", false
	}
	if cluster != clusters.DefaultID && clusters.ValidID(cluster) != nil {
		return "", false
	}
	tok, err := readTokenPath(filepath.Join(s.o.MMTokensDir, cluster))
	if err != nil {
		return "", false
	}
	return tok, true
}

func (s *Service) mmTokenFromFile(cluster string) bool {
	if s.o.MMTokensDir == "" {
		return false
	}
	if cluster != clusters.DefaultID && clusters.ValidID(cluster) != nil {
		return false
	}
	info, err := os.Stat(filepath.Join(s.o.MMTokensDir, cluster))
	return err == nil && !info.IsDir()
}

func (s *Service) mmTokenFromData(data map[string][]byte, cluster string) (tok, source string, err error) {
	if s.channelsInitialized(data, cluster) {
		chs, cerr := s.channelsFromData(data, cluster)
		if cerr != nil {
			return "", "", cerr
		}
		for _, ch := range chs {
			if ch.rec.Type == ChannelMattermost {
				return ch.tok, ch.tokSrc, ch.tokErr
			}
		}
		return "", "", errNoMMToken
	}
	if s.mmTokenFromFile(cluster) {
		tok, ok := s.mmDirToken(cluster)
		if !ok {
			return "", SourceFile, errNoMMToken
		}
		return tok, SourceFile, nil
	}
	if len(s.o.TokenKey) == 0 {
		return "", "", errNoMMToken
	}
	rec, err := decode[tokenRecord](data, clusterKey(cluster, keyMMToken))
	if err != nil {
		return "", "", errors.New("the stored Mattermost-compatible bot token cannot be read")
	}
	if len(rec.Sealed) == 0 {
		return "", "", errNoMMToken
	}
	b, err := store.Open(s.o.TokenKey, mmTokenAAD(cluster), rec.Sealed)
	if err != nil {
		return "", SourceWeb, errors.New("the stored Mattermost-compatible bot token cannot be read: set it again")
	}
	return string(b), SourceWeb, nil
}

func (s *Service) mmConfigFromData(data map[string][]byte, cluster string) (cfg mmConfig, tok, src string, err error) {
	cfg, _, _, _, err = s.mmEffectiveConfig(data, cluster)
	if err != nil {
		return mmConfig{}, "", "", err
	}
	tok, src, err = s.mmTokenFromData(data, cluster)
	return cfg, tok, src, err
}

// mmReadyFromData reports whether cluster has a usable Mattermost-compatible bot
// (API URL + token; ChannelID is optional for direct-message-only mode).
func (s *Service) mmReadyFromData(data map[string][]byte, cluster string) bool {
	if chs, err := s.channelsFromData(data, cluster); err == nil {
		for _, ch := range chs {
			if ch.mmBotReady() {
				return true
			}
		}
		return false
	}
	cfg, tok, _, err := s.mmConfigFromData(data, cluster)
	return err == nil && cfg.APIURL != "" && tok != ""
}

func (s *Service) hasMMConfiguredData(data map[string][]byte) bool {
	for _, c := range s.clusters() {
		if s.mmReadyFromData(data, c.ID) {
			return true
		}
	}
	return false
}

func (s *Service) hasTGConfiguredData(data map[string][]byte) bool {
	for _, c := range s.clusters() {
		if chs, err := s.channelsFromData(data, c.ID); err == nil {
			for _, ch := range chs {
				if ch.rec.Type == ChannelTelegram && ch.tokErr == nil && ch.tok != "" {
					return true
				}
			}
		} else if tok, _, err := s.tokenFromData(data, c.ID); err == nil && tok != "" {
			return true
		}
	}
	return false
}

func (s *Service) mmNetPolicy() *netguard.Policy {
	if s.o.Net != nil {
		return s.o.Net
	}
	return defaultMMNetPolicy()
}

func (s *Service) checkMMURLs(ctx context.Context, apiURL, wsURL string) error {
	pol := s.mmNetPolicy()
	if err := pol.CheckServer(ctx, apiURL); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if wsURL != "" {
		if err := pol.CheckServer(ctx, wsURL); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalid, err)
		}
	}
	return nil
}

func (s *Service) mmClientFromData(data map[string][]byte, cluster string) (c *mmClient, cfg mmConfig, tokHash, botID string, err error) {
	cfg, tok, _, err := s.mmConfigFromData(data, cluster)
	if err != nil {
		return nil, cfg, "", "", err
	}
	if cfg.APIURL == "" {
		return nil, cfg, "", "", ErrNotLinked
	}
	th := tokenHash(tok)
	gate := s.mmGateFor(th)
	if bs, berr := decode[mmBotState](data, mmBotKey(th)); berr == nil {
		gate.seedSuspension(bs.SuspendedUntil)
		botID = bs.BotID
	}
	c, err = newMMClientWithPolicy(cfg.APIURL, cfg.WSURL, tok, s.mmHTTP, s.mmWSHTTP, s.mmNetPolicy(), gate)
	if err != nil {
		return nil, cfg, "", "", err
	}
	if s.o.MMWSPing > 0 {
		c.pingInt = s.o.MMWSPing
	}
	return c, cfg, th, botID, nil
}

func (s *Service) mmMessengerCtx(ctx context.Context, cluster string) (*mmMessenger, mmConfig, error) {
	snap, err := s.loadSnap(ctx)
	if err != nil {
		return nil, mmConfig{}, err
	}
	c, cfg, _, botID, err := s.mmClientFromData(snap.Data, cluster)
	if err != nil {
		return nil, cfg, err
	}
	return &mmMessenger{c: c, botUserID: botID, editInterval: s.mmEditInterval()}, cfg, nil
}

// SetMattermost validates and stores cluster's Mattermost-compatible config and
// optional bot token (empty token keeps the stored or file token).
func (s *Service) SetMattermost(ctx context.Context, cluster string, in MMConfigInput, by string) error {
	cluster, err := normCluster(cluster)
	if err != nil {
		return err
	}
	if s.mmConfigFromFile(cluster) {
		return ErrConfigFromFile
	}
	apiURL, err := validateMMAPIURL(in.APIURL)
	if err != nil {
		return err
	}
	wsURL, err := validateMMWSURL(in.WSURL)
	if err != nil {
		return err
	}
	if err := s.checkMMURLs(ctx, apiURL, wsURL); err != nil {
		return err
	}
	chanID, err := validateMMChannelID(in.ChannelID)
	if err != nil {
		return err
	}
	tokIn := strings.TrimSpace(in.Token)
	fromFile := s.mmTokenFromFile(cluster)
	if fromFile && tokIn != "" {
		return ErrTokenFromFile
	}
	if tokIn != "" {
		if len(s.o.TokenKey) == 0 {
			return ErrNoTokenKey
		}
		if tokIn, err = validateMMToken(tokIn); err != nil {
			return err
		}
	}
	var errNoTok error
	if _, err := s.mutateLegacyOrChannels(ctx, cluster,
		func(data map[string][]byte, cur []ChannelRecord) ([]ChannelRecord, error) {
			idx := -1
			for i := range cur {
				if cur[i].ID == ChannelMattermost && cur[i].Type == ChannelMattermost {
					idx = i
					break
				}
				if idx < 0 && cur[i].Type == ChannelMattermost {
					idx = i
				}
			}
			chID := ChannelMattermost
			var prevCfg mmConfig
			hasTok := tokIn != "" || (idx >= 0 && cur[idx].ID == ChannelMattermost && fromFile)
			if idx >= 0 {
				chID = cur[idx].ID
				if cur[idx].MM != nil {
					prevCfg = *cur[idx].MM
				}
				if !hasTok && cur[idx].MMToken != nil && len(cur[idx].MMToken.Sealed) > 0 {
					if _, _, terr := s.openChannelMMToken(cluster, cur[idx].ID, cur[idx].MMToken); terr == nil {
						hasTok = true
					}
				}
			}
			if !hasTok {
				errNoTok = invalidf("bot token is required")
				return nil, errNoTok
			}
			nextCfg := mmConfig{
				APIURL:          apiURL,
				WSURL:           wsURL,
				ChannelID:       chanID,
				ChannelBoundURL: normMMURL(apiURL),
				At:              s.now().UTC(),
				By:              clipRunes(by, 64),
				Gen:             prevCfg.Gen + 1,
			}
			if chanID == "" {
				nextCfg.ChannelBoundURL = ""
			}
			if chanID != "" && chanID == prevCfg.ChannelID {
				nextCfg.ChannelName = prevCfg.ChannelName
				nextCfg.LinkedAt = prevCfg.LinkedAt
				nextCfg.LinkedBy = prevCfg.LinkedBy
			}
			var chTok *tokenRecord
			if tokIn != "" {
				sealedCh, serr := store.Seal(s.o.TokenKey, mmTokenAADForChannel(cluster, chID), []byte(tokIn))
				if serr != nil {
					return nil, errors.New("alerts: cannot seal the Mattermost-compatible bot token")
				}
				chTok = &tokenRecord{V: mmTokenVersion, Sealed: sealedCh, At: s.now().UTC(), By: clipRunes(by, 64)}
			}
			if idx >= 0 {
				cur[idx].MM = &nextCfg
				if chTok != nil {
					cur[idx].MMToken = chTok
				}
				return cur, nil
			}
			return append(cur, ChannelRecord{ID: ChannelMattermost, Name: "Mattermost-compatible", Type: ChannelMattermost, Enabled: true, MM: &nextCfg, MMToken: chTok}), nil
		},
		func(data map[string][]byte) error {
			if tokIn != "" {
				sealed, serr := store.Seal(s.o.TokenKey, mmTokenAAD(cluster), []byte(tokIn))
				if serr != nil {
					return errors.New("alerts: cannot seal the Mattermost-compatible bot token")
				}
				rec := tokenRecord{V: mmTokenVersion, Sealed: sealed, At: s.now().UTC(), By: clipRunes(by, 64)}
				if serr := setStoredJSON(data, clusterKey(cluster, keyMMToken), rec); serr != nil {
					return serr
				}
			} else if _, _, terr := s.mmTokenFromData(data, cluster); terr != nil {
				errNoTok = invalidf("bot token is required")
				return errNoTok
			}
			cfg, derr := decode[mmConfig](data, clusterKey(cluster, keyMM))
			if derr != nil {
				return derr
			}
			next := mmConfig{
				APIURL:          apiURL,
				WSURL:           wsURL,
				ChannelID:       chanID,
				ChannelBoundURL: normMMURL(apiURL),
				At:              s.now().UTC(),
				By:              clipRunes(by, 64),
				Gen:             cfg.Gen + 1,
			}
			if chanID == "" {
				next.ChannelBoundURL = ""
			}
			if chanID != "" && chanID == cfg.ChannelID {
				next.ChannelName = cfg.ChannelName
				next.LinkedAt = cfg.LinkedAt
				next.LinkedBy = cfg.LinkedBy
			}
			return setStoredJSON(data, clusterKey(cluster, keyMM), next)
		},
	); err != nil {
		if errNoTok != nil {
			return errNoTok
		}
		return err
	}
	s.Kick()
	return nil
}

// forgetMM clears Mattermost-compatible channel alert/thread tracking for cluster.
func (s *Service) forgetMM(ctx context.Context, cluster string) {
	_ = mutate(ctx, s.o.Backend, clusterKey(cluster, keyRuntime), func(rt *runtime) error {
		if len(rt.MMThreads) == 0 && rt.MMActiveConv == "" && len(rt.MMAlerts) == 0 {
			return errKeep
		}
		rt.MMThreads, rt.MMAlerts = nil, nil
		rt.MMActiveConv, rt.MMActiveAt = "", time.Time{}
		return nil
	})
}

// UnlinkMattermost clears cluster's linked Mattermost-compatible alert channel
// while keeping API URL, WebSocket URL and bot token intact (direct-message-only mode).
func (s *Service) UnlinkMattermost(ctx context.Context, cluster string) error {
	cluster, err := normCluster(cluster)
	if err != nil {
		return err
	}
	if s.mmChannelFromFile(cluster) {
		return ErrConfigFromFile
	}
	var unlinkedID string
	var otherSameType, otherAny bool
	changed := false
	if _, err := s.mutateLegacyOrChannels(ctx, cluster,
		func(_ map[string][]byte, cur []ChannelRecord) ([]ChannelRecord, error) {
			for i := range cur {
				if cur[i].Type == ChannelMattermost && cur[i].MM != nil && cur[i].MM.ChannelID != "" {
					if cur[i].ID == ChannelMattermost && s.mmChannelFromFile(cluster) {
						continue
					}
					unlinkedID = cur[i].ID
					cur[i].MM.ChannelID = ""
					cur[i].MM.ChannelName = ""
					cur[i].MM.ChannelBoundURL = ""
					cur[i].MM.LinkedAt = time.Time{}
					cur[i].MM.LinkedBy = ""
					changed = true
					otherSameType, otherAny = s.linkedSiblingsInRecords(cluster, cur, ChannelMattermost, cur[i].ID)
					return cur, nil
				}
			}
			return nil, errKeep
		},
		func(data map[string][]byte) error {
			cfg, derr := decode[mmConfig](data, clusterKey(cluster, keyMM))
			if derr != nil {
				return derr
			}
			if cfg.ChannelID == "" && cfg.ChannelName == "" && cfg.LinkedAt.IsZero() && cfg.LinkedBy == "" {
				return errKeep
			}
			unlinkedID = ChannelMattermost
			cfg.ChannelID = ""
			cfg.ChannelName = ""
			cfg.ChannelBoundURL = ""
			cfg.LinkedAt = time.Time{}
			cfg.LinkedBy = ""
			changed = true
			if recs, _, lerr := s.loadChannelRecords(data, cluster); lerr == nil {
				otherSameType, otherAny = s.linkedSiblingsInRecords(cluster, recs, ChannelMattermost, ChannelMattermost)
			}
			return setStoredJSON(data, clusterKey(cluster, keyMM), cfg)
		},
	); err != nil {
		return err
	}
	if changed {
		s.forgetChannel(ctx, cluster, ChannelMattermost, unlinkedID, otherSameType, otherAny)
	} else {
		s.forgetMM(ctx, cluster)
	}
	s.Kick()
	return nil
}

// ClearMattermost removes cluster's Mattermost-compatible config and stored
// console token (leaving any Telegram config intact).
func (s *Service) ClearMattermost(ctx context.Context, cluster string) error {
	cluster, err := normCluster(cluster)
	if err != nil {
		return err
	}
	if s.mmConfigFromFile(cluster) {
		return ErrConfigFromFile
	}
	if _, err := s.mutateLegacyOrChannels(ctx, cluster,
		func(_ map[string][]byte, cur []ChannelRecord) ([]ChannelRecord, error) {
			changed := false
			kept := cur[:0]
			for _, c := range cur {
				if c.Type == ChannelMattermost || c.ID == ChannelMattermost {
					if c.ID == ChannelMattermost && s.mmTokenFromFile(cluster) {
						if c.MM != nil {
							c.MM = nil
							changed = true
						}
						kept = append(kept, c)
						continue
					}
					changed = true
					continue
				}
				kept = append(kept, c)
			}
			if !changed {
				return nil, errKeep
			}
			return kept, nil
		},
		func(data map[string][]byte) error {
			changed := false
			cfg, derr := decode[mmConfig](data, clusterKey(cluster, keyMM))
			if derr != nil {
				return derr
			}
			if cfg.APIURL != "" || cfg.WSURL != "" || cfg.ChannelID != "" {
				if serr := setStoredJSON(data, clusterKey(cluster, keyMM), mmConfig{}); serr != nil {
					return serr
				}
				changed = true
			}
			if !s.mmTokenFromFile(cluster) {
				r, terr := decode[tokenRecord](data, clusterKey(cluster, keyMMToken))
				if terr != nil {
					return terr
				}
				if len(r.Sealed) > 0 {
					if serr := setStoredJSON(data, clusterKey(cluster, keyMMToken), tokenRecord{}); serr != nil {
						return serr
					}
					changed = true
				}
			}
			if !changed {
				return errKeep
			}
			return nil
		},
	); err != nil {
		return err
	}
	s.forgetMM(ctx, cluster)
	s.Kick()
	return nil
}

// TestMattermost tests a saved or candidate Mattermost-compatible configuration
// with GET /api/v4/users/me and GET /api/v4/channels/{id} without posting.
func (s *Service) TestMattermost(ctx context.Context, cluster string, in MMConfigInput) (MMTestResult, error) {
	cluster, err := normCluster(cluster)
	if err != nil {
		return MMTestResult{}, err
	}
	apiIn := strings.TrimSpace(in.APIURL)
	wsIn := strings.TrimSpace(in.WSURL)
	chanIn := strings.TrimSpace(in.ChannelID)
	tokIn := strings.TrimSpace(in.Token)
	useSaved := apiIn == ""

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
	if useSaved || tokIn == "" {
		snap, lerr := s.loadSnap(ctx)
		if lerr != nil {
			return MMTestResult{}, lerr
		}
		saved, savedTok, _, _ := s.mmConfigFromData(snap.Data, cluster)
		if useSaved {
			if apiIn == "" {
				apiIn = saved.APIURL
			}
			if wsIn == "" {
				wsIn = saved.WSURL
			}
			if chanIn == "" {
				chanIn = saved.ChannelID
			}
		}
		if tokIn == "" {
			tokIn = savedTok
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

func (s *Service) mmViewFromData(data map[string][]byte, cluster string, enabled bool) MMView {
	cfg, cfgSrc, chanSrc, cfgErr, _ := s.mmEffectiveConfig(data, cluster)
	tok, src, terr := s.mmTokenFromData(data, cluster)
	v := MMView{
		Source:        src,
		ConfigSource:  cfgSrc,
		ChannelSource: chanSrc,
		Storable:      src != SourceFile && cfgSrc != SourceFile && len(s.o.TokenKey) > 0,
		APIURL:        cfg.APIURL,
		WSURL:         cfg.WSURL,
		ChannelID:     cfg.ChannelID,
		ChannelName:   cfg.ChannelName,
		State:         MMStateOff,
	}
	if !cfg.LinkedAt.IsZero() {
		v.LinkedAt = cfg.LinkedAt.UTC().Format(time.RFC3339)
	}
	if cfgErr != "" {
		v.State = MMStateError
		v.LastError = cfgErr
		return v
	}
	if cfg.APIURL != "" && terr == nil && tok != "" {
		v.Configured = true
	}
	if !v.Configured {
		if terr != nil && !errors.Is(terr, errNoMMToken) && (cfg.APIURL != "" || cfg.ChannelID != "" || src == SourceFile) {
			v.State = MMStateError
			v.LastError = terr.Error()
		}
		return v
	}
	th := tokenHash(tok)
	now := s.now().UTC()
	var suspUntil time.Time
	if bs, err := decode[mmBotState](data, mmBotKey(th)); err == nil {
		v.BotName = bs.BotName
		if !bs.LastConnect.IsZero() {
			v.LastConnect = bs.LastConnect.UTC().Format(time.RFC3339)
		}
		v.LastError = bs.LastError
		if !bs.LastErrAt.IsZero() {
			v.LastErrorAt = bs.LastErrAt.UTC().Format(time.RFC3339)
		}
		if now.Before(bs.SuspendedUntil) {
			suspUntil = bs.SuspendedUntil
		}
		if enabled && bs.State != "" {
			v.State = bs.State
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
		v.SuspendedUntil = suspUntil.UTC().Format(time.RFC3339)
		if enabled {
			v.State = MMStateSuspended
		}
	}
	if !enabled {
		v.State = MMStateOff
	} else if v.State == MMStateSuspended && suspUntil.IsZero() {
		// Previous suspension elapsed; wait for next connect/call.
		if v.LastConnect != "" && v.LastError == "" {
			v.State = MMStateOK
		} else {
			v.State = MMStateOff
		}
	}
	return v
}

// MMBotNames returns the sorted unique Mattermost-compatible bot usernames
// currently known from configured clusters' bot states.
func (s *Service) MMBotNames(ctx context.Context) []string {
	snap, err := s.loadSnap(ctx)
	if err != nil {
		return nil
	}
	seen := map[string]struct{}{}
	for _, c := range s.clusters() {
		chs, cerr := s.channelsFromData(snap.Data, c.ID)
		if cerr != nil {
			continue
		}
		for _, ch := range chs {
			if ch.rec.Type != ChannelMattermost || ch.tokErr != nil || ch.tok == "" {
				continue
			}
			if bs, berr := decode[mmBotState](snap.Data, mmBotKey(tokenHash(ch.tok))); berr == nil && bs.BotName != "" {
				seen[bs.BotName] = struct{}{}
			}
		}
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}
