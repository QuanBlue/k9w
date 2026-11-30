package ai

import (
	"context"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/store"
)

// A key stored on the web is bound to the endpoint it was entered for. When
// the file configuration changes under it (edited, then k9w restarted), the key
// is refused for the new endpoint and shown as needing to be entered again.

func fileProv(base string) *Config {
	return &Config{Providers: []ProviderConfig{{
		ID: "p", Type: "openai", BaseURL: base, AllowUserKeys: true, Models: []ModelConfig{{ID: "m"}},
	}}}
}

// restart builds a new admin on the same backend with another file config.
func (e *adminEnv) restart(file *Config) *adminEnv {
	e.t.Helper()
	n := newAdminEnv(e.t, file)
	n.b, n.key = e.b, e.key
	st, err := NewStore(e.b, e.key, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	n.adm = NewAdmin(context.Background(), AdminOptions{Service: n.svc, File: file, Store: st, Groups: func() []string { return n.allow }})
	return n
}

func TestStoredKeysAreBoundToTheEndpointAcrossRestart(t *testing.T) {
	ctx := context.Background()
	e := newAdminEnv(t, fileProv("https://llm.example.com/v1"))
	if err := e.adm.SetSharedKey(ctx, "p", secretShared); err != nil {
		t.Fatal(err)
	}
	if err := e.adm.SetUserKey(ctx, "alice", "p", secretUser); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(e.allEntries(), " "); got != "bind.key.p bind.ukey.alice.p key.p ukey.alice.p" {
		t.Fatalf("entries %s", got)
	}

	// Restart with the same endpoint (trailing slash only): keys stay in use.
	same := e.restart(fileProv("https://LLM.example.com/v1/"))
	if v := same.adm.View(ctx); v.Keys["p"] != SourceWeb {
		t.Fatalf("view %+v", v)
	}
	same.turn(idAliceE, "p/m")
	if c := same.provs.lastCall(t); c.key != secretUser {
		t.Fatalf("call %+v", c)
	}

	// Restart with another host: neither key may be sent there.
	moved := e.restart(fileProv("https://evil.example.net/v1"))
	v := moved.adm.View(ctx)
	if v.Keys["p"] != SourceStale {
		t.Fatalf("shared key not shown as stale: %+v", v)
	}
	info, err := moved.adm.UserKeys("alice")
	if err != nil || len(info) != 1 || info[0].HasOwnKey || info[0].HasSharedKey || !info[0].OwnKeyStale || !info[0].SharedKeyStale {
		t.Fatalf("user keys %+v err %v", info, err)
	}
	m := moved.provs.mark()
	moved.turn(idAliceE, "p/m")
	if _, err := moved.adm.Check(ctx, "p", "m"); err != nil {
		t.Fatal(err)
	}
	if len(moved.provs.keysSince(m)) == 0 {
		t.Fatal("nothing was built or called")
	}
	noKeyLeaked(t, moved.provs, m)

	// Entering the keys again binds them to the new endpoint.
	if err := moved.adm.SetSharedKey(ctx, "p", secretShared); err != nil {
		t.Fatal(err)
	}
	if err := moved.adm.SetUserKey(ctx, "alice", "p", secretUser); err != nil {
		t.Fatal(err)
	}
	if v := moved.adm.View(ctx); v.Keys["p"] != SourceWeb {
		t.Fatalf("view %+v", v)
	}
	moved.turn(idAliceE, "p/m")
	if c := moved.provs.lastCall(t); c.key != secretUser {
		t.Fatalf("call %+v", c)
	}
}

func TestKeysWithoutRecordAreBoundOnFirstLoad(t *testing.T) {
	ctx := context.Background()
	e := newAdminEnv(t, fileProv("https://llm.example.com/v1"))
	// A key stored before keys were bound has no record.
	sealed, err := store.Seal(e.key, sharedAAD("p"), []byte(secretShared))
	if err != nil {
		t.Fatal(err)
	}
	snap, err := e.b.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.b.Save(ctx, snap, map[string][]byte{"key.p": sealed}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(e.allEntries(), " "); got != "key.p" {
		t.Fatalf("entries %s", got)
	}
	n := e.restart(fileProv("https://llm.example.com/v1"))
	if v := n.adm.View(ctx); v.Keys["p"] != SourceWeb {
		t.Fatalf("view %+v", v)
	}
	if got := strings.Join(n.allEntries(), " "); got != "bind.key.p key.p" {
		t.Fatalf("the endpoint was not recorded: %s", got)
	}
	// A later move of the endpoint now makes it stale.
	moved := n.restart(fileProv("https://evil.example.net/v1"))
	if v := moved.adm.View(ctx); v.Keys["p"] != SourceStale {
		t.Fatalf("view %+v", v)
	}
}

func TestBindFingerprint(t *testing.T) {
	a := bindFP("openai", "https://llm.example.com/v1", false)
	for name, b := range map[string]string{
		"slash/case": bindFP("openai", "https://LLM.example.com/v1/", false),
		"default":    bindFP("openai", "", false),
	} {
		if name == "slash/case" && a != b {
			t.Fatalf("%s: fingerprints differ", name)
		}
		if name == "default" && a == b {
			t.Fatalf("%s: fingerprints equal", name)
		}
	}
	if a == bindFP("openai", "https://llm.example.com/v1", true) || a == bindFP("anthropic", "https://llm.example.com/v1", false) {
		t.Fatal("type or allowInsecure not part of the fingerprint")
	}
}
