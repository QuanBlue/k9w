package config

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"strconv"
	"strings"
)

// AlertsListenDefault is the address Helm passes when the receiver is on.
const AlertsListenDefault = ":9094"

// alertsListenFlag defines --alerts-listen: the address of the listener that
// receives alerts from Prometheus and vmalert (docs/decisions/0029). Empty
// leaves the receiver off.
func alertsListenFlag(fs *flag.FlagSet, getenv func(string) string) *string {
	v := getenv("K9W_ALERTS_LISTEN")
	fs.StringVar(&v, "alerts-listen", v, "address of the listener that receives alerts from Prometheus and vmalert (api/v2/alerts and webhook, token only), for example :9094; empty: off (env K9W_ALERTS_LISTEN)")
	return &v
}

// validateAlertsListen checks --alerts-listen: host:port with a port from 1 to 65535.
// It must not be the main listen address.
func (c *Config) validateAlertsListen() error {
	c.AlertsListen = strings.TrimSpace(c.AlertsListen)
	if c.AlertsListen == "" {
		return nil
	}
	if c.Mode == ModeDev {
		return errors.New("--alerts-listen needs accounts: tokens are made in the admin console, which dev mode does not have")
	}
	_, port, err := net.SplitHostPort(c.AlertsListen)
	if err != nil {
		return fmt.Errorf("--alerts-listen %q: %w", c.AlertsListen, err)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("--alerts-listen %q: invalid port", c.AlertsListen)
	}
	if c.AlertsListen == c.Listen {
		return errors.New("--alerts-listen must differ from --listen")
	}
	return nil
}
