// Package objstore is a small client of S3-compatible object storage (AWS S3,
// MinIO, Ceph RGW, Cloudflare R2, Google Cloud Storage's XML API with HMAC
// keys): PUT, GET, HEAD, LIST (v2) and DELETE of single objects, signed with
// AWS Signature Version 4, path-style or virtual-hosted, over TLS with an
// optional CA of its own. It is what the scheduled backups need and nothing
// more (docs/decisions/0017-object-storage-backups.md); the AWS SDK would add
// several megabytes to the binary.
//
// Credentials are never logged nor put in an error: an error names the
// operation, the bucket and key, the HTTP status and the storage's error code
// and message.
package objstore

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Signature Version 4 (docs.aws.amazon.com/IAM/latest/UserGuide/reference_sigv-create-signed-request.html).

const (
	sigAlgorithm = "AWS4-HMAC-SHA256"
	amzDate      = "20060102T150405Z"
	// EmptySHA256 is the payload hash of an empty body.
	EmptySHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
)

// signer signs requests for one service and region.
type signer struct {
	region, service string
}

// sign adds X-Amz-Date, X-Amz-Content-Sha256 (for S3), X-Amz-Security-Token
// (with a session token) and Authorization to req. payloadHash is the
// hex SHA-256 of the body. The signed headers are Host and every header
// already on req; set them all before.
func (s signer) sign(req *http.Request, c Credentials, payloadHash string, t time.Time) {
	t = t.UTC()
	req.Header.Set("X-Amz-Date", t.Format(amzDate))
	if s.service == "s3" {
		req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	}
	if c.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", c.SessionToken)
	}
	req.Header.Del("Authorization")
	signed, canonHeaders := canonicalHeaders(req)
	creq := strings.Join([]string{
		req.Method,
		canonicalURI(req.URL),
		canonicalQuery(req.URL),
		canonHeaders,
		signed,
		payloadHash,
	}, "\n")
	day := t.Format("20060102")
	scope := day + "/" + s.region + "/" + s.service + "/aws4_request"
	h := sha256.Sum256([]byte(creq))
	sts := sigAlgorithm + "\n" + t.Format(amzDate) + "\n" + scope + "\n" + hex.EncodeToString(h[:])
	k := hmacSHA256([]byte("AWS4"+c.SecretAccessKey), day)
	k = hmacSHA256(k, s.region)
	k = hmacSHA256(k, s.service)
	k = hmacSHA256(k, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(k, sts))
	req.Header.Set("Authorization", sigAlgorithm+" Credential="+c.AccessKeyID+"/"+scope+", SignedHeaders="+signed+", Signature="+sig)
}

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

// canonicalURI is the path, each segment URI-encoded once (S3 does not
// normalise paths).
func canonicalURI(u *url.URL) string {
	p := u.EscapedPath()
	if u.Opaque != "" {
		p = u.Opaque
	}
	if p == "" {
		return "/"
	}
	// EscapedPath keeps characters RFC 3986 allows in a path that SigV4
	// wants encoded; decode and encode again with SigV4's rule.
	dec, err := url.PathUnescape(p)
	if err != nil {
		return p
	}
	return uriEncode(dec, false)
}

// canonicalQuery sorts the parameters by name, then value, each encoded.
func canonicalQuery(u *url.URL) string {
	q := u.Query()
	if len(q) == 0 {
		return ""
	}
	var parts []string
	for k, vs := range q {
		for _, v := range vs {
			parts = append(parts, uriEncode(k, true)+"="+uriEncode(v, true))
		}
	}
	slices.Sort(parts)
	return strings.Join(parts, "&")
}

// canonicalHeaders returns the signed header names and the canonical block:
// Host and every header of req, lower case, values trimmed with inner runs
// of spaces collapsed.
func canonicalHeaders(req *http.Request) (string, string) {
	host := req.Host
	if host == "" {
		host = req.URL.Host
	}
	vals := map[string][]string{"host": {host}}
	for k, vs := range req.Header {
		lk := strings.ToLower(k)
		if lk == "authorization" || lk == "user-agent" || lk == "content-length" {
			continue
		}
		vals[lk] = append(vals[lk], vs...)
	}
	names := make([]string, 0, len(vals))
	for k := range vals {
		names = append(names, k)
	}
	slices.Sort(names)
	var b strings.Builder
	for _, k := range names {
		vs := make([]string, len(vals[k]))
		for i, v := range vals[k] {
			vs[i] = strings.Join(strings.Fields(v), " ")
		}
		b.WriteString(k)
		b.WriteByte(':')
		b.WriteString(strings.Join(vs, ","))
		b.WriteByte('\n')
	}
	return strings.Join(names, ";"), b.String()
}

// uriEncode encodes every byte but the unreserved characters of RFC 3986;
// '/' too when slash is set.
func uriEncode(s string, slash bool) string {
	const hexd = "0123456789ABCDEF"
	var b strings.Builder
	for i := range len(s) {
		c := s[i]
		switch {
		case 'A' <= c && c <= 'Z', 'a' <= c && c <= 'z', '0' <= c && c <= '9', c == '-', c == '_', c == '.', c == '~':
			b.WriteByte(c)
		case c == '/' && !slash:
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(hexd[c>>4])
			b.WriteByte(hexd[c&15])
		}
	}
	return b.String()
}

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
