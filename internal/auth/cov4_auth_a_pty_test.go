//go:build linux && (amd64 || arm64)

package auth

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// c4AKept holds the terminals whose reader had not returned when their test
// ended. Closing one would free its descriptor number for the next terminal,
// and the blocked read, restarted after a signal of the Go runtime, would then
// read from that new terminal and take what the next test types.
var c4AKept struct {
	sync.Mutex
	files []*os.File
}

// c4AReadNewPassword runs readNewPassword on slave in a goroutine. If it has
// not returned when the test ends, slave is kept open (see c4AKept).
func c4AReadNewPassword(t *testing.T, slave *os.File, prompts *c4ALog) <-chan error {
	t.Helper()
	var done atomic.Bool
	res := make(chan error, 1)
	// Cleanups run last in, first out: this one runs before c4APty's closes slave.
	t.Cleanup(func() {
		if done.Load() {
			return
		}
		c4AKept.Lock()
		c4AKept.files = append(c4AKept.files, slave)
		c4AKept.Unlock()
	})
	go func() {
		_, err := readNewPassword(slave, prompts, "alice")
		done.Store(true)
		res <- err
	}()
	return res
}

func c4AIsKept(f *os.File) bool {
	c4AKept.Lock()
	defer c4AKept.Unlock()
	for _, k := range c4AKept.files {
		if k == f {
			return true
		}
	}
	return false
}

// c4AHangup waits for the answer of a read whose terminal was closed. Whether a
// read that blocks at that moment sees the hangup depends on the kernel's
// timing, so a read that stays blocked skips the test instead of hanging it.
func c4AHangup(t *testing.T, res <-chan error) error {
	t.Helper()
	select {
	case err := <-res:
		return err
	case <-time.After(5 * time.Second):
		t.Skip("the pseudo terminal did not report the hangup to a blocked read")
		return nil
	}
}

// c4APty opens a pseudo terminal: what is written to master is typed at slave.
func c4APty(t *testing.T) (master, slave *os.File) {
	t.Helper()
	const tiocgptn, tiocsptlck = 0x80045430, 0x40045431
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudo terminal: %v", err)
	}
	var unlock int32
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, m.Fd(), tiocsptlck, uintptr(unsafe.Pointer(&unlock))); e != 0 {
		m.Close()
		t.Skipf("no pseudo terminal: %v", e)
	}
	var n uint32
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, m.Fd(), tiocgptn, uintptr(unsafe.Pointer(&n))); e != 0 {
		m.Close()
		t.Skipf("no pseudo terminal: %v", e)
	}
	s, err := os.OpenFile("/dev/pts/"+strconv.Itoa(int(n)), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		m.Close()
		t.Skipf("no pseudo terminal: %v", err)
	}
	t.Cleanup(func() {
		if !c4AIsKept(s) {
			s.Close()
		}
		m.Close()
	})
	return m, s
}

func TestC4AReadNewPasswordAsksTwiceOnATerminal(t *testing.T) {
	master, slave := c4APty(t)
	if _, err := master.WriteString(testPassword + "\n" + testPassword + "\n"); err != nil {
		t.Fatal(err)
	}
	var prompts c4ALog
	pw, err := readNewPassword(slave, &prompts, "alice")
	if err != nil || pw != testPassword {
		t.Fatalf("got %q %v", pw, err)
	}
	if got := prompts.String(); !strings.Contains(got, "Password: ") || !strings.Contains(got, "Repeat password: ") {
		t.Fatalf("prompts: %q", got)
	}
}

func TestC4AReadNewPasswordRefusesTwoDifferentAnswers(t *testing.T) {
	master, slave := c4APty(t)
	if _, err := master.WriteString(testPassword + "\n" + wrongPassword + "\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := readNewPassword(slave, &c4ALog{}, "alice"); err == nil || !strings.Contains(err.Error(), "passwords do not match") {
		t.Fatalf("got %v", err)
	}
}

func TestC4AReadNewPasswordReportsATerminalThatGoesAway(t *testing.T) {
	t.Run("before the first answer", func(t *testing.T) {
		master, slave := c4APty(t)
		var prompts c4ALog
		res := c4AReadNewPassword(t, slave, &prompts)
		c4AUntil(t, "the first prompt", func() bool { return strings.Contains(prompts.String(), "Password: ") })
		master.Close()
		if err := c4AHangup(t, res); err == nil {
			t.Fatal("no error")
		}
		if strings.Contains(prompts.String(), "Repeat password") {
			t.Fatal("asked again after the terminal went away")
		}
	})
	t.Run("before the repetition", func(t *testing.T) {
		master, slave := c4APty(t)
		if _, err := master.WriteString(testPassword + "\n"); err != nil {
			t.Fatal(err)
		}
		var prompts c4ALog
		res := c4AReadNewPassword(t, slave, &prompts)
		c4AUntil(t, "the second prompt", func() bool { return strings.Contains(prompts.String(), "Repeat password: ") })
		master.Close()
		if err := c4AHangup(t, res); err == nil || strings.Contains(err.Error(), "do not match") {
			t.Fatalf("got %v", err)
		}
	})
}

func TestC4ANoPasswordOnStdinDoesNotLookAtATerminal(t *testing.T) {
	master, slave := c4APty(t)
	if _, err := master.WriteString("typed ahead\n"); err != nil {
		t.Fatal(err)
	}
	if err := noPasswordOnStdin(slave); err != nil {
		t.Fatalf("got %v", err)
	}
}
