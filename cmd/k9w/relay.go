package main

import (
	"errors"
	"net"
	"sync"
	"time"
)

// relay owns a listening socket that outlives http.Server instances. A server
// calls Accept on a view; Shutdown closes only the view, never the socket, so
// the next generation can take over the same address without a gap. Once a new
// view exists, the old one gets no more connections.
type relay struct {
	ln   net.Listener
	mu   sync.Mutex
	cur  *relayView
	once sync.Once
	dead chan struct{} // closed when the socket fails or is closed
	err  error         // valid after dead is closed
}

func newRelay(ln net.Listener) *relay {
	return &relay{ln: ln, dead: make(chan struct{})}
}

// view returns a listener for the next http.Server and makes it the one that
// receives new connections; the previous view is closed.
func (r *relay) view() *relayView {
	v := &relayView{r: r, conns: make(chan net.Conn), done: make(chan struct{})}
	r.mu.Lock()
	old := r.cur
	r.cur = v
	r.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	r.once.Do(func() { go r.pump() })
	return v
}

// listener is the socket in use; swap replaces it.
func (r *relay) listener() net.Listener {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ln
}

// swap replaces the socket by one for addr, which may overlap the current one
// (another host, the same port), so the current one is closed first. If addr
// cannot be opened the old address is opened again and the error is returned.
// Connections already accepted are not touched.
func (r *relay) swap(listen func(string) (net.Listener, error), addr string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	old := r.ln.Addr().String()
	_ = r.ln.Close()
	ln, err := listen(addr)
	if err != nil {
		back, berr := listen(old)
		if berr != nil {
			return errors.Join(err, berr) // the closed socket stays: the server ends
		}
		r.ln = back
		return err
	}
	r.ln = ln
	return nil
}

// Close closes the socket.
func (r *relay) Close() error { return r.listener().Close() }

// Addr is the address of the socket.
func (r *relay) Addr() net.Addr { return r.listener().Addr() }

func (r *relay) pump() {
	for {
		ln := r.listener() // waits for a swap in progress
		c, err := ln.Accept()
		if err != nil {
			if r.listener() != ln {
				continue // swapped: accept on the new socket
			}
			if errors.Is(err, net.ErrClosed) {
				r.err = err
				close(r.dead)
				return
			}
			time.Sleep(50 * time.Millisecond) // a transient failure, such as no free descriptors
			continue
		}
		for {
			r.mu.Lock()
			v := r.cur
			r.mu.Unlock()
			select {
			case v.conns <- c:
			case <-v.done:
				r.mu.Lock()
				replaced := r.cur != v
				r.mu.Unlock()
				if replaced {
					continue // hand it to the new view
				}
				_ = c.Close() // shutting down: nobody takes it
			}
			break
		}
	}
}

type relayView struct {
	r     *relay
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func (v *relayView) Accept() (net.Conn, error) {
	select {
	case c := <-v.conns:
		return c, nil
	case <-v.done:
		return nil, net.ErrClosed
	case <-v.r.dead:
		return nil, v.r.err
	}
}

// Close ends this view only; the socket stays open.
func (v *relayView) Close() error {
	v.once.Do(func() { close(v.done) })
	return nil
}

func (v *relayView) Addr() net.Addr { return v.r.Addr() }
