package main

// A viewer is one browser tab as far as the server can tell: one WebSocket
// with one subscription to the pods of all namespaces (docs/api.md section 7).
// It does not decode the frames, so that the load generator stays cheap.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/pquerna/otp/totp"
)

// frameType returns the "t" of a server frame.
func frameType(b []byte) string {
	head := b[:min(len(b), 192)]
	i := bytes.Index(head, []byte(`"t":"`))
	if i < 0 {
		return ""
	}
	rest := head[i+5:]
	j := bytes.IndexByte(rest, '"')
	if j < 0 {
		return ""
	}
	return string(rest[:j])
}

// lastPage reports whether a rows frame is the last one of a snapshot.
func lastPage(b []byte) bool { return !bytes.HasSuffix(b, []byte(`,"more":true}`)) }

// probeNames returns the names of the probe pods among the rows of a frame.
func probeNames(b []byte) []string {
	const key = `"name":"bench-probe-`
	var out []string
	for {
		i := bytes.Index(b, []byte(key))
		if i < 0 {
			return out
		}
		b = b[i+len(`"name":"`):]
		j := bytes.IndexByte(b, '"')
		if j < 0 {
			return out
		}
		out = append(out, string(b[:j]))
		b = b[j:]
	}
}

type viewer struct {
	url    string
	header http.Header

	mu        sync.Mutex
	subAt     time.Time
	firstRows time.Duration // from sub to the first rows frame
	fullTable time.Duration // from sub to the last page of the snapshot
	rows      int           // rows of the first snapshot
	loaded    chan struct{} // closed when the first snapshot is complete
	counting  bool          // inside the measuring window
	bytes     int64
	frames    int64
	byType    map[string]int64
	maxFrame  int
	drops     map[string]int // why the server closed the socket or the stream
	seen      map[string]time.Time
}

func newViewer(url string, header http.Header) *viewer {
	return &viewer{url: url, header: header, loaded: make(chan struct{}), byType: map[string]int64{}, drops: map[string]int{}, seen: map[string]time.Time{}}
}

var viewerReconnectDelay = 500 * time.Millisecond

// wsDial is websocket.Dial; tests replace it.
var wsDial = websocket.Dial

// run keeps the subscription open until ctx ends, reconnecting like the app.
func (v *viewer) run(ctx context.Context) {
	for ctx.Err() == nil {
		reason := v.session(ctx)
		if ctx.Err() != nil {
			return
		}
		v.mu.Lock()
		v.drops[reason]++
		v.mu.Unlock()
		select {
		case <-time.After(viewerReconnectDelay):
		case <-ctx.Done():
			return
		}
	}
}

// session is one socket; it returns why it ended.
func (v *viewer) session(ctx context.Context) string {
	dctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	c, resp, err := wsDial(dctx, v.url, &websocket.DialOptions{HTTPHeader: v.header})
	if err != nil {
		if resp != nil {
			return fmt.Sprintf("connect refused: %d", resp.StatusCode)
		}
		return "connect failed: " + err.Error()
	}
	defer c.CloseNow()
	c.SetReadLimit(-1)
	v.mu.Lock()
	if v.subAt.IsZero() {
		v.subAt = time.Now() // the load times include the reconnects of a dropped viewer
	}
	select {
	case <-v.loaded:
	default:
		v.rows = 0 // a new socket gets a new snapshot
	}
	v.mu.Unlock()
	if err := c.Write(ctx, websocket.MessageText, []byte(`{"op":"sub","id":"1","gvr":"v1/pods","ns":""}`)); err != nil {
		return "write failed"
	}
	var buf bytes.Buffer
	for {
		_, r, err := c.Reader(ctx)
		if err == nil {
			buf.Reset()
			_, err = buf.ReadFrom(r)
		}
		if err != nil {
			var ce websocket.CloseError
			if errors.As(err, &ce) {
				return fmt.Sprintf("closed %d %s", ce.Code, ce.Reason)
			}
			// The server drops a slow client; its close frame may not arrive.
			return "connection lost"
		}
		if reason := v.frame(buf.Bytes(), time.Now()); reason != "" {
			return reason
		}
	}
}

// frame accounts for one frame; it returns a reason when the stream ended.
func (v *viewer) frame(b []byte, at time.Time) string {
	t := frameType(b)
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.counting {
		v.bytes += int64(len(b))
		v.frames++
		v.byType[t] += int64(len(b))
		v.maxFrame = max(v.maxFrame, len(b))
	}
	switch t {
	case "rows":
		select {
		case <-v.loaded:
		default:
			if v.firstRows == 0 {
				v.firstRows = at.Sub(v.subAt)
			}
			v.rows += bytes.Count(b, []byte(`{"uid":`))
			if lastPage(b) {
				v.fullTable = at.Sub(v.subAt)
				close(v.loaded)
			}
		}
	case "diff":
		for _, n := range probeNames(b) {
			if _, ok := v.seen[n]; !ok {
				v.seen[n] = at
			}
		}
	case "err":
		var e struct {
			Code    int    `json:"code"`
			Reason  string `json:"reason"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(b, &e)
		return fmt.Sprintf("err %d %s %s", e.Code, e.Reason, e.Message)
	}
	return ""
}

func (v *viewer) setCounting(on bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.counting = on
}

// login enrolls a new account in two-factor and returns its session cookie.
func login(ctx context.Context, base, user, password string) (string, error) {
	var cookie string
	jar := map[string]string{}
	post := func(path string, body, out any) error {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, bytes.NewReader(b))
		if err != nil {
			return err
		}
		req.Header.Set("Origin", base)
		req.Header.Set("Content-Type", "application/json")
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			return err
		}
		if resp.StatusCode != http.StatusOK {
			// The body of a refused login holds an error code, no secret.
			return fmt.Errorf("%s: %d %s", path, resp.StatusCode, strings.TrimSpace(string(data)))
		}
		// The cookies are Secure; a cookie jar would not send them over http.
		// Keep every one by name: the session and the device cookie differ.
		for _, c := range resp.Cookies() {
			if c.Value != "" {
				jar[c.Name] = c.Value
			}
		}
		var pairs []string
		for name, value := range jar {
			pairs = append(pairs, name+"="+value)
		}
		cookie = strings.Join(pairs, "; ")
		return json.Unmarshal(data, out)
	}
	var next struct {
		Next string `json:"next"`
	}
	if err := post("/api/auth/login", map[string]string{"username": user, "password": password}, &next); err != nil {
		return "", err
	}
	if next.Next != "enroll_totp" {
		return "", fmt.Errorf("login: unexpected next step %q", next.Next)
	}
	var enroll struct {
		Secret string `json:"secret"`
	}
	if err := post("/api/auth/totp/enroll", map[string]string{}, &enroll); err != nil {
		return "", err
	}
	code, err := totp.GenerateCode(enroll.Secret, time.Now())
	if err != nil {
		return "", err
	}
	var done struct{}
	if err := post("/api/auth/totp/enroll", map[string]string{"code": code}, &done); err != nil {
		return "", err
	}
	return cookie, nil
}
