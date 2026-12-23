package server

import (
	"net/http/httptest"
	"testing"

	"github.com/QuanBlue/k9w/internal/events"
	"github.com/QuanBlue/k9w/internal/kube"
)

type eventSink struct{ evs []events.Event }

func (s *eventSink) Add(e events.Event) { s.evs = append(s.evs, e) }

// Every refusal over HTTP is one record with the object it was about. Those
// with an audit line come from that line, as internal/app wires it.
func TestRefusalsAreRecordedWithTheirObject(t *testing.T) {
	sink := &eventSink{}
	id := kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}}
	api := newWriteAPI(t)
	e := newEnvWith(t, api.srv.URL, false, &writeAuth{stepUp: true, id: &id}, func(o *Options) {
		o.Events = sink
		o.Audit = events.Audited(o.Audit, sink)
	}, "--read-only=false", "--protected-namespaces=vault")
	for _, c := range []struct {
		method, path string
		csrf         bool
		want         events.Event
	}{
		{"DELETE", "/api/object/_/v1/pods/default/forbidden", true, events.Event{Type: events.TypeForbidden, Reason: "forbidden", Verb: "delete", Resource: "v1/pods", Namespace: "default", Name: "forbidden"}},
		{"POST", "/api/scale/apps/v1/deployments/default/web", false, events.Event{Type: events.TypeAbnormal, Reason: "csrf", Verb: "scale", Resource: "apps/v1/deployments", Namespace: "default", Name: "web"}},
		{"DELETE", "/api/object/_/v1/pods/vault/db", true, events.Event{Type: events.TypeProtected, Reason: "protected_namespace_denied", Verb: "delete", Resource: "v1/pods", Namespace: "vault", Name: "db"}},
		{"GET", "/api/object/_/v1/pods/vault/db", false, events.Event{Type: events.TypeProtected, Reason: "protected_namespace_denied", Verb: "read", Resource: "v1/pods", Namespace: "vault", Name: "db"}},
		{"GET", "/api/object/_/v1/secrets/default/db?format=yaml&reveal=true", false, events.Event{Type: events.TypeFeatureDenied, Reason: "feature_denied", Verb: "reveal", Resource: "v1/secrets", Namespace: "default", Name: "db"}},
	} {
		sink.evs = nil
		body := ""
		if c.method == "POST" {
			body = `{"replicas":1}`
		}
		w := e.do(c.method, c.path, body, c.csrf)
		if len(sink.evs) != 1 {
			t.Errorf("%s %s: %d %s: %+v", c.method, c.path, w.Code, w.Body, sink.evs)
			continue
		}
		got := sink.evs[0]
		c.want.User, c.want.IP, c.want.Channel, c.want.Cluster, c.want.Outcome = "alice", "192.0.2.7", events.ChannelWeb, "default", "denied"
		got.Time = c.want.Time
		if got != c.want {
			t.Errorf("%s %s:\n got %+v\nwant %+v", c.method, c.path, got, c.want)
		}
	}
}

func TestRefusedTarget(t *testing.T) {
	for in, want := range map[string]wanted{
		"GET /api/object/_/v1/nodes/_/n1":              {"read", "v1/nodes", "", "n1", true},
		"PUT /api/object/_/v1/configmaps/a/b":          {"apply", "v1/configmaps", "a", "b", true},
		"POST /api/helm/shop/web/rollback":             {"rollback", kube.HelmGVR.String(), "shop", "web", true},
		"POST /api/admin/users":                        {"create", "admin/users", "", "", false},
		"DELETE /api/admin/users/typed-name":           {"delete", "admin/users", "", "", false},
		"GET /api/overview?ns=shop":                    {"read", "overview", "shop", "", true},
		"GET /api/overview?ns=NOT%20VALID":             {"read", "overview", "", "", false},
		"GET /api/%3Cscript%3E/x":                      {"read", "", "", "", false},
		"POST /api/object/_/v1/pods/Bad%20Space/x%0Ay": {"create", "object", "", "", false},
		"GET /ws": {"read", "", "", "", false},
	} {
		var m, p string
		for i := range in {
			if in[i] == ' ' {
				m, p = in[:i], in[i+1:]
				break
			}
		}
		if got := refusedTarget(httptest.NewRequest(m, p, nil)); got != want {
			t.Errorf("%s: %+v, want %+v", in, got, want)
		}
	}
}
