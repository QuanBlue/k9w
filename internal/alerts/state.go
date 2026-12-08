package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// Everything the feature keeps is in one store (Secret k9w-alerts, or
// alerts.json): the settings, the linked group, the poller's claim and what it
// has to remember, so that another replica takes over without repeating or
// losing alerts. The bot token set in the admin console is in it too, sealed
// (see token.go); a token from a file is never copied into it.

// Schema is the version of the stored format (backups).
const Schema = 1

// The data keys of the store.
const (
	keySettings = "settings"
	keyLink     = "link"
	keyLease    = "lease"
	keyRuntime  = "runtime"
	keySwitch   = "switch"
	keyToken    = "token"
)

// Bounds of what is remembered, far below the 1 MiB of a Secret.
const (
	maxDeliveries = 50
	maxOpen       = 500
	maxThreads    = 200
	maxInbox      = 100
	maxNotLinked  = 200
)

// Link is the linked group and the pending one-time code.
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

// lease says which replica polls. It holds no expiry time, because hosts'
// clocks differ: each process counts the TTL from when it first saw Seq.
type lease struct {
	Holder string `json:"holder,omitempty"`
	Seq    int64  `json:"seq,omitempty"`
}

// Status is what the poller last saw, for the admin console.
type Status struct {
	Replica   string    `json:"replica,omitempty"`
	BotName   string    `json:"botName,omitempty"`
	LastPoll  time.Time `json:"lastPoll,omitzero"`
	LastError string    `json:"lastError,omitempty"`
	LastErrAt time.Time `json:"lastErrorAt,omitzero"`
	// RuleErrors says why a rule could not be checked.
	RuleErrors map[string]string `json:"ruleErrors,omitempty"`
}

// Open is a condition that is true now, or a security event not sent yet.
type Open struct {
	Kind      string    `json:"kind"`
	Namespace string    `json:"ns,omitempty"`
	Name      string    `json:"name"`
	Detail    string    `json:"detail,omitempty"`
	FirstSeen time.Time `json:"firstSeen"`
	LastSeen  time.Time `json:"lastSeen"`
	// Sent is when it was last told to the group; zero: not yet.
	Sent time.Time `json:"sent,omitzero"`
	// Resolved is set when it cleared and the group has not been told yet.
	Resolved bool `json:"resolved,omitempty"`
}

// Delivery is one message of the delivery log.
type Delivery struct {
	ID    string    `json:"id"`
	At    time.Time `json:"at"`
	Kind  string    `json:"kind"`
	State string    `json:"state"` // firing, repeat, resolved or test
	Count int       `json:"count"`
	Items []string  `json:"items,omitempty"`
	// Result is sent, failed or held (the hourly limit).
	Result string `json:"result"`
	Error  string `json:"error,omitempty"`
}

// thread ties a message of the bot to the conversation it belongs to.
type thread struct {
	Message int64  `json:"m"`
	Conv    string `json:"c"`
}

type runtime struct {
	Offset     int64                `json:"offset,omitempty"`
	Status     Status               `json:"status"`
	Open       map[string]*Open     `json:"open,omitempty"`
	Sent       []time.Time          `json:"sent,omitempty"`
	Deliveries []Delivery           `json:"deliveries,omitempty"`
	Threads    []thread             `json:"threads,omitempty"`
	NotLinked  map[string]time.Time `json:"notLinked,omitempty"`
	// Inbox holds the security events any replica saw, for the poller.
	Inbox []Event `json:"inbox,omitempty"`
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

// mutate changes one key with a compare-and-swap, retrying on conflicts. fn
// returns errKeep to write nothing. A value that cannot be read starts over,
// except the settings: those are never replaced by guesses.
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
			if key == keySettings {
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

// Check verifies the data of the store, for backups.
func Check(data map[string][]byte) error {
	if _, err := decode[Settings](data, keySettings); err != nil {
		return err
	}
	if _, err := decode[Link](data, keyLink); err != nil {
		return err
	}
	if _, err := decode[switchState](data, keySwitch); err != nil {
		return err
	}
	if _, err := decode[tokenRecord](data, keyToken); err != nil {
		return err
	}
	_, err := decode[runtime](data, keyRuntime)
	return err
}
