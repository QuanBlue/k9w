package auth

// Passkeys (WebAuthn) are a second factor equal to TOTP (ADR 0013). The
// password stays the first factor: there is no passwordless login, and no
// ceremony starts without a cookie that proves the password was accepted.
//
// This file holds the relying party, the challenges, the stored credentials and
// their verification; webauthn_handlers.go is the HTTP side.

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/protocol/webauthncose"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/QuanBlue/k9w/internal/store"
)

const (
	// MaxPasskeys is how many passkeys an account may register.
	MaxPasskeys = 10
	// passkeyRecordOverhead is what the JSON of a passkey adds to its ID and data,
	// and what the first one adds to a record (recovery codes), rounded up.
	passkeyRecordOverhead = 1 << 10
	// maxPasskeyLabel bounds the name a user gives a passkey, in characters.
	maxPasskeyLabel = 64
	// passkeyChallengeTTL is how long a challenge can be answered.
	passkeyChallengeTTL = 2 * time.Minute
	// maxChallenges bounds the challenges waiting for an answer.
	maxChallenges = 4096
	// maxPasskeyBody bounds the body of a request that carries what the
	// authenticator returned.
	maxPasskeyBody = 16 << 10
	// maxCredentialID is the longest credential ID the specification allows.
	maxCredentialID = 1023
	// maxPublicKey bounds a stored public key. An RSA key of 8192 bits takes
	// about 1 KiB. The key arrives from the client and goes into the users
	// Secret, which holds 1 MiB for everyone.
	maxPublicKey = 2048
)

// --- relying party --------------------------------------------------------

// relyingParty is what this server is to an authenticator. wa is nil when
// passkeys cannot work at the external URL, and reason then says why.
type relyingParty struct {
	wa     *webauthn.WebAuthn
	id     string
	reason string
}

// newRelyingParty derives the relying party from the external origin
// (CheckOrigin's canonical form): the RP ID is its host name, without the port
// and, under a base path, without the path; the only accepted origin is the
// origin itself.
func newRelyingParty(origin string) relyingParty {
	const byName = "open k9w by a host name (http://localhost:PORT works) and set --external-url to match"
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" {
		return relyingParty{reason: "passkeys cannot be used: the external URL has no host name"}
	}
	host := strings.ToLower(u.Hostname())
	if net.ParseIP(host) != nil {
		return relyingParty{reason: "passkeys need a host name, because browsers refuse them for an IP address: " + byName}
	}
	if u.Scheme != "https" && host != "localhost" {
		return relyingParty{reason: "passkeys need HTTPS (plain HTTP works only on localhost)"}
	}
	wa, err := webauthn.New(&webauthn.Config{
		RPID:                  host,
		RPDisplayName:         "k9w",
		RPOrigins:             []string{origin},
		AttestationPreference: protocol.PreferNoAttestation,
	})
	if err != nil {
		return relyingParty{reason: "passkeys cannot be used with the host name " + host + ": use a fully qualified domain name, or localhost"}
	}
	return relyingParty{wa: wa, id: host}
}

// PasskeysUnavailable says why passkeys cannot be used on this server; it is
// empty when they can.
func (s *Service) PasskeysUnavailable() string { return s.rp.reason }

// --- stored credentials ---------------------------------------------------

// passkeyData is what is sealed in store.Passkey.Data.
type passkeyData struct {
	Label        string   `json:"label"`
	CredentialID []byte   `json:"credentialId"`
	PublicKey    []byte   `json:"publicKey"`
	SignCount    uint32   `json:"signCount"`
	AAGUID       []byte   `json:"aaguid,omitempty"`
	Transports   []string `json:"transports,omitempty"`
	// Flags is the authenticator data's flag byte, which later assertions must
	// agree with (backup eligibility never changes).
	Flags uint8 `json:"flags"`
	// RPID is the host name the passkey was made for. It works nowhere else.
	RPID     string    `json:"rpId"`
	Created  time.Time `json:"created"`
	LastUsed time.Time `json:"lastUsed,omitzero"`
	// Suspect is when the signature counter went backwards: the passkey may
	// have been copied, and it is refused from then on.
	Suspect time.Time `json:"suspect,omitzero"`
}

// verifiedUser reports whether the authenticator has ever verified its user
// (PIN, fingerprint, face) with this passkey: it did at registration or at a
// later use.
func (k passkeyData) verifiedUser() bool {
	return protocol.AuthenticatorFlags(k.Flags).HasUserVerified()
}

// passkey is an opened stored credential.
type passkey struct {
	id string
	passkeyData
}

// passkeyID names a credential in the record, the API and (shortened) the logs.
func passkeyID(credentialID []byte) string {
	h := sha256.Sum256(credentialID)
	return hex.EncodeToString(h[:16])
}

// shortID is all of a credential's identity that is ever logged.
func shortID(id string) string { return id[:min(len(id), 8)] }

// Passkeys at rest, like TOTP secrets: "v1:" + base64(nonce || AES-256-GCM
// ciphertext) under the same key. The additional data binds the ciphertext to
// the account and the credential, so one copied into another record, or under
// another ID, does not open. The seal is what keeps someone who can write the
// users file, but cannot read the keys, from adding a passkey of their own.
const passkeyEncPrefix = "v1:"

var errPasskeyDecrypt = errors.New("auth: cannot decrypt passkey")

func passkeyAAD(u store.User, id string) []byte {
	return []byte("k9w/webauthn/v1\x00" + u.Username + "\x00" + u.ID + "\x00" + id)
}

func sealPasskey(key []byte, u store.User, d passkeyData) (store.Passkey, error) {
	if len(key) != store.KeySize {
		return store.Passkey{}, errors.New("auth: TOTP key must be 32 bytes")
	}
	pt, err := json.Marshal(d)
	if err != nil {
		return store.Passkey{}, err
	}
	id := passkeyID(d.CredentialID)
	ct, err := store.Seal(key, passkeyAAD(u, id), pt)
	if err != nil {
		return store.Passkey{}, err
	}
	return store.Passkey{ID: id, Data: passkeyEncPrefix + base64.RawStdEncoding.EncodeToString(ct)}, nil
}

func openPasskey(key []byte, u store.User, p store.Passkey) (passkey, error) {
	if len(key) != store.KeySize {
		return passkey{}, errPasskeyDecrypt
	}
	enc, ok := strings.CutPrefix(p.Data, passkeyEncPrefix)
	if !ok {
		return passkey{}, errPasskeyDecrypt
	}
	raw, err := base64.RawStdEncoding.DecodeString(enc)
	if err != nil {
		return passkey{}, errPasskeyDecrypt
	}
	pt, err := store.Open(key, passkeyAAD(u, p.ID), raw)
	if err != nil {
		return passkey{}, errPasskeyDecrypt
	}
	out := passkey{id: p.ID}
	if json.Unmarshal(pt, &out.passkeyData) != nil || len(out.CredentialID) == 0 || passkeyID(out.CredentialID) != p.ID {
		return passkey{}, errPasskeyDecrypt
	}
	return out, nil
}

// usablePasskeys are the passkeys of u that can answer a challenge here: those
// that open, were made for this host name and are not suspected to be copied.
func (s *Service) usablePasskeys(u store.User) []passkey {
	if s.rp.wa == nil {
		return nil
	}
	var out []passkey
	for _, p := range u.Passkeys {
		k, err := openPasskey(s.keys.TOTP, u, p)
		if err != nil {
			s.log.Error("auth: cannot decrypt a passkey; was totp-key replaced?", "user", u.Username, "passkey", shortID(p.ID))
			continue
		}
		if k.RPID == s.rp.id && k.Suspect.IsZero() {
			out = append(out, k)
		}
	}
	return out
}

func (k passkey) credential() webauthn.Credential {
	tr := make([]protocol.AuthenticatorTransport, len(k.Transports))
	for i, t := range k.Transports {
		tr[i] = protocol.AuthenticatorTransport(t)
	}
	return webauthn.Credential{
		ID: k.CredentialID, PublicKey: k.PublicKey, Transport: tr,
		Flags:         webauthn.NewCredentialFlags(protocol.AuthenticatorFlags(k.Flags)),
		Authenticator: webauthn.Authenticator{AAGUID: k.AAGUID, SignCount: k.SignCount},
	}
}

// knownTransports keeps the transport hints of the specification; the rest of
// what a client claims is dropped.
func knownTransports(in []protocol.AuthenticatorTransport) []string {
	var out []string
	for _, t := range in {
		switch s := string(t); s {
		case "usb", "nfc", "ble", "smart-card", "hybrid", "internal":
			if !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
	}
	return out
}

// waUser is an account as the library sees it.
type waUser struct {
	name  string
	id    []byte
	creds []webauthn.Credential
}

func (u waUser) WebAuthnID() []byte                         { return u.id }
func (u waUser) WebAuthnName() string                       { return u.name }
func (u waUser) WebAuthnDisplayName() string                { return u.name }
func (u waUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }

// userHandle is the opaque account identifier an authenticator is given. It is
// stable for the life of the account and differs for a later account of the
// same name.
func userHandle(u store.User) []byte {
	h := sha256.Sum256([]byte("k9w/webauthn-user/v1\x00" + u.Username + "\x00" + u.ID))
	return h[:]
}

func newWAUser(u store.User, keys []passkey) waUser {
	out := waUser{name: u.Username, id: userHandle(u)}
	for _, k := range keys {
		out.creds = append(out.creds, k.credential())
	}
	return out
}

// cleanLabel validates the name a user gives a passkey.
func cleanLabel(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" || !utf8.ValidString(s) || utf8.RuneCountInString(s) > maxPasskeyLabel {
		return "", false
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return "", false
		}
	}
	return s, true
}

// --- challenges -----------------------------------------------------------

type ceremony uint8

const (
	ceremonyRegister ceremony = iota + 1
	ceremonyLogin
	ceremonyStepUp
)

type challengeKey struct {
	// sid is the session (or pending login) the challenge was made for.
	sid     string
	purpose ceremony
}

type challenge struct {
	data    webauthn.SessionData
	user    string
	uid     string
	epoch   uint64
	expires time.Time
}

// answers reports whether c can be answered now by the login of p.
func (c challenge) answers(p payload, now time.Time) bool {
	return now.Before(c.expires) && c.user == p.User && c.uid == p.UID && c.epoch == p.Epoch
}

// challengeKeeper holds the challenges waiting for an answer: in memory
// (challengeStore) or, with Options.Shared, where every replica reads them
// (sharedChallengeStore). A challenge is answered at most once.
type challengeKeeper interface {
	// put stores c, replacing the challenge of the same session and purpose.
	put(ctx context.Context, k challengeKey, c challenge, now time.Time) error
	// take removes and returns the challenge for k and the account of p.
	// Whatever the answer, it cannot be asked for again.
	take(ctx context.Context, k challengeKey, p payload, now time.Time) (challenge, bool, error)
}

// challengeStore holds the challenges in memory: a restart only means starting
// again.
type challengeStore struct {
	mu  sync.Mutex
	max int
	m   map[challengeKey]challenge
}

func newChallengeStore(max int) *challengeStore {
	return &challengeStore{max: max, m: map[challengeKey]challenge{}}
}

// put drops the expired challenges when full, then the one that expires
// soonest.
func (cs *challengeStore) put(_ context.Context, k challengeKey, c challenge, now time.Time) error {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if _, ok := cs.m[k]; !ok && len(cs.m) >= cs.max {
		var soonest challengeKey
		var at time.Time
		for key, v := range cs.m {
			if !now.Before(v.expires) {
				delete(cs.m, key)
			} else if at.IsZero() || v.expires.Before(at) {
				soonest, at = key, v.expires
			}
		}
		if len(cs.m) >= cs.max {
			delete(cs.m, soonest)
		}
	}
	cs.m[k] = c
	return nil
}

func (cs *challengeStore) take(_ context.Context, k challengeKey, p payload, now time.Time) (challenge, bool, error) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	c, ok := cs.m[k]
	delete(cs.m, k)
	if !ok || !c.answers(p, now) {
		return challenge{}, false, nil
	}
	return c, true, nil
}

// --- verification ---------------------------------------------------------

var (
	errClonedPasskey = errors.New("auth: passkey signature counter went backwards")
	errNotVerified   = errors.New("auth: the authenticator did not verify the user")
	errNoSuchPasskey = errors.New("auth: passkey is not registered")
)

// beginAssertion makes the options for navigator.credentials.get and remembers
// the challenge.
func (s *Service) beginAssertion(ctx context.Context, u store.User, p payload, purpose ceremony, now time.Time) (protocol.PublicKeyCredentialRequestOptions, error) {
	keys := s.usablePasskeys(u)
	if len(keys) == 0 {
		return protocol.PublicKeyCredentialRequestOptions{}, errNoPasskey
	}
	// A step-up opens exec, Secrets and administration: the authenticator
	// must verify the user. At sign-in the password is the other factor, and a
	// passkey that never verified its user (an older registration with a key
	// without a PIN) still signs in, but earns no step-up.
	uv := protocol.VerificationRequired
	if purpose == ceremonyLogin && slices.ContainsFunc(keys, func(k passkey) bool { return !k.verifiedUser() }) {
		uv = protocol.VerificationPreferred
	}
	opts, data, err := s.rp.wa.BeginLogin(newWAUser(u, keys), webauthn.WithUserVerification(uv))
	if err != nil {
		return protocol.PublicKeyCredentialRequestOptions{}, err
	}
	opts.Response.Timeout = int(passkeyChallengeTTL / time.Millisecond)
	if err := s.challenges.put(ctx, challengeKey{p.SID, purpose}, challenge{data: *data, user: p.User, uid: p.UID, epoch: p.Epoch, expires: now.Add(passkeyChallengeTTL)}, now); err != nil {
		return protocol.PublicKeyCredentialRequestOptions{}, err
	}
	return opts.Response, nil
}

// verifyAssertion checks what the authenticator returned for challenge c and
// records the new signature counter, both inside the compare-and-swap that
// writes the account: of two concurrent assertions with the same counter only
// one passes. It returns the account, the ID of the passkey the response
// names (empty when it names none) and whether the authenticator verified the
// user.
//
// The library checks the challenge, the origin, the RP ID hash, the user
// presence flag, the signature and that the credential is the account's. User
// verification is required for a step-up and for a passkey that has ever
// verified its user. A counter that did not move forward is refused here (the
// library only marks it) and marks the passkey suspect: whoever holds the other
// copy cannot use it either, and every session of the account ends. An
// authenticator without a counter reports 0 every time and passes.
func (s *Service) verifyAssertion(ctx context.Context, p payload, c challenge, response []byte, purpose ceremony, now time.Time) (u store.User, id string, verified bool, err error) {
	parsed, perr := protocol.ParseCredentialRequestResponseBytes(response)
	if perr != nil {
		return store.User{}, "", false, errWrongCode
	}
	id = passkeyID(parsed.RawID)
	verified = parsed.Response.AuthenticatorData.Flags.HasUserVerified()
	cloned := false
	u, err = s.users.Update(ctx, p.User, func(u *store.User) error {
		cloned = false
		if u.Disabled || !p.matches(*u) {
			return errStale
		}
		i := slices.IndexFunc(u.Passkeys, func(k store.Passkey) bool { return k.ID == id })
		if i < 0 {
			return errNoSuchPasskey
		}
		keys := s.usablePasskeys(*u)
		j := slices.IndexFunc(keys, func(k passkey) bool { return k.id == id })
		if j < 0 {
			if k, oerr := openPasskey(s.keys.TOTP, *u, u.Passkeys[i]); oerr == nil && !k.Suspect.IsZero() {
				return errClonedPasskey
			}
			return errNoSuchPasskey
		}
		if !verified && (purpose == ceremonyStepUp || keys[j].verifiedUser()) {
			return errNotVerified
		}
		cred, verr := s.rp.wa.ValidateLogin(newWAUser(*u, keys), c.data, parsed)
		if verr != nil {
			return errWrongCode
		}
		d := keys[j].passkeyData
		if cred.Authenticator.CloneWarning {
			cloned = true
			d.Suspect = now.UTC()
			u.SessionEpoch++
		} else {
			d.SignCount = cred.Authenticator.SignCount
			flags := cred.Flags.ProtocolValue()
			// Once verified, always required. The library keeps the flags of
			// the registration, so a first verification is noted here.
			if verified || keys[j].verifiedUser() {
				flags |= protocol.FlagUserVerified
			}
			d.Flags = uint8(flags)
			d.LastUsed = now.UTC()
		}
		sealed, serr := sealPasskey(s.keys.TOTP, *u, d)
		if serr != nil {
			return serr
		}
		u.Passkeys[i] = sealed
		return nil
	})
	if errors.Is(err, store.ErrNotFound) {
		err = errStale
	}
	if err == nil {
		s.invalidate(p.User)
		if cloned {
			err = errClonedPasskey
		}
	}
	return u, id, verified, err
}

// --- registration ---------------------------------------------------------

// credentialAlgorithms are the signature algorithms k9w accepts: the three the
// specification recommends.
func credentialAlgorithms() []protocol.CredentialParameter {
	out := []protocol.CredentialParameter{}
	for _, a := range []webauthncose.COSEAlgorithmIdentifier{webauthncose.AlgES256, webauthncose.AlgEdDSA, webauthncose.AlgRS256} {
		out = append(out, protocol.CredentialParameter{Type: protocol.PublicKeyCredentialType, Algorithm: a})
	}
	return out
}

// beginRegistration makes the options for navigator.credentials.create and
// remembers the challenge.
func (s *Service) beginRegistration(ctx context.Context, u store.User, p payload, now time.Time) (protocol.PublicKeyCredentialCreationOptions, error) {
	keys := s.usablePasskeys(u)
	user := newWAUser(u, keys)
	exclude := make([]protocol.CredentialDescriptor, len(user.creds))
	for i, c := range user.creds {
		exclude[i] = c.Descriptor()
	}
	opts, data, err := s.rp.wa.BeginRegistration(user,
		webauthn.WithConveyancePreference(protocol.PreferNoAttestation),
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			ResidentKey:        protocol.ResidentKeyRequirementDiscouraged,
			RequireResidentKey: protocol.ResidentKeyNotRequired(),
			UserVerification:   protocol.VerificationRequired,
		}),
		webauthn.WithExclusions(exclude),
		webauthn.WithCredentialParameters(credentialAlgorithms()),
	)
	if err != nil {
		return protocol.PublicKeyCredentialCreationOptions{}, err
	}
	opts.Response.Timeout = int(passkeyChallengeTTL / time.Millisecond)
	if err := s.challenges.put(ctx, challengeKey{p.SID, ceremonyRegister}, challenge{data: *data, user: p.User, uid: p.UID, epoch: p.Epoch, expires: now.Add(passkeyChallengeTTL)}, now); err != nil {
		return protocol.PublicKeyCredentialCreationOptions{}, err
	}
	return opts.Response, nil
}

// verifyRegistration checks a new credential against challenge c and returns
// what to store. Attestation is not asked for and not trusted: k9w accepts any
// authenticator.
func (s *Service) verifyRegistration(u store.User, c challenge, response []byte, label string, now time.Time) (passkeyData, error) {
	parsed, err := protocol.ParseCredentialCreationResponseBytes(response)
	if err != nil {
		return passkeyData{}, errWrongCode
	}
	cred, err := s.rp.wa.CreateCredential(newWAUser(u, nil), c.data, parsed)
	if err != nil || len(cred.ID) == 0 || len(cred.ID) > maxCredentialID || len(cred.PublicKey) > maxPublicKey {
		return passkeyData{}, errWrongCode
	}
	return passkeyData{
		Label: label, CredentialID: cred.ID, PublicKey: cred.PublicKey, SignCount: cred.Authenticator.SignCount,
		AAGUID: cred.Authenticator.AAGUID, Transports: knownTransports(cred.Transport),
		Flags: uint8(cred.Flags.ProtocolValue()), RPID: s.rp.id, Created: now.UTC(),
	}, nil
}

// passkeyTaken reports whether a credential ID is registered to any account.
// The specification asks the server to refuse registering one twice. The check
// is not atomic across accounts, which is harmless: an assertion is only ever
// checked against the account that is signing in.
func (s *Service) passkeyTaken(ctx context.Context, id string) (bool, error) {
	us, err := s.users.List(ctx)
	if err != nil {
		return false, err
	}
	for _, u := range us {
		if slices.ContainsFunc(u.Passkeys, func(k store.Passkey) bool { return k.ID == id }) {
			return true, nil
		}
	}
	return false, nil
}
