package audit

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestParseReadLevel(t *testing.T) {
	for in, want := range map[string]ReadLevel{"": ReadsOff, "off": ReadsOff, "objects": ReadsObjects, "all": ReadsAll} {
		if got, err := ParseReadLevel(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	if _, err := ParseReadLevel("some"); err == nil {
		t.Error("an unknown level was accepted")
	}
}

func TestReadsLevels(t *testing.T) {
	now := func() time.Time { return time.Unix(1000, 0) }
	for level, want := range map[ReadLevel]string{
		ReadsOff:     "describe:denied list:denied",
		ReadsObjects: "describe:success describe:denied list:denied",
		ReadsAll:     "describe:success describe:denied list:success list:denied",
	} {
		rec := &Recorder{}
		r := NewReads(rec, level, now)
		for _, view := range []string{"describe", "list"} {
			for _, o := range []Outcome{Success, Denied} {
				r.Record(ReadEvent{User: "ann", Cluster: "prod", View: view, Event: Event{Outcome: o}})
			}
		}
		var got []string
		for _, e := range rec.Events() {
			_, view, _ := strings.Cut(e.Detail, "view=")
			got = append(got, view+":"+e.Outcome.String())
			if e.Action != ObjectRead || e.User != "ann" || !e.Time.Equal(now()) {
				t.Errorf("%+v", e)
			}
		}
		if strings.Join(got, " ") != want || r.Level() != level {
			t.Errorf("%s: %v, want %s", level, got, want)
		}
	}
	var none *Reads
	none.Record(ReadEvent{Event: Event{Outcome: Denied}})
	if none.Level() != ReadsOff {
		t.Error("the level of none")
	}
}

func TestReadsRepeats(t *testing.T) {
	at := time.Unix(1000, 0)
	rec := &Recorder{}
	r := NewReads(rec, ReadsAll, func() time.Time { return at })
	read := func(name string, background bool) {
		r.Record(ReadEvent{User: "ann", Cluster: "default", View: "yaml", Via: "ai", Background: background, Event: Event{Name: name, Outcome: Success}})
	}
	read("a", false)
	read("a", false) // the same within the minute
	read("a", true)  // what the page asked is not what the person did
	read("b", false)
	at = at.Add(readEvery)
	read("a", false)
	ev := rec.Events()
	if len(ev) != 4 || ev[0].Detail != "cluster=default view=yaml via=ai" || ev[1].Detail != "cluster=default view=yaml via=ai background=true" {
		t.Fatalf("%+v", ev)
	}
	// Full of recent reads: nothing is forgotten, everything is written.
	for i := range maxReadKeys + 5 {
		read("x"+strconv.Itoa(i), false)
	}
	n := len(rec.Events())
	read("late", false)
	read("late", false)
	if got := len(rec.Events()); got != n+2 || len(r.seen) > maxReadKeys {
		t.Fatalf("%d lines more, %d remembered", got-n, len(r.seen))
	}
}

// 20,000 reads leave the changes where they were: in the ring, and in the queue
// of a webhook that does not answer.
func TestReadsDoNotPushOutChanges(t *testing.T) {
	recv := &receiver{block: make(chan struct{})}
	srv := httptest.NewServer(recv)
	defer srv.Close()
	hook, logs := startHook(t, WebhookOptions{URL: srv.URL, QueueSize: 100, BatchEvents: 1, Linger: time.Millisecond, FlushWait: 5 * time.Second})
	ring := NewRing(10, time.Now())
	var stdout bytes.Buffer
	log := NewSplit(Fanout(nil, &stdout, ring, hook), Fanout(nil, &stdout, hook.Reads()))
	log.Record(Event{Action: ObjectDelete, Name: "before", Outcome: Success})
	for i := range 20000 {
		log.Record(Event{Action: ObjectRead, Name: "r" + strconv.Itoa(i), Outcome: Success})
	}
	log.Record(Event{Action: ObjectDelete, Name: "after", Outcome: Success})
	if got, _ := ring.Query(Query{}); len(got) != 2 {
		t.Fatalf("the ring has %d events", len(got))
	}
	if n := strings.Count(stdout.String(), "\n"); n != 20002 {
		t.Fatalf("%d lines on stdout", n)
	}
	if _, dropped := hook.Counts(); dropped != 0 {
		t.Fatalf("%d changes dropped", dropped)
	}
	close(recv.block)
	_ = hook.Close()
	sent := strings.Join(recv.lines(), "\n")
	if !strings.Contains(sent, `"before"`) || !strings.Contains(sent, `"after"`) || !strings.Contains(logs.String(), "reads_dropped=199") {
		t.Fatalf("log %s", logs)
	}
	if n, _ := hook.Reads().Write([]byte("x\n")); n != 2 {
		t.Fatal("a write after Close")
	}
}

func TestWebhookLoki(t *testing.T) {
	type push struct {
		Streams []struct {
			Stream map[string]string
			Values [][2]string
		}
	}
	got := make(chan push, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p push
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, &p); err != nil || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("X-Scope-OrgID") != "team" {
			t.Errorf("%v %v: %s", err, r.Header, b)
		}
		w.WriteHeader(http.StatusNoContent)
		got <- p
	}))
	defer srv.Close()
	hook, _ := startHook(t, WebhookOptions{URL: srv.URL, Format: FormatLoki, LokiTenant: "team", Linger: 50 * time.Millisecond})
	log := NewSplit(hook, hook.Reads())
	at := time.Unix(1700000000, 123456789)
	log.Record(Event{Time: at, Action: ObjectDelete, Name: "a", Outcome: Success})
	log.Record(Event{Time: at, Action: ObjectRead, Name: "b", Outcome: Success})
	log.Record(Event{Time: at.Add(1), Action: ObjectScale, Name: "c", Outcome: Success})
	p := <-got
	if len(p.Streams) != 2 || p.Streams[0].Stream["log"] != "audit" || p.Streams[1].Stream["log"] != "reads" || p.Streams[0].Stream["app"] != "k9w" {
		t.Fatalf("%+v", p)
	}
	v := p.Streams[0].Values
	if len(v) != 2 || v[0][0] != "1700000000123456789" || v[1][0] != "1700000000123456790" || !strings.HasPrefix(v[0][1], `{"time":`) || strings.HasSuffix(v[0][1], "\n") {
		t.Fatalf("%+v", v)
	}
	// A line that is not ours keeps its text and gets the time of sending.
	if b := string(lokiBody([][]byte{[]byte("plain\n")}, at)); !strings.Contains(b, `["1700000000123456789","plain"]`) {
		t.Fatal(b)
	}
}

// Plain http beyond loopback is for those who asked for it.
func TestWebhookAllowHTTP(t *testing.T) {
	var ip string
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() && n.IP.To4() != nil && n.IP.IsPrivate() {
			ip = n.IP.String()
		}
	}
	if ip == "" {
		t.Skip("no private address on this machine")
	}
	l, err := net.Listen("tcp", net.JoinHostPort(ip, "0"))
	if err != nil {
		t.Skip(err)
	}
	r := &receiver{}
	srv := &http.Server{Handler: r}
	go func() { _ = srv.Serve(l) }()
	defer srv.Close()
	for _, allow := range []bool{false, true} {
		w, _ := startHook(t, WebhookOptions{URL: "http://" + l.Addr().String(), AllowHTTP: allow, FlushWait: 300 * time.Millisecond})
		send(w, 1)
		_ = w.Close()
		if sent, _ := w.Counts(); (sent == 1) != allow {
			t.Errorf("allow %v: %d sent", allow, sent)
		}
	}
}
