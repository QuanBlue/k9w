package kube

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// forbiddenSubject is the subject in an API server refusal
// (`pods is forbidden: User "k9w:install:monitoring" cannot list ...`). It
// names the identity k9w impersonates, or k9w's own credential, which the
// person who made the request has no need to know (pentest 2026-12-14 F3).
var forbiddenSubject = regexp.MustCompile(`\bUser "[^"]*" `)

// ScrubForbidden removes the subject from an API server refusal message.
func ScrubForbidden(msg string) string {
	return forbiddenSubject.ReplaceAllString(msg, "")
}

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

// noteGuard rewrites the message of a 403 answer: the subject goes
// (ScrubForbidden) and the factory's note, when there is one, is added.
type noteGuard struct {
	next http.RoundTripper
	note func() string
}

func (g *noteGuard) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := g.next.RoundTrip(req)
	if err != nil || resp.StatusCode != http.StatusForbidden {
		return resp, err
	}
	note := ""
	if g.note != nil {
		note = g.note()
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	_ = resp.Body.Close()
	var st map[string]any
	if json.Unmarshal(body, &st) == nil && st != nil {
		msg, _ := st["message"].(string)
		if msg == "" {
			msg = http.StatusText(http.StatusForbidden)
		}
		msg = ScrubForbidden(msg)
		if note != "" {
			msg = strings.TrimRight(msg, ". ") + ". " + note
		}
		st["message"] = msg
		if b, err := json.Marshal(st); err == nil {
			body = b
		}
	} else {
		body = []byte(ScrubForbidden(string(body)))
		if note != "" {
			body = append(bytes.TrimRight(body, "\n"), []byte(" "+note)...)
		}
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	resp.Header.Set("Content-Length", strconv.Itoa(len(body)))
	return resp, nil
}
