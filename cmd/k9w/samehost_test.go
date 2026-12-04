package main

import (
	"net"
	"testing"
)

// Another host on the same port: the old socket is closed for the new one, and
// comes back when the new one cannot be opened (state-9).
func TestListenAnotherHostSamePort(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_, port, _ := net.SplitHostPort(addr)
	_ = l.Close()
	h := startSup(t, nil, "--listen="+addr)
	h.waitFor(h.addr, "gen=1 idle=30m0s")
	setValues(t, h.st, map[string]string{"listen": "0.0.0.0:" + port, "session-idle-timeout": "45m"}, nil)
	h.sup.Restart("test")
	// The new generation answers on the loopback address of the same port.
	h.waitFor(h.addr, "gen=2 idle=45m0s")
	// And back again.
	setValues(t, h.st, map[string]string{"listen": addr, "session-idle-timeout": "50m"}, nil)
	h.sup.Restart("test")
	h.waitFor(h.addr, "gen=3 idle=50m0s")
	// A host that cannot be bound (generation 4 is built and dropped): the
	// settings fall back to the running ones, which start again as generation 5
	// on the same address. Waiting for it, and not for 3, waits for the restart.
	setValues(t, h.st, map[string]string{"listen": "192.0.2.1:" + port}, nil)
	h.sup.Restart("test")
	h.waitFor(h.addr, "gen=5 idle=50m0s")
}
