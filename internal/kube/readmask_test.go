package kube

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
)

const (
	maskPW   = "hunter2-marker"
	maskPWB  = "aHVudGVyMi1tYXJrZXI=" // base64 of maskPW
	maskLast = "kubectl.kubernetes.io/last-applied-configuration"
)

func leaks(s string) []string {
	var out []string
	for _, bad := range []string{maskPW, maskPWB, "last-applied", "managedFields"} {
		if strings.Contains(s, bad) {
			out = append(out, bad)
		}
	}
	return out
}

func manifestSecret(kind string) string {
	return "kind: " + kind + "\napiVersion: v1\nmetadata:\n  name: s\n  annotations:\n    " + maskLast + ": '{\"data\":{\"p\":\"" + maskPWB + "\"}}'\ndata:\n  p: " + maskPWB + "\nstringData:\n  q: " + maskPW + "\n"
}

func TestMaskManifestEveryShape(t *testing.T) {
	cm := "kind: ConfigMap\napiVersion: v1\nmetadata:\n  name: c\ndata:\n  k: plain\n"
	for name, manifest := range map[string]string{
		"plain separators":            "---\n# Source: a\n" + cm + "---\n# Source: b\n" + manifestSecret("Secret"),
		"separator with comment":      "--- # first\n" + cm + "--- # second\n" + manifestSecret("Secret"),
		"document end marker":         cm + "...\n" + manifestSecret("Secret"),
		"secret without apiVersion":   "kind: Secret\nmetadata: {name: s}\ndata: {p: " + maskPWB + "}\nstringData: {q: " + maskPW + "}\n",
		"secret list, items w/o kind": "kind: SecretList\napiVersion: v1\nitems:\n- metadata:\n    name: a\n    annotations: {" + maskLast + ": '" + maskPW + "'}\n  data: {p: " + maskPWB + "}\n  stringData: {q: " + maskPW + "}\n",
		"list with kinded items":      "kind: List\napiVersion: v1\nitems:\n- kind: Secret\n  apiVersion: v1\n  metadata: {name: a}\n  data: {p: " + maskPWB + "}\n  stringData: {q: " + maskPW + "}\n",
		"unparsable secret":           "kind: Secret\ndata: {p: " + maskPWB + "\n  stringData: [" + maskPW + "\n",
		// The text "Secret" is not in these documents: the kind is decoded.
		"kind with a \\x escape":      manifestSecret(`"Secr\x65t"`),
		"kind with a unicode escape":  manifestSecret("\"Secr\\" + "u0065t\""),
		"JSON document, escaped kind": "{\"kind\":\"Secr\\" + "u0065t\",\"apiVersion\":\"v1\",\"metadata\":{\"name\":\"s\"},\"data\":{\"p\":\"" + maskPWB + "\"},\"stringData\":{\"q\":\"" + maskPW + "\"}}\n",
		"escaped kind in a list":      "kind: List\napiVersion: v1\nitems:\n- kind: \"Secr\\x65t\"\n  apiVersion: v1\n  metadata: {name: a}\n  data: {p: " + maskPWB + "}\n  stringData: {q: " + maskPW + "}\n",
	} {
		out, masked := MaskManifest(manifest)
		if !masked || len(leaks(out)) > 0 {
			t.Errorf("%s: masked=%v leaks=%v\n%s", name, masked, leaks(out), out)
		}
	}
	out, _ := MaskManifest("---\n" + cm + "---\n" + manifestSecret("Secret"))
	if !strings.Contains(out, "k: plain") {
		t.Errorf("a ConfigMap was changed:\n%s", out)
	}
}

func TestMaskedNotesHideSensitiveValues(t *testing.T) {
	r := &HelmRelease{
		Notes:  "open http://x\nlogin admin / s3cret-pw and key abcd-1234\nreplicas 2 name web",
		config: map[string]any{"auth": map[string]any{"adminPassword": "s3cret-pw"}, "name": "web"},
		chart:  chartDoc{Values: map[string]any{"apiKey": "abcd-1234", "replicas": float64(2)}},
	}
	got := r.MaskedNotes()
	if strings.Contains(got, "s3cret-pw") || strings.Contains(got, "abcd-1234") || strings.Count(got, MaskedValue) != 2 {
		t.Errorf("notes: %s", got)
	}
	if !strings.Contains(got, "open http://x") || !strings.Contains(got, "replicas 2 name web") {
		t.Errorf("notes lost text: %s", got)
	}
}

// A real client: describe, the object read and the Table paths never carry a
// Secret's values or its last-applied annotation.
func TestClientReadPathsMaskSecret(t *testing.T) {
	secret := fmt.Sprintf(`{"apiVersion":"v1","kind":"Secret","type":"Opaque","metadata":{"name":"db","namespace":"default","managedFields":[{"manager":"x"}],"annotations":{%q:"{\"data\":{\"p\":\"%s\"}}"}},"data":{"p":%q},"stringData":{"q":%q}}`,
		maskLast, maskPWB, maskPWB, maskPW)
	var mu sync.Mutex
	var tableQueries []string
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/secrets/db"):
			io.WriteString(w, secret)
		case r.URL.Query().Get("watch") != "" || strings.Contains(r.Header.Get("Accept"), "as=Table"):
			mu.Lock()
			tableQueries = append(tableQueries, r.URL.RawQuery)
			mu.Unlock()
			// A server that put more than the metadata into the rows.
			row := fmt.Sprintf(`{"cells":["db","Opaque",2,"1d"],"object":{"kind":"PartialObjectMetadata","metadata":{"name":"db","namespace":"default","uid":"u","resourceVersion":"3","annotations":{%q:%q}},"data":{"p":%q}}}`, maskLast, maskPW, maskPWB)
			tbl := `{"kind":"Table","metadata":{"resourceVersion":"3"},"columnDefinitions":[{"name":"Name"},{"name":"Type"},{"name":"Data"},{"name":"Age"}],"rows":[` + row + `]}`
			if r.URL.Query().Get("watch") != "" {
				io.WriteString(w, `{"type":"ADDED","object":`+tbl+`}`)
				return
			}
			io.WriteString(w, tbl)
		default:
			io.WriteString(w, `{"items":[]}`)
		}
	}))
	ctx := context.Background()
	gvr := GVR{Version: "v1", Resource: "secrets"}

	text, err := c.Describe(ctx, gvr, "default", "db")
	if err != nil || len(leaks(text)) > 0 || !strings.Contains(text, "bytes") {
		t.Errorf("describe: %v %v\n%s", err, leaks(text), text)
	}

	obj, err := c.GetObject(ctx, gvr, "default", "db")
	if err != nil {
		t.Fatal(err)
	}
	Sanitize(gvr, obj)
	j, _ := json.Marshal(obj)
	y, _ := ToYAML(obj)
	for form, s := range map[string]string{"json": string(j), "yaml": y} {
		if l := leaks(s); len(l) > 0 {
			t.Errorf("%s leaks %v: %s", form, l, s)
		}
	}

	tbl, err := c.ListTable(ctx, gvr, "default", Selectors{}, "")
	if err != nil {
		t.Fatal(err)
	}
	rows := tbl.Rows
	w, err := c.WatchTable(ctx, gvr, "default", Selectors{}, "3")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	ev, err := w.Next()
	if err != nil {
		t.Fatal(err)
	}
	rows = append(rows, ev.Rows...)
	if len(rows) != 2 {
		t.Fatalf("rows %d", len(rows))
	}
	for _, row := range rows {
		b, _ := json.Marshal(row)
		if l := leaks(string(b)); len(l) > 0 {
			t.Errorf("table row leaks %v: %s", l, b)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	for _, q := range tableQueries {
		if !strings.Contains(q, "includeObject=Metadata") {
			t.Errorf("Secret tables must ask for metadata only: %s", q)
		}
	}
}
