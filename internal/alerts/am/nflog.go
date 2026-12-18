package am

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/prometheus/alertmanager/nflog"
	pb "github.com/prometheus/alertmanager/nflog/nflogpb"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/common/model"
	"google.golang.org/protobuf/encoding/protodelim"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// MaxLogBytes bounds the stored notification log; the oldest entries go first.
const MaxLogBytes = 256 << 10

// Told is what one channel was told about one alert.
type Told struct {
	// Sent is when it was last sent as firing or still open; zero: never.
	Sent time.Time
	// Resolved: the resolution was sent.
	Resolved bool
	// Fails counts failed attempts since the last success.
	Fails int
}

// Log is the notification log of one cluster: per group and channel (an
// upstream nflog entry whose receiver integration is the channel ID), the
// alerts the channel was told about, firing or resolved, and per alert in
// the entry's receiver data when it was sent and how often it failed.
type Log struct {
	l         *nflog.Log
	retention time.Duration
	dirty     bool
}

// LoadLog reads a snapshot written by Snapshot (nil: none). Entries are
// kept retention after their last change.
func LoadLog(snapshot []byte, retention time.Duration) (*Log, error) {
	o := nflog.Options{Retention: retention, Metrics: prometheus.NewRegistry()}
	if len(snapshot) > 0 {
		o.SnapshotReader = bytes.NewReader(snapshot)
	}
	l, err := nflog.New(o)
	if err != nil {
		return nil, fmt.Errorf("am: the stored notification log cannot be read: %w", err)
	}
	return &Log{l: l, retention: retention}, nil
}

// Dirty says whether the log changed since it was loaded.
func (l *Log) Dirty() bool { return l.dirty }

// Receiver is the nflog receiver of channel in receiver.
func Receiver(receiver, channel string) *pb.Receiver {
	return &pb.Receiver{GroupName: receiver, Integration: channel}
}

func (l *Log) entry(groupKey string, r *pb.Receiver) *pb.Entry {
	es, err := l.l.Query(nflog.QGroupKey(groupKey), nflog.QReceiver(r))
	if err != nil || len(es) != 1 {
		return nil
	}
	return es[0]
}

func sentKey(fp model.Fingerprint) string     { return "s:" + fp.String() }
func resolvedKey(fp model.Fingerprint) string { return "r:" + fp.String() }
func failsKey(fp model.Fingerprint) string    { return "f:" + fp.String() }
func knownKey(fp model.Fingerprint) string    { return "k:" + fp.String() }

// Get returns what channel was told about fp in the group; ok is false
// when there is no record of fp at all.
func (l *Log) Get(groupKey string, r *pb.Receiver, fp model.Fingerprint) (Told, bool) {
	e := l.entry(groupKey, r)
	if e == nil {
		return Told{}, false
	}
	st := nflog.NewStore(e)
	var t Told
	sent, ok1 := st.GetInt(sentKey(fp))
	res, ok2 := st.GetInt(resolvedKey(fp))
	fails, _ := st.GetInt(failsKey(fp))
	if _, known := st.GetInt(knownKey(fp)); !known && !ok1 && !ok2 {
		return Told{}, false
	}
	if ok1 && sent != 0 {
		t.Sent = time.Unix(0, sent).UTC()
	}
	t.Resolved = ok2 && res != 0
	t.Fails = int(fails)
	return t, true
}

// Set records what channel was told about fp in the group at now.
func (l *Log) Set(groupKey string, r *pb.Receiver, fp model.Fingerprint, t Told, now time.Time) error {
	return l.update(groupKey, r, now, func(d map[string]*pb.ReceiverDataValue) {
		setOrDelete(d, sentKey(fp), unixNano(t.Sent))
		setOrDelete(d, resolvedKey(fp), boolInt(t.Resolved))
		setOrDelete(d, failsKey(fp), int64(t.Fails))
		setOrDelete(d, knownKey(fp), 1)
	})
}

// Forget drops fp from the group's entries of every channel in receivers.
func (l *Log) Forget(groupKey string, rs []*pb.Receiver, fp model.Fingerprint, now time.Time) error {
	for _, r := range rs {
		if _, ok := l.Get(groupKey, r, fp); !ok {
			continue
		}
		if err := l.update(groupKey, r, now, func(d map[string]*pb.ReceiverDataValue) {
			delete(d, sentKey(fp))
			delete(d, resolvedKey(fp))
			delete(d, failsKey(fp))
			delete(d, knownKey(fp))
		}); err != nil {
			return err
		}
	}
	return nil
}

// Prune forgets every alert of the log that keep does not accept.
func (l *Log) Prune(keep func(fp model.Fingerprint) bool, now time.Time) error {
	es, err := l.Entries()
	if err != nil {
		return err
	}
	for _, me := range es {
		e := me.Entry
		drop := map[model.Fingerprint]bool{}
		for k := range e.ReceiverData {
			if fp, ok := FingerprintKey(k); ok && !keep(fp) {
				drop[fp] = true
			}
		}
		for fp := range drop {
			if err := l.Forget(string(e.GroupKey), []*pb.Receiver{e.Receiver}, fp, now); err != nil {
				return err
			}
		}
	}
	return nil
}

func unixNano(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixNano()
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

func setOrDelete(d map[string]*pb.ReceiverDataValue, key string, v int64) {
	if v == 0 {
		delete(d, key)
		return
	}
	d[key] = &pb.ReceiverDataValue{Value: &pb.ReceiverDataValue_IntVal{IntVal: v}}
}

func (l *Log) update(groupKey string, r *pb.Receiver, now time.Time, change func(map[string]*pb.ReceiverDataValue)) error {
	prev := l.entry(groupKey, r)
	data := map[string]*pb.ReceiverDataValue{}
	if prev != nil {
		maps.Copy(data, prev.ReceiverData)
	}
	change(data)
	ts := now
	if prev != nil && !prev.Timestamp.AsTime().Before(ts) {
		// Upstream keeps the newer of two entries.
		ts = prev.Timestamp.AsTime().Add(time.Nanosecond)
	}
	e := &pb.Entry{Receiver: r, GroupKey: []byte(groupKey), Timestamp: timestamppb.New(ts), ReceiverData: data}
	for k, v := range data {
		fp, ok := FingerprintKey(k)
		if !ok {
			continue
		}
		switch k[0] {
		case 's':
			if !slices.Contains(e.FiringAlerts, uint64(fp)) && v.GetIntVal() != 0 {
				e.FiringAlerts = append(e.FiringAlerts, uint64(fp))
			}
		case 'r':
			e.ResolvedAlerts = append(e.ResolvedAlerts, uint64(fp))
		}
	}
	e.FiringAlerts = slices.DeleteFunc(e.FiringAlerts, func(h uint64) bool { return slices.Contains(e.ResolvedAlerts, h) })
	slices.Sort(e.FiringAlerts)
	slices.Sort(e.ResolvedAlerts)
	// Upstream drops an entry whose expiry is behind the wall clock; k9w's
	// clock can be behind it in tests.
	base := ts
	if wall := time.Now(); wall.After(base) {
		base = wall
	}
	var b bytes.Buffer
	if _, err := protodelim.MarshalTo(&b, &pb.MeshEntry{Entry: e, ExpiresAt: timestamppb.New(base.Add(l.retention))}); err != nil {
		return err
	}
	if err := l.l.Merge(b.Bytes()); err != nil {
		return err
	}
	l.dirty = true
	return nil
}

// Entries returns every entry of the log.
func (l *Log) Entries() ([]*pb.MeshEntry, error) {
	raw, err := l.l.MarshalBinary()
	if err != nil {
		return nil, err
	}
	return decodeEntries(raw)
}

func decodeEntries(raw []byte) ([]*pb.MeshEntry, error) {
	var out []*pb.MeshEntry
	br := bufio.NewReader(bytes.NewReader(raw))
	for {
		var e pb.MeshEntry
		err := protodelim.UnmarshalFrom(br, &e)
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		out = append(out, &e)
	}
}

// Snapshot writes the log in upstream's snapshot format, dropping the
// oldest entries beyond MaxLogBytes.
func (l *Log) Snapshot() ([]byte, error) {
	raw, err := l.l.MarshalBinary()
	if err != nil || len(raw) <= MaxLogBytes {
		return raw, err
	}
	es, err := decodeEntries(raw)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(es, func(a, b *pb.MeshEntry) int {
		return b.Entry.Timestamp.AsTime().Compare(a.Entry.Timestamp.AsTime())
	})
	var out bytes.Buffer
	for _, e := range es {
		var one bytes.Buffer
		if _, err := protodelim.MarshalTo(&one, e); err != nil {
			return nil, err
		}
		if out.Len()+one.Len() > MaxLogBytes {
			break
		}
		out.Write(one.Bytes())
	}
	return out.Bytes(), nil
}

// Rewrite keeps only the entries keep accepts, changed as keep leaves them.
func (l *Log) Rewrite(keep func(e *pb.Entry) bool) error {
	es, err := l.Entries()
	if err != nil {
		return err
	}
	var out bytes.Buffer
	changed := false
	for _, e := range es {
		if !keep(e.Entry) {
			changed = true
			continue
		}
		if _, err := protodelim.MarshalTo(&out, e); err != nil {
			return err
		}
	}
	if !changed {
		return nil
	}
	nl, err := LoadLog(out.Bytes(), l.retention)
	if err != nil {
		return err
	}
	l.l, l.dirty = nl.l, true
	return nil
}

// SeedEntry is one channel's record of one alert, for the upgrade from the
// state k9w kept before the engine.
type SeedEntry struct {
	GroupKey string
	Receiver *pb.Receiver
	FP       model.Fingerprint
	Told     Told
}

// Seed records entries that the log does not know yet.
func (l *Log) Seed(entries []SeedEntry, now time.Time) error {
	for _, s := range entries {
		if _, ok := l.Get(s.GroupKey, s.Receiver, s.FP); ok {
			continue
		}
		if err := l.Set(s.GroupKey, s.Receiver, s.FP, s.Told, now); err != nil {
			return err
		}
	}
	return nil
}

// FingerprintKey parses the alert of a receiver data key ("s:<fp>").
func FingerprintKey(k string) (model.Fingerprint, bool) {
	if len(k) < 3 || k[1] != ':' {
		return 0, false
	}
	fp, err := strconv.ParseUint(k[2:], 16, 64)
	return model.Fingerprint(fp), err == nil
}
