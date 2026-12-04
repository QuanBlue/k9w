package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/portforward"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestPortForwardCommand(t *testing.T) {
	// The pod: a TCP server that greets, then echoes.
	pod, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pod.Close()
	go func() {
		for {
			c, err := pod.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = io.WriteString(c, "hello\n")
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	m := portforward.New(portforward.Options{Sweep: 50 * time.Millisecond})
	defer m.Close()
	info, token, err := m.Create(context.Background(), portforward.Spec{
		User: "alice", Target: portforward.Target{Namespace: "default", Pod: "db-0", Port: 5432, TCP: true},
		Dial: func(ctx context.Context) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", pod.Addr().String())
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(m)
	defer srv.Close()
	link := srv.URL + "/_pf/" + token + "/"

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var out, errs syncBuffer
	done := make(chan int, 1)
	go func() {
		done <- runPortForward(ctx, nil, strings.NewReader(""), &out, &errs, func(k string) string {
			if k == pfLinkEnv {
				return link
			}
			return ""
		})
	}()
	var addr string
	for addr == "" {
		if m := regexp.MustCompile(`Forwarding from (\S+) `).FindStringSubmatch(out.String()); m != nil {
			addr = m[1]
		} else if ctx.Err() != nil {
			t.Fatalf("not listening: %s %s", out.String(), errs.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatalf("listening on %s", addr)
	}
	// Two connections at once, each with its own bytes.
	var conns []net.Conn
	for _, word := range []string{"one\n", "two\n"} {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		conns = append(conns, c)
		if _, err := io.WriteString(c, word); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len("hello\n")+len(word))
		if _, err := io.ReadFull(c, got); err != nil || string(got) != "hello\n"+word {
			t.Fatalf("%q %v", got, err)
		}
	}
	// Stopping the forward cuts the connections and ends the command.
	if ok, err := m.Stop(ctx, "alice", info.ID); !ok || err != nil {
		t.Fatal(ok, err)
	}
	for _, c := range conns {
		if _, err := c.Read(make([]byte, 1)); err == nil {
			t.Fatal("still connected")
		}
	}
	select {
	case code := <-done:
		if code != 1 || !strings.Contains(errs.String(), "has ended") {
			t.Fatalf("exit %d: %s", code, errs.String())
		}
	case <-ctx.Done():
		t.Fatal("the command went on")
	}
	if strings.Contains(out.String()+errs.String(), token) {
		t.Fatal("the key was printed")
	}
}

func TestPortForwardCommandRefusals(t *testing.T) {
	token := strings.Repeat("A", 43)
	good := "https://k9w.example/a/k9w/_pf/" + token + "/"
	l, err := parseForwardLink(good, false)
	if err != nil || l.token != token || l.tunnel.String() != "https://k9w.example/a/k9w/_pf/_tcp" {
		t.Fatalf("%+v %v", l, err)
	}
	for _, bad := range []string{
		"", "k9w.example", "ftp://k9w.example/_pf/" + token + "/", "https://k9w.example/", "https://k9w.example/_pf/short/",
		"https://k9w.example/_pf/" + token + "/x", "https://user@k9w.example/_pf/" + token + "/", good + "?a=1",
		"http://k9w.example/_pf/" + token + "/",
	} {
		if _, err := parseForwardLink(bad, false); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	for _, ok := range []string{"http://127.0.0.1:8080/_pf/" + token + "/", "http://localhost/_pf/" + token} {
		if _, err := parseForwardLink(ok, false); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	if _, err := parseForwardLink("http://k9w.example/_pf/"+token+"/", true); err != nil {
		t.Errorf("--insecure-http: %v", err)
	}
	for name, args := range map[string][]string{
		"link as argument": {good},
		"public address":   {"--address", "0.0.0.0"},
		"no link":          nil,
	} {
		var out, errs bytes.Buffer
		if code := runPortForward(context.Background(), args, strings.NewReader(""), &out, &errs, func(string) string { return "" }); code == 0 || out.Len() > 0 {
			t.Errorf("%s: exit %d %s", name, code, errs.String())
		}
	}
}
