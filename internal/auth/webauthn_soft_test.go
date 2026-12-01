package auth

// A software authenticator for the passkey tests: an ECDSA P-256 key that
// builds the attestation object and assertions a browser would hand back, with
// every field a test may want to get wrong.

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/fxamacker/cbor/v2"

	"github.com/QuanBlue/k9w/internal/store"
)

const (
	flagUP = 0x01
	flagUV = 0x04
	flagAT = 0x40
)

type softKey struct {
	t    *testing.T
	priv *ecdsa.PrivateKey
	id   []byte
	// counter is the signature counter sent with the next response.
	counter uint32
	origin  string
	rpID    string
	flags   byte
	// pad adds that many bytes to the public key, in an entry a verifier ignores.
	pad int
}

func newSoftKey(t *testing.T) *softKey {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 32)
	if _, err := rand.Read(id); err != nil {
		t.Fatal(err)
	}
	return &softKey{t: t, priv: priv, id: id, origin: testOrigin, rpID: "k9w.example.test", flags: flagUP | flagUV}
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// options is the part of a begin response the authenticator reads.
type options struct {
	PublicKey struct {
		Challenge string `json:"challenge"`
		RPID      string `json:"rpId"`
		RP        struct {
			ID string `json:"id"`
		} `json:"rp"`
		User struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"user"`
		Timeout          int    `json:"timeout"`
		Attestation      string `json:"attestation"`
		UserVerification string `json:"userVerification"`
		Selection        struct {
			ResidentKey      string `json:"residentKey"`
			UserVerification string `json:"userVerification"`
		} `json:"authenticatorSelection"`
		AllowCredentials []struct {
			ID string `json:"id"`
		} `json:"allowCredentials"`
		ExcludeCredentials []struct {
			ID string `json:"id"`
		} `json:"excludeCredentials"`
	} `json:"publicKey"`
	PasswordRequired bool `json:"passwordRequired"`
}

func parseOptions(t *testing.T, rr *httptest.ResponseRecorder) options {
	t.Helper()
	var o options
	if rr.Code != 200 {
		t.Fatalf("begin: %d %s", rr.Code, rr.Body)
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &o); err != nil || o.PublicKey.Challenge == "" {
		t.Fatalf("options %s: %v", rr.Body, err)
	}
	return o
}

func (k *softKey) clientData(typ, challenge string) []byte {
	b, err := json.Marshal(map[string]any{"type": typ, "challenge": challenge, "origin": k.origin, "crossOrigin": false})
	if err != nil {
		k.t.Fatal(err)
	}
	return b
}

func (k *softKey) authData(flags byte) []byte {
	h := sha256.Sum256([]byte(k.rpID))
	out := append(h[:], flags)
	return binary.BigEndian.AppendUint32(out, k.counter)
}

// publicKey is the COSE form of the key.
func (k *softKey) publicKey() []byte {
	point, err := k.priv.PublicKey.Bytes() // 0x04 || X || Y
	if err != nil {
		k.t.Fatal(err)
	}
	em, err := cbor.CTAP2EncOptions().EncMode()
	if err != nil {
		k.t.Fatal(err)
	}
	m := map[int]any{1: 2, 3: -7, -1: 1, -2: point[1:33], -3: point[33:]}
	if k.pad > 0 {
		m[-99] = make([]byte, k.pad)
	}
	b, err := em.Marshal(m)
	if err != nil {
		k.t.Fatal(err)
	}
	return b
}

func credentialJSON(id []byte, response map[string]any) string {
	b, _ := json.Marshal(map[string]any{
		"id": b64(id), "rawId": b64(id), "type": "public-key",
		"clientExtensionResults": map[string]any{}, "response": response,
	})
	return string(b)
}

// attest answers registration options: navigator.credentials.create.
func (k *softKey) attest(o options) string {
	ad := k.authData(k.flags | flagAT)
	ad = append(ad, make([]byte, 16)...) // AAGUID
	ad = binary.BigEndian.AppendUint16(ad, uint16(len(k.id)))
	ad = append(ad, k.id...)
	ad = append(ad, k.publicKey()...)
	obj, err := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": ad})
	if err != nil {
		k.t.Fatal(err)
	}
	return credentialJSON(k.id, map[string]any{
		"clientDataJSON":    b64(k.clientData("webauthn.create", o.PublicKey.Challenge)),
		"attestationObject": b64(obj),
		"transports":        []string{"internal", "made-up"},
	})
}

// assert answers request options: navigator.credentials.get.
func (k *softKey) assert(o options) string {
	return k.assertType(o, "webauthn.get")
}

func (k *softKey) assertType(o options, typ string) string {
	cd := k.clientData(typ, o.PublicKey.Challenge)
	ad := k.authData(k.flags)
	cdh := sha256.Sum256(cd)
	digest := sha256.Sum256(append(append([]byte{}, ad...), cdh[:]...))
	sig, err := k.priv.Sign(rand.Reader, digest[:], crypto.SHA256)
	if err != nil {
		k.t.Fatal(err)
	}
	return credentialJSON(k.id, map[string]any{
		"clientDataJSON": b64(cd), "authenticatorData": b64(ad), "signature": b64(sig),
	})
}

// --- browser helpers ------------------------------------------------------

func assertionBody(cred string) string { return `{"credential":` + cred + `}` }

func registerBody(label, cred, password string) string {
	m := map[string]any{"label": label, "credential": json.RawMessage(cred)}
	if password != "" {
		m["password"] = password
	}
	b, _ := json.Marshal(m)
	return string(b)
}

const (
	pathRegisterBegin  = "/api/auth/webauthn/register/begin"
	pathRegisterFinish = "/api/auth/webauthn/register/finish"
	pathLoginBegin     = "/api/auth/webauthn/login/begin"
	pathLoginFinish    = "/api/auth/webauthn/login/finish"
	pathStepUpBegin    = "/api/auth/webauthn/stepup/begin"
	pathStepUpFinish   = "/api/auth/webauthn/stepup/finish"
	pathCredentials    = "/api/auth/webauthn/credentials"
	pathRename         = "/api/auth/webauthn/credentials/rename"
	pathDelete         = "/api/auth/webauthn/credentials/delete"
)

// register adds k as a passkey from b, whatever b is (enrollment or signed in).
func (b *browser) register(k *softKey, label, password string) *httptest.ResponseRecorder {
	b.h.t.Helper()
	o := parseOptions(b.h.t, b.post(pathRegisterBegin, `{}`))
	return b.post(pathRegisterFinish, registerBody(label, k.attest(o), password))
}

// passkeyLogin finishes a pending login with k.
func (b *browser) passkeyLogin(k *softKey) *httptest.ResponseRecorder {
	b.h.t.Helper()
	o := parseOptions(b.h.t, b.post(pathLoginBegin, `{}`))
	return b.post(pathLoginFinish, assertionBody(k.assert(o)))
}

// addPasskey stores k for a user directly, as an earlier registration would.
func (h *harness) addPasskey(name string, k *softKey, label string) string {
	h.t.Helper()
	u := h.user(name)
	p, err := sealPasskey(h.keys.TOTP, u, passkeyData{
		Label: label, CredentialID: k.id, PublicKey: k.publicKey(), SignCount: k.counter,
		Flags: k.flags, RPID: k.rpID, Created: h.clock.Now().UTC(),
	})
	if err != nil {
		h.t.Fatal(err)
	}
	h.update(name, func(u *store.User) { u.Passkeys = append(u.Passkeys, p) })
	h.svc.invalidate(name)
	return p.ID
}
