package alerts

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"

	"github.com/QuanBlue/k9w/internal/alerts/am"
)

// AMBackupSchema is the format of the alertmanager part of a backup: the
// per-cluster configuration and silences kept in the alerts receiver's store.
const AMBackupSchema = 1

// amBackupKey reports whether key of the alerts receiver's store goes into a
// backup. Only the configuration and the silences do: the external alerts
// come back from the sources, the notification log and the history are
// working state, and the receiver's tokens stay with the installation.
func amBackupKey(key string) bool {
	if !strings.HasPrefix(key, clusterPrefix) {
		return false
	}
	return strings.HasSuffix(key, "."+keyAMConfig) || strings.HasSuffix(key, "."+keySilences)
}

// AMBackup returns the keys of the alerts receiver's store that a backup holds.
func AMBackup(data map[string][]byte) map[string][]byte {
	out := map[string][]byte{}
	for k, v := range data {
		if amBackupKey(k) {
			out[k] = v
		}
	}
	return out
}

// AMRestore merges the configuration and silences of a backup into cur, the
// store as it is: its other keys (external alerts, tokens, notification log,
// history) stay; its configurations and silences are replaced by the backup's.
func AMRestore(backup, cur map[string][]byte) map[string][]byte {
	out := maps.Clone(cur)
	if out == nil {
		out = map[string][]byte{}
	}
	maps.DeleteFunc(out, func(k string, _ []byte) bool { return amBackupKey(k) })
	for k, v := range AMBackup(backup) {
		out[k] = v
	}
	return out
}

// CheckAM checks the configuration and silences of a backup's alertmanager
// part. Other keys are ignored: a restore does not write them.
func CheckAM(data map[string][]byte) error {
	for k, v := range AMBackup(data) {
		if len(v) == 0 {
			continue
		}
		switch {
		case strings.HasSuffix(k, "."+keyAMConfig):
			var st am.Stored
			if err := json.Unmarshal(v, &st); err != nil {
				return fmt.Errorf("%s: %w", k, err)
			}
			if len(st.YAML) > am.MaxConfigBytes {
				return fmt.Errorf("%s: the configuration is larger than %d bytes", k, am.MaxConfigBytes)
			}
		case strings.HasSuffix(k, "."+keySilences):
			if _, err := am.LoadSilences(v); err != nil {
				return fmt.Errorf("%s: %w", k, err)
			}
		}
	}
	return nil
}
