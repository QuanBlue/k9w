package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/alerts/am"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/store"
)

// Everything the feature keeps is in one store (Secret k9w-alerts, or
// alerts.json): per-cluster settings, linked group, switch, sealed bot token
// and runtime state, plus per-bot-token polling state and the leader lease,
// so that another replica takes over without repeating or losing alerts.
// A token from a deployment file is never copied into the store.

// Schema is the version of the stored format (backups).
// Version 1 stored one global set of keys; version 2 keyed everything per
// cluster ("cluster.<id>.*") and per bot token ("bot.<hash>"); version 3
// stores per-cluster channels in "cluster.<id>.channels" and deletes legacy
// single-channel keys once initialized; version 4 runs the alerts on the
// Alertmanager engine (ADR 0029): mutes became silences in
// "cluster.<id>.silences" and what each channel was told moved to the
// notification log in "cluster.<id>.nflog", both in upstream's snapshot
// format. A version 3 replica must not write into a version 4 store.
const Schema = 4

// The data keys of the store.
const (
	keySchema  = "schema"
	keyLease   = "lease"
	keyPrivate = "private"

	// Per-cluster suffixes (also the legacy v1 flat key names).
	keySettings = "settings"
	keyLink     = "link"
	keyRuntime  = "runtime"
	keySwitch   = "switch"
	keyToken    = "token"
	keyMM       = "mm"
	keyMMToken  = "mmtoken"
	keyChannels = "channels"
	// keySilences and keyNflog hold upstream snapshots (protobuf), not JSON.
	keySilences = "silences"
	keyNflog    = "nflog"

	clusterPrefix = "cluster."
	botPrefix     = "bot."
	mmBotPrefix   = "mmbot."
)

var legacyKeys = []string{keySettings, keyLink, keySwitch, keyToken, keyRuntime}

func normCluster(cluster string) (string, error) {
	if cluster == "" || cluster == clusters.DefaultID {
		return clusters.DefaultID, nil
	}
	if err := clusters.ValidID(cluster); err != nil {
		return "", invalidf("unknown cluster")
	}
	return cluster, nil
}

func clusterKey(cluster, suffix string) string { return clusterPrefix + cluster + "." + suffix }

func botKey(tokHash string) string { return botPrefix + tokHash }

func mmBotKey(tokHash string) string { return mmBotPrefix + tokHash }

// Bounds of what is remembered per cluster/bot, far below the 1 MiB of a Secret.
const (
	maxDeliveries        = 50
	maxOpen              = 500
	maxThreads           = 200
	maxInbox             = 100
	maxNotLinked         = 200
	maxLastAddressed     = 200
	maxNonK9wBotsPerChat = 32
	// activeConvTTL bounds how long consecutive /ask or @bot questions reuse
	// the group's latest conversation without an explicit reply or /new reset.
	activeConvTTL = 2 * time.Hour
	// lastAddressedTTL bounds how long a group remembers which bot users last
	// addressed before unnamed /ask falls back to the lowest-ID bot admin.
	lastAddressedTTL = 24 * time.Hour
)

// Link is the linked group and the pending one-time code of one cluster.
type Link struct {
	ChatID   int64     `json:"chatId,omitempty"`
	Title    string    `json:"title,omitempty"`
	LinkedAt time.Time `json:"linkedAt,omitzero"`
	LinkedBy string    `json:"linkedBy,omitempty"`
	// CodeHash is the SHA-256 of the pending code, hex; Tries counts wrong ones.
	CodeHash    string    `json:"codeHash,omitempty"`
	CodeExpires time.Time `json:"codeExpires,omitzero"`
	Tries       int       `json:"tries,omitempty"`
}

// lease says which replica leads. It holds no expiry time, because hosts'
// clocks differ: each process counts the TTL from when it first saw Seq.
type lease struct {
	Holder string `json:"holder,omitempty"`
	Seq    int64  `json:"seq,omitempty"`
}

// Status is what the poller and engine last saw, for the admin console.
type Status struct {
	Replica                 string    `json:"replica,omitempty"`
	BotName                 string    `json:"botName,omitempty"`
	CanReadAllGroupMessages *bool     `json:"canReadAllGroupMessages,omitempty"`
	LastPoll                time.Time `json:"lastPoll,omitzero"`
	LastError               string    `json:"lastError,omitempty"`
	LastErrAt               time.Time `json:"lastErrorAt,omitzero"`
	// RuleErrors says why a rule could not be checked.
	RuleErrors map[string]string `json:"ruleErrors,omitempty"`
	// TemplateErrors is the last failure of a receiver's own template, by
	// receiver; the default message was sent instead.
	TemplateErrors map[string]string `json:"templateErrors,omitempty"`
}

// Open is a condition that is true now, or a security event not sent yet.
type Open struct {
	FindingID string `json:"findingId,omitempty"`
	Kind      string `json:"kind"`
	Namespace string `json:"ns,omitempty"`
	Name      string `json:"name"`
	Resource  string `json:"resource,omitempty"`
	// Node is the node of a pod when it was first seen (the "node" label).
	Node      string    `json:"node,omitempty"`
	Detail    string    `json:"detail,omitempty"`
	FirstSeen time.Time `json:"firstSeen"`
	LastSeen  time.Time `json:"lastSeen"`
	// Sent is when it was last told to the group; zero: not yet.
	Sent time.Time `json:"sent,omitzero"`
	// Resolved is set when it cleared and the group has not been told yet.
	Resolved bool `json:"resolved,omitempty"`
	// ResolvedAt is when it cleared: the end of its alert.
	ResolvedAt time.Time `json:"resolvedAt,omitzero"`
	// Reset asks the next flush to clear what each channel was told of the
	// resolution and of failures: the condition fired again or resolved.
	Reset bool `json:"reset,omitempty"`
	// Channels is the per-channel state of schema 3; the engine moves it into
	// the notification log (keyNflog) and clears it.
	Channels map[string]*openChannel `json:"channels,omitempty"`
}

// openChannel tracks delivery, resolution and retry state for one alert channel.
type openChannel struct {
	Sent     time.Time `json:"sent,omitzero"`
	Resolved bool      `json:"resolved,omitempty"`
	Fails    int       `json:"fails,omitempty"`
}

// Delivery is one message of the delivery log.
type Delivery struct {
	ID          string    `json:"id"`
	At          time.Time `json:"at"`
	ChannelID   string    `json:"channelId,omitempty"`
	ChannelName string    `json:"channelName,omitempty"`
	ChannelType string    `json:"channelType,omitempty"`
	Kind        string    `json:"kind"`
	State       string    `json:"state"` // firing, repeat, resolved or test
	Count       int       `json:"count"`
	Items       []string  `json:"items,omitempty"`
	// Path is the page of k9w the alert is about, relative to its cluster.
	Path string `json:"path,omitempty"`
	// Result is sent, failed or held (the hourly limit).
	Result string `json:"result"`
	Error  string `json:"error,omitempty"`
	// Delivery metadata ties mute actions to the objects grouped in the post.
	MuteKeys        []string `json:"muteKeys,omitempty"`
	TelegramChat    string   `json:"telegramChat,omitempty"`
	TelegramMessage string   `json:"telegramMessage,omitempty"`
}

// thread ties a message of the bot to the conversation it belongs to.
type thread struct {
	Message   int64  `json:"m"`
	ChannelID string `json:"channelId,omitempty"`
	Conv      string `json:"c"`
}

// mmThread ties a Mattermost-compatible post ID to the conversation it belongs to.
type mmThread struct {
	Message   string `json:"m"`
	ChannelID string `json:"channelId,omitempty"`
	Conv      string `json:"c"`
}

// mmAlertPost records an alert posted to a Mattermost-compatible channel so
// replies to it can trigger AI analysis even without quoted-reply metadata.
type mmAlertPost struct {
	PostID     string   `json:"p"`
	ChannelID  string   `json:"channelId,omitempty"`
	DeliveryID string   `json:"d"`
	Kind       string   `json:"k"`
	Items      []string `json:"i,omitempty"`
	Path       string   `json:"path,omitempty"`
}

type activeConv struct {
	Conv string    `json:"conv"`
	At   time.Time `json:"at,omitzero"`
}

type runtime struct {
	Offset int64            `json:"offset,omitempty"`
	Status Status           `json:"status"`
	Open   map[string]*Open `json:"open,omitempty"`
	// Mutes are the mutes of schema 3; the engine moves them into silences.
	Mutes map[string]Mute `json:"mutes,omitempty"`
	// Pending keeps first observations for timed conditions with no Kubernetes timestamp.
	Pending        map[string]time.Time  `json:"pending,omitempty"`
	Sent           []time.Time           `json:"sent,omitempty"`
	Deliveries     []Delivery            `json:"deliveries,omitempty"`
	Threads        []thread              `json:"threads,omitempty"`
	ActiveConv     string                `json:"activeConv,omitempty"`
	ActiveAt       time.Time             `json:"activeAt,omitzero"`
	MMThreads      []mmThread            `json:"mmThreads,omitempty"`
	MMActiveConv   string                `json:"mmActiveConv,omitempty"`
	MMActiveAt     time.Time             `json:"mmActiveAt,omitzero"`
	ActiveChannels map[string]activeConv `json:"activeChannels,omitempty"`
	MMAlerts       []mmAlertPost         `json:"mmAlerts,omitempty"`
	NotLinked      map[string]time.Time  `json:"notLinked,omitempty"`
	// Inbox holds the security events any replica saw, for the poller.
	Inbox []Event `json:"inbox,omitempty"`
	// AM is 1 once the engine moved Mutes and the per-channel state of Open
	// into silences and the notification log.
	AM int `json:"am,omitempty"`
}

// lastAddressedBot records which bot username humans most recently addressed in
// a Telegram group so unnamed /ask messages route to one bot only.
type lastAddressedBot struct {
	Bot string    `json:"bot"`
	At  time.Time `json:"at,omitzero"`
}

// nonK9wBot records a bot seen authoring a non-k9w replied message in a
// Telegram group so it can be excluded from the lowest-ID bot-admin fallback.
type nonK9wBot struct {
	ID       int64     `json:"id,omitempty"`
	Username string    `json:"username,omitempty"`
	At       time.Time `json:"at,omitzero"`
}

// botState is the polling state of one Telegram bot token (shared by every
// cluster that uses the same bot token).
type botState struct {
	Offset        int64                       `json:"offset,omitempty"`
	NotLinked     map[string]time.Time        `json:"notLinked,omitempty"`
	LastAddressed map[string]lastAddressedBot `json:"lastAddressed,omitempty"`
	NonK9wBots    map[string][]nonK9wBot      `json:"nonK9wBots,omitempty"`
	// SeenChats are the groups this bot recently got updates from (newest
	// maxSeenChats), for the Alerts tab's "Groups this bot sees".
	SeenChats []seenChat `json:"seenChats,omitempty"`
	// Migrations are the basic groups Telegram moved to a supergroup (a new
	// chat ID), so a chat ID from Helm can be told to follow.
	Migrations              []chatMigration `json:"migrations,omitempty"`
	Replica                 string          `json:"replica,omitempty"`
	BotName                 string          `json:"botName,omitempty"`
	CanReadAllGroupMessages *bool           `json:"canReadAllGroupMessages,omitempty"`
	LastPoll                time.Time       `json:"lastPoll,omitzero"`
	LastError               string          `json:"lastError,omitempty"`
	LastErrAt               time.Time       `json:"lastErrorAt,omitzero"`
}

func decode[T any](data map[string][]byte, key string) (T, error) {
	var v T
	raw := data[key]
	if len(raw) == 0 {
		return v, nil
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return v, fmt.Errorf("alerts: the stored %s cannot be read: %w", key, err)
	}
	return v, nil
}

// errKeep leaves the store as it is.
var errKeep = errors.New("alerts: unchanged")

const storeTimeout = 10 * time.Second

func isSettingsKey(key string) bool {
	return key == keySettings || strings.HasSuffix(key, "."+keySettings)
}

// mutate changes one key with a compare-and-swap, retrying on conflicts. fn
// returns errKeep to write nothing. A value that cannot be read starts over,
// except settings: those are never replaced by guesses.
func mutate[T any](ctx context.Context, b store.Backend, key string, fn func(*T) error) error {
	ctx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	for attempt := range store.CASAttempts {
		if err := store.CASBackoff(ctx, attempt); err != nil {
			return err
		}
		snap, err := b.Load(ctx)
		if err != nil {
			return err
		}
		v, err := decode[T](snap.Data, key)
		if err != nil {
			if isSettingsKey(key) {
				return err
			}
			var zero T
			v = zero
		}
		if err := fn(&v); err != nil {
			if errors.Is(err, errKeep) {
				return nil
			}
			return err
		}
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		data := maps.Clone(snap.Data)
		if data == nil {
			data = map[string][]byte{}
		}
		data[key] = raw
		if strings.HasPrefix(key, clusterPrefix) || strings.HasPrefix(key, botPrefix) || strings.HasPrefix(key, mmBotPrefix) {
			data[keySchema] = []byte(strconv.Itoa(Schema))
		}
		err = b.Save(ctx, snap, data)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		return err
	}
	return store.ErrConflict
}

func read[T any](ctx context.Context, b store.Backend, key string) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	snap, err := b.Load(ctx)
	if err != nil {
		var zero T
		return zero, err
	}
	return decode[T](snap.Data, key)
}

func (s *Service) loadSnap(ctx context.Context) (store.Snapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	return s.o.Backend.Load(ctx)
}

func hasLegacyKeys(data map[string][]byte) bool {
	for _, k := range legacyKeys {
		if len(data[k]) > 0 {
			return true
		}
	}
	return false
}

var renameBackup = os.Rename

// writeBackup0600 saves a one-time backup copy of the v1 alerts store before
// migrating it, never overwriting an existing backup file.
func writeBackup0600(backupPath, sourcePath string, snapData map[string][]byte) error {
	if _, err := os.Stat(backupPath); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var raw []byte
	var err error
	if sourcePath != "" {
		raw, err = os.ReadFile(sourcePath)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if len(raw) == 0 {
		raw, _ = json.MarshalIndent(snapData, "", "  ")
	}
	tmp, err := os.CreateTemp(filepath.Dir(backupPath), "."+filepath.Base(backupPath)+".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if err = tmp.Chmod(0o600); err == nil {
		if _, err = tmp.Write(raw); err == nil {
			err = tmp.Sync()
		}
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = renameBackup(name, backupPath)
	}
	if err != nil {
		_ = os.Remove(name)
	}
	return err
}

var legacyChannelSuffixes = []string{keyToken, keyLink, keyMM, keyMMToken}

func hasInitializedLegacyKeys(data map[string][]byte) bool {
	for k, raw := range data {
		if !strings.HasPrefix(k, clusterPrefix) || !strings.HasSuffix(k, "."+keyChannels) {
			continue
		}
		var cs channelStore
		if json.Unmarshal(raw, &cs) != nil || !cs.Initialized {
			continue
		}
		cid := strings.TrimSuffix(strings.TrimPrefix(k, clusterPrefix), "."+keyChannels)
		for _, suffix := range legacyChannelSuffixes {
			if len(data[clusterKey(cid, suffix)]) > 0 {
				return true
			}
		}
	}
	return false
}

func pruneInitializedLegacyKeys(data map[string][]byte) {
	for k, raw := range data {
		if !strings.HasPrefix(k, clusterPrefix) || !strings.HasSuffix(k, "."+keyChannels) {
			continue
		}
		var cs channelStore
		if json.Unmarshal(raw, &cs) != nil || !cs.Initialized {
			continue
		}
		cid := strings.TrimSuffix(strings.TrimPrefix(k, clusterPrefix), "."+keyChannels)
		for _, suffix := range legacyChannelSuffixes {
			delete(data, clusterKey(cid, suffix))
		}
	}
}

func checkSchema(data map[string][]byte) error {
	if raw := data[keySchema]; len(raw) > 0 {
		v, err := strconv.Atoi(strings.TrimSpace(string(raw)))
		if err != nil || v < 1 {
			return fmt.Errorf("alerts: invalid schema %q", clipRunes(string(raw), 16))
		}
		if v > Schema {
			return fmt.Errorf("%w: alerts format %d", store.ErrNewerSchema, v)
		}
	}
	return nil
}

// Migrate moves legacy v1 global alert state (settings, link, switch, token,
// runtime) into the primary cluster ("default") keys, re-sealing the stored bot
// token under the cluster-bound AAD and keeping a backup copy of the old file
// when BackupFile is configured. It also drops leftover legacy single-channel
// keys for clusters whose channels list is already initialized, and refuses
// stores written by a newer schema with store.ErrNewerSchema.
func (s *Service) Migrate(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	if err := s.moveAMState(ctx); err != nil {
		s.log.Warn("alerts: cannot move the engine state to the alerts receiver's store; it stays where it is", "err", err)
	}
	backedUp := false
	for attempt := range store.CASAttempts {
		if err := store.CASBackoff(ctx, attempt); err != nil {
			return false, err
		}
		snap, err := s.o.Backend.Load(ctx)
		if err != nil {
			return false, err
		}
		if err := checkSchema(snap.Data); err != nil {
			return false, err
		}
		legacyV1 := hasLegacyKeys(snap.Data)
		legacyCh := hasInitializedLegacyKeys(snap.Data)
		if !legacyV1 && !legacyCh {
			return false, nil
		}
		if legacyV1 && !backedUp && s.o.BackupFile != "" {
			if err := writeBackup0600(s.o.BackupFile, s.o.SourceFile, snap.Data); err != nil {
				return false, fmt.Errorf("alerts: cannot back up the old file before migration: %w", err)
			}
			backedUp = true
		}
		data := maps.Clone(snap.Data)
		if data == nil {
			data = map[string][]byte{}
		}
		if legacyV1 {
			def := clusters.DefaultID
			move := func(k string) {
				dst := clusterKey(def, k)
				if len(data[k]) > 0 && len(data[dst]) == 0 {
					data[dst] = data[k]
				}
				delete(data, k)
			}
			move(keySettings)
			move(keyLink)
			move(keySwitch)

			// Token: re-seal under the cluster-bound AAD when the key is available.
			var migratedToken string
			if raw := data[keyToken]; len(raw) > 0 {
				dst := clusterKey(def, keyToken)
				if len(data[dst]) == 0 {
					var rec tokenRecord
					if json.Unmarshal(raw, &rec) == nil && len(rec.Sealed) > 0 && len(s.o.TokenKey) > 0 {
						if plain, oerr := store.Open(s.o.TokenKey, tokenAADLegacy, rec.Sealed); oerr == nil {
							migratedToken = string(plain)
							if sealed, serr := store.Seal(s.o.TokenKey, tokenAAD(def), plain); serr == nil {
								rec.V, rec.Sealed = tokenVersion, sealed
								if m, merr := json.Marshal(rec); merr == nil {
									raw = m
								}
							}
						}
					}
					data[dst] = raw
				}
				delete(data, keyToken)
			}

			// Runtime: move to primary cluster and seed bot polling state if token is known.
			if raw := data[keyRuntime]; len(raw) > 0 {
				dst := clusterKey(def, keyRuntime)
				if len(data[dst]) == 0 {
					var rt runtime
					if json.Unmarshal(raw, &rt) == nil {
						tok := migratedToken
						if tok == "" {
							tok, _, _ = s.readFileToken(def)
						}
						if tok != "" && (rt.Offset != 0 || len(rt.NotLinked) > 0 || rt.Status.BotName != "" || !rt.Status.LastPoll.IsZero() || rt.Status.LastError != "") {
							bk := botKey(tokenHash(tok))
							if len(data[bk]) == 0 {
								bs := botState{
									Offset:    rt.Offset,
									NotLinked: rt.NotLinked,
									Replica:   rt.Status.Replica,
									BotName:   rt.Status.BotName,
									LastPoll:  rt.Status.LastPoll,
									LastError: rt.Status.LastError,
									LastErrAt: rt.Status.LastErrAt,
								}
								if braw, merr := json.Marshal(bs); merr == nil {
									data[bk] = braw
								}
							}
						}
						rt.Offset, rt.NotLinked = 0, nil
						if m, merr := json.Marshal(rt); merr == nil {
							raw = m
						}
					}
					data[dst] = raw
				}
				delete(data, keyRuntime)
			}
		}
		if legacyCh {
			pruneInitializedLegacyKeys(data)
		}

		data[keySchema] = []byte(strconv.Itoa(Schema))
		err = s.o.Backend.Save(ctx, snap, data)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		if err != nil {
			return false, err
		}
		if legacyV1 {
			s.log.Info("alerts: migrated global settings to primary cluster", "cluster", clusters.DefaultID)
		} else {
			s.log.Info("alerts: removed legacy keys from initialized alert stores")
		}
		return true, nil
	}
	return false, store.ErrConflict
}

// Check verifies the data of the store, for backups. Accepts v1 (global), v2,
// and v3 (multi-channel) layouts; refuses newer schemas with store.ErrNewerSchema.
func Check(data map[string][]byte) error {
	if err := checkSchema(data); err != nil {
		return err
	}
	checkKind := func(key, kind string) error {
		switch kind {
		case keySettings:
			_, err := decode[Settings](data, key)
			return err
		case keyLink:
			_, err := decode[Link](data, key)
			return err
		case keySwitch:
			_, err := decode[switchState](data, key)
			return err
		case keyToken:
			_, err := decode[tokenRecord](data, key)
			return err
		case keyMM:
			_, err := decode[mmConfig](data, key)
			return err
		case keyMMToken:
			_, err := decode[tokenRecord](data, key)
			return err
		case keyChannels:
			_, err := decode[channelStore](data, key)
			return err
		case keyRuntime:
			_, err := decode[runtime](data, key)
			return err
		case keySilences:
			_, err := am.LoadSilences(data[key])
			return err
		case keyNflog:
			_, err := am.LoadLog(data[key], time.Hour)
			return err
		}
		return fmt.Errorf("alerts: unknown key %q", clipRunes(key, 64))
	}
	for _, k := range legacyKeys {
		if len(data[k]) > 0 {
			if err := checkKind(k, k); err != nil {
				return err
			}
		}
	}
	if len(data[keyLease]) > 0 {
		if _, err := decode[lease](data, keyLease); err != nil {
			return err
		}
	}
	if len(data[keyPrivate]) > 0 {
		if _, err := decode[sealedRecord](data, keyPrivate); err != nil {
			return err
		}
	}
	for k := range data {
		switch {
		case strings.HasPrefix(k, clusterPrefix):
			rest := strings.TrimPrefix(k, clusterPrefix)
			dot := strings.LastIndexByte(rest, '.')
			if dot <= 0 {
				return fmt.Errorf("alerts: malformed key %q", clipRunes(k, 64))
			}
			id, suffix := rest[:dot], rest[dot+1:]
			if _, err := normCluster(id); err != nil {
				return fmt.Errorf("alerts: invalid cluster in key %q", clipRunes(k, 64))
			}
			if err := checkKind(k, suffix); err != nil {
				return err
			}
		case strings.HasPrefix(k, botPrefix):
			if _, err := decode[botState](data, k); err != nil {
				return err
			}
		case strings.HasPrefix(k, mmBotPrefix):
			if _, err := decode[mmBotState](data, k); err != nil {
				return err
			}
		}
	}
	return nil
}
