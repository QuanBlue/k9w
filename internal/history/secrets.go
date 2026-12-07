package history

// Whether Secrets are recorded is an administrator's switch, off by default.
// It is kept next to the history (sealed, in the first store), so every replica
// follows it and no restart is needed. While it is off no Secret is listed,
// watched or recorded; what was recorded before stays until the retention
// drops it.

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// States of the Secret history besides those of a watch (Status).
const WatchOff = "off"

const (
	// settingsKey is the key of the switch in the first store.
	settingsKey  = "settings"
	settingsPoll = 15 * time.Second
)

var settingsAAD = []byte("k9w-history:settings")

// SecretsSetting is the switch as stored.
type SecretsSetting struct {
	Secrets bool   `json:"secrets"`
	By      string `json:"by,omitempty"`
	// At is when it was last changed, unix milliseconds.
	At int64 `json:"at,omitempty"`
}

// settings reads the switch; off when nothing was stored, or when what was
// stored cannot be read (keys replaced by a restore, a damaged value). An error
// means the store did not answer.
func (s *docStore) settings(ctx context.Context) (SecretsSetting, error) {
	var out SecretsSetting
	ctx, cancel := context.WithTimeout(ctx, loadTimeout)
	defer cancel()
	snap, err := s.shards[0].Load(ctx)
	if err != nil {
		return out, err
	}
	raw := snap.Data[settingsKey]
	if len(raw) == 0 {
		return out, nil
	}
	if s.key != nil {
		if raw, err = store.Open(s.key, settingsAAD, raw); err != nil {
			s.log.Warn("history: the stored setting cannot be read; Secrets are not recorded", "err", err)
			return SecretsSetting{}, nil
		}
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		s.log.Warn("history: the stored setting cannot be read; Secrets are not recorded", "err", err)
		return SecretsSetting{}, nil
	}
	return out, nil
}

func (s *docStore) saveSettings(ctx context.Context, v SecretsSetting) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if s.key != nil {
		if raw, err = store.Seal(s.key, settingsAAD, raw); err != nil {
			return err
		}
	}
	for attempt := range store.CASAttempts {
		if err := store.CASBackoff(ctx, attempt); err != nil {
			return err
		}
		snap, err := s.shards[0].Load(ctx)
		if err != nil {
			return err
		}
		data := maps.Clone(snap.Data)
		if data == nil {
			data = map[string][]byte{}
		}
		data[settingsKey] = raw
		err = s.shards[0].Save(ctx, snap, data)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		return err
	}
	return store.ErrConflict
}

// watching is what Start gives the watch of the Secrets to run with.
type watching struct {
	ctx    context.Context
	client *kube.Client
	lists  chan struct{}
}

// SecretsState says whether Secrets are recorded.
type SecretsState struct {
	SecretsSetting
	// Status is WatchOff, or the state of the watch of the Secrets:
	// WatchForbidden means nothing is recorded although the switch is on.
	Status string
}

// Secrets returns the switch and the state of the watch, after reading the
// stored switch again: another replica may have changed it.
func (r *Recorder) Secrets(ctx context.Context) (SecretsState, error) {
	r.ctl.Lock()
	defer r.ctl.Unlock()
	v, err := r.syncSecretsLocked(ctx)
	return SecretsState{SecretsSetting: v, Status: r.SecretsStatus()}, err
}

// SetSecrets stores the switch and starts or stops the watch of the Secrets.
func (r *Recorder) SetSecrets(ctx context.Context, on bool, by string) error {
	r.ctl.Lock()
	defer r.ctl.Unlock()
	v := SecretsSetting{Secrets: on, By: by, At: r.now().UnixMilli()}
	if err := r.docs.saveSettings(ctx, v); err != nil {
		return err
	}
	r.applySecretsLocked(on)
	return nil
}

// RecordsSecrets reports whether the switch is on.
func (r *Recorder) RecordsSecrets() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.secretsOn
}

// SecretsStatus is the state of the Secret history, as this replica knows it.
func (r *Recorder) SecretsStatus() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.secretsOn {
		return WatchOff
	}
	if s := r.status[secretGVR]; s != "" {
		return s
	}
	return WatchStarting
}

var secretGVR = kube.GVR{Version: "v1", Resource: "secrets"}

// syncSecretsLocked applies the stored switch; r.ctl is held. When the store
// does not answer, what is known stays.
func (r *Recorder) syncSecretsLocked(ctx context.Context) (SecretsSetting, error) {
	v, err := r.docs.settings(ctx)
	if err != nil {
		return SecretsSetting{Secrets: r.RecordsSecrets()}, err
	}
	r.applySecretsLocked(v.Secrets)
	return v, nil
}

// applySecretsLocked starts or stops the watch of the Secrets; r.ctl is held.
func (r *Recorder) applySecretsLocked(on bool) {
	r.mu.Lock()
	r.secretsOn = on
	r.mu.Unlock()
	if !on {
		if r.secretStop != nil {
			r.secretStop()
			<-r.secretDone
			r.secretStop, r.secretDone = nil, nil
		}
		r.dropSecrets()
		return
	}
	run := r.run
	if r.secretStop != nil || run == nil || run.ctx.Err() != nil {
		return
	}
	k, _ := Tracked(secretGVR)
	ctx, cancel := context.WithCancel(run.ctx)
	done := make(chan struct{})
	r.secretStop, r.secretDone = cancel, done
	r.wg.Go(func() {
		defer close(done)
		r.watch(ctx, run.client, k, run.lists)
	})
}

// dropSecrets forgets what is known of the Secrets, but for the hashes of what
// is stored: turning the switch on again records what changed meanwhile.
func (r *Recorder) dropSecrets() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.secretsAllowed = false
	delete(r.status, secretGVR)
	for key := range r.cache {
		if strings.HasPrefix(key, "/secrets/") {
			r.forget(key)
		}
	}
}

// followSetting runs the watch of the Secrets as the stored switch says, until
// ctx ends.
func (r *Recorder) followSetting(ctx context.Context, c *kube.Client, lists chan struct{}) {
	sync := func() {
		r.ctl.Lock()
		defer r.ctl.Unlock()
		if _, err := r.syncSecretsLocked(ctx); err != nil && ctx.Err() == nil {
			r.log.Warn("history: cannot read the stored setting", "err", err)
		}
	}
	r.ctl.Lock()
	if ctx.Err() == nil {
		r.run = &watching{ctx: ctx, client: c, lists: lists}
		// The switch may have been set before the watches began.
		r.applySecretsLocked(r.RecordsSecrets())
	}
	r.ctl.Unlock()
	sync()
	t := time.NewTicker(r.poll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			sync()
		}
	}
}
