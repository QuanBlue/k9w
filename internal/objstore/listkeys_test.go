package objstore

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A listing holds only keys this client can use, and the bounds count every
// entry the page held.
func TestParseListKeys(t *testing.T) {
	long := strings.Repeat("a", 1025)
	page := `<ListBucketResult><IsTruncated>false</IsTruncated>` +
		`<Contents><Key>k9w/k9w-backup-20261202-020000.k9wb</Key><Size>1</Size></Contents>` +
		`<Contents><Key>` + long + `</Key><Size>1</Size></Contents>` +
		`<Contents><Key>k9w/has space.k9wb</Key><Size>1</Size></Contents>` +
		`<Contents><Key>k9w/../x</Key><Size>1</Size></Contents>` +
		`<Contents><Key>/abs</Key><Size>1</Size></Contents>` +
		`<Contents><Key>k9w/` + strings.Repeat("b", 1020) + `</Key><Size>1</Size></Contents>` +
		`</ListBucketResult>`
	objs, _, seen, err := parseList([]byte(page))
	if err != nil || seen != 6 || len(objs) != 2 {
		t.Fatalf("%d objects of %d entries: %v", len(objs), seen, err)
	}
	for _, o := range objs {
		if !ValidKey(o.Key) {
			t.Errorf("key %.40q", o.Key)
		}
	}
	// A page of entries this client cannot use still counts toward the bound.
	var big strings.Builder
	big.WriteString(`<ListBucketResult><IsTruncated>false</IsTruncated>`)
	for i := range listPage + 1 {
		fmt.Fprintf(&big, `<Contents><Key>has space %d</Key><Size>1</Size></Contents>`, i)
	}
	big.WriteString(`</ListBucketResult>`)
	b := big.String()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, b) }))
	defer srv.Close()
	c, err := New(Config{Endpoint: srv.URL, Bucket: "bkt", PathStyle: true, AllowHTTP: true, Creds: staticCreds{Credentials{AccessKeyID: "a", SecretAccessKey: "b"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.List(context.Background(), "k/"); err == nil || !strings.Contains(err.Error(), "more than the 1000 asked for") {
		t.Fatalf("oversized page of unusable keys: %v", err)
	}
}
