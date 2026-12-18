package alerts

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

func key32() []byte { return bytes.Repeat([]byte{7}, store.KeySize) }

// webEnv has no token file: the token is the admin console's.
func webEnv(t *testing.T, change func(*Options)) *env {
	return newEnv(t, func(o *Options) {
		o.TokenFile, o.TokenKey = "", key32()
		o.Tick, o.PollTimeout, o.LeaseTTL = 20*time.Millisecond, time.Second, 600*time.Millisecond
		o.Now = time.Now
		if change != nil {
			change(o)
		}
	})
}

// waitFor polls ok for up to 30s; loaded -race runs of the whole repo can
// take over 10s to deliver a fake chat event.
func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("timed out: " + what)
		}
	}
}

func TestWebTokenIsSealedAndNeverShown(t *testing.T) {
	e := webEnv(t, nil)
	ctx := t.Context()
	v, err := e.s.View(ctx, primaryID)
	if err != nil || v.TokenSet || !v.TokenStorable || v.TokenSource != "" || !strings.Contains(v.TokenProblem, "Admin > Clusters") {
		t.Fatalf("before: %+v %v", v, err)
	}
	for _, bad := range []string{"", "nope", "12:short", testToken + " x"} {
		if err := e.s.SetToken(ctx, primaryID, bad, "root"); !errors.Is(err, ErrInvalid) || strings.Contains(err.Error(), "nope") {
			t.Fatalf("token %q: %v", bad, err)
		}
	}
	if err := e.s.SetToken(ctx, primaryID, "  "+testToken+"\n", "root"); err != nil {
		t.Fatal(err)
	}
	v, err = e.s.View(ctx, primaryID)
	if err != nil || !v.TokenSet || v.TokenSource != SourceWeb || v.TokenProblem != "" {
		t.Fatalf("after: %+v %v", v, err)
	}
	out, _ := json.Marshal(v)
	if strings.Contains(string(out), testToken) || strings.Contains(string(out), "SECRET-token") {
		t.Fatalf("the view holds the token: %s", out)
	}
	// At rest: sealed, in no key as plain text.
	snap, _ := e.s.o.Backend.Load(ctx)
	for k, raw := range snap.Data {
		if strings.Contains(string(raw), "SECRET-token") {
			t.Fatalf("key %s holds the token in plain text", k)
		}
	}
	if len(snap.Data[clusterKey(primaryID, keyToken)]) == 0 {
		t.Fatal("no token record")
	}
	if c, err := e.s.clientCtx(ctx, primaryID); err != nil || c.token != testToken {
		t.Fatalf("client %v", err)
	}
	// Ciphertext copied to another cluster fails to open because AAD binds the cluster ID.
	raw := append([]byte(nil), snap.Data[clusterKey(primaryID, keyToken)]...)
	snap.Data[clusterKey("prod", keyToken)] = raw
	if err := e.s.o.Backend.Save(ctx, snap, snap.Data); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.s.token(ctx, "prod"); err == nil {
		t.Fatal("token sealed for default opened under prod")
	}

	// Another key cannot open it: it counts as unset, with a reason.
	other := webEnv(t, func(o *Options) { o.Backend, o.TokenKey = e.s.o.Backend, bytes.Repeat([]byte{9}, store.KeySize) })
	v, _ = other.s.View(ctx, primaryID)
	if v.TokenSet || !strings.Contains(v.TokenProblem, "set it again") {
		t.Fatalf("wrong key: %+v", v)
	}
	if err := e.s.ClearToken(ctx, primaryID); err != nil {
		t.Fatal(err)
	}
	if v, _ = e.s.View(ctx, primaryID); v.TokenSet {
		t.Fatalf("cleared: %+v", v)
	}
	if err := e.s.ClearToken(ctx, primaryID); err != nil { // nothing to clear
		t.Fatal(err)
	}
}

func TestTokenFileWinsOverTheWebTokenOnlyOnPrimary(t *testing.T) {
	ctx := t.Context()
	shared := store.NewMemoryBackend()
	web := webEnv(t, func(o *Options) { o.Backend = shared })
	if err := web.s.SetToken(ctx, primaryID, "999999:another-token-0123456789", "root"); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, func(o *Options) { o.Backend, o.TokenKey = shared, key32() }) // with a token file
	v, err := e.s.View(ctx, primaryID)
	if err != nil || !v.TokenSet || v.TokenSource != SourceFile || v.TokenStorable {
		t.Fatalf("view %+v %v", v, err)
	}
	if c, err := e.s.clientCtx(ctx, primaryID); err != nil || c.token != testToken {
		t.Fatalf("the file's token must be used: %v", err)
	}
	if err := e.s.SetToken(ctx, primaryID, testToken, "root"); !errors.Is(err, ErrTokenFromFile) {
		t.Fatalf("set: %v", err)
	}
	if err := e.s.ClearToken(ctx, primaryID); !errors.Is(err, ErrTokenFromFile) {
		t.Fatalf("clear: %v", err)
	}
	// A remote cluster is NOT bound by the primary cluster's TokenFile.
	vp, err := e.s.View(ctx, "prod")
	if err != nil || vp.TokenSet || !vp.TokenStorable || vp.TokenSource != "" {
		t.Fatalf("remote view: %+v %v", vp, err)
	}
	if err := e.s.SetToken(ctx, "prod", testToken2, "root"); err != nil {
		t.Fatalf("remote set token: %v", err)
	}
	if c, err := e.s.clientCtx(ctx, "prod"); err != nil || c.token != testToken2 {
		t.Fatalf("remote client: %v", err)
	}

	// A file that cannot be used does not fall back to the web token.
	if err := os.WriteFile(e.s.o.TokenFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.clientCtx(ctx, primaryID); err == nil {
		t.Fatal("an empty file fell back to the web token")
	}
}

func TestNoKeyNoWebToken(t *testing.T) {
	e := webEnv(t, func(o *Options) { o.TokenKey = nil })
	if err := e.s.SetToken(t.Context(), primaryID, testToken, "root"); !errors.Is(err, ErrNoTokenKey) {
		t.Fatalf("%v", err)
	}
	if v, _ := e.s.View(t.Context(), primaryID); v.TokenStorable {
		t.Fatal("storable without a key")
	}
}

func TestSwitchDefaultAndOverride(t *testing.T) {
	ctx := t.Context()
	for _, def := range []bool{false, true} {
		e := webEnv(t, func(o *Options) { o.Enabled = def })
		v, err := e.s.View(ctx, primaryID)
		if err != nil || v.Enabled != def || v.EnabledSource != SourceDeployment || v.DeploymentEnabled != def {
			t.Fatalf("default %v: %+v %v", def, v, err)
		}
		if err := e.s.SetEnabled(ctx, primaryID, !def, "root"); err != nil {
			t.Fatal(err)
		}
		v, _ = e.s.View(ctx, primaryID)
		if v.Enabled != !def || v.EnabledSource != SourceWeb || v.DeploymentEnabled != def {
			t.Fatalf("override of %v: %+v", def, v)
		}
		// Back to the deployment's value: no override is left to hide a later change of it.
		if err := e.s.SetEnabled(ctx, primaryID, def, "root"); err != nil {
			t.Fatal(err)
		}
		if v, _ = e.s.View(ctx, primaryID); v.Enabled != def || v.EnabledSource != SourceDeployment {
			t.Fatalf("back to %v: %+v", def, v)
		}
		// Remote clusters always default to false (SourceDefault) regardless of primary deployment flag.
		vr, err := e.s.View(ctx, "prod")
		if err != nil || vr.Enabled || vr.EnabledSource != SourceDefault || vr.DeploymentEnabled {
			t.Fatalf("remote default %v: %+v %v", def, vr, err)
		}
	}
}

func TestSwitchStartsAndStopsThePollerWithoutRestart(t *testing.T) {
	ctx := t.Context()
	e := webEnv(t, func(o *Options) { o.Enabled = false })
	if err := e.s.SetToken(ctx, primaryID, testToken, "root"); err != nil {
		t.Fatal(err)
	}
	e.s.Start()
	defer e.s.Close()

	time.Sleep(300 * time.Millisecond)
	if n := e.tg.pollCount(); n != 0 {
		t.Fatalf("polled %d times while off", n)
	}
	// Events are not collected while off.
	e.s.Notify(primaryID, Event{Kind: KindSecurity, Name: "x"})
	if len(e.s.events) != 0 {
		t.Fatal("an event was taken while off")
	}

	if err := e.s.SetEnabled(ctx, primaryID, true, "root"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "polling after the switch is on", func() bool { return e.tg.pollCount() > 0 })

	if err := e.s.SetEnabled(ctx, primaryID, false, "root"); err != nil {
		t.Fatal(err)
	}
	// The claim is given up, and polling stops.
	waitFor(t, "the claim is released", func() bool {
		l, _ := read[lease](ctx, e.s.o.Backend, keyLease)
		return l.Holder == ""
	})
	time.Sleep(100 * time.Millisecond)
	n := e.tg.pollCount()
	time.Sleep(400 * time.Millisecond)
	if m := e.tg.pollCount(); m > n+1 {
		t.Fatalf("still polling after the switch was turned off: %d -> %d", n, m)
	}
}

func TestSwitchReachesAnotherReplicaThroughTheStore(t *testing.T) {
	ctx := t.Context()
	shared := store.NewMemoryBackend()
	clustersFn := func() []ClusterInfo {
		return []ClusterInfo{
			{ID: primaryID, DisplayName: "Primary", Primary: true},
			{ID: "prod", DisplayName: "Prod"},
		}
	}
	a := webEnv(t, func(o *Options) { o.Backend = shared; o.Enabled = false; o.Clusters = clustersFn })
	b := webEnv(t, func(o *Options) { o.Backend = shared; o.Enabled = false; o.Clusters = clustersFn })
	b.s.o.APIBase = a.tg.URL // b talks to a's Telegram stub
	b.s.Start()              // b is never told here: it reads the store
	defer b.s.Close()
	if err := a.s.SetToken(ctx, "prod", testToken2, "root"); err != nil {
		t.Fatal(err)
	}
	if err := a.s.SetEnabled(ctx, "prod", true, "root"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "b polls prod with the token and switch set through a", func() bool {
		return a.tg.pollCountFor(testToken2) > 0
	})
	// Turning prod off through a stops b's poller too.
	if err := a.s.SetEnabled(ctx, "prod", false, "root"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "b releases claim when all clusters off", func() bool {
		l, _ := read[lease](ctx, shared, keyLease)
		return l.Holder == ""
	})
}

func TestPollerPicksUpANewWebToken(t *testing.T) {
	ctx := t.Context()
	e := webEnv(t, func(o *Options) { o.Enabled = true })
	e.s.Start()
	defer e.s.Close()
	time.Sleep(200 * time.Millisecond)
	if n := e.tg.pollCount(); n != 0 {
		t.Fatalf("polled %d times without a token", n)
	}
	v, _ := e.s.View(ctx, primaryID)
	if v.TokenSet || v.TokenProblem == "" {
		t.Fatalf("status without a token: %+v", v)
	}
	if err := e.s.SetToken(ctx, primaryID, testToken, "root"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "polling with the new token", func() bool {
		if e.tg.pollCount() == 0 {
			return false
		}
		v, _ = e.s.View(ctx, primaryID)
		return v.TokenSet && v.Status.BotName != ""
	})
	// Clearing it stops the polling; the logs never hold the token.
	if err := e.s.ClearToken(ctx, primaryID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	n := e.tg.pollCount()
	time.Sleep(300 * time.Millisecond)
	if m := e.tg.pollCount(); m != n {
		t.Fatalf("polling went on without a token: %d -> %d", n, m)
	}
	if strings.Contains(e.logs.String(), "SECRET-token") {
		t.Fatal("the log holds the token")
	}
}

func TestMultiClusterSharedAndSeparateTokens(t *testing.T) {
	ctx := t.Context()
	clustersFn := func() []ClusterInfo {
		return []ClusterInfo{
			{ID: primaryID, DisplayName: "Primary", Primary: true},
			{ID: "prod", DisplayName: "Prod"},
			{ID: "lab", DisplayName: "Lab"},
		}
	}
	e := webEnv(t, func(o *Options) {
		o.Enabled = true
		o.Clusters = clustersFn
	})
	// Primary and prod share testToken; lab uses testToken2 (disabled initially).
	if err := e.s.SetToken(ctx, primaryID, testToken, "root"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.SetToken(ctx, "prod", testToken, "root"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.SetEnabled(ctx, "prod", true, "root"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.SetToken(ctx, "lab", testToken2, "root"); err != nil {
		t.Fatal(err)
	}
	e.s.Start()
	defer e.s.Close()

	waitFor(t, "shared token polled", func() bool { return e.tg.pollCountFor(testToken) > 0 })
	if n := e.tg.pollCountFor(testToken2); n != 0 {
		t.Fatalf("disabled lab token polled %d times", n)
	}

	// Both primary and prod can link via the shared bot without conflict.
	code1, _, err := e.s.LinkCode(ctx, primaryID)
	if err != nil {
		t.Fatal(err)
	}
	code2, _, err := e.s.LinkCode(ctx, "prod")
	if err != nil {
		t.Fatal(err)
	}
	e.tg.queueFor(testToken, update(groupID, 7, "/link "+code1), update(groupID2, 7, "/link "+code2))
	waitFor(t, "both clusters linked", func() bool {
		v1, _ := e.s.View(ctx, primaryID)
		v2, _ := e.s.View(ctx, "prod")
		return v1.Linked && v2.Linked
	})

	// Enable lab -> second independent poller starts for testToken2.
	if err := e.s.SetEnabled(ctx, "lab", true, "root"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "second bot polled", func() bool { return e.tg.pollCountFor(testToken2) > 0 })

	// List returns all 3 clusters in order with distinct summaries.
	summaries, err := e.s.List(ctx, clustersFn())
	if err != nil || len(summaries) != 3 {
		t.Fatalf("List: %+v %v", summaries, err)
	}
	if !summaries[0].Primary || !summaries[0].Linked || !summaries[1].Linked || summaries[2].Linked || !summaries[2].TokenSet {
		t.Fatalf("summaries: %+v", summaries)
	}
}

func TestMigrationFromV1AndBackup(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	srcFile := filepath.Join(dir, "alerts.json")
	bakFile := filepath.Join(dir, "alerts.json.v1.bak")

	// Seed a legacy v1 backend + source file containing a v1 sealed token (legacy AAD),
	// settings, link, switch, and runtime with an offset and status.
	sealed, err := store.Seal(key32(), tokenAADLegacy, []byte(testToken))
	if err != nil {
		t.Fatal(err)
	}
	legacySettings := DefaultSettings()
	legacySettings.RepeatHours = 8
	legacySettings.MaxPerHour = 12
	legacyLink := Link{ChatID: groupID, Title: "Legacy Ops", LinkedBy: "7"}
	legacySwitch := switchState{Set: true, Enabled: true, By: "root"}
	legacyRuntime := runtime{
		Offset: 42,
		Status: Status{BotName: "k9w_test_bot", Replica: "r1"},
		Open:   map[string]*Open{"k": {Kind: KindCrashLoop, Namespace: "a", Name: "p"}},
		NotLinked: map[string]time.Time{
			"-999": time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC),
		},
	}
	legacyTok := tokenRecord{Sealed: sealed, By: "root"}

	raw := map[string][]byte{}
	mustSet := func(k string, v any) {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		raw[k] = b
	}
	mustSet(keySettings, legacySettings)
	mustSet(keyLink, legacyLink)
	mustSet(keySwitch, legacySwitch)
	mustSet(keyToken, legacyTok)
	mustSet(keyRuntime, legacyRuntime)

	// Write matching source file on disk to verify backup creation.
	origFileBytes := []byte(`{"legacy":"v1-backup-content"}`)
	if err := os.WriteFile(srcFile, origFileBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	b := store.NewMemoryBackend()
	snap, _ := b.Load(ctx)
	if err := b.Save(ctx, snap, raw); err != nil {
		t.Fatal(err)
	}

	e := webEnv(t, func(o *Options) {
		o.Backend = b
		o.SourceFile = srcFile
		o.BackupFile = bakFile
	})

	migrated, err := e.s.Migrate(ctx)
	if err != nil || !migrated {
		t.Fatalf("Migrate: %v %v", migrated, err)
	}

	// Backup exists with 0600 permissions and original contents.
	info, err := os.Stat(bakFile)
	if err != nil {
		t.Fatalf("backup stat: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("backup mode: %o", info.Mode().Perm())
	}
	gotBak, _ := os.ReadFile(bakFile)
	if string(gotBak) != string(origFileBytes) {
		t.Fatalf("backup content: %q", gotBak)
	}

	// Primary cluster now holds all migrated settings, link, switch, token (re-sealed with v2 AAD), and runtime.
	v, err := e.s.View(ctx, primaryID)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Enabled || v.EnabledSource != SourceWeb || !v.TokenSet || v.TokenSource != SourceWeb || !v.Linked || v.ChatTitle != "Legacy Ops" || v.Settings.RepeatHours != 8 || v.Settings.MaxPerHour != 12 || v.Open != 1 || v.Status.BotName != "k9w_test_bot" {
		t.Fatalf("migrated view: %+v", v)
	}
	// Token re-sealed to v2 AAD opens cleanly and cannot open with legacy AAD.
	tok, src, err := e.s.token(ctx, primaryID)
	if err != nil || tok != testToken || src != SourceWeb {
		t.Fatalf("migrated token: %v %q", err, src)
	}
	snap2, _ := b.Load(ctx)
	var tokRec tokenRecord
	if err := json.Unmarshal(snap2.Data[clusterKey(primaryID, keyToken)], &tokRec); err != nil || tokRec.V != tokenVersion {
		t.Fatalf("migrated token record: %+v %v", tokRec, err)
	}
	// Legacy flat keys are deleted and the current schema is recorded.
	if string(snap2.Data[keySchema]) != strconv.Itoa(Schema) {
		t.Fatalf("schema: %q", snap2.Data[keySchema])
	}
	for _, lk := range legacyKeys {
		if _, exists := snap2.Data[lk]; exists {
			t.Fatalf("legacy key %s still present", lk)
		}
	}
	// Bot state migrated to bot.<hash> with offset=42 and NotLinked preserved.
	bs, err := read[botState](ctx, b, botKey(tokenHash(testToken)))
	if err != nil || bs.Offset != 42 || len(bs.NotLinked) != 1 {
		t.Fatalf("migrated bot state: %+v %v", bs, err)
	}

	// Second Migrate is a no-op and never overwrites the existing backup file.
	if err := os.WriteFile(srcFile, []byte(`{"changed":"after"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if migrated2, err := e.s.Migrate(ctx); err != nil || migrated2 {
		t.Fatalf("second Migrate: %v %v", migrated2, err)
	}
	gotBak2, _ := os.ReadFile(bakFile)
	if string(gotBak2) != string(origFileBytes) {
		t.Fatalf("backup was overwritten: %q", gotBak2)
	}
}

func TestCheckAcceptsV1AndV2AndRejectsNewerSchema(t *testing.T) {
	// Legacy v1 keys pass Check (for pre-migration backups).
	v1 := map[string][]byte{
		keySwitch:   []byte(`{"set":true,"enabled":true}`),
		keyToken:    []byte(`{"sealed":"AAEC"}`),
		keySettings: []byte(`{"repeatHours":4}`),
		keyLink:     []byte(`{"chatId":1}`),
		keyRuntime:  []byte(`{"offset":2}`),
	}
	if err := Check(v1); err != nil {
		t.Fatalf("v1 Check: %v", err)
	}
	// Version 2 keys pass Check.
	v2 := map[string][]byte{
		keySchema:                        []byte("2"),
		clusterKey("default", keySwitch): []byte(`{"set":true,"enabled":true}`),
		clusterKey("default", keyToken):  []byte(`{"v":2,"sealed":"AAEC"}`),
		clusterKey("prod", keySettings):  []byte(`{"repeatHours":4}`),
		clusterKey("prod", keyLink):      []byte(`{"chatId":1}`),
		clusterKey("prod", keyRuntime):   []byte(`{}`),
		botKey("0123456789abcdef"):       []byte(`{"offset":5}`),
	}
	if err := Check(v2); err != nil {
		t.Fatalf("v2 Check: %v", err)
	}
	// Newer schema rejected with store.ErrNewerSchema.
	if err := Check(map[string][]byte{keySchema: []byte("99")}); !errors.Is(err, store.ErrNewerSchema) {
		t.Fatalf("newer schema: %v", err)
	}
	// Invalid schema string rejected.
	if err := Check(map[string][]byte{keySchema: []byte("abc")}); err == nil {
		t.Fatal("bad schema accepted")
	}
	// Corrupt cluster or bot JSON rejected.
	for k, bad := range map[string][]byte{
		clusterKey("prod", keySwitch):   []byte(`{`),
		clusterKey("prod", keyToken):    []byte(`{`),
		clusterKey("prod", keySettings): []byte(`{`),
		clusterKey("prod", keyLink):     []byte(`{`),
		clusterKey("prod", keyRuntime):  []byte(`{`),
		botKey("0123456789abcdef"):      []byte(`{`),
	} {
		if err := Check(map[string][]byte{k: bad}); err == nil {
			t.Errorf("corrupt %s accepted", k)
		}
	}
}

func TestTokensDirPerClusterAndPrecedence(t *testing.T) {
	ctx := t.Context()
	tokDir := t.TempDir()
	// Simulate Kubernetes Secret volume symlink layout for "prod".
	dataSub := filepath.Join(tokDir, "..data")
	if err := os.Mkdir(dataSub, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataSub, "prod"), []byte("  "+testToken2+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..data", "prod"), filepath.Join(tokDir, "prod")); err != nil {
		t.Fatal(err)
	}
	// Primary token in TokensDir, blank file for "blank", directory for "subdir", bad token for "badfmt".
	dirDefaultTok := "777777:DIR-DEFAULT-token-0123456"
	if err := os.WriteFile(filepath.Join(tokDir, primaryID), []byte(dirDefaultTok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tokDir, "blank"), []byte(" \t\n "), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(tokDir, "subdir"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tokDir, "badfmt"), []byte("not-a-telegram-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Secret outside TokensDir to prove invalid cluster ids never traverse out.
	parentSecret := filepath.Join(filepath.Dir(tokDir), "escape")
	if err := os.WriteFile(parentSecret, []byte(testToken), 0o600); err != nil {
		t.Fatal(err)
	}

	shared := store.NewMemoryBackend()
	// Pre-store console tokens on default, prod, staging, and blank to verify precedence.
	web := webEnv(t, func(o *Options) { o.Backend = shared })
	for id, tok := range map[string]string{
		primaryID: "999999:console-default-0123456789",
		"prod":    "888888:console-prod-0123456789012",
		"staging": "555555:console-staging-0123456789",
		"blank":   "444444:console-blank-012345678901",
	} {
		if err := web.s.SetToken(ctx, id, tok, "root"); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}

	// 1) TokensDir alone (no legacy TokenFile): default and prod come from TokensDir;
	//    staging, blank (whitespace-only file), and subdir (directory) fall back to console.
	e := webEnv(t, func(o *Options) {
		o.Backend = shared
		o.TokensDir = tokDir
		o.Enabled = false
		o.Clusters = func() []ClusterInfo {
			return []ClusterInfo{
				{ID: primaryID, DisplayName: "Primary", Primary: true},
				{ID: "prod", DisplayName: "Prod"},
				{ID: "staging", DisplayName: "Staging"},
				{ID: "blank", DisplayName: "Blank"},
				{ID: "subdir", DisplayName: "Subdir"},
				{ID: "badfmt", DisplayName: "BadFmt"},
			}
		}
	})
	e.tg.tokens[dirDefaultTok] = "k9w_dir_default_bot"

	// Primary comes from TokensDir/default.
	vDef, err := e.s.View(ctx, primaryID)
	if err != nil || !vDef.TokenSet || vDef.TokenSource != SourceFile || vDef.TokenStorable {
		t.Fatalf("default view: %+v %v", vDef, err)
	}
	if c, err := e.s.clientCtx(ctx, primaryID); err != nil || c.token != dirDefaultTok {
		t.Fatalf("default client: %v", err)
	}
	if err := e.s.SetToken(ctx, primaryID, testToken, "root"); !errors.Is(err, ErrTokenFromFile) {
		t.Fatalf("default SetToken: %v", err)
	}
	if err := e.s.ClearToken(ctx, primaryID); !errors.Is(err, ErrTokenFromFile) {
		t.Fatalf("default ClearToken: %v", err)
	}

	// Remote cluster "prod" comes from TokensDir/prod (symlinked, trimmed), wins over console token.
	vProd, err := e.s.View(ctx, "prod")
	if err != nil || !vProd.TokenSet || vProd.TokenSource != SourceFile || vProd.TokenStorable {
		t.Fatalf("prod view: %+v %v", vProd, err)
	}
	out, _ := json.Marshal(vProd)
	if strings.Contains(string(out), testToken2) || strings.Contains(string(out), "SECOND-token") {
		t.Fatalf("view leaked token: %s", out)
	}
	if c, err := e.s.clientCtx(ctx, "prod"); err != nil || c.token != testToken2 {
		t.Fatalf("prod client: %v", err)
	}
	if err := e.s.SetToken(ctx, "prod", testToken, "root"); !errors.Is(err, ErrTokenFromFile) {
		t.Fatalf("prod SetToken: %v", err)
	}
	if err := e.s.ClearToken(ctx, "prod"); !errors.Is(err, ErrTokenFromFile) {
		t.Fatalf("prod ClearToken: %v", err)
	}

	// Remote cluster without file ("staging"), blank file ("blank"), and subdir ("subdir") keep console storage.
	for _, id := range []string{"staging", "blank"} {
		v, err := e.s.View(ctx, id)
		if err != nil || !v.TokenSet || v.TokenSource != SourceWeb || !v.TokenStorable {
			t.Fatalf("%s view: %+v %v", id, v, err)
		}
	}
	vSub, err := e.s.View(ctx, "subdir")
	if err != nil || vSub.TokenSet || vSub.TokenSource != "" || !vSub.TokenStorable {
		t.Fatalf("subdir view: %+v %v", vSub, err)
	}

	// Malformed non-empty file in TokensDir still locks the cluster and reports a problem (never falls back).
	vBad, err := e.s.View(ctx, "badfmt")
	if err != nil || vBad.TokenSet || vBad.TokenSource != SourceFile || vBad.TokenStorable || vBad.TokenProblem == "" {
		t.Fatalf("badfmt view: %+v %v", vBad, err)
	}
	if err := e.s.SetToken(ctx, "badfmt", testToken, "root"); !errors.Is(err, ErrTokenFromFile) {
		t.Fatalf("badfmt SetToken: %v", err)
	}

	// Invalid cluster id never reads outside TokensDir.
	if tok, ok := e.s.dirToken("../escape"); ok || tok != "" {
		t.Fatalf("path traversal read token: ok=%v", ok)
	}

	// Remote cluster "prod" token from TokensDir drives polling when enabled.
	if err := e.s.SetEnabled(ctx, "prod", true, "root"); err != nil {
		t.Fatal(err)
	}
	e.s.Start()
	defer e.s.Close()
	waitFor(t, "prod polled via TokensDir", func() bool {
		return e.tg.pollCountFor(testToken2) > 0
	})
	if strings.Contains(e.logs.String(), "SECOND-token") {
		t.Fatal("logs leaked TokensDir token")
	}

	// 2) Precedence: legacy TokenFile wins over TokensDir for primary cluster "default",
	//    while TokensDir still supplies remote cluster "prod".
	legacyFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(legacyFile, []byte(testToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	both := webEnv(t, func(o *Options) {
		o.Backend = shared
		o.TokenFile = legacyFile
		o.TokensDir = tokDir
	})
	if c, err := both.s.clientCtx(ctx, primaryID); err != nil || c.token != testToken {
		t.Fatalf("TokenFile must win over TokensDir for default: %v", err)
	}
	if c, err := both.s.clientCtx(ctx, "prod"); err != nil || c.token != testToken2 {
		t.Fatalf("TokensDir must still serve prod alongside TokenFile: %v", err)
	}
	// Empty legacy TokenFile still owns default (does not fall back to TokensDir/default or console).
	if err := os.WriteFile(legacyFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := both.s.clientCtx(ctx, primaryID); err == nil {
		t.Fatal("empty legacy TokenFile fell back to TokensDir/console")
	}
	if v, _ := both.s.View(ctx, primaryID); v.TokenStorable || v.TokenSource != SourceFile {
		t.Fatalf("empty legacy TokenFile view: %+v", v)
	}

	// 3) Migration from v1 uses TokensDir/default when TokenFile is unset.
	migBackend := store.NewMemoryBackend()
	rtRaw, _ := json.Marshal(runtime{Offset: 77, Status: Status{BotName: "k9w_dir_default_bot"}})
	snap, _ := migBackend.Load(ctx)
	if err := migBackend.Save(ctx, snap, map[string][]byte{keyRuntime: rtRaw}); err != nil {
		t.Fatal(err)
	}
	migEnv := webEnv(t, func(o *Options) {
		o.Backend = migBackend
		o.TokensDir = tokDir
	})
	if migrated, err := migEnv.s.Migrate(ctx); err != nil || !migrated {
		t.Fatalf("Migrate with TokensDir: %v %v", migrated, err)
	}
	if bs, err := read[botState](ctx, migBackend, botKey(tokenHash(dirDefaultTok))); err != nil || bs.Offset != 77 {
		t.Fatalf("migrated bot state from TokensDir: %+v %v", bs, err)
	}
}

func TestTestToken(t *testing.T) {
	ctx := t.Context()
	e := webEnv(t, func(o *Options) { o.Enabled = false })
	// Store an existing token first; TestToken must leave it untouched.
	if err := e.s.SetToken(ctx, primaryID, testToken, "root"); err != nil {
		t.Fatal(err)
	}

	for _, bad := range []string{"", "nope", "12:short", testToken + " x"} {
		if _, err := e.s.TestToken(ctx, bad); !errors.Is(err, ErrInvalid) || strings.Contains(err.Error(), "nope") {
			t.Fatalf("bad token %q: %v", bad, err)
		}
	}

	res, err := e.s.TestToken(ctx, "  "+testToken2+"\n")
	if err != nil || !res.OK || res.BotName != "k9w_second_bot" || res.Took < 0 || res.Error != "" {
		t.Fatalf("valid token: %+v %v", res, err)
	}

	badTok := "999999:BAD-SECRET-token-value-1234"
	res, err = e.s.TestToken(ctx, badTok)
	if err != nil || res.OK || res.Error == "" {
		t.Fatalf("rejected token: %+v %v", res, err)
	}
	if strings.Contains(res.Error, badTok) || strings.Contains(res.Error, "BAD-SECRET-token-value-1234") {
		t.Fatalf("rejected token leaked in error: %s", res.Error)
	}

	// Stored token remains testToken; TestClusterToken tests it without exposing it.
	if c, err := e.s.clientCtx(ctx, primaryID); err != nil || c.token != testToken {
		t.Fatalf("stored token changed: %v", err)
	}
	res, err = e.s.TestClusterToken(ctx, primaryID)
	if err != nil || !res.OK || res.BotName != "k9w_test_bot" {
		t.Fatalf("stored TestClusterToken: %+v %v", res, err)
	}
	res, err = e.s.TestClusterToken(ctx, "prod")
	if err != nil || res.OK || res.Error == "" {
		t.Fatalf("empty TestClusterToken: %+v %v", res, err)
	}
	// Invalid cluster id returns error.
	if _, err := e.s.TestClusterToken(ctx, "BAD ID!"); err == nil {
		t.Fatal("expected error for invalid cluster id")
	}
	// Store read failure returns the store error (not ErrInvalid / errNoToken).
	failStore := &scriptedStore{loadErr: errors.New("store read boom")}
	eFailStore := webEnv(t, func(o *Options) { o.Backend = failStore })
	if _, err := eFailStore.s.TestClusterToken(ctx, "prod"); err == nil {
		t.Fatal("expected error when backend Load fails")
	}
	// Malformed token inside a TokenFile triggers newClient rejection inside testResolvedToken.
	badFile := filepath.Join(t.TempDir(), "bad-token")
	if err := os.WriteFile(badFile, []byte("not-a-valid-bot-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	eBadFile := webEnv(t, func(o *Options) { o.TokenFile = badFile })
	if _, err := eBadFile.s.TestClusterToken(ctx, primaryID); !errors.Is(err, ErrInvalid) {
		t.Fatalf("malformed file token TestClusterToken = %v, want ErrInvalid", err)
	}
}
