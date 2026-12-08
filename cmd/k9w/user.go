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

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/prefs"
	"github.com/QuanBlue/k9w/internal/store"
)

// containerLogFunc opens a writer to the container log, if there is one.
type containerLogFunc func() (io.WriteCloser, error)

// userCommand runs `k9w user ...`.
func userCommand(args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string, containerLog containerLogFunc) int {
	args, deps, done, err := userDeps(args, stderr, getenv, containerLog)
	if err != nil {
		fmt.Fprintf(stderr, "k9w user: %v\n", err)
		return 1
	}
	defer done()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return auth.RunUserCommand(ctx, args, stdin, stdout, stderr, deps)
}

// userDeps prepares the CLI. The group allowlist is K9W_GROUPS, the same
// variable the server reads, so the CLI in the pod checks the same list.
// K9W_USERS_FILE stands in for a missing --users-file.
//
// Without --users-file the accounts are in the in-cluster Secret. The output
// of `kubectl exec` is not part of the container log, so audit lines then
// also go to the stdout of PID 1 when PID 1 is this k9w binary. They always
// go to stderr as well, so a failure there loses nothing.
func userDeps(args []string, stderr io.Writer, getenv func(string) string, containerLog containerLogFunc) ([]string, auth.CLIDeps, func(), error) {
	done := func() {}
	groups := config.DefaultGroups
	if v := getenv("K9W_GROUPS"); v != "" {
		g, err := config.ParseGroups(v)
		if err != nil {
			return nil, auth.CLIDeps{}, done, fmt.Errorf("K9W_GROUPS: %w", err)
		}
		groups = g
	}
	if !hasUsersFile(args) {
		if f := getenv("K9W_USERS_FILE"); f != "" {
			args = append([]string{"--users-file", f}, args...)
		}
	}
	deps := auth.CLIDeps{AllowedGroups: groups, AccountEnded: deleteConversations,
		ExternalURL: getenv("K9W_EXTERNAL_URL"),
		AccountDeleted: func(ctx context.Context, usersFile, username string) error {
			return errors.Join(dropAccessRows(ctx, usersFile, username, groups), deletePrefs(ctx, usersFile, username))
		}}
	if !hasUsersFile(args) && getenv("KUBERNETES_SERVICE_HOST") != "" && !isHelp(args) {
		w := stderr
		if cl, err := containerLog(); err != nil {
			fmt.Fprintf(stderr, "k9w user: audit lines go to stderr only: %v\n", err)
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

// osExecutable is os.Executable; a var so a test can make it fail.
var osExecutable = os.Executable

// procContainerLog opens the container log of a pod: the stdout of PID 1.
func procContainerLog() (io.WriteCloser, error) {
	self, err := osExecutable()
	if err != nil {
		return nil, err
	}
	return openContainerLog(self, "/proc/1/exe", "/proc/1/fd/1")
}

// openContainerLog opens fdPath for writing if exePath is the same file as
// self (PID 1 is k9w, not a pause container or a shell) and the target is a
// pipe or a regular file, not a terminal or /dev/null. O_NONBLOCK makes the
// open fail instead of hanging on a pipe nobody reads; writes still wait
// through the runtime poller.
var statFile = (*os.File).Stat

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
		return nil, errors.New("PID 1 is not k9w")
	}
	f, err := os.OpenFile(fdPath, os.O_WRONLY|os.O_APPEND|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("cannot open the stdout of PID 1: %w", err)
	}
	st, err := statFile(f)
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

// dropAccessRows removes the rows of a deleted account from the access tables
// of the clusters, in the files next to usersFile or in the Secrets of the
// cluster, as the admin console does. An installation that has no clusters store
// has no rows. A running server reads the store again within seconds and
// before its next change of a table, so it neither keeps nor writes back the
// deleted rows (authz-5 of assessment 1).
// dropUserFromStores is clusters.DropUserFromStores; a var so a test can
// return store.ErrNotFound as in a cluster without the clusters Secret.
var dropUserFromStores = clusters.DropUserFromStores

func dropAccessRows(ctx context.Context, usersFile, username string, groups []string) error {
	err := dropUserFromStores(ctx, usersFile, username, clusters.CLIDeps{Groups: groups})
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	return err
}

// inClusterPrefsBackend and inClusterConvBackends open the Secrets of the pod's
// namespace; vars so that a test can stand in for a pod.
var (
	inClusterPrefsBackend = func() (store.Backend, error) { return store.InClusterSecretBackend("", store.PrefsSecretName) }
	inClusterConvBackends = store.InClusterConvBackends
)

// deletePrefs deletes the UI preferences of an account: in prefs.json next to
// usersFile, or in the Secret k9w-prefs in the cluster. None stored is not an
// error.
func deletePrefs(ctx context.Context, usersFile, username string) error {
	var b store.Backend
	if usersFile != "" {
		f := store.DefaultPrefsFile(usersFile)
		if _, err := os.Stat(f); errors.Is(err, os.ErrNotExist) {
			return nil
		}
		b = store.NewFileBackend(f)
	} else {
		sb, err := inClusterPrefsBackend()
		if err != nil {
			return err
		}
		b = sb
	}
	err := prefs.New(b, nil).Delete(ctx, username)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	return err
}

// deleteConversations deletes the stored assistant conversations of an
// account: the files next to usersFile, or the Secrets k9w-conv-* in the
// cluster. A local install that never stored any has nothing to delete.
func deleteConversations(ctx context.Context, usersFile, username string) error {
	var shards []store.Backend
	if usersFile != "" {
		dir := store.DefaultConvDir(usersFile)
		if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
			return nil
		}
		b, err := store.ConvFileBackends(dir)
		if err != nil {
			return err
		}
		shards = b
	} else {
		b, err := inClusterConvBackends("")
		if err != nil {
			return err
		}
		shards = b
	}
	_, err := ai.DeleteStoredOwner(ctx, shards, username)
	return err
}
