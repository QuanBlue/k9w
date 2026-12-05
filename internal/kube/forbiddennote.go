package kube

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// SetForbiddenNote sets fn, asked each time the API server refuses (403) a
// request of a user client of this factory: what it returns, when not "", is
// added to the message of that refusal. The status and the reason stay. The
// cluster registry uses it to say that the cluster's RBAC manifest is out of
// date when it knows so (D6 of the authorization test): a role group of a row
// changed since the manifest was applied may not be bound yet.
func (f *Factory) SetForbiddenNote(fn func() string) {
	if fn == nil {
		f.forbidNote.Store(nil)
		return
	}
	f.forbidNote.Store(&fn)
}

func (f *Factory) forbiddenNote() string {
	if fn := f.forbidNote.Load(); fn != nil {
		return (*fn)()
	}
	return ""
}

// noteGuard adds the factory's note to the message of a 403 answer.
type noteGuard struct {
	next http.RoundTripper
	note func() string
}

func (g *noteGuard) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := g.next.RoundTrip(req)
	if err != nil || resp.StatusCode != http.StatusForbidden {
		return resp, err
	}
	note := g.note()
	if note == "" {
		return resp, nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	_ = resp.Body.Close()
	var st map[string]any
	if json.Unmarshal(body, &st) == nil && st != nil {
		msg, _ := st["message"].(string)
		if msg == "" {
			msg = http.StatusText(http.StatusForbidden)
		}
		st["message"] = strings.TrimRight(msg, ". ") + ". " + note
		if b, err := json.Marshal(st); err == nil {
			body = b
		}
	} else {
		body = append(bytes.TrimRight(body, "\n"), []byte(" "+note)...)
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	resp.Header.Set("Content-Length", strconv.Itoa(len(body)))
	return resp, nil
}
