package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// clockTicks is USER_HZ, the unit of the CPU times in /proc/<pid>/stat.
const clockTicks = 100

var (
	serverStopTimeout = 15 * time.Second
	sampleInterval    = 250 * time.Millisecond
	// clearRefs is the file that resets the peak RSS of a process.
	clearRefs = "/proc/%d/clear_refs"
)

// server is a running k9w process.
type server struct {
	cmd  *exec.Cmd
	base string // http://127.0.0.1:<port>
	done chan error
	logs []*os.File
}

// startServer runs k9w with args on the benchmark port and waits for /healthz.
func startServer(ctx context.Context, o options, name string, args ...string) (*server, error) {
	addr := "127.0.0.1:" + strconv.Itoa(o.port)
	// Measuring another process that holds the port would be worse than failing.
	if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
		_ = c.Close()
		return nil, fmt.Errorf("something already listens on %s", addr)
	}
	s := &server{base: "http://" + addr, done: make(chan error, 1)}
	full := append([]string{"serve", "--listen", addr, "--external-url", s.base}, args...)
	s.cmd = exec.Command(o.k9w, full...)
	if o.goMemLimit != "" {
		s.cmd.Env = append(os.Environ(), "GOMEMLIMIT="+o.goMemLimit)
	}
	for i, suffix := range []string{".audit.log", ".log"} {
		f, err := os.Create(filepath.Join(o.logs, name+suffix))
		if err != nil {
			return nil, err
		}
		s.logs = append(s.logs, f)
		if i == 0 {
			s.cmd.Stdout = f
		} else {
			s.cmd.Stderr = f
		}
	}
	if err := s.cmd.Start(); err != nil {
		return nil, err
	}
	go func() { s.done <- s.cmd.Wait() }()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) && ctx.Err() == nil {
		select {
		case err := <-s.done:
			return nil, fmt.Errorf("k9w exited at start (see %s): %v", s.logs[1].Name(), err)
		default:
		}
		if r, err := http.Get(s.base + "/healthz"); err == nil {
			_, _ = io.Copy(io.Discard, r.Body)
			_ = r.Body.Close()
			if r.StatusCode == http.StatusOK {
				return s, nil
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	s.stop()
	return nil, errors.New("k9w did not become healthy")
}

func (s *server) stop() {
	_ = s.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-s.done:
	case <-time.After(serverStopTimeout):
		_ = s.cmd.Process.Kill()
		<-s.done
	}
	for _, f := range s.logs {
		_ = f.Close()
	}
}

// logCount returns how often text occurs in the server's log.
func (s *server) logCount(text string) int {
	b, err := os.ReadFile(s.logs[1].Name())
	if err != nil {
		return 0
	}
	return bytes.Count(b, []byte(text))
}

// memKiB reads a "VmRSS" style field of /proc/<pid>/status, in KiB.
func (s *server) memKiB(field string) int64 {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", s.cmd.Process.Pid))
	if err != nil {
		return 0
	}
	return statusKiB(b, field)
}

func statusKiB(status []byte, field string) int64 {
	for _, line := range strings.Split(string(status), "\n") {
		if v, ok := strings.CutPrefix(line, field+":"); ok {
			f := strings.Fields(v)
			if len(f) > 0 {
				n, _ := strconv.ParseInt(f[0], 10, 64)
				return n
			}
		}
	}
	return 0
}

// resetPeak makes VmHWM start again from the current RSS.
func (s *server) resetPeak() error {
	return os.WriteFile(fmt.Sprintf(clearRefs, s.cmd.Process.Pid), []byte("5"), 0o200)
}

// cpuTime is the user plus system time the process has used.
func (s *server) cpuTime() time.Duration {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", s.cmd.Process.Pid))
	if err != nil {
		return 0
	}
	return statCPU(string(b))
}

func statCPU(stat string) time.Duration {
	// The second field, the command name, may hold spaces; it ends at the last ")".
	f := strings.Fields(stat[strings.LastIndexByte(stat, ')')+1:])
	if len(f) < 13 {
		return 0
	}
	u, _ := strconv.ParseInt(f[11], 10, 64) // field 14, utime
	k, _ := strconv.ParseInt(f[12], 10, 64) // field 15, stime
	return time.Duration(u+k) * time.Second / clockTicks
}

// sampler records the RSS of the server a few times a second.
type sampler struct {
	mu      sync.Mutex
	samples []float64 // MiB
	stop    chan struct{}
	done    chan struct{}
}

func (s *server) sample() *sampler {
	sm := &sampler{stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(sm.done)
		t := time.NewTicker(sampleInterval)
		defer t.Stop()
		for {
			if v := s.memKiB("VmRSS"); v > 0 {
				sm.mu.Lock()
				sm.samples = append(sm.samples, float64(v)/1024)
				sm.mu.Unlock()
			}
			select {
			case <-sm.stop:
				return
			case <-t.C:
			}
		}
	}()
	return sm
}

// finish stops sampling and returns the samples.
func (sm *sampler) finish() []float64 {
	close(sm.stop)
	<-sm.done
	return sm.samples
}
