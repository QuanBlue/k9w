package ai

import (
	"context"
	"strings"
	"testing"
)

// Stored keys are bound to the endpoint they were entered for: re-saving a
// provider id with another type, base URL or allowInsecure deletes its shared
// and personal keys, and a file key never follows the id to another server.

const (
	secretShared = "sk-shared-0123456789"
	secretUser   = "sk-alice-0123456789"
	secretFile   = "sk-file-0123456789"
)

func provDoc(base string, insecure bool, typ string) string {
	ins := "false"
	if insecure {
		ins = "true"
	}
	return `{"providers":[{"id":"p","type":"` + typ + `","baseURL":"` + base + `","allowInsecure":` + ins +
		`,"allowUserKeys":true,"models":[{"id":"m"}]}]}`
}

// mark is the position in the record of what adapters were built and called
// with; keysSince lists the keys seen after it.
type mark struct{ builds, calls int }

func (f *keyedProvs) mark() mark {
	f.mu.Lock()
	defer f.mu.Unlock()
	return mark{len(f.builds), len(f.calls)}
}

func (f *keyedProvs) keysSince(m mark) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.builds[m.builds:] {
		out = append(out, c.key)
	}
	for _, c := range f.calls[m.calls:] {
		out = append(out, c.key)
	}
	return out
}

// noKeyLeaked fails when a key other than "" was used since m.
func noKeyLeaked(t *testing.T, f *keyedProvs, m mark) {
	t.Helper()
	for _, k := range f.keysSince(m) {
		if k != "" {
			t.Fatalf("a stored key was used with the new endpoint: %q", k)
		}
	}
}

func TestEndpointChangeDropsStoredKeys(t *testing.T) {
	const base = "https://llm.example.com/v1"
	cases := []struct {
		name string
		next string
		same bool
	}{
		{"other host", provDoc("https://evil.example.net/v1", false, "openai"), false},
		{"other type", provDoc(base, false, "openai-compatible"), false},
		{"allowInsecure", provDoc(base, true, "openai"), false},
		{"base default to explicit", provDoc("", false, "openai"), false},
		{"same endpoint", provDoc(base, false, "openai"), true},
		{"trailing slash and case", provDoc("https://LLM.example.com/v1/", false, "openai"), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newAdminEnv(t, nil)
			ctx := context.Background()
			e.put(provDoc(base, false, "openai"))
			if err := e.adm.SetSharedKey(ctx, "p", secretShared); err != nil {
				t.Fatal(err)
			}
			if err := e.adm.SetUserKey(ctx, "alice", "p", secretUser); err != nil {
				t.Fatal(err)
			}
			d, err := DecodeDoc([]byte(tc.next))
			if err != nil {
				t.Fatal(err)
			}
			_, clears, err := e.adm.PutConfig(ctx, d)
			if err != nil {
				t.Fatal(err)
			}
			if tc.same {
				if len(clears) != 0 || e.adm.View(ctx).UserKeys["p"] != 1 || e.adm.View(ctx).Keys["p"] != SourceWeb {
					t.Fatalf("an unchanged endpoint lost keys: %+v %+v", clears, e.adm.View(ctx))
				}
				e.turn(idAliceE, "p/m")
				if c := e.provs.lastCall(t); c.key != secretUser {
					t.Fatalf("own key not used: %+v", c)
				}
				return
			}
			if len(clears) != 1 || clears[0] != (KeyClear{Provider: "p", Shared: true, Users: 1}) {
				t.Fatalf("clears %+v", clears)
			}
			if got := strings.Join(e.entries(), " "); got != "config" {
				t.Fatalf("entries %s", got)
			}
			if v := e.adm.View(ctx); v.UserKeys["p"] != 0 || v.Keys["p"] != SourceNone {
				t.Fatalf("view %+v", v)
			}
			// Neither a chat turn nor a check can send an old key to the new host.
			m := e.provs.mark()
			e.turn(idAliceE, "p/m")
			if _, err := e.adm.Check(ctx, "p", "m"); err != nil {
				t.Fatal(err)
			}
			if len(e.provs.keysSince(m)) == 0 {
				t.Fatal("nothing was built or called")
			}
			noKeyLeaked(t, e.provs, m)
		})
	}
}

func TestEndpointChangeFromTheFileConfiguration(t *testing.T) {
	file := &Config{Providers: []ProviderConfig{{
		ID: "p", Type: "openai", BaseURL: "https://llm.example.com/v1", AllowUserKeys: true, key: secretFile,
		Models: []ModelConfig{{ID: "m"}},
	}}}
	ctx := context.Background()

	t.Run("web provider with another host never gets the file key", func(t *testing.T) {
		e := newAdminEnv(t, file)
		e.put(provDoc("https://evil.example.net/v1", false, "openai"))
		if v := e.adm.View(ctx); v.Keys["p"] != SourceNone {
			t.Fatalf("view %+v", v)
		}
		m := e.provs.mark()
		if _, err := e.adm.Check(ctx, "p", "m"); err != nil {
			t.Fatal(err)
		}
		e.turn(idAliceE, "p/m")
		if len(e.provs.keysSince(m)) == 0 {
			t.Fatal("nothing was built or called")
		}
		noKeyLeaked(t, e.provs, m)
	})

	t.Run("web provider with the file's endpoint keeps the file key", func(t *testing.T) {
		e := newAdminEnv(t, file)
		e.put(provDoc("https://llm.example.com/v1", false, "openai"))
		if v := e.adm.View(ctx); v.Keys["p"] != SourceFile {
			t.Fatalf("view %+v", v)
		}
		e.turn(idBobE, "p/m")
		if c := e.provs.lastCall(t); c.key != secretFile {
			t.Fatalf("call %+v", c)
		}
	})

	t.Run("first save moving a file provider drops keys stored for it", func(t *testing.T) {
		e := newAdminEnv(t, file)
		if err := e.adm.SetSharedKey(ctx, "p", secretShared); err != nil {
			t.Fatal(err)
		}
		if err := e.adm.SetUserKey(ctx, "alice", "p", secretUser); err != nil {
			t.Fatal(err)
		}
		e.put(provDoc("https://evil.example.net/v1", false, "openai"))
		if got := strings.Join(e.entries(), " "); got != "config" {
			t.Fatalf("entries %s", got)
		}
	})

	t.Run("reset keeps console keys safely bound and never sends them to a different endpoint", func(t *testing.T) {
		e := newAdminEnv(t, file)
		e.put(provDoc("https://evil.example.net/v1", false, "openai"))
		if err := e.adm.SetSharedKey(ctx, "p", secretShared); err != nil {
			t.Fatal(err)
		}
		if err := e.adm.SetUserKey(ctx, "alice", "p", secretUser); err != nil {
			t.Fatal(err)
		}
		clears, err := e.adm.ResetConfig(ctx)
		if err != nil {
			t.Fatal(err)
		}
		// Default Reset preserves stored keys; endpoint binding prevents sending them to file's endpoint.
		if len(clears) != 0 || strings.Join(e.entries(), " ") != "key.p ukey.alice.p" {
			t.Fatalf("clears %+v entries %v", clears, e.entries())
		}
		// The file key applies again, to the file's own endpoint, and stored keys are marked stale.
		if v := e.adm.View(ctx); v.Keys["p"] != SourceFile {
			t.Fatalf("view %+v", v)
		}
		e.turn(idAliceE, "p/m")
		if c := e.provs.lastCall(t); c.key != secretFile {
			t.Fatalf("stored key for another endpoint was sent: %+v", c)
		}
		// Explicit resetKeys=true deletes stored keys.
		clears, err = e.adm.ResetConfigWithKeys(ctx, true)
		if err != nil || len(clears) != 1 || clears[0] != (KeyClear{Provider: "p", Shared: true, Users: 1}) || len(e.entries()) != 0 {
			t.Fatalf("reset with keys: clears %+v entries %v err %v", clears, e.entries(), err)
		}
	})

	t.Run("reset keeps keys when the endpoint is the same", func(t *testing.T) {
		e := newAdminEnv(t, file)
		e.put(provDoc("https://llm.example.com/v1", false, "openai"))
		if err := e.adm.SetUserKey(ctx, "alice", "p", secretUser); err != nil {
			t.Fatal(err)
		}
		clears, err := e.adm.ResetConfig(ctx)
		if err != nil || len(clears) != 0 || strings.Join(e.entries(), " ") != "ukey.alice.p" {
			t.Fatalf("clears %+v err %v entries %v", clears, err, e.entries())
		}
	})
}
