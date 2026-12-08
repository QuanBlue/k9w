package alerts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/store"
)

// Each cluster has its own bot token and on/off switch, configured in Admin >
// Clusters or Admin > Alerts.
//
// Token: on the primary cluster, a file from the deployment (TokenFile, a
// Secret mounted by the chart) wins over the one of the admin console; with a
// file the console cannot set or clear anything for the primary cluster. Each
// cluster's console token is sealed with AES-256-GCM (store.Seal) under
// Options.TokenKey, bound to the cluster id, and stored in the alerts store.
// No API answer, audit line or log line carries it.
//
// Switch: on the primary cluster, Options.Enabled (--alerts, alerts.enabled) is
// the default; remote clusters default to off. Once an admin sets a cluster's
// switch it overrides the default until it is set again; the deployment does
// not lock it. Every replica reads switches from the store, so a change reaches
// all of them without a restart.

// Errors of the token and the switch.
var (
	// ErrTokenFromFile: the deployment gives the primary cluster's token, the
	// console cannot change it.
	ErrTokenFromFile = errors.New("alerts: the bot token comes from a file of the deployment")
	// ErrNoTokenKey: nothing to seal the token with.
	ErrNoTokenKey = errors.New("alerts: this installation cannot store a bot token")
)

// Sources of the token and of the switch.
const (
	SourceFile       = "file"       // token: a file of the deployment (primary cluster)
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

func (s *Service) tokenFromFile(cluster string) bool {
	return cluster == clusters.DefaultID && s.o.TokenFile != ""
}

// readTokenFile returns the token of the mounted file.
func (s *Service) readTokenFile() (string, error) {
	f, err := os.Open(s.o.TokenFile)
	if err != nil {
		return "", errors.New("the bot token file cannot be read")
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 512))
	if err != nil {
		return "", errors.New("the bot token file cannot be read")
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return "", errNoToken
	}
	return strings.TrimSpace(string(b)), nil
}

// tokenFromData resolves cluster's bot token from a loaded store snapshot.
func (s *Service) tokenFromData(data map[string][]byte, cluster string) (tok, source string, err error) {
	if s.tokenFromFile(cluster) {
		tok, err = s.readTokenFile()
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
	if s.tokenFromFile(cluster) {
		tok, err = s.readTokenFile()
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
	if err := mutate(ctx, s.o.Backend, clusterKey(cluster, keyToken), func(r *tokenRecord) error {
		*r = tokenRecord{V: tokenVersion, Sealed: sealed, At: s.now().UTC(), By: clipRunes(by, 64)}
		return nil
	}); err != nil {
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
	if err := mutate(ctx, s.o.Backend, clusterKey(cluster, keyToken), func(r *tokenRecord) error {
		if len(r.Sealed) == 0 {
			return errKeep
		}
		*r = tokenRecord{}
		return nil
	}); err != nil {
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
	cluster, err = normCluster(cluster)
	if err != nil {
		return false, "", err
	}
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
// restart.
func (s *Service) SetEnabled(ctx context.Context, cluster string, on bool, by string) error {
	cluster, err := normCluster(cluster)
	if err != nil {
		return err
	}
	err = mutate(ctx, s.o.Backend, clusterKey(cluster, keySwitch), func(st *switchState) error {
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
