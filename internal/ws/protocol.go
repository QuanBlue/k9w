// Package ws implements the /ws WebSocket endpoint: protocol, hub, and
// reference-counted Table watches shared per identity.
package ws

import (
	"bytes"
	"encoding/json"
	"errors"

	"github.com/QuanBlue/w9s/internal/kube"
)

// Client operations.
const (
	OpSub    = "sub"
	OpUnsub  = "unsub"
	OpLogs   = "logs"
	OpExec   = "exec"
	OpResize = "resize"
	OpClose  = "close"
)

// maxIDLen bounds the client-chosen stream id.
const maxIDLen = 128

// ClientMsg is a message from the browser. Only the fields of the ops this
// build supports are decoded.
type ClientMsg struct {
	Op  string `json:"op"`
	ID  string `json:"id"`
	GVR string `json:"gvr"`
	NS  string `json:"ns"`
}

// ParseClientMsg decodes and checks the envelope of a client message.
func ParseClientMsg(data []byte) (ClientMsg, error) {
	var m ClientMsg
	if err := json.Unmarshal(data, &m); err != nil {
		return ClientMsg{}, errors.New("invalid JSON message")
	}
	if m.ID == "" {
		return ClientMsg{}, errors.New("missing id")
	}
	if len(m.ID) > maxIDLen {
		return ClientMsg{}, errors.New("id too long")
	}
	if m.Op == "" {
		return ClientMsg{}, errors.New("missing op")
	}
	return m, nil
}

// Frame bodies are encoded once without the id and prefixed per subscriber
// by withID, so one encoding serves every subscriber of a watch.

// withID turns body `{"t":...}` into `{"id":"<id>","t":...}`.
func withID(id string, body []byte) []byte {
	q, _ := json.Marshal(id)
	out := make([]byte, 0, len(q)+len(body)+7)
	out = append(out, `{"id":`...)
	out = append(out, q...)
	out = append(out, ',')
	return append(out, body[1:]...)
}

type wireCol struct {
	Name     string `json:"name"`
	Priority int32  `json:"priority"`
	Type     string `json:"type,omitempty"`
}

func colsBody(cols []kube.Column) []byte {
	wc := make([]wireCol, len(cols))
	for i, c := range cols {
		wc[i] = wireCol{Name: c.Name, Priority: c.Priority, Type: c.Type}
	}
	b, _ := json.Marshal(struct {
		T    string    `json:"t"`
		Cols []wireCol `json:"cols"`
	}{"cols", wc})
	return b
}

type wireRow struct {
	UID   string            `json:"uid"`
	NS    string            `json:"ns"`
	Name  string            `json:"name"`
	Cells []json.RawMessage `json:"cells"`
}

// entry is one encoded row as kept in a watch's table.
type entry struct {
	uid, ns, name string
	row           []byte
}

func encodeRow(r *kube.Row) (entry, error) {
	m := r.Meta()
	cells := r.Cells
	if cells == nil {
		cells = []json.RawMessage{}
	}
	b, err := json.Marshal(wireRow{UID: m.UID, NS: m.Namespace, Name: m.Name, Cells: cells})
	if err != nil {
		return entry{}, err
	}
	return entry{uid: m.UID, ns: m.Namespace, name: m.Name, row: b}, nil
}

func rowsBody(rows []entry, more bool) []byte {
	var b bytes.Buffer
	n := 32
	for _, r := range rows {
		n += len(r.row) + 1
	}
	b.Grow(n)
	b.WriteString(`{"t":"rows","rows":[`)
	for i, r := range rows {
		if i > 0 {
			b.WriteByte(',')
		}
		b.Write(r.row)
	}
	b.WriteByte(']')
	if more {
		b.WriteString(`,"more":true`)
	}
	b.WriteByte('}')
	return b.Bytes()
}

func diffBody(add, upd []entry, del []string) []byte {
	var b bytes.Buffer
	b.WriteString(`{"t":"diff"`)
	list := func(name string, es []entry) {
		if len(es) == 0 {
			return
		}
		b.WriteString(`,"` + name + `":[`)
		for i, e := range es {
			if i > 0 {
				b.WriteByte(',')
			}
			b.Write(e.row)
		}
		b.WriteByte(']')
	}
	list("add", add)
	list("upd", upd)
	if len(del) > 0 {
		d, _ := json.Marshal(del)
		b.WriteString(`,"del":`)
		b.Write(d)
	}
	b.WriteByte('}')
	return b.Bytes()
}

func errBody(code int, message string) []byte {
	b, _ := json.Marshal(struct {
		T       string `json:"t"`
		Code    int    `json:"code"`
		Message string `json:"message"`
	}{"err", code, message})
	return b
}

// errFrame is a complete err frame for id.
func errFrame(id string, code int, message string) []byte {
	return withID(id, errBody(code, message))
}
