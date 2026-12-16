// Package prefs keeps the UI preferences of each account on the server (the
// theme, line wrap, panel sizes, ...), so that they follow the account to any
// browser. They live in one store: the Secret k9w-prefs in a cluster,
// prefs.json next to the users file in local mode. Dev mode has no accounts
// and keeps them in the browser only.
//
// Each account has one data key, "u-" and the first 32 hex digits of the
// SHA-256 of its name, holding a small JSON record. Only the keys the web app
// knows are accepted, each with a checked value, and an account's document is
// at most MaxBytes. A read goes to the store each time, so every replica
// answers with what any of them saved.
package prefs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/QuanBlue/k9w/internal/langs"
	"maps"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"
	"unicode"
	"unicode/utf8"

	"github.com/QuanBlue/k9w/internal/store"
)

// Schema is the version of the records this build writes and reads.
const Schema = 1

// MaxBytes bounds one account's preferences, JSON-encoded.
const MaxBytes = 8 << 10

const keyPrefix = "u-"

// KeyAILanguage is the synced preference for the AI assistant's answer language.
const KeyAILanguage = "k9w.ai.language"

// KeyTimezone is the synced preference for the account's display timezone.
const KeyTimezone = "k9w.timezone"

// ErrInvalid: an unknown key, a value that does not check, or more than
// MaxBytes. The concrete error says which.
var ErrInvalid = errors.New("prefs: invalid preferences")

// ErrNewer: the store holds a record of a later schema.
var ErrNewer = fmt.Errorf("prefs: %w", store.ErrNewerSchema)

// Prefs maps a preference key (the browser's localStorage key) to its value.
type Prefs map[string]string

var (
	themeRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	shapeRe = regexp.MustCompile(`^[a-z0-9+|-]{1,200}$`)
	splitRe = regexp.MustCompile(`^[a-z0-9]{1,16}$`)
)

// keys are the preferences that are kept, each with its check.
var keys = map[string]func(string) bool{
	// A theme id, or "auto" (follow the OS).
	"k9w.theme": func(v string) bool { return v == "auto" || themeRe.MatchString(v) },
	// The themes of "auto": {"dark":id,"light":id}.
	"k9w.theme.auto": autoPair,
	// Soft wrap of the describe, YAML and logs views.
	"k9w.text.wrap": func(v string) bool { return v == "1" },
	// Vim keybindings in the YAML editor (on by default; "0" turns it off).
	"k9w.vim": func(v string) bool { return v == "0" },
	// The first-visit pointer to the guide was shown.
	"k9w.guide.seen": func(v string) bool { return v == "1" },
	// Splitters: the width of the assistant dock and of the admin sidebar.
	"k9w.aiDockWidth":    fraction,
	"k9w.adminSideWidth": fraction,
	// The sizes of the :overview cards, per layout.
	"k9w.overview.sizes": overviewSizes,
	// The assistant model last chosen.
	"k9w.ai.model": modelRef,
	// Answer language of the AI assistant: "auto" (default) or a language code.
	"k9w.ai.language": aiLanguage,
	// Display timezone override: "browser" or an IANA timezone name (absent: server default).
	"k9w.timezone": timezone,
	// Start page route: an internal /ns/... or /c/... route (absent: overview).
	"k9w.start": startRoute,
}

// Known reports whether key is a preference that is kept.
func Known(key string) bool { _, ok := keys[key]; return ok }

func fraction(v string) bool {
	if len(v) > 16 {
		return false
	}
	f, err := strconv.ParseFloat(v, 64)
	return err == nil && f >= 0.05 && f <= 0.95
}

func autoPair(v string) bool {
	if len(v) > 200 {
		return false
	}
	var m map[string]string
	if json.Unmarshal([]byte(v), &m) != nil || m == nil {
		return false
	}
	for k, id := range m {
		if (k != "dark" && k != "light") || !themeRe.MatchString(id) {
			return false
		}
	}
	return true
}

func overviewSizes(v string) bool {
	if len(v) > 4096 {
		return false
	}
	var m map[string]map[string]float64
	if json.Unmarshal([]byte(v), &m) != nil || m == nil || len(m) > 32 {
		return false
	}
	for shape, sizes := range m {
		if !shapeRe.MatchString(shape) || len(sizes) > 16 {
			return false
		}
		for id, f := range sizes {
			if !splitRe.MatchString(id) || f < 0.05 || f > 0.95 {
				return false
			}
		}
	}
	return true
}

func modelRef(v string) bool {
	if v == "" || len(v) > 200 || !utf8.ValidString(v) {
		return false
	}
	for _, r := range v {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func aiLanguage(v string) bool { return langs.Valid(v) }

func timezone(v string) bool {
	if v == "browser" {
		return true
	}
	if v == "" || len(v) > 64 || strings.TrimSpace(v) != v || strings.EqualFold(v, "local") || !utf8.ValidString(v) {
		return false
	}
	if strings.HasPrefix(v, "/") || strings.Contains(v, "..") || strings.ContainsRune(v, '\\') {
		return false
	}
	for _, r := range v {
		if unicode.IsControl(r) {
			return false
		}
	}
	_, err := time.LoadLocation(v)
	return err == nil
}

func startRoute(v string) bool {
	if len(v) == 0 || len(v) > 512 || !utf8.ValidString(v) {
		return false
	}
	if !strings.HasPrefix(v, "/ns/") && !strings.HasPrefix(v, "/c/") {
		return false
	}
	if strings.Contains(v, "//") || strings.ContainsRune(v, '\\') || strings.ContainsRune(v, '#') {
		return false
	}
	for _, r := range v {
		if unicode.IsControl(r) {
			return false
		}
	}
	p := v
	if i := strings.IndexByte(p, '?'); i >= 0 {
		p = p[:i]
	}
	segs := strings.Split(p[1:], "/")
	if len(segs) < 2 {
		return false
	}
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
		dec, err := url.PathUnescape(seg)
		if err != nil {
			return false
		}
		if dec == "." || dec == ".." || strings.ContainsAny(dec, `/\`) {
			return false
		}
		for _, r := range dec {
			if unicode.IsControl(r) {
				return false
			}
		}
	}
	return true
}

// Validate checks every key and value of p and its size.
func Validate(p Prefs) error {
	for k, v := range p {
		check, ok := keys[k]
		if !ok {
			return fmt.Errorf("%w: unknown key %q", ErrInvalid, truncate(k))
		}
		if !check(v) {
			return fmt.Errorf("%w: bad value for %s", ErrInvalid, k)
		}
	}
	raw, _ := json.Marshal(p)
	if len(raw) > MaxBytes {
		return fmt.Errorf("%w: %d bytes, at most %d", ErrInvalid, len(raw), MaxBytes)
	}
	return nil
}

func truncate(s string) string {
	if len(s) > 64 {
		return s[:64] + "..."
	}
	return s
}

// DataKey is the data key of an account's record.
func DataKey(user string) string {
	sum := sha256.Sum256([]byte(user))
	return keyPrefix + hex.EncodeToString(sum[:16])
}

type record struct {
	V       int       `json:"v"`
	User    string    `json:"user"`
	Prefs   Prefs     `json:"prefs"`
	Updated time.Time `json:"updated"`
}

// Store reads and writes the preferences in a store.Backend.
type Store struct {
	b   store.Backend
	now func() time.Time
}

// New returns a Store over b; now nil is time.Now.
func New(b store.Backend, now func() time.Time) *Store {
	if now == nil {
		now = time.Now
	}
	return &Store{b: b, now: now}
}

// Get returns the preferences of user and whether any were saved. Keys this
// build does not know, or values that do not check, are left out.
func (s *Store) Get(ctx context.Context, user string) (Prefs, bool, error) {
	snap, err := s.b.Load(ctx)
	if err != nil {
		return nil, false, err
	}
	raw, ok := snap.Data[DataKey(user)]
	if !ok {
		return Prefs{}, false, nil
	}
	var r record
	if err := json.Unmarshal(raw, &r); err != nil || r.User != user {
		// Damaged, or another name with the same hash prefix: none saved.
		return Prefs{}, false, nil
	}
	if r.V > Schema {
		return nil, false, ErrNewer
	}
	out := Prefs{}
	for k, v := range r.Prefs {
		if check, ok := keys[k]; ok && check(v) {
			out[k] = v
		}
	}
	return out, true, nil
}

// Put replaces the preferences of user with p.
func (s *Store) Put(ctx context.Context, user string, p Prefs) error {
	if user == "" {
		return fmt.Errorf("%w: no account", ErrInvalid)
	}
	if err := Validate(p); err != nil {
		return err
	}
	if p == nil {
		p = Prefs{}
	}
	raw, err := json.Marshal(record{V: Schema, User: user, Prefs: p, Updated: s.now().UTC()})
	if err != nil {
		return err
	}
	return s.edit(ctx, func(d map[string][]byte) bool {
		d[DataKey(user)] = raw
		return true
	})
}

// Delete removes the preferences of user (a deleted account, or a new one
// under the name of an old one). None saved is not an error.
func (s *Store) Delete(ctx context.Context, user string) error {
	return s.edit(ctx, func(d map[string][]byte) bool {
		k := DataKey(user)
		if _, ok := d[k]; !ok {
			return false
		}
		delete(d, k)
		return true
	})
}

// edit applies change to the store's data with a compare-and-swap, tried
// again when another writer came first. change reports whether it changed
// anything.
func (s *Store) edit(ctx context.Context, change func(map[string][]byte) bool) error {
	for attempt := range store.CASAttempts {
		if err := store.CASBackoff(ctx, attempt); err != nil {
			return err
		}
		snap, err := s.b.Load(ctx)
		if err != nil {
			return err
		}
		data := maps.Clone(snap.Data)
		if data == nil {
			data = map[string][]byte{}
		}
		if !change(data) {
			return nil
		}
		err = s.b.Save(ctx, snap, data)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		return err
	}
	return store.ErrConflict
}

// Check verifies the data of a preferences store (a backup's part): every key
// is an account's record of a schema this build reads, under the key of its
// account, with preferences that check.
func Check(data map[string][]byte) error {
	for k, raw := range data {
		if !strings.HasPrefix(k, keyPrefix) {
			return fmt.Errorf("unexpected key %q", truncate(k))
		}
		var r record
		if err := json.Unmarshal(raw, &r); err != nil {
			return fmt.Errorf("record %s: %v", k, err)
		}
		if r.V > Schema {
			return fmt.Errorf("record %s: %w", k, ErrNewer)
		}
		if DataKey(r.User) != k {
			return fmt.Errorf("record %s: not the key of its account", k)
		}
		// A later release may know more keys; Get leaves them out.
		known := Prefs{}
		for pk, v := range r.Prefs {
			if Known(pk) {
				known[pk] = v
			}
		}
		if err := Validate(known); err != nil {
			return fmt.Errorf("record %s: %v", k, err)
		}
	}
	return nil
}
