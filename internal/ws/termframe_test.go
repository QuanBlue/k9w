package ws

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/coder/websocket"
)

// termFrames are the "term" frames the shared test readers skipped, by stream
// id: most tests read a shell's frames in order and do not expect one.
var termFrames sync.Map // id -> wireTerm

type wireTerm struct {
	ID        string `json:"id"`
	T         string `json:"t"`
	Session   string `json:"session"`
	Cluster   string `json:"cluster"`
	NS        string `json:"ns"`
	Pod       string `json:"pod"`
	Container string `json:"container"`
}

// readSkipTerm is c.Read without "term" frames, which it records in termFrames.
func readSkipTerm(ctx context.Context, c *websocket.Conn) (websocket.MessageType, []byte, error) {
	for {
		typ, b, err := c.Read(ctx)
		if err != nil || typ != websocket.MessageText {
			return typ, b, err
		}
		var f wireTerm
		if json.Unmarshal(b, &f) == nil && f.T == "term" {
			termFrames.Store(f.ID, f)
			continue
		}
		return typ, b, err
	}
}
