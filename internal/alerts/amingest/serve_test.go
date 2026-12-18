package amingest

import (
	"context"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestServeAndRetryBind(t *testing.T) {
	s := newSvc(t, nil, newClock(), nil)
	tok := mkToken(t, s, "default", KindIngest)
	// Hold a port, as the previous generation of the server does.
	hold, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := hold.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); s.Serve(ctx, addr) }()
	time.Sleep(700 * time.Millisecond)
	if st, _ := s.Status(ctx, "default", true); st.Port != 0 && st.Listen == addr {
		t.Fatal("bound a port that is taken")
	}
	hold.Close()
	deadline := time.Now().Add(5 * time.Second)
	for {
		s.mu.Lock()
		l := s.listen
		s.mu.Unlock()
		if l == addr {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("did not bind after the port was freed")
		}
		time.Sleep(50 * time.Millisecond)
	}
	req, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/alertmanager/default/api/v2/alerts", strings.NewReader(`[`+alertJSON("A")+`]`))
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Errorf("status %d", resp.StatusCode)
	}
	// Only the receiver is served: no UI, no API.
	resp, err = http.Get("http://" + addr + "/api/me")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Errorf("/api/me on the receiver: %d", resp.StatusCode)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Serve did not stop")
	}
}

func TestStartCloseWritesPending(t *testing.T) {
	b := &countBackend{Backend: memBackend()}
	clk := newClock()
	s := newSvc(t, b, clk, func(o *Options) { o.SyncEvery = time.Hour })
	tok := mkToken(t, s, "default", KindIngest)
	s.Start(context.Background())
	post(t, s.Handler(), v2Path, tok, `[`+alertJSON("A")+`]`)
	s.Close()
	if b.count() != 1 {
		t.Errorf("Close wrote %d times", b.count())
	}
	// A second service on the same store sees it.
	s2 := newSvc(t, b, clk, nil)
	if l, err := s2.Snapshot(context.Background(), "default"); err != nil || len(l) != 1 {
		t.Errorf("after restart: %v %v", l, err)
	}
}
