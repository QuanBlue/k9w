package auth

// Passkey challenges of every replica, in one store (Secret k9w-challenges),
// so that a request begun on one replica can be finished on another. A record
// is found by a hash of the session and the purpose it was made for, and is
// sealed with the session keys, bound to that hash: whoever writes the Secret
// without the keys cannot make a challenge or move one to another session.
// Taking a challenge removes it with a compare-and-swap, so it is answered at
// most once.

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/QuanBlue/k9w/internal/store"
)

const (
	challengesKey     = "challenges"
	challengesVersion = 1
	// sharedChallenges and challengesPerAccount bound the records waiting for
	// an answer, and maxChallengeBytes what they take: a Secret holds 1 MiB.
	sharedChallenges     = 1024
	challengesPerAccount = 8
	maxChallengeBytes    = 512 << 10
	challengeTimeout     = 5 * time.Second
)

type challengesDoc struct {
	Version int `json:"version"`
	// Challenges are keyed by challengeName.
	Challenges map[string]challengeRecord `json:"challenges"`
}

type challengeRecord struct {
	// Account is a hash of the username, for the limit per account.
	Account string `json:"a"`
	// Expires is Unix seconds.
	Expires int64  `json:"x"`
	Sealed  []byte `json:"s"`
}

// sealedChallenge is the content of challengeRecord.Sealed.
type sealedChallenge struct {
	Data    webauthn.SessionData `json:"d"`
	User    string               `json:"u"`
	UID     string               `json:"uid"`
	Epoch   uint64               `json:"e"`
	Expires time.Time            `json:"x"`
}

type sharedChallengeStore struct {
	b    store.Backend
	log  *slog.Logger
	seal func(aad, data []byte) ([]byte, error)
	open func(aad, sealed []byte) ([]byte, error)
	// timeout bounds one change of the shared document; zero is challengeTimeout.
	timeout time.Duration
}

// challengeName names the challenge of k without giving away the session ID.
func challengeName(k challengeKey) string {
	h := sha256.Sum256([]byte("k9w/challenge/v1\x00" + string(rune('0'+k.purpose)) + "\x00" + k.sid))
	return base64.RawURLEncoding.EncodeToString(h[:])
}

func challengeAccount(user string) string {
	h := sha256.Sum256([]byte("k9w/challenge-account/v1\x00" + user))
	return base64.RawURLEncoding.EncodeToString(h[:12])
}

func challengeAAD(name string) []byte { return []byte("k9w/challenge/v1\x00" + name) }

func (cs *sharedChallengeStore) put(ctx context.Context, k challengeKey, c challenge, now time.Time) error {
	data, err := json.Marshal(sealedChallenge{Data: c.data, User: c.user, UID: c.uid, Epoch: c.epoch, Expires: c.expires})
	if err != nil {
		return err
	}
	name := challengeName(k)
	sealed, err := cs.seal(challengeAAD(name), data)
	if err != nil {
		return err
	}
	rec := challengeRecord{Account: challengeAccount(c.user), Expires: c.expires.Unix(), Sealed: sealed}
	return cs.change(ctx, now, func(m map[string]challengeRecord) bool {
		delete(m, name)
		for count(m, rec.Account) >= challengesPerAccount {
			dropSoonest(m, rec.Account)
		}
		for len(m) >= sharedChallenges {
			dropSoonest(m, "")
		}
		m[name] = rec
		return true
	})
}

func (cs *sharedChallengeStore) take(ctx context.Context, k challengeKey, p payload, now time.Time) (challenge, bool, error) {
	name := challengeName(k)
	var rec challengeRecord
	var found bool
	err := cs.change(ctx, now, func(m map[string]challengeRecord) bool {
		rec, found = m[name]
		delete(m, name)
		return found
	})
	if err != nil || !found {
		// Nothing is given out unless its removal is stored.
		return challenge{}, false, err
	}
	data, err := cs.open(challengeAAD(name), rec.Sealed)
	if err != nil {
		cs.log.Warn("auth: a stored passkey challenge cannot be opened")
		return challenge{}, false, nil
	}
	var s sealedChallenge
	if json.Unmarshal(data, &s) != nil {
		return challenge{}, false, nil
	}
	c := challenge{data: s.Data, user: s.User, uid: s.UID, epoch: s.Epoch, expires: s.Expires}
	if !c.answers(p, now) {
		return challenge{}, false, nil
	}
	return c, true, nil
}

// change drops the expired records, lets edit change the others and stores them
// when edit says it did, again when another replica wrote in between. It
// returns ErrUnavailable when that cannot be done.
func (cs *sharedChallengeStore) change(ctx context.Context, now time.Time, edit func(map[string]challengeRecord) bool) error {
	// A client that goes away must not leave a challenge that can be asked for
	// again.
	timeout := cmp.Or(cs.timeout, challengeTimeout)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	var err error
	for attempt := range store.CASAttempts {
		if err = store.CASBackoff(ctx, attempt); err != nil {
			break
		}
		var snap store.Snapshot
		if snap, err = cs.b.Load(ctx); err != nil {
			break
		}
		var d challengesDoc
		if raw := snap.Data[challengesKey]; len(raw) > 0 && (json.Unmarshal(raw, &d) != nil || d.Version != challengesVersion) {
			cs.log.Error("auth: the stored passkey challenges are unreadable and start empty")
			d = challengesDoc{}
		}
		if d.Challenges == nil {
			d.Challenges = map[string]challengeRecord{}
		}
		maps.DeleteFunc(d.Challenges, func(_ string, r challengeRecord) bool { return r.Expires < now.Unix() })
		if !edit(d.Challenges) {
			return nil
		}
		d.Version = challengesVersion
		var raw []byte
		for {
			if raw, err = json.Marshal(d); err != nil {
				return err
			}
			if len(raw) <= maxChallengeBytes || len(d.Challenges) <= 1 {
				break
			}
			for range len(d.Challenges)/8 + 1 {
				dropSoonest(d.Challenges, "")
			}
		}
		data := maps.Clone(snap.Data)
		if data == nil {
			data = map[string][]byte{}
		}
		data[challengesKey] = raw
		if err = cs.b.Save(ctx, snap, data); err == nil {
			return nil
		}
		if !errors.Is(err, store.ErrConflict) {
			break
		}
	}
	cs.log.Error("auth: the shared passkey challenges cannot be used", "err", err)
	return ErrUnavailable
}

// count is the number of records of account.
func count(m map[string]challengeRecord, account string) int {
	n := 0
	for _, r := range m {
		if r.Account == account {
			n++
		}
	}
	return n
}

// dropSoonest removes the record that expires soonest, of account or, with "",
// of any.
func dropSoonest(m map[string]challengeRecord, account string) {
	var name string
	var at int64
	for k, r := range m {
		if (account == "" || r.Account == account) && (name == "" || r.Expires < at) {
			name, at = k, r.Expires
		}
	}
	delete(m, name)
}
