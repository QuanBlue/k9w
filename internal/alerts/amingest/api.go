package amingest

import (
	"context"
	"net/http"
)

// This file is what API v2 on the main server (internal/app) shares with the
// receiver: the same tokens, the same way to read one from a request, and the
// two ingest routes, which the main server mounts too when asked
// (--alerts-ingest-on-main).

// Authenticate finds the token of cluster with this secret (any kind), and notes
// its use. It is the check the receiver makes, in constant time.
func (s *Service) Authenticate(ctx context.Context, cluster, secret string) (Token, bool) {
	return s.authenticate(ctx, cluster, secret)
}

// Bearer returns the token a request carries: a bearer header, or the password
// of basic authentication (any user name). "" if there is none.
func Bearer(r *http.Request) string { return bearer(r) }

// ValidCluster reports whether id can name a cluster.
func ValidCluster(id string) bool { return validCluster(id) }

// ReceiveV2 serves POST /alertmanager/{cluster}/api/v2/alerts, with the path value "cluster".
func (s *Service) ReceiveV2() http.HandlerFunc { return s.receive(parseV2) }

// ReceiveWebhook serves POST /alertmanager/{cluster}/webhook, with the path value "cluster".
func (s *Service) ReceiveWebhook() http.HandlerFunc { return s.receive(parseWebhook) }
