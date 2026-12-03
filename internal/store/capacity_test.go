package store

import (
	"errors"
	"testing"
)

func TestFullSecretIsAnErrorOfItsOwn(t *testing.T) {
	b := &SecretBackend{namespace: "ns", name: "k9w-users"}
	body := []byte(`{"reason":"Invalid","message":"Secret \"k9w-users\" is invalid: data: Too long: may not be more than 1048576 bytes"}`)
	err := b.statusError("PUT", 422, body)
	var fe *FullError
	if !errors.Is(err, ErrFull) || !errors.As(err, &fe) || fe.Secret != "k9w-users" {
		t.Fatalf("err %v", err)
	}
	if err := b.statusError("PUT", 422, []byte(`{"reason":"Invalid","message":"something else"}`)); errors.Is(err, ErrFull) {
		t.Fatalf("any 422 is full: %v", err)
	}
}

func TestSecretUsage(t *testing.T) {
	noteUsage("cap-test", "k9w-users", map[string][]byte{"a": make([]byte, SecretLimit*85/100)})
	noteUsage("cap-test", ConvSecretPrefix+"1", map[string][]byte{"a": make([]byte, SecretLimit)})
	defer usage.Delete("cap-test/k9w-users")
	defer usage.Delete("cap-test/" + ConvSecretPrefix + "1")
	u := Usage()
	if len(u) == 0 || u[0].Secret != "k9w-users" || u[0].Percent() != 84 && u[0].Percent() != 85 {
		t.Fatalf("%+v", u)
	}
	for _, x := range u {
		if x.Secret == ConvSecretPrefix+"1" {
			t.Fatal("a conversation shard is listed")
		}
	}
}
