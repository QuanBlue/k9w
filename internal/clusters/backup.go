package clusters

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// StoreSchema is the record format of the clusters store, as a backup's
// manifest names it.
const StoreSchema = recordVersion

// CheckStored opens every cluster of the data of a clusters store with key
// (the totp-key of the same keys) and returns their IDs. A record that does
// not open is an error, not a warning: a backup is refused before it replaces
// anything.
func CheckStored(data map[string][]byte, key []byte) ([]string, error) {
	s := &Store{key: key}
	var ids []string
	for name, raw := range data {
		if !strings.HasPrefix(name, entryPrefix) {
			continue
		}
		var v struct {
			V int `json:"v"`
		}
		if err := json.Unmarshal(raw, &v); err == nil && v.V > recordVersion {
			return nil, fmt.Errorf("%w: cluster entry %q has format %d; this k9w reads up to %d", store.ErrNewerSchema, name, v.V, recordVersion)
		}
		if len(key) != store.KeySize {
			return nil, fmt.Errorf("the keys have no totp-key, but clusters are stored")
		}
		c, _, err := s.decode(name, raw)
		if err != nil {
			return nil, fmt.Errorf("cluster entry %q: %v", name, err)
		}
		ids = append(ids, c.ID)
	}
	return ids, nil
}

// Reach is the answer of one stored cluster to a connection test.
type Reach struct {
	ID, Name string
	OK       bool
	Error    string
}

// CheckReachable tests the connection to every cluster of the data of a
// clusters store, opened with key, through np (nil: the strictest policy).
func CheckReachable(ctx context.Context, data map[string][]byte, key []byte, userAgent string, np *NetPolicy) []Reach {
	s := &Store{key: key, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	var out []Reach
	for _, c := range s.parse(store.Snapshot{Data: data}) {
		cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		res := testCredentials(cctx, c.Creds, userAgent, np, kube.InstallUser(kube.DefaultInstallName))
		cancel()
		out = append(out, Reach{ID: c.ID, Name: c.DisplayName, OK: res.OK, Error: res.Error})
	}
	return out
}
