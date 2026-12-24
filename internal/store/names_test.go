package store

import (
	"math"
	"testing"
	"time"
)

func TestStoreNames(t *testing.T) {
	if got := DefaultAlertmanagerFile("/data/users.json"); got != "/data/alertmanager.json" {
		t.Error(got)
	}
	names := EventsSecretNames()
	if len(names) != EventsShards || names[0] != EventsSecretPrefix+"0" || names[EventsShards-1] != EventsSecretPrefix+"7" {
		t.Error(names)
	}
}

func TestAccountCreationTimeIsKnownOnlyFromATimeVersion(t *testing.T) {
	for ver, want := range map[uint64]time.Time{
		0:                   {},
		7:                   {},
		math.MaxUint64:      {},
		uint64(userVerTime): time.UnixMilli(userVerTime),
	} {
		if got := (User{Ver: ver}).CreatedAbout(); !got.Equal(want) {
			t.Errorf("%d: %v", ver, got)
		}
	}
}
