// Package ws implements the /ws WebSocket endpoint: protocol, hub, and
// reference-counted Table watches shared per identity.
package ws

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/kube"
)

// Client operations.
const (
	OpSub    = "sub"
	OpUnsub  = "unsub"
	OpLogs   = "logs"
	OpExec   = "exec"
	OpResize = "resize"
	OpClose  = "close"
	OpStats  = "stats"
	// OpAI runs one turn of the assistant; the payload is field "ai".
	OpAI = "ai"
)

// Limits on client input.
const (
	maxIDLen       = 128
	maxSelectorLen = 1024
	maxCommandArgs = 64
	maxCommandLen  = 8 << 10
	maxTermDim     = 1000
)

// ClientMsg is a message from the browser.
type ClientMsg struct {
	Op  string `json:"op"`
	ID  string `json:"id"`
	GVR string `json:"gvr"`
	NS  string `json:"ns"`

	// sub
	LabelSelector string `json:"labelSelector"`
	FieldSelector string `json:"fieldSelector"`

	// logs and exec
	Pod       string `json:"pod"`
	Container string `json:"container"`

	// logs
	Follow       bool   `json:"follow"`
	Previous     bool   `json:"previous"`
	Timestamps   bool   `json:"timestamps"`
	TailLines    *int64 `json:"tailLines"`
	SinceSeconds int64  `json:"sinceSeconds"`

	// exec and resize
	Command []string `json:"command"`
	Cols    int      `json:"cols"`
	Rows    int      `json:"rows"`

	// ai: an ai.ClientTurn, checked by the assistant, not here.
	AI json.RawMessage `json:"ai"`
}

// validSelector checks a label or field selector. Its syntax is left to the
// API server; only the length and control characters are checked here.
func validSelector(s string) bool {
	if len(s) > maxSelectorLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < ' ' || s[i] == 0x7f {
			return false
		}
	}
	return true
}

// validStreamID reports whether id fits the binary frame layout (printable ASCII).
func validStreamID(id string) bool {
	if id == "" || len(id) > 255 {
		return false
	}
	for i := 0; i < len(id); i++ {
		if id[i] < 0x21 || id[i] > 0x7e {
			return false
		}
	}
	return true
}

func validCommand(cmd []string) bool {
	if len(cmd) == 0 || len(cmd) > maxCommandArgs || cmd[0] == "" {
		return false
	}
	n := 0
	for _, a := range cmd {
		n += len(a)
		if strings.ContainsRune(a, 0) {
			return false
		}
	}
	return n <= maxCommandLen
}

func validTermSize(cols, rows int) bool {
	return cols >= 1 && rows >= 1 && cols <= maxTermDim && rows <= maxTermDim
}

// Binary frames: one byte N (1-255), N bytes of stream id, then the payload.

// encodeBinary builds a binary frame. id must satisfy validStreamID.
func encodeBinary(id string, payload []byte) []byte {
	out := make([]byte, 0, 1+len(id)+len(payload))
	out = append(out, byte(len(id)))
	out = append(out, id...)
	return append(out, payload...)
}

var errBadBinary = errors.New("invalid binary frame")

// decodeBinary splits a binary frame. The payload aliases b.
func decodeBinary(b []byte) (id string, payload []byte, err error) {
	if len(b) < 2 || b[0] == 0 || int(b[0]) > len(b)-1 {
		return "", nil, errBadBinary
	}
	n := int(b[0])
	id = string(b[1 : 1+n])
	if !validStreamID(id) {
		return "", nil, errBadBinary
	}
	return id, b[1+n:], nil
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
	if m.Op == OpAI {
		if len(m.AI) > ai.MaxTurnBytes {
			return ClientMsg{}, errors.New("ai payload too large")
		}
		if t := bytes.TrimSpace(m.AI); len(t) == 0 || t[0] != '{' {
			return ClientMsg{}, errors.New("ai payload must be a JSON object")
		}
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
	// Ctl is the UID of the row's controlling owner (Jobs only).
	Ctl string `json:"ctl,omitempty"`
}

// entry is one encoded row as kept in a watch's table.
type entry struct {
	uid, ns, name string
	// claimNS is the namespace of a PersistentVolume's claim: a cluster-scoped
	// row hidden where that namespace is (authz-7 of assessment 1).
	claimNS string
	row     []byte
	u       *usage // extended tables only
}

// scopeNS is the namespace that decides whether the row is hidden.
func (e entry) scopeNS() string {
	if e.ns == "" {
		return e.claimNS
	}
	return e.ns
}

func encodeRow(r *kube.Row) (entry, error) {
	m := r.Meta()
	cells := r.Cells
	if cells == nil {
		cells = []json.RawMessage{}
	}
	b, err := json.Marshal(wireRow{UID: m.UID, NS: m.Namespace, Name: m.Name, Cells: cells, Ctl: r.Controller})
	if err != nil {
		return entry{}, err
	}
	return entry{uid: m.UID, ns: m.Namespace, name: m.Name, claimNS: r.ClaimNamespace, row: b}, nil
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

// rowsBodies encodes rows as rows frames of at most kube.PageSize rows and
// about maxDiffBytes each, all but the last with "more" (the last has more):
// a page whose cells are large must not become one frame larger than the
// send queue of a connection, which would end it as too slow. No rows is one
// empty frame.
func rowsBodies(rows []entry, more bool) [][]byte {
	var out [][]byte
	start, size := 0, 0
	for i, r := range rows {
		if n := i - start; n == kube.PageSize || (n > 0 && size+len(r.row) > maxDiffBytes) {
			out = append(out, rowsBody(rows[start:i], true))
			start, size = i, 0
		}
		size += len(r.row) + 1
	}
	return append(out, rowsBody(rows[start:], more))
}

// diffBodies encodes a change as diff frames of at most kube.PageSize rows and
// about maxDiffBytes each: one frame for an ordinary change, none for an empty
// one. A UID is in one frame only, so the client may apply them one by one.
func diffBodies(add, upd []entry, del []string) [][]byte {
	var (
		out        [][]byte
		a, u       []entry
		d          []string
		rows, size int
	)
	flush := func() {
		out = append(out, diffBody(a, u, d))
		a, u, d, rows, size = nil, nil, nil, 0, 0
	}
	room := func(n int) {
		if rows == kube.PageSize || (rows > 0 && size+n > maxDiffBytes) {
			flush()
		}
		rows, size = rows+1, size+n
	}
	for _, e := range add {
		room(len(e.row))
		a = append(a, e)
	}
	for _, e := range upd {
		room(len(e.row))
		u = append(u, e)
	}
	for _, uid := range del {
		room(len(uid) + 3)
		d = append(d, uid)
	}
	if rows > 0 {
		flush()
	}
	return out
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

// staleBody says that the table is not being updated: the watch goes on trying,
// and a fresh snapshot ends it.
func staleBody(code int, message string) []byte {
	b, _ := json.Marshal(struct {
		T       string `json:"t"`
		Code    int    `json:"code"`
		Message string `json:"message"`
	}{"stale", code, message})
	return b
}

// errFrame is a complete err frame for id.
func errFrame(id string, code int, message string) []byte {
	return withID(id, errBody(code, message))
}

// errReasonBody is an err body (no id yet) with a machine-readable reason.
func errReasonBody(code int, reason, message string) []byte {
	b, _ := json.Marshal(struct {
		T       string `json:"t"`
		Code    int    `json:"code"`
		Reason  string `json:"reason"`
		Message string `json:"message"`
	}{"err", code, reason, message})
	return b
}

// errReasonFrame is an err frame with a machine-readable reason.
func errReasonFrame(id string, code int, reason, message string) []byte {
	return withID(id, errReasonBody(code, reason, message))
}

// ReasonUnknownCluster is the reason of the err frame that ends every stream
// of a cluster that was removed (or whose credentials changed): the same
// thing a request for it answers, 404 unknown_cluster.
const ReasonUnknownCluster = "unknown_cluster"

func unknownClusterBody() []byte {
	return errReasonBody(http.StatusNotFound, ReasonUnknownCluster, "unknown cluster: it was removed, or its credentials changed")
}

func logFrame(id string, lines []string) []byte {
	b, _ := json.Marshal(struct {
		T     string   `json:"t"`
		Lines []string `json:"lines"`
	}{"log", lines})
	return withID(id, b)
}

func endFrame(id string) []byte { return withID(id, []byte(`{"t":"end"}`)) }

func exitFrame(id string, code int) []byte {
	return withID(id, []byte(`{"t":"exit","code":`+strconv.Itoa(code)+`}`))
}
