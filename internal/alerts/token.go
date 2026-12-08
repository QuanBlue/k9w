package alerts

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// The bot token and the on/off switch can be set in Admin > Alerts.
//
// Token: a file from the deployment (TokenFile, a Secret mounted by the chart)
// wins over the one of the admin console; with a file the console cannot set or
// clear anything. The console's token is sealed with AES-256-GCM (store.Seal)
// under Options.TokenKey, bound to the entry, and stored in the alerts store.
// No API answer, audit line or log line carries it.
//
// Switch: Options.Enabled (--alerts, alerts.enabled) is the default. Once the
// admin sets the switch it overrides the default until it is set again; the
// deployment does not lock it. Every replica reads it from the store, so a
// change reaches all of them without a restart.

// Errors of the token and the switch.
var (
	// ErrTokenFromFile: the deployment gives the token, the console cannot
	// change it.
	ErrTokenFromFile = errors.New("alerts: the bot token comes from a file of the deployment")
	// ErrNoTokenKey: nothing to seal the token with.
	ErrNoTokenKey = errors.New("alerts: this installation cannot store a bot token")
)

// Sources of the token and of the switch.
const (
	SourceFile       = "file"       // token: a file of the deployment
	SourceWeb        = "web"        // token or switch: set in the admin console
	SourceDeployment = "deployment" // switch: the flag or the chart value
)

// switchState is the switch set in the console. Absent: the default applies.
type switchState struct {
	// Set says the admin chose; Enabled is the choice.
	Set     bool      `json:"set"`
	Enabled bool      `json:"enabled"`
	At      time.Time `json:"at,omitzero"`
	By      string    `json:"by,omitempty"`
}

// tokenRecord holds the sealed token of the console.
type tokenRecord struct {
	Sealed []byte    `json:"sealed,omitempty"`
	At     time.Time `json:"at,omitzero"`
	By     string    `json:"by,omitempty"`
}

// tokenAAD binds the sealed token to its entry.
var tokenAAD = []byte("alerts.token")

func (s *Service) tokenFromFile() bool { return s.o.TokenFile != "" }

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
	return string(b), nil
}

// token returns the bot token and where it comes from. It is read each time,
// so a rotated file or a new token of the console applies at once.
func (s *Service) token(ctx context.Context) (tok, source string, err error) {
	if s.tokenFromFile() {
		tok, err = s.readTokenFile()
		return tok, SourceFile, err
	}
	if len(s.o.TokenKey) == 0 {
		return "", "", errNoToken
	}
	rec, err := read[tokenRecord](ctx, s.o.Backend, keyToken)
	if err != nil {
		return "", "", errors.New("the stored bot token cannot be read")
	}
	if len(rec.Sealed) == 0 {
		return "", "", errNoToken
	}
	b, err := store.Open(s.o.TokenKey, tokenAAD, rec.Sealed)
	if err != nil {
		return "", SourceWeb, errors.New("the stored bot token cannot be read: set it again")
	}
	return string(b), SourceWeb, nil
}

// SetToken seals and stores the token of the console. by is the administrator.
// The errors never quote the token.
func (s *Service) SetToken(ctx context.Context, tok, by string) error {
	if s.tokenFromFile() {
		return ErrTokenFromFile
	}
	if len(s.o.TokenKey) == 0 {
		return ErrNoTokenKey
	}
	tok = strings.TrimSpace(tok)
	if !tokenRE.MatchString(tok) {
		return invalidf("the bot token does not look like a Telegram bot token (123456:ABC...)")
	}
	sealed, err := store.Seal(s.o.TokenKey, tokenAAD, []byte(tok))
	if err != nil {
		return errors.New("alerts: cannot seal the bot token")
	}
	return mutate(ctx, s.o.Backend, keyToken, func(r *tokenRecord) error {
		*r = tokenRecord{Sealed: sealed, At: s.now().UTC(), By: clipRunes(by, 64)}
		return nil
	})
}

// ClearToken removes the token of the console.
func (s *Service) ClearToken(ctx context.Context) error {
	if s.tokenFromFile() {
		return ErrTokenFromFile
	}
	return mutate(ctx, s.o.Backend, keyToken, func(r *tokenRecord) error {
		if len(r.Sealed) == 0 {
			return errKeep
		}
		*r = tokenRecord{}
		return nil
	})
}

// enabled is whether the alerts run, and who decided.
func (s *Service) enabled(ctx context.Context) (on bool, source string, err error) {
	st, err := read[switchState](ctx, s.o.Backend, keySwitch)
	if err != nil {
		return s.o.Enabled, SourceDeployment, err
	}
	if !st.Set {
		return s.o.Enabled, SourceDeployment, nil
	}
	return st.Enabled, SourceWeb, nil
}

// Enabled reports whether the alerts are on now. When the store cannot be read
// it returns what the service last knew.
func (s *Service) Enabled(ctx context.Context) (bool, error) {
	on, _, err := s.enabled(ctx)
	if err != nil {
		return s.on.Load(), err
	}
	return on, nil
}

// SetEnabled turns the alerts on or off, for every replica, without a restart.
func (s *Service) SetEnabled(ctx context.Context, on bool, by string) error {
	err := mutate(ctx, s.o.Backend, keySwitch, func(st *switchState) error {
		*st = switchState{Set: true, Enabled: on, At: s.now().UTC(), By: clipRunes(by, 64)}
		return nil
	})
	if err != nil {
		return err
	}
	s.on.Store(on)
	select {
	case s.kick <- struct{}{}:
	default:
	}
	return nil
}
