package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"path/filepath"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/netguard"
	"github.com/QuanBlue/k9w/internal/secscan"
	"github.com/QuanBlue/k9w/internal/secscan/scanner"
	"github.com/QuanBlue/k9w/internal/store"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"
)

// securityImagesFile is the image inventory and its results in local mode.
const securityImagesFile = "security-images.json"

func securityCheckGlue(cfg *config.Config, d Deps, dataDir string, own []netip.Addr, log *slog.Logger) SecurityCheckEngine {
	images := securityImagesBackend(cfg, d, dataDir, log)
	e := SecurityCheckEngine{
		Scan:        secscan.Scan,
		ProxyProber: func(api rest.Interface) secscan.Prober { return secscan.NewProxyProber(proxyGetter{api}) },
		Images:      func(r secscan.Reader) secscan.ImageSource { return secscan.NewCombinedImageSource(r, images) },
		WriteImageList: func(ctx context.Context, cluster string, refs []string) error {
			return scanner.WriteImageList(ctx, images, map[string][]string{cluster: refs})
		},
		Advice: func(rule string) secscan.Advice {
			advice, _ := secscan.AdviceFor(rule)
			return advice
		},
	}
	// Pod addresses are only reachable from inside the cluster. Elsewhere the
	// primary cluster is probed through its API server, like the others.
	if cfg.Mode == config.ModeInCluster {
		e.DirectProber = func() secscan.Prober { return secscan.NewDirectProber(netguard.Policy{Own: own}) }
	}
	return e
}

func securityImagesBackend(cfg *config.Config, d Deps, dataDir string, log *slog.Logger) store.Backend {
	switch {
	case cfg.Dev || d.UsersBackend != nil:
		return store.NewMemoryBackend()
	case cfg.Mode == config.ModeInCluster:
		return d.guard.wrap(&securityBackend{name: store.SecurityImagesSecretName, log: log})
	case dataDir != "":
		return d.guard.wrap(store.NewFileBackend(filepath.Join(dataDir, securityImagesFile)))
	default:
		return store.NewMemoryBackend()
	}
}

// proxyGetter sends the GET of a probe through services/proxy of the API
// server. client-go would follow a redirect, which the API server rewrites to
// another proxied path, and read an answer of any size: the probe allows neither.
type proxyGetter struct{ api rest.Interface }

func (p proxyGetter) Get(ctx context.Context, path string, maxBytes int) (int, []byte, error) {
	rc, ok := p.api.(*rest.RESTClient)
	if !ok {
		return 0, nil, errors.New("the cluster client cannot proxy")
	}
	client := http.Client{}
	if rc.Client != nil {
		client = *rc.Client
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rc.Get().AbsPath(path).URL().String(), nil)
	if err != nil {
		return 0, nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(maxBytes)))
	if err != nil {
		return 0, nil, err
	}
	// An answer of the API server itself is not an answer of the workload: it
	// must become a gap, not a closed endpoint.
	switch {
	case resp.StatusCode == http.StatusUnauthorized && statusReason(body) == metav1.StatusReasonUnauthorized:
		return 0, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "services"}, "", errors.New("the API server refused the credential"))
	case resp.StatusCode >= http.StatusInternalServerError &&
		(statusReason(body) != "" || bytes.Contains(bytes.ToLower(body), []byte("error trying to reach service"))):
		return 0, nil, errors.New("the API server could not reach the service")
	}
	return resp.StatusCode, body, nil
}

// statusReason is the reason of a Kubernetes Status, or empty for anything else.
func statusReason(body []byte) metav1.StatusReason {
	var s metav1.Status
	if json.Unmarshal(body, &s) != nil || s.Kind != "Status" {
		return ""
	}
	return s.Reason
}
