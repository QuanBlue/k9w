package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/QuanBlue/w9s/internal/audit"
	"github.com/QuanBlue/w9s/internal/auth"
	"github.com/QuanBlue/w9s/internal/config"
)

// containerLogFunc opens a writer to the container log, if there is one.
type containerLogFunc func() (io.WriteCloser, error)

// userCommand runs `w9s user ...`.
func userCommand(args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string, containerLog containerLogFunc) int {
	args, deps, done, err := userDeps(args, stderr, getenv, containerLog)
	if err != nil {
		fmt.Fprintf(stderr, "w9s user: %v\n", err)
		return 1
	}
	defer done()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return auth.RunUserCommand(ctx, args, stdin, stdout, stderr, deps)
}

// userDeps prepares the CLI. The group allowlist is W9S_GROUPS, the same
// variable the server reads, so the CLI in the pod checks the same list.
// W9S_USERS_FILE stands in for a missing --users-file.
//
// Without --users-file the accounts are in the in-cluster Secret. The output
// of `kubectl exec` is not part of the container log, so audit lines then
// also go to the stdout of PID 1 when PID 1 is this w9s binary. They always
// go to stderr as well, so a failure there loses nothing.
func userDeps(args []string, stderr io.Writer, getenv func(string) string, containerLog containerLogFunc) ([]string, auth.CLIDeps, func(), error) {
	done := func() {}
	groups := config.DefaultGroups
	if v := getenv("W9S_GROUPS"); v != "" {
		g, err := config.ParseGroups(v)
		if err != nil {
			return nil, auth.CLIDeps{}, done, fmt.Errorf("W9S_GROUPS: %w", err)
		}
		groups = g
	}
	if !hasUsersFile(args) {
		if f := getenv("W9S_USERS_FILE"); f != "" {
			args = append([]string{"--users-file", f}, args...)
		}
	}
	deps := auth.CLIDeps{AllowedGroups: groups}
	if !hasUsersFile(args) && getenv("KUBERNETES_SERVICE_HOST") != "" && !isHelp(args) {
		w := stderr
		if cl, err := containerLog(); err != nil {
			fmt.Fprintf(stderr, "w9s user: audit lines go to stderr only: %v\n", err)
		} else {
			done = func() { _ = cl.Close() }
			w = io.MultiWriter(stderr, cl)
		}
		deps.Auditor = audit.New(w)
	}
	return args, deps, done, nil
}

// hasUsersFile reports whether args carry --users-file (any spelling the
// auth CLI parser accepts).
func hasUsersFile(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		k, _, _ := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if strings.HasPrefix(a, "-") && k == "users-file" {
			return true
		}
	}
	return false
}

func isHelp(args []string) bool {
	for _, a := range args {
		if a == "-h" || a == "--help" || a == "-help" {
			return true
		}
	}
	return false
}

// procContainerLog opens the container log of a pod: the stdout of PID 1.
func procContainerLog() (io.WriteCloser, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return openContainerLog(self, "/proc/1/exe", "/proc/1/fd/1")
}

// openContainerLog opens fdPath for writing if exePath is the same file as
// self (PID 1 is w9s, not a pause container or a shell) and the target is a
// pipe or a regular file, not a terminal or /dev/null. O_NONBLOCK makes the
// open fail instead of hanging on a pipe nobody reads; writes still wait
// through the runtime poller.
func openContainerLog(self, exePath, fdPath string) (io.WriteCloser, error) {
	si, err := os.Stat(self)
	if err != nil {
		return nil, err
	}
	pi, err := os.Stat(exePath)
	if err != nil {
		return nil, fmt.Errorf("cannot inspect PID 1: %w", err)
	}
	if !os.SameFile(si, pi) {
		return nil, errors.New("PID 1 is not w9s")
	}
	f, err := os.OpenFile(fdPath, os.O_WRONLY|os.O_APPEND|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("cannot open the stdout of PID 1: %w", err)
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if m := st.Mode(); m&os.ModeNamedPipe == 0 && !m.IsRegular() {
		f.Close()
		return nil, fmt.Errorf("the stdout of PID 1 is not a pipe or a file (%v)", m.Type())
	}
	return f, nil
}
