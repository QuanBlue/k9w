package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/settings"
)

const settingsUsage = `Usage:
  k9w settings show  --users-file FILE   print the settings saved in the admin console
  k9w settings reset --users-file FILE   remove them, so the flags and environment apply again

The settings file is settings.json next to the users file. 'reset' is the way
back when a saved setting keeps the server from starting or from being
reached; restart k9w afterwards. 'k9w serve --ignore-settings' starts the
server without the file.
`

// settingsCommand runs `k9w settings show|reset`.
func settingsCommand(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, "k9w settings: missing command\n\n"+settingsUsage)
		return 2
	}
	cmd := args[0]
	if cmd == "-h" || cmd == "--help" || cmd == "help" {
		fmt.Fprint(stdout, settingsUsage)
		return 0
	}
	if cmd != "show" && cmd != "reset" {
		fmt.Fprintf(stderr, "k9w settings: unknown command %q\n\n%s", cmd, settingsUsage)
		return 2
	}
	fs := flag.NewFlagSet("settings "+cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	uf := fs.String("users-file", getenv("K9W_USERS_FILE"), "the users file (env K9W_USERS_FILE)")
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 || *uf == "" {
		fmt.Fprint(stderr, "k9w settings: need --users-file FILE and no other argument\n\n"+settingsUsage)
		return 2
	}
	path := settings.Path(config.ExpandHome(*uf, getenv))
	if cmd == "show" {
		b, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(stdout, "no settings file (%s): the flags and environment apply\n", path)
			return 0
		}
		if err != nil {
			fmt.Fprintf(stderr, "k9w settings: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "# %s\n%s", path, b)
		return 0
	}
	err := os.Remove(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		fmt.Fprintf(stdout, "no settings file (%s): nothing to reset\n", path)
	case err != nil:
		fmt.Fprintf(stderr, "k9w settings: %v\n", err)
		return 1
	default:
		fmt.Fprintf(stdout, "removed %s; restart k9w for the flags and environment to apply again\n", path)
	}
	return 0
}
