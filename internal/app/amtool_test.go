package app

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestAMAPIWithAmtool drives the API with the real amtool, as an operator
// would (docs/deploy.md): bearer token from a http config file, a base path in
// front. It is skipped when amtool is not installed:
//
//	go install github.com/prometheus/alertmanager/cmd/amtool@v0.35.1
func TestAMAPIWithAmtool(t *testing.T) {
	bin, err := exec.LookPath("amtool")
	if err != nil {
		t.Skip("amtool is not installed")
	}
	m := newAMEnv(t, "/a/k9w")
	dir := t.TempDir()
	run := func(tok string, args ...string) (string, error) {
		cfg := filepath.Join(dir, "http-"+tok[len(tok)-6:]+".yml")
		if err := os.WriteFile(cfg, []byte("authorization:\n  type: Bearer\n  credentials: "+tok+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		args = append([]string{"--alertmanager.url=" + m.srv.URL + "/a/k9w/alertmanager/default", "--http.config.file=" + cfg}, args...)
		cmd := exec.Command(bin, args...)
		cmd.Env = append(os.Environ(), "HOME="+dir, "USER=nobody")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	must := func(tok string, args ...string) string {
		t.Helper()
		out, err := run(tok, args...)
		if err != nil {
			t.Fatalf("amtool %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return out
	}

	var alerts []struct {
		Labels map[string]string `json:"labels"`
	}
	if err := json.Unmarshal([]byte(must(m.readTok, "alert", "query", "-o", "json")), &alerts); err != nil || len(alerts) != 4 {
		t.Fatalf("alert query: %v %+v", err, alerts)
	}
	// amtool asks for the active alerts only unless told otherwise.
	if got := m.fake.filter(); !got.Active || got.Silenced || got.Inhibited || got.Unprocessed {
		t.Errorf("amtool's default query %+v", got)
	}
	must(m.readTok, "alert", "query", "alertname=PodA", "namespace=~team.*", "--silenced", "--inhibited")
	if f := m.fake.filter(); !f.Silenced || !f.Inhibited || len(f.Matchers) != 2 {
		t.Errorf("amtool's filter %+v", f)
	}
	must(m.readTok, "config", "show")

	// A read token can read and not silence.
	if out, err := run(m.readTok, "silence", "add", "alertname=Foo", "-c", "why", "-a", "me"); err == nil {
		t.Fatalf("a read token silenced:\n%s", out)
	}
	id := strings.TrimSpace(must(m.silenceTok, "silence", "add", "alertname=Foo", "namespace=team-a", "-c", "why", "-a", "someone-else", "-d", "1h"))
	if len(id) != 36 {
		t.Fatalf("silence add printed %q", id)
	}
	if p := m.fake.putCalls(); len(p) != 1 || p[0].by != "token:oncall" || len(p[0].silence.Matchers) != 2 {
		t.Fatalf("silence add reached the engine as %+v", p)
	}
	var sils []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(must(m.readTok, "silence", "query", "-o", "json")), &sils); err != nil || len(sils) != 3 {
		t.Fatalf("silence query: %v %+v", err, sils)
	}
	must(m.silenceTok, "silence", "update", id, "-c", "longer", "-d", "2h")
	must(m.silenceTok, "silence", "expire", id)
	if got := m.fake.expiredIDs(); !slices.Equal(got, []string{id}) {
		t.Errorf("expired %v", got)
	}
	if out, err := run(m.silenceTok, "silence", "expire", "99999999-9999-4999-8999-999999999999"); err == nil {
		t.Errorf("an unknown silence expired:\n%s", out)
	}
}
