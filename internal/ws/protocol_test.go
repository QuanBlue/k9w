package ws

import (
	"encoding/json"
	"testing"

	"github.com/QuanBlue/w9s/internal/kube"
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
		{`{"op":"logs","id":"2","pod":"p","follow":true}`, ClientMsg{Op: "logs", ID: "2"}, false},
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
			if got != tt.want {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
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
