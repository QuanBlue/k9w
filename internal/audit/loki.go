package audit

import (
	"bytes"
	"encoding/json"
	"strconv"
	"time"
)

// The formats of the webhook.
const (
	FormatNDJSON = "ndjson" // one event per line, as on stdout
	FormatLoki   = "loki"   // the push API of Grafana Loki (/loki/api/v1/push)
)

type lokiStream struct {
	Stream map[string]string `json:"stream"`
	Values [][2]string       `json:"values"` // Unix nanoseconds, line
}

// lokiBody is a batch of audit lines as a push request. The labels are few and
// fixed, as Loki needs: app="k9w", and log="audit" or "reads", so that reads can
// have a retention of their own. The rest is in the line (| json).
func lokiBody(batch [][]byte, now time.Time) []byte {
	streams := []lokiStream{}
	index := map[string]int{}
	for _, l := range batch {
		l = bytes.TrimSpace(l)
		var e struct {
			Time   time.Time `json:"time"`
			Action string    `json:"action"`
		}
		if json.Unmarshal(l, &e) != nil || e.Time.IsZero() {
			e.Time = now
		}
		log := "audit"
		if e.Action == ObjectRead.name {
			log = "reads"
		}
		i, ok := index[log]
		if !ok {
			i = len(streams)
			index[log] = i
			streams = append(streams, lokiStream{Stream: map[string]string{"app": "k9w", "log": log}})
		}
		streams[i].Values = append(streams[i].Values, [2]string{strconv.FormatInt(e.Time.UnixNano(), 10), string(l)})
	}
	// Strings only: it cannot fail.
	b, _ := json.Marshal(map[string]any{"streams": streams})
	return b
}
