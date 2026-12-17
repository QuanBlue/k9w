package alerts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/store"
)

// Each cluster has its own bot token and on/off switch, configured in Admin >
// Clusters or Admin > Alerts.
//
// Token: a file from the deployment wins over the admin console for that
// cluster: TokenFile (legacy, primary cluster "default" only; wins over
// TokensDir for "default") or a non-empty file named after the cluster id in
// TokensDir. While a deployment file applies to a cluster, the console cannot
// set or clear its token. Each cluster's console token is sealed with
// AES-256-GCM (store.Seal) under Options.TokenKey, bound to the cluster id,
// and stored in the alerts store. No API answer, audit line or log line
// carries it.
//
// Switch: on the primary cluster, Options.Enabled (--alerts, alerts.enabled) is
// the default; remote clusters default to off. Once an admin sets a cluster's
// switch it overrides the default until it is set again; the deployment does
// not lock it. Every replica reads switches from the store, so a change reaches
// all of them without a restart.

// Errors of the token and the switch.
var (
	// ErrTokenFromFile: the deployment gives this cluster's token, the console
	// cannot change it.
	ErrTokenFromFile = errors.New("alerts: the bot token comes from a file of the deployment")
	// ErrNoTokenKey: nothing to seal the token with.
	ErrNoTokenKey = errors.New("alerts: this installation cannot store a bot token")
)

// Sources of the token and of the switch.
const (
	SourceFile       = "file"       // token: a file of the deployment
	SourceWeb        = "web"        // token or switch: set in the admin console
	SourceDeployment = "deployment" // switch: the flag or chart value (primary cluster)
	SourceDefault    = "default"    // switch: built-in default (remote cluster)
)

const tokenVersion = 2

// switchState is a cluster's switch set in the console. Absent: the default applies.
type switchState struct {
	// Set says an admin chose; Enabled is the choice.
	Set     bool      `json:"set"`
	Enabled bool      `json:"enabled"`
	At      time.Time `json:"at,omitzero"`
	By      string    `json:"by,omitempty"`
}

// tokenRecord holds a cluster's sealed token of the console.
type tokenRecord struct {
	V      int       `json:"v,omitempty"`
	Sealed []byte    `json:"sealed,omitempty"`
	At     time.Time `json:"at,omitzero"`
	By     string    `json:"by,omitempty"`
}

// tokenAADLegacy is the v1 AAD of the global token before per-cluster migration.
var tokenAADLegacy = []byte("alerts.token")

// tokenAAD binds a sealed bot token to its cluster id.
func tokenAAD(cluster string) []byte {
	return []byte("k9w/alerts-token/v2\x00" + cluster)
}

// tokenHash identifies a bot token in the store without storing the token.
func tokenHash(tok string) string {
	h := sha256.Sum256([]byte(strings.TrimSpace(tok)))
	return hex.EncodeToString(h[:8])
}

// readTokenPath reads and trims a bot token file with a small size cap.
func readTokenPath(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", errors.New("the bot token file cannot be read")
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 512))
	if err != nil {
		return "", errors.New("the bot token file cannot be read")
	}
	tok := strings.TrimSpace(string(b))
	if tok == "" {
		return "", errNoToken
	}
	return tok, nil
}

// dirToken reads cluster's bot token from Options.TokensDir when a non-empty
// file named after cluster is present there.
func (s *Service) dirToken(cluster string) (string, bool) {
	if s.o.TokensDir == "" {
		return "", false
	}
	if cluster != clusters.DefaultID && clusters.ValidID(cluster) != nil {
		return "", false
	}
	tok, err := readTokenPath(filepath.Join(s.o.TokensDir, cluster))
	if err != nil {
		return "", false
	}
	return tok, true
}

// readFileToken reads cluster's deployment-provided bot token. For the primary
// cluster ("default"), the legacy TokenFile wins over TokensDir. ok reports
// whether the deployment owns this cluster's token.
func (s *Service) readFileToken(cluster string) (tok string, ok bool, err error) {
	if cluster == clusters.DefaultID && s.o.TokenFile != "" {
		tok, err = readTokenPath(s.o.TokenFile)
		return tok, true, err
	}
	if tok, ok = s.dirToken(cluster); ok {
		return tok, true, nil
	}
	return "", false, nil
}

func (s *Service) tokenFromFile(cluster string) bool {
	if cluster == clusters.DefaultID && s.o.TokenFile != "" {
		return true
	}
	_, ok := s.dirToken(cluster)
	return ok
}

// tokenFromData resolves cluster's primary Telegram bot token from a loaded store snapshot.
func (s *Service) tokenFromData(data map[string][]byte, cluster string) (tok, source string, err error) {
	cs, cerr := decode[channelStore](data, clusterKey(cluster, keyChannels))
	if cerr != nil {
		return "", "", errors.New("the stored bot token cannot be read")
	}
	if cs.Initialized {
		for _, wantPrimary := range []bool{true, false} {
			for _, ch := range cs.Channels {
				if ch.Type != ChannelTelegram {
					continue
				}
				if wantPrimary && ch.ID != ChannelTelegram {
					continue
				}
				if ch.ID == ChannelTelegram {
					if tok, ok, err := s.readFileToken(cluster); ok {
						return tok, SourceFile, err
					}
				}
				return s.openChannelTGToken(cluster, ch.ID, ch.Token)
			}
		}
		return "", "", errNoToken
	}
	if tok, ok, err := s.readFileToken(cluster); ok {
		return tok, SourceFile, err
	}
	if len(s.o.TokenKey) == 0 {
		return "", "", errNoToken
	}
	rec, err := decode[tokenRecord](data, clusterKey(cluster, keyToken))
	if err != nil {
		return "", "", errors.New("the stored bot token cannot be read")
	}
	if len(rec.Sealed) == 0 {
		return "", "", errNoToken
	}
	b, err := store.Open(s.o.TokenKey, tokenAAD(cluster), rec.Sealed)
	if err != nil && rec.V < tokenVersion && cluster == clusters.DefaultID {
		b, err = store.Open(s.o.TokenKey, tokenAADLegacy, rec.Sealed)
	}
	if err != nil {
		return "", SourceWeb, errors.New("the stored bot token cannot be read: set it again")
	}
	return string(b), SourceWeb, nil
}

// token returns cluster's bot token and where it comes from.
func (s *Service) token(ctx context.Context, cluster string) (tok, source string, err error) {
	cluster, err = normCluster(cluster)
	if err != nil {
		return "", "", err
	}
	if tok, ok, err := s.readFileToken(cluster); ok {
		return tok, SourceFile, err
	}
	if len(s.o.TokenKey) == 0 {
		return "", "", errNoToken
	}
	snap, err := s.loadSnap(ctx)
	if err != nil {
		return "", "", errors.New("the stored bot token cannot be read")
	}
	return s.tokenFromData(snap.Data, cluster)
}

// TokenTestResult is the outcome of checking a candidate Telegram bot token
// with getMe without storing it. Error never carries the token.
type TokenTestResult struct {
	OK                      bool
	BotName                 string
	CanReadAllGroupMessages bool
	Took                    time.Duration
	Error                   string
}

// TestToken checks a candidate bot token with Telegram's getMe without
// reading or changing any stored token. Invalid token syntax returns
// ErrInvalid; Telegram or transport failures are returned in Error with the
// token scrubbed.
func (s *Service) TestToken(ctx context.Context, tok string) (TokenTestResult, error) {
	tok = strings.TrimSpace(tok)
	if !tokenRE.MatchString(tok) {
		return TokenTestResult{}, invalidf("the bot token does not look like a Telegram bot token (123456:ABC...)")
	}
	return s.testResolvedToken(ctx, tok)
}

// TestClusterToken checks cluster's configured bot token (file or stored web
// token) with Telegram's getMe without exposing it.
func (s *Service) TestClusterToken(ctx context.Context, cluster string) (TokenTestResult, error) {
	cluster, err := normCluster(cluster)
	if err != nil {
		return TokenTestResult{}, err
	}
	tok, _, err := s.token(ctx, cluster)
	if err != nil {
		if errors.Is(err, errNoToken) {
			return TokenTestResult{Error: errNoToken.Error()}, nil
		}
		return TokenTestResult{}, err
	}
	return s.testResolvedToken(ctx, tok)
}

func (s *Service) testResolvedToken(ctx context.Context, tok string) (TokenTestResult, error) {
	c, err := newClient(s.o.APIBase, tok, s.o.HTTPClient)
	if err != nil {
		return TokenTestResult{}, invalidf("the bot token does not look like a Telegram bot token (123456:ABC...)")
	}
	callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	start := time.Now()
	me, err := c.getMe(callCtx)
	if err != nil {
		return TokenTestResult{Error: c.scrub(err.Error())}, nil
	}
	return TokenTestResult{OK: true, BotName: me.Username, CanReadAllGroupMessages: me.CanReadAllGroupMessages, Took: time.Since(start)}, nil
}

// SetToken seals and stores cluster's bot token. by is the administrator.
// The errors never quote the token.
func (s *Service) SetToken(ctx context.Context, cluster, tok, by string) error {
	cluster, err := normCluster(cluster)
	if err != nil {
		return err
	}
	if s.tokenFromFile(cluster) {
		return ErrTokenFromFile
	}
	if len(s.o.TokenKey) == 0 {
		return ErrNoTokenKey
	}
	tok = strings.TrimSpace(tok)
	if !tokenRE.MatchString(tok) {
		return invalidf("the bot token does not look like a Telegram bot token (123456:ABC...)")
	}
	sealed, err := store.Seal(s.o.TokenKey, tokenAAD(cluster), []byte(tok))
	if err != nil {
		return errors.New("alerts: cannot seal the bot token")
	}
	rec := tokenRecord{V: tokenVersion, Sealed: sealed, At: s.now().UTC(), By: clipRunes(by, 64)}
	if _, err := s.mutateLegacyOrChannels(ctx, cluster,
		func(_ map[string][]byte, cur []ChannelRecord) ([]ChannelRecord, error) {
			idx := -1
			for i := range cur {
				if cur[i].ID == ChannelTelegram && cur[i].Type == ChannelTelegram {
					idx = i
					break
				}
				if idx < 0 && cur[i].Type == ChannelTelegram {
					idx = i
				}
			}
			chID := ChannelTelegram
			if idx >= 0 {
				chID = cur[idx].ID
			}
			sealedCh, serr := store.Seal(s.o.TokenKey, tokenAADForChannel(cluster, chID), []byte(tok))
			if serr != nil {
				return nil, errors.New("alerts: cannot seal the bot token")
			}
			chTok := &tokenRecord{V: tokenVersion, Sealed: sealedCh, At: rec.At, By: rec.By}
			if idx >= 0 {
				cur[idx].Token = chTok
				return cur, nil
			}
			return append([]ChannelRecord{{ID: ChannelTelegram, Name: "Telegram", Type: ChannelTelegram, Enabled: true, Token: chTok}}, cur...), nil
		},
		func(data map[string][]byte) error {
			return setStoredJSON(data, clusterKey(cluster, keyToken), rec)
		},
	); err != nil {
		return err
	}
	s.Kick()
	return nil
}

// ClearToken removes cluster's stored console token.
func (s *Service) ClearToken(ctx context.Context, cluster string) error {
	cluster, err := normCluster(cluster)
	if err != nil {
		return err
	}
	if s.tokenFromFile(cluster) {
		return ErrTokenFromFile
	}
	if _, err := s.mutateLegacyOrChannels(ctx, cluster,
		func(_ map[string][]byte, cur []ChannelRecord) ([]ChannelRecord, error) {
			changed := false
			for i := range cur {
				if cur[i].Type == ChannelTelegram && cur[i].Token != nil {
					cur[i].Token = nil
					changed = true
					break
				}
			}
			if !changed {
				return nil, errKeep
			}
			return cur, nil
		},
		func(data map[string][]byte) error {
			r, derr := decode[tokenRecord](data, clusterKey(cluster, keyToken))
			if derr != nil {
				return derr
			}
			if len(r.Sealed) == 0 {
				return errKeep
			}
			return setStoredJSON(data, clusterKey(cluster, keyToken), tokenRecord{})
		},
	); err != nil {
		return err
	}
	s.Kick()
	return nil
}

func (s *Service) defaultEnabled(cluster string) (bool, string) {
	if cluster == clusters.DefaultID {
		return s.o.Enabled, SourceDeployment
	}
	return false, SourceDefault
}

// DeploymentSetsEnabled reports whether the deployment itself turns cluster's
// alerts on (Helm alerts.enabled=true / --alerts, primary cluster only). The
// chart renders nothing when alerts are off, so off is the built-in default,
// not a deployment choice. A switch the deployment sets is not changed in the
// console.
func (s *Service) DeploymentSetsEnabled(cluster string) bool {
	cluster, err := normCluster(cluster)
	if err != nil {
		return false
	}
	on, src := s.defaultEnabled(cluster)
	return on && src == SourceDeployment
}

// enabledFromData reports whether cluster's alerts are on and who decided.
func (s *Service) enabledFromData(data map[string][]byte, cluster string) (on bool, source string, err error) {
	defOn, defSrc := s.defaultEnabled(cluster)
	st, err := decode[switchState](data, clusterKey(cluster, keySwitch))
	if err != nil {
		return defOn, defSrc, err
	}
	if !st.Set {
		return defOn, defSrc, nil
	}
	return st.Enabled, SourceWeb, nil
}

func (s *Service) enabled(ctx context.Context, cluster string) (on bool, source string, err error) {
	defOn, defSrc := s.defaultEnabled(cluster)
	snap, err := s.loadSnap(ctx)
	if err != nil {
		return defOn, defSrc, err
	}
	return s.enabledFromData(snap.Data, cluster)
}

// Enabled reports whether cluster's alerts are on now. When the store cannot
// be read it returns what the service last knew.
func (s *Service) Enabled(ctx context.Context, cluster string) (bool, error) {
	cluster, err := normCluster(cluster)
	if err != nil {
		return false, err
	}
	on, _, err := s.enabled(ctx, cluster)
	if err != nil {
		return s.isOn(cluster), err
	}
	return on, nil
}

// SetEnabled turns cluster's alerts on or off for every replica without a
// restart. The deployment's own value is no override: the cluster then follows
// the deployment again, so that a later change of alerts.enabled applies.
func (s *Service) SetEnabled(ctx context.Context, cluster string, on bool, by string) error {
	cluster, err := normCluster(cluster)
	if err != nil {
		return err
	}
	def, _ := s.defaultEnabled(cluster)
	err = mutate(ctx, s.o.Backend, clusterKey(cluster, keySwitch), func(st *switchState) error {
		if on == def {
			*st = switchState{}
			return nil
		}
		*st = switchState{Set: true, Enabled: on, At: s.now().UTC(), By: clipRunes(by, 64)}
		return nil
	})
	if err != nil {
		return err
	}
	s.setOn(cluster, on)
	s.Kick()
	return nil
}
