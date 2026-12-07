package backup

// The encrypted envelope of a .k9wb file.
//
//	magic      8 bytes  0x89 'K' '9' 'W' 'B' '\r' '\n' 0x1a
//	version    1 byte   FormatVersion
//	length     4 bytes  big endian, length of the header
//	header     JSON     header (below), plain text
//	body       chunks   the tar archive, encrypted
//
// The body is encrypted with a random 256-bit file key. The header carries the
// file key wrapped once per recipient ("stanza"). Two kinds: "passphrase"
// (argon2id, 64 MiB, t=3, then XChaCha20-Poly1305), and "X25519" (a public
// key, as age's X25519 recipient; x25519.go) for the scheduled backups. A
// file has one passphrase stanza or 1 to 16 X25519 stanzas, never both. The
// body only depends on the file key.
//
// The body is the STREAM construction (Hoang, Reyhanitabar, Rogaway,
// Vizár, 2015), as age uses it: chunks of ChunkSize bytes of plaintext, each
// sealed with XChaCha20-Poly1305 under a key derived from the file key, with
// the nonce prefix (16 random bytes of the header) || chunk counter (7 bytes)
// || last flag (1 byte). Moving, dropping or repeating a chunk changes its
// counter; cutting the file after a chunk leaves no chunk sealed as the last.
// The additional data of every chunk is the SHA-256 of everything before the
// body, so a header that was changed (other parameters, another stanza)
// fails at the first chunk.

import (
	"bufio"
	"bytes"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime/debug"
	"unicode"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/text/unicode/norm"
)

// FormatVersion is the version of the envelope this build writes and reads.
const FormatVersion = 1

// magic starts every backup file. The high byte and the CR LF / ^Z catch a
// transfer that changed line endings, like PNG's signature.
var magic = [8]byte{0x89, 'K', '9', 'W', 'B', '\r', '\n', 0x1a}

const (
	// ChunkSize is the plaintext size of a body chunk: a reader or writer
	// holds one chunk, never the whole file.
	ChunkSize = 1 << 20
	// maxHeader bounds the header a reader accepts.
	maxHeader = 64 << 10
	// MinPassphrase is the shortest passphrase accepted.
	MinPassphrase = 16
	// maxPassphrase bounds what is fed to argon2id.
	maxPassphrase = 1024
	tagSize       = chacha20poly1305.Overhead
	noncePrefix   = 16
	fileKeySize   = 32
)

// The argon2id parameters of a new passphrase stanza, and the bounds a reader
// accepts. The header is not authenticated before the derivation, so a
// crafted file chooses them: they stay near what this build writes (twice at
// most), and a header holds one passphrase stanza (as age does for scrypt),
// so that opening a file in a pod (the CLI, the admin console's import) costs
// at most 128 MiB once.
const (
	argonTime      = 3
	argonMemoryKiB = 64 << 10
	argonThreads   = 4
	maxArgonTime   = 4
	maxArgonMemKiB = 128 << 10
	minArgonMemKiB = 8 << 10
	maxArgonThread = 8
)

// Errors of the envelope. Compare with errors.Is.
var (
	ErrNotBackup  = errors.New("backup: not a k9w backup file")
	ErrNewFormat  = errors.New("backup: the file was written by a newer k9w (format version)")
	ErrPassphrase = errors.New("backup: wrong passphrase, or the file header was changed")
	ErrNoMatch    = errors.New("backup: the file is not encrypted for this key or passphrase")
	ErrTampered   = errors.New("backup: the file was changed or is damaged")
	ErrTruncated  = errors.New("backup: the file is cut short")
	ErrWeakPass   = fmt.Errorf("backup: the passphrase must have at least %d characters", MinPassphrase)
)

// randRead is crypto/rand.Read; a var so a test can make it fail.
var randRead = rand.Read

// header is the plain part after the fixed prefix.
type header struct {
	Cipher     string   `json:"cipher"`
	ChunkSize  int      `json:"chunkSize"`
	Nonce      []byte   `json:"nonce"`
	Recipients []stanza `json:"recipients"`
}

const cipherName = "xchacha20poly1305-stream"

// stanza is the file key wrapped for one recipient. Fields not used by a kind
// stay empty.
type stanza struct {
	Type string `json:"type"`
	// passphrase
	KDF       string `json:"kdf,omitempty"`
	Salt      []byte `json:"salt,omitempty"`
	Time      uint32 `json:"time,omitempty"`
	MemoryKiB uint32 `json:"memoryKiB,omitempty"`
	Threads   uint8  `json:"threads,omitempty"`
	// X25519: the ephemeral public key
	Share []byte `json:"share,omitempty"`
	// passphrase
	Nonce []byte `json:"nonce,omitempty"`
	// every kind
	Key []byte `json:"key"`
}

// Recipient wraps the file key of a new file.
type Recipient interface {
	wrap(fileKey []byte) (stanza, error)
}

// Identity unwraps the file key of an existing file. unwrap returns ErrNoMatch
// for a stanza of another kind.
type Identity interface {
	unwrap(s stanza) ([]byte, error)
}

// Passphrase is a Recipient and an Identity.
type Passphrase struct {
	pass []byte
	// params of new stanzas; tests lower the cost.
	time, memKiB uint32
}

// minDistinct is how many different characters a new passphrase needs, so
// that "aaaaaaaaaaaaaaaa" or sixteen spaces cannot protect a file that holds
// every key.
const minDistinct = 6

// ErrTrivialPass: a new passphrase that repeats the same few characters.
var ErrTrivialPass = fmt.Errorf("backup: the passphrase repeats the same few characters; use at least %d different ones", minDistinct)

// NewExportPassphrase is NewPassphrase for a file being made: it also refuses
// a trivially repetitive one. Opening a file takes any passphrase of the
// minimum length, so that older backups stay readable.
func NewExportPassphrase(p string) (*Passphrase, error) {
	pass, err := NewPassphrase(p)
	if err != nil {
		return nil, err
	}
	seen := map[rune]bool{}
	for _, r := range norm.NFC.String(p) {
		if seen[unicode.ToLower(r)] = true; len(seen) >= minDistinct {
			return pass, nil
		}
	}
	return nil, ErrTrivialPass
}

// NewPassphrase checks the length of p (at least MinPassphrase characters).
// p is normalised to Unicode NFC first: the same phrase typed on systems that
// compose accents differently (é as one code point or e + ´) opens the file.
func NewPassphrase(p string) (*Passphrase, error) {
	p = norm.NFC.String(p)
	if len([]rune(p)) < MinPassphrase {
		return nil, ErrWeakPass
	}
	if len(p) > maxPassphrase {
		return nil, fmt.Errorf("backup: the passphrase is longer than %d bytes", maxPassphrase)
	}
	return &Passphrase{pass: []byte(p), time: argonTime, memKiB: argonMemoryKiB}, nil
}

const passAAD = "k9w-backup/v1 passphrase"

// kek derives the key that wraps the file key, then hands argon2's memory
// back to the OS at once. A restore derives twice (the backup, then the safety
// backup) inside a pod whose memory limit it shares with the running server;
// without this the garbage of the first derivation is still resident during
// the second, and the process was OOM-killed on kind in the middle of a
// restore (192 MiB limit).
func kek(pass []byte, s stanza) []byte {
	k := argon2.IDKey(pass, s.Salt, s.Time, s.MemoryKiB, s.Threads, 32)
	debug.FreeOSMemory()
	return k
}

func (p *Passphrase) wrap(fileKey []byte) (stanza, error) {
	s := stanza{Type: "passphrase", KDF: "argon2id", Salt: make([]byte, 16), Time: p.time, MemoryKiB: p.memKiB, Threads: argonThreads, Nonce: make([]byte, chacha20poly1305.NonceSizeX)}
	if _, err := randRead(s.Salt); err != nil {
		return s, err
	}
	if _, err := randRead(s.Nonce); err != nil {
		return s, err
	}
	aead, err := chacha20poly1305.NewX(kek(p.pass, s))
	if err != nil {
		return s, err
	}
	s.Key = aead.Seal(nil, s.Nonce, fileKey, []byte(passAAD))
	return s, nil
}

func (p *Passphrase) unwrap(s stanza) ([]byte, error) {
	if s.Type != "passphrase" {
		return nil, ErrNoMatch
	}
	if s.KDF != "argon2id" || len(s.Salt) < 16 || len(s.Salt) > 64 || len(s.Nonce) != chacha20poly1305.NonceSizeX ||
		s.Time < 1 || s.Time > maxArgonTime || s.MemoryKiB < minArgonMemKiB || s.MemoryKiB > maxArgonMemKiB ||
		s.Threads < 1 || s.Threads > maxArgonThread || len(s.Key) != fileKeySize+tagSize {
		return nil, fmt.Errorf("%w: unexpected passphrase parameters", ErrTampered)
	}
	aead, err := chacha20poly1305.NewX(kek(p.pass, s))
	if err != nil {
		return nil, err
	}
	k, err := aead.Open(nil, s.Nonce, s.Key, []byte(passAAD))
	if err != nil {
		return nil, ErrPassphrase
	}
	return k, nil
}

// checkRecipients refuses a mix a reader would refuse: a passphrase with any
// other recipient, or more than maxRecipients.
func checkRecipients(rs []Recipient) error {
	if len(rs) == 0 {
		return errors.New("backup: no recipient")
	}
	if len(rs) > maxRecipients {
		return fmt.Errorf("backup: at most %d recipients", maxRecipients)
	}
	for _, r := range rs {
		if _, ok := r.(*Passphrase); ok && len(rs) > 1 {
			return errors.New("backup: a passphrase cannot be combined with other recipients")
		}
	}
	return nil
}

// checkStanzas is the rule of a header: exactly one passphrase stanza and
// nothing else, or X25519 stanzas only, each strictly formed. The header is
// not authenticated before a stanza is opened, so a crafted one may not ask
// for more than one argon2 derivation, nor hide a passphrase next to the
// public keys of a scheduled backup.
func checkStanzas(ss []stanza) error {
	pass, x := 0, 0
	for _, s := range ss {
		switch s.Type {
		case "passphrase":
			pass++
			if s.Share != nil {
				return fmt.Errorf("%w: unexpected passphrase parameters", ErrTampered)
			}
		case x25519Type:
			x++
			if err := checkX25519(s); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%w: unknown recipient type", ErrTampered)
		}
	}
	switch {
	case pass > 1:
		return fmt.Errorf("%w: more than one passphrase stanza", ErrTampered)
	case pass == 1 && x > 0:
		return fmt.Errorf("%w: a passphrase stanza next to public keys", ErrTampered)
	}
	return nil
}

// payloadKey derives the key of the body chunks from the file key.
func payloadKey(fileKey, nonce []byte) ([]byte, error) {
	return hkdf.Key(sha256.New, fileKey, nonce, "k9w-backup/v1 payload", chacha20poly1305.KeySize)
}

// chunkNonce is prefix || counter (7 bytes, big endian) || last.
func chunkNonce(prefix []byte, counter uint64, last bool) []byte {
	n := make([]byte, chacha20poly1305.NonceSizeX)
	copy(n, prefix)
	var c [8]byte
	binary.BigEndian.PutUint64(c[:], counter)
	copy(n[noncePrefix:], c[1:])
	if last {
		n[len(n)-1] = 1
	}
	return n
}

// maxChunks keeps the 7-byte counter from wrapping.
const maxChunks = 1<<56 - 1

// writer encrypts the body.
type writer struct {
	w    io.Writer
	aead interface {
		Seal(dst, nonce, plaintext, ad []byte) []byte
	}
	prefix  []byte
	ad      []byte
	buf     []byte
	size    int
	counter uint64
	closed  bool
}

// Encrypt writes the header for the recipients to w and returns the writer of
// the body. Close writes the last chunk; without it the file is truncated and
// does not open.
func Encrypt(w io.Writer, recipients ...Recipient) (io.WriteCloser, error) {
	return encrypt(w, ChunkSize, recipients...)
}

func encrypt(w io.Writer, chunk int, recipients ...Recipient) (io.WriteCloser, error) {
	recipients = expand(recipients)
	if err := checkRecipients(recipients); err != nil {
		return nil, err
	}
	fileKey := make([]byte, fileKeySize)
	if _, err := randRead(fileKey); err != nil {
		return nil, err
	}
	h := header{Cipher: cipherName, ChunkSize: chunk, Nonce: make([]byte, noncePrefix)}
	if _, err := randRead(h.Nonce); err != nil {
		return nil, err
	}
	for _, r := range recipients {
		s, err := r.wrap(fileKey)
		if err != nil {
			return nil, err
		}
		h.Recipients = append(h.Recipients, s)
	}
	hb, err := json.Marshal(h)
	if err != nil {
		return nil, err
	}
	var pre bytes.Buffer
	pre.Write(magic[:])
	pre.WriteByte(FormatVersion)
	_ = binary.Write(&pre, binary.BigEndian, uint32(len(hb)))
	pre.Write(hb)
	if _, err := w.Write(pre.Bytes()); err != nil {
		return nil, err
	}
	ad := sha256.Sum256(pre.Bytes())
	pk, err := payloadKey(fileKey, h.Nonce)
	if err != nil {
		return nil, err
	}
	aead, err := chacha20poly1305.NewX(pk)
	if err != nil {
		return nil, err
	}
	return &writer{w: w, aead: aead, prefix: h.Nonce, ad: ad[:], size: chunk, buf: make([]byte, 0, chunk)}, nil
}

func (w *writer) Write(p []byte) (int, error) {
	if w.closed {
		return 0, errors.New("backup: write after close")
	}
	n := 0
	for len(p) > 0 {
		if len(w.buf) == w.size {
			// Full, and more follows: not the last chunk.
			if err := w.flush(false); err != nil {
				return n, err
			}
		}
		k := min(len(p), w.size-len(w.buf))
		w.buf = append(w.buf, p[:k]...)
		p = p[k:]
		n += k
	}
	return n, nil
}

func (w *writer) flush(last bool) error {
	if w.counter >= maxChunks {
		return errors.New("backup: file too large")
	}
	ct := w.aead.Seal(nil, chunkNonce(w.prefix, w.counter, last), w.buf, w.ad)
	w.counter++
	w.buf = w.buf[:0]
	_, err := w.w.Write(ct)
	return err
}

// Close writes the last chunk (possibly empty).
func (w *writer) Close() error {
	if w.closed {
		return nil
	}
	w.closed = true
	return w.flush(true)
}

// reader decrypts the body.
type reader struct {
	r    *bufio.Reader
	aead interface {
		Open(dst, nonce, ciphertext, ad []byte) ([]byte, error)
	}
	prefix  []byte
	ad      []byte
	size    int
	counter uint64
	// plain is what is left of the last chunk; it points into pbuf, which every
	// chunk is opened into in turn (a chunk is read only when plain is empty).
	plain []byte
	pbuf  []byte
	ct    []byte
	done  bool
	err   error
}

// Decrypt reads the header of r, unwraps the file key with id and returns the
// reader of the body. Every chunk is authenticated before any of its bytes is
// returned; the reader returns io.EOF only after the chunk sealed as the last,
// and an error for anything after it.
func Decrypt(r io.Reader, id Identity) (io.Reader, error) {
	br := bufio.NewReaderSize(r, 64<<10)
	var pre [13]byte
	if _, err := io.ReadFull(br, pre[:]); err != nil {
		return nil, ErrNotBackup
	}
	if !bytes.Equal(pre[:8], magic[:]) {
		return nil, ErrNotBackup
	}
	if pre[8] > FormatVersion {
		return nil, fmt.Errorf("%w %d; this k9w reads version %d", ErrNewFormat, pre[8], FormatVersion)
	}
	if pre[8] != FormatVersion {
		return nil, ErrNotBackup
	}
	n := binary.BigEndian.Uint32(pre[9:])
	if n == 0 || n > maxHeader {
		return nil, fmt.Errorf("%w: header of %d bytes", ErrTampered, n)
	}
	hb := make([]byte, n)
	if _, err := io.ReadFull(br, hb); err != nil {
		return nil, ErrTruncated
	}
	var h header
	dec := json.NewDecoder(bytes.NewReader(hb))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&h); err != nil {
		return nil, fmt.Errorf("%w: unreadable header", ErrTampered)
	}
	if h.Cipher != cipherName || len(h.Nonce) != noncePrefix || h.ChunkSize < 64 || h.ChunkSize > 16<<20 || len(h.Recipients) == 0 || len(h.Recipients) > maxRecipients {
		return nil, fmt.Errorf("%w: unexpected header", ErrTampered)
	}
	if err := checkStanzas(h.Recipients); err != nil {
		return nil, err
	}
	var fileKey []byte
	var firstErr error
	for _, s := range h.Recipients {
		k, err := id.unwrap(s)
		if err == nil {
			fileKey = k
			break
		}
		if firstErr == nil || errors.Is(firstErr, ErrNoMatch) {
			firstErr = err
		}
	}
	if fileKey == nil {
		return nil, firstErr
	}
	ad := sha256.New()
	ad.Write(pre[:])
	ad.Write(hb)
	pk, err := payloadKey(fileKey, h.Nonce)
	if err != nil {
		return nil, err
	}
	aead, err := chacha20poly1305.NewX(pk)
	if err != nil {
		return nil, err
	}
	return &reader{r: br, aead: aead, prefix: h.Nonce, ad: ad.Sum(nil), size: h.ChunkSize,
		ct: make([]byte, h.ChunkSize+tagSize), pbuf: make([]byte, 0, h.ChunkSize)}, nil
}

func (r *reader) Read(p []byte) (int, error) {
	for len(r.plain) == 0 {
		if r.err != nil {
			return 0, r.err
		}
		if r.done {
			return 0, io.EOF
		}
		r.err = r.next()
	}
	n := copy(p, r.plain)
	r.plain = r.plain[n:]
	return n, nil
}

// next reads and opens one chunk.
func (r *reader) next() error {
	n, err := io.ReadFull(r.r, r.ct)
	switch {
	case errors.Is(err, io.EOF):
		// No chunk at all after the previous one, which was not the last.
		return ErrTruncated
	case errors.Is(err, io.ErrUnexpectedEOF):
		// A short chunk can only be the last one.
	case err != nil:
		return err
	}
	last := n < len(r.ct)
	if !last {
		// A full chunk is the last one when nothing follows it.
		if _, perr := r.r.Peek(1); errors.Is(perr, io.EOF) {
			last = true
		} else if perr != nil {
			return perr
		}
	}
	if n < tagSize {
		return ErrTruncated
	}
	plain, oerr := r.aead.Open(r.pbuf[:0], chunkNonce(r.prefix, r.counter, last), r.ct[:n], r.ad)
	if oerr != nil {
		if last {
			// Either changed, or a chunk sealed as "not last" with the
			// rest of the file cut off.
			if _, e2 := r.aead.Open(nil, chunkNonce(r.prefix, r.counter, false), r.ct[:n], r.ad); e2 == nil {
				return ErrTruncated
			}
		}
		return fmt.Errorf("%w (chunk %d)", ErrTampered, r.counter)
	}
	r.counter++
	r.plain = plain
	if last {
		r.done = true
	}
	return nil
}
