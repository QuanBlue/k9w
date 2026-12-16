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
	OpDebug  = "debug"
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

	// debug (ADR 0027)
	Mode    string        `json:"mode"`
	Node    string        `json:"node"`
	Image   string        `json:"image"`
	Profile string        `json:"profile"`
	Target  string        `json:"target"`
	Copy    *DebugCopyMsg `json:"copy"`

	// ai: an ai.ClientTurn, checked by the assistant, not here.
	AI json.RawMessage `json:"ai"`
}

// DebugCopyMsg holds copy-pod options of an op "debug" message.
type DebugCopyMsg struct {
	ShareProcesses *bool                `json:"shareProcesses,omitempty"`
	StripLabels    *bool                `json:"stripLabels,omitempty"`
	StripProbes    *bool                `json:"stripProbes,omitempty"`
	SetImage       map[string]string    `json:"setImage,omitempty"`
	ReplaceCommand *DebugReplaceCommand `json:"replaceCommand,omitempty"`
	AttachTo       string               `json:"attachTo,omitempty"`
}

// DebugReplaceCommand replaces one container's command in a debug copy pod.
type DebugReplaceCommand struct {
	Container string   `json:"container"`
	Command   []string `json:"command"`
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

// Frame bodies are encoded once without the id, so one encoding serves every
// subscriber of a watch: the id is put in front by withID, or, without a copy,
// as the frame is written (Sub.SendBody).

// withID turns body `{"t":...}` into `{"id":"<id>","t":...}`.
func withID(id string, body []byte) []byte {
	head := idHead(id)
	out := make([]byte, 0, len(head)+len(body)-1)
	out = append(out, head...)
	return append(out, body[1:]...)
}

// idHead is what withID puts before body[1:]: `{"id":<id>,`.
func idHead(id string) []byte {
	q, _ := json.Marshal(id)
	out := make([]byte, 0, len(q)+7)
	out = append(out, `{"id":`...)
	out = append(out, q...)
	return append(out, ',')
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
	claimNS, claimName string
	row                []byte
	u                  *usage // extended tables only
}

// scope is the namespace and name that decide whether the row is hidden: the
// row's own, or those of a volume's claim.
func (e entry) scope() (ns, name string) {
	if e.ns == "" && e.claimNS != "" {
		return e.claimNS, e.claimName
	}
	return e.ns, e.name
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
	return entry{uid: m.UID, ns: m.Namespace, name: m.Name, claimNS: r.ClaimNamespace, claimName: r.ClaimName, row: b}, nil
}

func rowsBody(rows []entry, more bool) []byte { return rowsBodyOf(rows, entryRow, more) }

func entryRow(e entry) []byte { return e.row }

func rawRow(b []byte) []byte { return b }

// rowsBodyOf is a rows frame of the encoded rows row(r) of rows.
func rowsBodyOf[T any](rows []T, row func(T) []byte, more bool) []byte {
	var b bytes.Buffer
	n := 32
	for _, r := range rows {
		n += len(row(r)) + 1
	}
	b.Grow(n)
	b.WriteString(`{"t":"rows","rows":[`)
	for i, r := range rows {
		if i > 0 {
			b.WriteByte(',')
		}
		b.Write(row(r))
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
	chunks := rowChunks(rows, entryRow)
	out := make([][]byte, len(chunks))
	for i, c := range chunks {
		out[i] = rowsBody(c, more || i < len(chunks)-1)
	}
	return out
}

// rowChunks cuts rows, without copying them, into the rows of the frames of
// rowsBodies.
func rowChunks[T any](rows []T, row func(T) []byte) [][]T {
	var out [][]T
	start, size := 0, 0
	for i, r := range rows {
		if n := i - start; n == kube.PageSize || (n > 0 && size+len(row(r)) > maxDiffBytes) {
			out = append(out, rows[start:i])
			start, size = i, 0
		}
		size += len(row(r)) + 1
	}
	return append(out, rows[start:])
}

// snapshot is the table as one subscriber is sent it, encoded one frame at a
// time as it is sent. Encoded in advance, a table of 20,000 pods is about
// 6 MiB of frames (twice that with the subscription id put in), held by every
// viewer that opens it until all of it is sent: 45 viewers opening one table
// at once made most of the memory peak of the 50-viewer benchmark. The rows
// are the table's encoded rows, which are replaced, never changed in place.
type snapshot struct {
	chunks [][][]byte // the rows of each rows frame
	more   bool       // the table is still being listed
	tail   []byte     // sent after the rows (a stale frame), or nil
}

func newSnapshot(rows [][]byte, more bool, tail []byte) *snapshot {
	return &snapshot{chunks: rowChunks(rows, rawRow), more: more, tail: tail}
}

// frames is the number of frames, the tail included.
func (sn *snapshot) frames() int {
	if sn.tail != nil {
		return len(sn.chunks) + 1
	}
	return len(sn.chunks)
}

// frame encodes frame i, as rowsBodies would: rows frames, all but the last
// with "more" (the last has more), then the tail.
func (sn *snapshot) frame(i int) []byte {
	if i < len(sn.chunks) {
		return rowsBodyOf(sn.chunks[i], rawRow, sn.more || i < len(sn.chunks)-1)
	}
	return sn.tail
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
	return staleReasonBody(code, "", message)
}

// staleReasonBody is a stale body with a machine-readable reason code (such as
// ReasonAPIServerTimeout or ReasonAPIServerUnavailable).
func staleReasonBody(code int, reason, message string) []byte {
	b, _ := json.Marshal(struct {
		T       string `json:"t"`
		Code    int    `json:"code"`
		Reason  string `json:"reason,omitempty"`
		Message string `json:"message"`
	}{"stale", code, reason, message})
	return b
}

// API server error reasons shared across stale and err frames (ADR 0028).
const (
	ReasonAPIServerTimeout        = "apiserver_timeout"
	ReasonAPIServerUnavailable    = "apiserver_unavailable"
	ReasonImpersonationNotAllowed = "impersonation_not_allowed"
)

// errImpersonationBody is an err body (no id yet) for a 403 Forbidden caused by
// Kubernetes refusing to impersonate a per-namespace access-table group.
func errImpersonationBody(im kube.ImpersonationForbidden, message string) []byte {
	b, _ := json.Marshal(struct {
		T         string `json:"t"`
		Code      int    `json:"code"`
		Reason    string `json:"reason"`
		Message   string `json:"message"`
		Group     string `json:"group"`
		Namespace string `json:"namespace"`
		Role      string `json:"role"`
	}{"err", http.StatusForbidden, ReasonImpersonationNotAllowed, message, im.Group, im.Namespace, im.Role})
	return b
}

// errImpersonationFrame is a complete err frame for a namespace-group
// impersonation refusal.
func errImpersonationFrame(id string, im kube.ImpersonationForbidden, message string) []byte {
	return withID(id, errImpersonationBody(im, message))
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

func debugStatusFrame(id, text string) []byte {
	b, _ := json.Marshal(struct {
		T    string `json:"t"`
		Text string `json:"text"`
	}{"debugStatus", text})
	return withID(id, b)
}

func debugReadyFrame(id, ns, pod, container string) []byte {
	b, _ := json.Marshal(struct {
		T         string `json:"t"`
		Pod       string `json:"pod"`
		Container string `json:"container"`
		NS        string `json:"ns"`
	}{"debugReady", pod, container, ns})
	return withID(id, b)
}

func exitCleanupFrame(id string, code int, cleanup string) []byte {
	b, _ := json.Marshal(struct {
		T       string `json:"t"`
		Code    int    `json:"code"`
		Cleanup string `json:"cleanup,omitempty"`
	}{"exit", code, cleanup})
	return withID(id, b)
}

func errCleanupFrame(id string, code int, reason, message, cleanup string) []byte {
	b, _ := json.Marshal(struct {
		T       string `json:"t"`
		Code    int    `json:"code"`
		Reason  string `json:"reason,omitempty"`
		Message string `json:"message"`
		Cleanup string `json:"cleanup,omitempty"`
	}{"err", code, reason, message, cleanup})
	return withID(id, b)
}
