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
	LinkedAt    time.Time `json:"linkedAt,omitzero"`
	LinkedBy    string    `json:"linkedBy,omitempty"`
	At          time.Time `json:"at,omitzero"`
	By          string    `json:"by,omitempty"`
	// Gen increments on every save so re-saving after a 401 restarts the WS loop.
	Gen int64 `json:"gen,omitempty"`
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
	var newTokRec *tokenRecord
	if tokIn != "" {
		if len(s.o.TokenKey) == 0 {
			return ErrNoTokenKey
		}
		if tokIn, err = validateMMToken(tokIn); err != nil {
			return err
		}
		sealed, serr := store.Seal(s.o.TokenKey, mmTokenAAD(cluster), []byte(tokIn))
		if serr != nil {
			return errors.New("alerts: cannot seal the Mattermost-compatible bot token")
		}
		rec := tokenRecord{V: mmTokenVersion, Sealed: sealed, At: s.now().UTC(), By: clipRunes(by, 64)}
		newTokRec = &rec
		if err := mutate(ctx, s.o.Backend, clusterKey(cluster, keyMMToken), func(r *tokenRecord) error {
			*r = rec
			return nil
		}); err != nil {
			return err
		}
	} else {
		snap, lerr := s.loadSnap(ctx)
		if lerr != nil {
			return lerr
		}
		if _, _, terr := s.mmTokenFromData(snap.Data, cluster); terr != nil {
			// Also check if channels list has a Mattermost channel with a token.
			hasChTok := false
			if chs, cerr := s.channelsFromData(snap.Data, cluster); cerr == nil {
				for _, ch := range chs {
					if ch.rec.Type == ChannelMattermost && ch.tokErr == nil && ch.tok != "" {
						hasChTok = true
						break
					}
				}
			}
			if !hasChTok {
				return invalidf("bot token is required")
			}
		}
	}
	var savedCfg mmConfig
	if err := mutate(ctx, s.o.Backend, clusterKey(cluster, keyMM), func(cfg *mmConfig) error {
		next := mmConfig{
			APIURL:    apiURL,
			WSURL:     wsURL,
			ChannelID: chanID,
			At:        s.now().UTC(),
			By:        clipRunes(by, 64),
			Gen:       cfg.Gen + 1,
		}
		if chanID != "" && chanID == cfg.ChannelID {
			next.ChannelName = cfg.ChannelName
			next.LinkedAt = cfg.LinkedAt
			next.LinkedBy = cfg.LinkedBy
		}
		*cfg = next
		savedCfg = next
		return nil
	}); err != nil {
		return err
	}
	_ = mutate(ctx, s.o.Backend, clusterKey(cluster, keyChannels), func(cs *channelStore) error {
		if !cs.Initialized {
			return errKeep
		}
		for i := range cs.Channels {
			if cs.Channels[i].ID == ChannelMattermost || cs.Channels[i].Type == ChannelMattermost {
				cp := savedCfg
				if cs.Channels[i].MM != nil && chanID != "" && chanID == cs.Channels[i].MM.ChannelID {
					cp.ChannelName = cs.Channels[i].MM.ChannelName
					cp.LinkedAt = cs.Channels[i].MM.LinkedAt
					cp.LinkedBy = cs.Channels[i].MM.LinkedBy
				}
				if cs.Channels[i].MM != nil && cp.Gen <= cs.Channels[i].MM.Gen {
					cp.Gen = cs.Channels[i].MM.Gen + 1
				}
				cs.Channels[i].MM = &cp
				if newTokRec != nil {
					if sealedCh, serr := store.Seal(s.o.TokenKey, mmTokenAADForChannel(cluster, cs.Channels[i].ID), []byte(tokIn)); serr == nil {
						cs.Channels[i].MMToken = &tokenRecord{V: mmTokenVersion, Sealed: sealedCh, At: newTokRec.At, By: newTokRec.By}
					} else {
						tr := *newTokRec
						cs.Channels[i].MMToken = &tr
					}
				}
				return nil
			}
		}
		cp := savedCfg
		var trPtr *tokenRecord
		if newTokRec != nil {
			tr := *newTokRec
			trPtr = &tr
		}
		cs.Channels = append(cs.Channels, ChannelRecord{ID: ChannelMattermost, Name: "Mattermost-compatible", Type: ChannelMattermost, Enabled: true, MM: &cp, MMToken: trPtr})
		return nil
	})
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
	if err := mutate(ctx, s.o.Backend, clusterKey(cluster, keyMM), func(cfg *mmConfig) error {
		if cfg.ChannelID == "" && cfg.ChannelName == "" && cfg.LinkedAt.IsZero() && cfg.LinkedBy == "" {
			return errKeep
		}
		cfg.ChannelID = ""
		cfg.ChannelName = ""
		cfg.LinkedAt = time.Time{}
		cfg.LinkedBy = ""
		return nil
	}); err != nil {
		return err
	}
	_ = mutate(ctx, s.o.Backend, clusterKey(cluster, keyChannels), func(cs *channelStore) error {
		if !cs.Initialized {
			return errKeep
		}
		changed := false
		for i := range cs.Channels {
			if cs.Channels[i].Type == ChannelMattermost && cs.Channels[i].MM != nil && cs.Channels[i].MM.ChannelID != "" {
				cs.Channels[i].MM.ChannelID = ""
				cs.Channels[i].MM.ChannelName = ""
				cs.Channels[i].MM.LinkedAt = time.Time{}
				cs.Channels[i].MM.LinkedBy = ""
				changed = true
				break
			}
		}
		if !changed {
			return errKeep
		}
		return nil
	})
	s.forgetMM(ctx, cluster)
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
	if err := mutate(ctx, s.o.Backend, clusterKey(cluster, keyMM), func(cfg *mmConfig) error {
		if cfg.APIURL == "" && cfg.WSURL == "" && cfg.ChannelID == "" {
			return errKeep
		}
		*cfg = mmConfig{}
		return nil
	}); err != nil {
		return err
	}
	if !s.mmTokenFromFile(cluster) {
		if err := mutate(ctx, s.o.Backend, clusterKey(cluster, keyMMToken), func(r *tokenRecord) error {
			if len(r.Sealed) == 0 {
				return errKeep
			}
			*r = tokenRecord{}
			return nil
		}); err != nil {
			return err
		}
	}
	_ = mutate(ctx, s.o.Backend, clusterKey(cluster, keyChannels), func(cs *channelStore) error {
		if !cs.Initialized {
			return errKeep
		}
		before := len(cs.Channels)
		cs.Channels = slices.DeleteFunc(cs.Channels, func(c ChannelRecord) bool {
			return c.ID == ChannelMattermost || c.Type == ChannelMattermost
		})
		if len(cs.Channels) == before {
			return errKeep
		}
		return nil
	})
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
