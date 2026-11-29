package ws

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
)

func TestParseClientMsg(t *testing.T) {
	tests := []struct {
		in   string
		want ClientMsg
		err  bool
	}{
		{`{"op":"sub","id":"1","gvr":"v1/pods","ns":"default"}`, ClientMsg{Op: "sub", ID: "1", GVR: "v1/pods", NS: "default"}, false},
		{`{"op":"sub","id":"1","gvr":"apps/v1/deployments"}`, ClientMsg{Op: "sub", ID: "1", GVR: "apps/v1/deployments"}, false},
		{`{"op":"unsub","id":"x"}`, ClientMsg{Op: "unsub", ID: "x"}, false},
		{`{"op":"logs","id":"2","pod":"p","follow":true}`, ClientMsg{Op: "logs", ID: "2", Pod: "p", Follow: true}, false},
		{`{"op":"sub","id":"1","gvr":"v1/pods","labelSelector":"app=web","fieldSelector":"spec.nodeName=n1"}`,
			ClientMsg{Op: "sub", ID: "1", GVR: "v1/pods", LabelSelector: "app=web", FieldSelector: "spec.nodeName=n1"}, false},
		{`{"op":"exec","id":"3","ns":"d","pod":"p","container":"c","command":["sh","-c","x"],"cols":120,"rows":40}`,
			ClientMsg{Op: "exec", ID: "3", NS: "d", Pod: "p", Container: "c", Command: []string{"sh", "-c", "x"}, Cols: 120, Rows: 40}, false},
		{`{"op":"sub","gvr":"v1/pods"}`, ClientMsg{}, true},
		{`{"op":"sub","id":""}`, ClientMsg{}, true},
		{`{"id":"1"}`, ClientMsg{}, true},
		{`{"op":"sub","id":1}`, ClientMsg{}, true},
		{`not json`, ClientMsg{}, true},
		{`[]`, ClientMsg{}, true},
		{`{"op":"sub","id":"` + string(make([]byte, 200)) + `"}`, ClientMsg{}, true},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := ParseClientMsg([]byte(tt.in))
			if (err != nil) != tt.err {
				t.Fatalf("err = %v, want err=%v", err, tt.err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
	m, err := ParseClientMsg([]byte(`{"op":"logs","id":"2","tailLines":200,"sinceSeconds":30,"previous":true,"timestamps":true}`))
	if err != nil || m.TailLines == nil || *m.TailLines != 200 || m.SinceSeconds != 30 || !m.Previous || !m.Timestamps {
		t.Fatalf("logs options %+v %v", m, err)
	}
}

func TestBinaryCodec(t *testing.T) {
	long := strings.Repeat("x", 255)
	for _, tt := range []struct {
		id      string
		payload []byte
	}{
		{"3", []byte("echo hi\n")},
		{"exec-1", nil},
		{long, []byte{0, 1, 2, 255}},
	} {
		b := encodeBinary(tt.id, tt.payload)
		if b[0] != byte(len(tt.id)) {
			t.Fatalf("length byte %d", b[0])
		}
		id, p, err := decodeBinary(b)
		if err != nil || id != tt.id || !bytes.Equal(p, tt.payload) {
			t.Fatalf("round trip %q: %q %q %v", tt.id, id, p, err)
		}
	}
	for _, bad := range [][]byte{
		nil,
		{0},
		{0, 'a'},       // N = 0
		{5, 'a', 'b'},  // N beyond the frame
		{1},            // no id byte
		{1, ' ', 'x'},  // space is not allowed in ids
		{1, 0x80, 'x'}, // non-ASCII
		{2, 'a', '\n'}, // control character
	} {
		if _, _, err := decodeBinary(bad); err == nil {
			t.Errorf("decodeBinary(%v) accepted", bad)
		}
	}
}

func TestValidators(t *testing.T) {
	for s, ok := range map[string]bool{
		"": true, "app=web": true, "app in (a,b),!canary": true, "spec.nodeName=n1,status.phase!=Running": true,
		strings.Repeat("a", maxSelectorLen): true, strings.Repeat("a", maxSelectorLen+1): false,
		"app=web\n": false, "a\x00": false, "a\x7f": false,
	} {
		if validSelector(s) != ok {
			t.Errorf("validSelector(%q) = %v", s, !ok)
		}
	}
	for id, ok := range map[string]bool{"3": true, "term-1_a.b": true, "": false, "a b": false, "é": false, strings.Repeat("a", 256): false} {
		if validStreamID(id) != ok {
			t.Errorf("validStreamID(%q) = %v", id, !ok)
		}
	}
	for _, tt := range []struct {
		cmd []string
		ok  bool
	}{
		{[]string{"sh"}, true},
		{[]string{"/bin/sh", "-c", "bash || sh"}, true},
		{nil, false},
		{[]string{""}, false},
		{[]string{"sh", "a\x00b"}, false},
		{make([]string, maxCommandArgs+1), false},
		{[]string{strings.Repeat("a", maxCommandLen+1)}, false},
	} {
		if validCommand(tt.cmd) != tt.ok {
			t.Errorf("validCommand(%q) = %v", tt.cmd, !tt.ok)
		}
	}
	for _, tt := range []struct {
		c, r int
		ok   bool
	}{{80, 24, true}, {1, 1, true}, {1000, 1000, true}, {0, 24, false}, {80, -1, false}, {1001, 10, false}} {
		if validTermSize(tt.c, tt.r) != tt.ok {
			t.Errorf("validTermSize(%d,%d)", tt.c, tt.r)
		}
	}
}

func TestStreamFrames(t *testing.T) {
	for _, tt := range []struct{ got, want string }{
		{string(logFrame("2", []string{"a", `b"c`, ""})), `{"id":"2","t":"log","lines":["a","b\"c",""]}`},
		{string(endFrame("2")), `{"id":"2","t":"end"}`},
		{string(exitFrame("3", 130)), `{"id":"3","t":"exit","code":130}`},
		{string(errReasonFrame("3", 401, "stepup_required", "x")), `{"id":"3","t":"err","code":401,"reason":"stepup_required","message":"x"}`},
	} {
		if tt.got != tt.want {
			t.Errorf("got  %s\nwant %s", tt.got, tt.want)
		}
	}
}

func testRow(uid, name, cell string) kube.Row {
	var r kube.Row
	c, _ := json.Marshal(cell)
	r.Cells = []json.RawMessage{c, json.RawMessage(`3`)}
	r.Object.Metadata = kube.ObjectMeta{UID: uid, Name: name, Namespace: "default", ResourceVersion: "1"}
	return r
}

func mustEntry(t *testing.T, uid, name, cell string) entry {
	t.Helper()
	r := testRow(uid, name, cell)
	e, err := encodeRow(&r)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestFrames(t *testing.T) {
	a := mustEntry(t, "u1", "a", "Running")
	b := mustEntry(t, "u2", "b", `quote" back\slash`)
	tests := []struct {
		name string
		id   string
		body []byte
		want string
	}{
		{"cols", "1", colsBody([]kube.Column{{Name: "Name", Type: "string", Priority: 0}, {Name: "IP", Priority: 1}}),
			`{"id":"1","t":"cols","cols":[{"name":"Name","priority":0,"type":"string"},{"name":"IP","priority":1}]}`},
		{"rows more", "1", rowsBody([]entry{a}, true),
			`{"id":"1","t":"rows","rows":[{"uid":"u1","ns":"default","name":"a","cells":["Running",3]}],"more":true}`},
		{"rows last", "1", rowsBody([]entry{a, b}, false),
			`{"id":"1","t":"rows","rows":[{"uid":"u1","ns":"default","name":"a","cells":["Running",3]},{"uid":"u2","ns":"default","name":"b","cells":["quote\" back\\slash",3]}]}`},
		{"rows empty", "1", rowsBody(nil, false), `{"id":"1","t":"rows","rows":[]}`},
		{"diff", "z", diffBody([]entry{a}, []entry{b}, []string{"u3"}),
			`{"id":"z","t":"diff","add":[{"uid":"u1","ns":"default","name":"a","cells":["Running",3]}],"upd":[{"uid":"u2","ns":"default","name":"b","cells":["quote\" back\\slash",3]}],"del":["u3"]}`},
		{"diff del only", "1", diffBody(nil, nil, []string{"u1"}), `{"id":"1","t":"diff","del":["u1"]}`},
		{"err", "", errBody(400, "bad"), `{"id":"","t":"err","code":400,"message":"bad"}`},
		{"id escaping", "a\"b\\c\n", errBody(501, "x"), `{"id":"a\"b\\c\n","t":"err","code":501,"message":"x"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := withID(tt.id, tt.body)
			if string(got) != tt.want {
				t.Fatalf("got  %s\nwant %s", got, tt.want)
			}
			if !json.Valid(got) {
				t.Fatalf("invalid JSON: %s", got)
			}
		})
	}
}

func TestCheckOrigin(t *testing.T) {
	const want = "http://127.0.0.1:8080"
	tests := []struct {
		got  string
		want string
		ok   bool
	}{
		{"http://127.0.0.1:8080", want, true},
		{"", want, false},
		{"null", want, false},
		{"http://127.0.0.1:8080/", want, false},
		{"https://127.0.0.1:8080", want, false},
		{"http://127.0.0.1:8081", want, false},
		{"http://127.0.0.1", want, false},
		{"http://localhost:8080", want, false},
		{"http://127.0.0.1:8080.evil.com", want, false},
		{"http://evil.com", want, false},
		{"HTTP://127.0.0.1:8080", want, false},
		{"http://127.0.0.1:8080", "", false},
		{"", "", false},
	}
	for _, tt := range tests {
		if CheckOrigin(tt.got, tt.want) != tt.ok {
			t.Errorf("CheckOrigin(%q, %q) = %v", tt.got, tt.want, !tt.ok)
		}
	}
}
