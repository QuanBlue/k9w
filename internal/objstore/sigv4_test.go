package objstore

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// AWS's published examples. The example keys are AWS's documentation keys,
// not credentials of anything.
var (
	s3DocCreds    = Credentials{AccessKeyID: "AKIAIOSFODNN7EXAMPLE", SecretAccessKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"}
	suiteCreds    = Credentials{AccessKeyID: "AKIDEXAMPLE", SecretAccessKey: "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY"}
	s3DocTime     = time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)
	suiteTime     = time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC)
	s3PutBodyHash = "44ce7dd67c959e0d3524ffac1771dfbba87d2b6b4b4e99e42034a8b803f8b072" // "Welcome to Amazon S3."
)

func signature(h string) string {
	_, sig, _ := strings.Cut(h, "Signature=")
	return sig
}

// The examples of "Signature Calculations for the Authorization Header"
// (Amazon S3 API reference, sig-v4-header-based-auth).
func TestSigV4S3Examples(t *testing.T) {
	s := signer{region: "us-east-1", service: "s3"}
	cases := []struct {
		name, method, url string
		hdr               map[string]string
		hash              string
		signed, sig       string
	}{
		{"GET object", "GET", "https://examplebucket.s3.amazonaws.com/test.txt", map[string]string{"Range": "bytes=0-9"}, EmptySHA256,
			"host;range;x-amz-content-sha256;x-amz-date", "f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"},
		{"PUT object", "PUT", "https://examplebucket.s3.amazonaws.com/test$file.text", map[string]string{"Date": "Fri, 24 May 2013 00:00:00 GMT", "X-Amz-Storage-Class": "REDUCED_REDUNDANCY"}, s3PutBodyHash,
			"date;host;x-amz-content-sha256;x-amz-date;x-amz-storage-class", "98ad721746da40c64f1a55b78f14c238d841ea1380cd77a1b5971af0ece108bd"},
		{"GET bucket lifecycle", "GET", "https://examplebucket.s3.amazonaws.com/?lifecycle", nil, EmptySHA256,
			"host;x-amz-content-sha256;x-amz-date", "fea454ca298b7da1c68078a5d1bdbfbbe0d65c699e0f91ac7a200a0136783543"},
		{"GET bucket (list objects)", "GET", "https://examplebucket.s3.amazonaws.com/?max-keys=2&prefix=J", nil, EmptySHA256,
			"host;x-amz-content-sha256;x-amz-date", "34b48302e7b5fa45bde8084f4b7868a86f0a534bc59db6670ed5711ef69dc6f7"},
	}
	for _, c := range cases {
		req, err := http.NewRequest(c.method, c.url, nil)
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range c.hdr {
			req.Header.Set(k, v)
		}
		s.sign(req, s3DocCreds, c.hash, s3DocTime)
		a := req.Header.Get("Authorization")
		if !strings.Contains(a, "Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request") || !strings.Contains(a, "SignedHeaders="+c.signed+",") {
			t.Errorf("%s: %s", c.name, a)
		}
		if got := signature(a); got != c.sig {
			t.Errorf("%s: signature %s, want %s", c.name, got, c.sig)
		}
	}
}

// Cases of the AWS SigV4 test suite (aws-sig-v4-test-suite) whose path needs
// no normalisation, which S3 does not do.
func TestSigV4Suite(t *testing.T) {
	s := signer{region: "us-east-1", service: "service"}
	cases := []struct {
		name, method, url string
		hdr               map[string]string
		sig               string
	}{
		{"get-vanilla", "GET", "https://example.amazonaws.com/", nil, "5fa00fa31553b73ebf1942676e86291e8372ff2a2260956d9b8aae1d763fbf31"},
		{"get-vanilla-query-order-key-case", "GET", "https://example.amazonaws.com/?Param2=value2&Param1=value1", nil, "b97d918cfa904a5beff61c982a1b6f458b799221646efd99d3219ec94cdf2500"},
		{"post-vanilla", "POST", "https://example.amazonaws.com/", nil, "5da7c1a2acd57cee7505fc6676e4e544621c30862966e37dddb68e92efbe5d6b"},
		{"get-header-value-trim", "GET", "https://example.amazonaws.com/", map[string]string{"My-Header1": " value1", "My-Header2": " \"a   b   c\""}, "acc3ed3afb60bb290fc8d2dd0098b9911fcaa05412b367055dee359757a9c736"},
	}
	for _, c := range cases {
		req, err := http.NewRequest(c.method, c.url, nil)
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range c.hdr {
			req.Header.Set(k, v)
		}
		s.sign(req, suiteCreds, EmptySHA256, suiteTime)
		if got := signature(req.Header.Get("Authorization")); got != c.sig {
			t.Errorf("%s: signature %s, want %s", c.name, got, c.sig)
		}
	}
}

func TestSessionTokenSigned(t *testing.T) {
	req, _ := http.NewRequest("GET", "https://b.s3.amazonaws.com/k", nil)
	signer{region: "eu-west-1", service: "s3"}.sign(req, Credentials{AccessKeyID: "AKID", SecretAccessKey: "secret", SessionToken: "tok"}, EmptySHA256, suiteTime)
	if req.Header.Get("X-Amz-Security-Token") != "tok" || !strings.Contains(req.Header.Get("Authorization"), "x-amz-security-token") {
		t.Fatal(req.Header)
	}
	if strings.Contains(req.Header.Get("Authorization"), "secret") {
		t.Fatal("the secret key is in the header")
	}
}

func TestURIEncode(t *testing.T) {
	for in, want := range map[string]string{
		"/test$file.text":    "/test%24file.text",
		"/a b/c~d_e.f-g":     "/a%20b/c~d_e.f-g",
		"/k9w/(x)!*'":        "/k9w/%28x%29%21%2A%27",
		"/ünï":               "/%C3%BCn%C3%AF",
		"/k9w-backup-1.k9wb": "/k9w-backup-1.k9wb",
	} {
		if got := uriEncode(in, false); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	if got := uriEncode("a/b", true); got != "a%2Fb" {
		t.Errorf("query: %q", got)
	}
}
