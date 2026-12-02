package app

import (
	"fmt"
	"log/slog"
	"os"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/volstats"
	"github.com/QuanBlue/k9w/internal/ws"
)

// newVolumeStats builds the kubelet poller of --volume-stats, or returns nil
// when the feature is off. The poller does nothing until a volume table is open.
// Only the primary cluster is covered: tables of remote clusters show n/a.
func newVolumeStats(cfg *config.Config, d Deps, f *kube.Factory, log *slog.Logger) (ws.VolumeStats, error) {
	if d.VolumeStats != nil {
		return d.VolumeStats, nil
	}
	v := cfg.VolumeStats
	if !v.Enabled {
		return nil, nil
	}
	s := volstats.Setup{
		Port: v.Port, Interval: v.Interval, CAFile: v.CAFile, Insecure: v.InsecureSkipTLSVerify,
		TokenFile: v.TokenFile, ServiceAccount: v.ServiceAccount,
		Base: f.RESTConfig(), Logger: log,
	}
	if v.ServiceAccount != "" {
		s.Namespace = config.OwnNamespace(os.Getenv)
		own, err := f.OwnClientset()
		if err != nil {
			return nil, fmt.Errorf("volume stats: %w", err)
		}
		s.Own = own
	}
	p, err := volstats.New(s)
	if err != nil {
		return nil, fmt.Errorf("volume stats: %w", err)
	}
	announceVolumeStats(log, v)
	return p, nil
}

// announceVolumeStats says at every start how the kubelets are reached. Without
// TLS verification the warning names the exposure: the kubelet address comes from
// Node.status, so whoever can write a Node's status receives the stats token.
func announceVolumeStats(log *slog.Logger, v config.VolumeStats) {
	switch {
	case v.TokenFile != "" || v.ServiceAccount != "":
		log.Info("volume stats enabled: the kubelets are asked for /stats/summary with a dedicated token", "port", v.Port, "interval", v.Interval, "verifyTLS", !v.InsecureSkipTLSVerify)
	default:
		log.Info("volume stats enabled: the kubelets are asked for /stats/summary with the kubeconfig credentials over verified TLS", "port", v.Port, "interval", v.Interval)
	}
	if v.InsecureSkipTLSVerify {
		log.Warn("volume stats: TLS verification of the kubelets is off, so the stats token goes to whatever address a Node's status.addresses names and anyone who can write Node status can receive it; set --volume-stats-ca-file instead")
	}
}
