package kube

import (
	"errors"
	"fmt"
	"net/http"
	"testing"
)

func TestAsImpersonationForbidden(t *testing.T) {
	cases := []struct {
		name      string
		err       error
		wantOK    bool
		wantGroup string
		wantNS    string
		wantRole  string
	}{
		{
			name:      "scrubbed viewer message",
			err:       &StatusError{Code: http.StatusForbidden, Reason: "Forbidden", Message: `groups "k9w:ns:default:viewer" is forbidden: cannot impersonate resource "groups" in API group "" at the cluster scope`},
			wantOK:    true,
			wantGroup: "k9w:ns:default:viewer",
			wantNS:    "default",
			wantRole:  "viewer",
		},
		{
			name:      "unscrubbed editor message with User prefix",
			err:       &StatusError{Code: http.StatusForbidden, Reason: "Forbidden", Message: `groups "k9w:ns:dms4-report:editor" is forbidden: User "system:serviceaccount:k9w:k9w" cannot impersonate resource "groups" in API group "" at the cluster scope`},
			wantOK:    true,
			wantGroup: "k9w:ns:dms4-report:editor",
			wantNS:    "dms4-report",
			wantRole:  "editor",
		},
		{
			name:      "admin role with appended stale manifest note",
			err:       &StatusError{Code: http.StatusForbidden, Reason: "Forbidden", Message: `groups "k9w:ns:kafka-kraft:admin" is forbidden: cannot impersonate resource "groups" in API group "" at the cluster scope. k9w: this cluster's RBAC manifest is out of date`},
			wantOK:    true,
			wantGroup: "k9w:ns:kafka-kraft:admin",
			wantNS:    "kafka-kraft",
			wantRole:  "admin",
		},
		{
			name:      "wrapped StatusError",
			err:       fmt.Errorf("watch failed: %w", &StatusError{Code: http.StatusForbidden, Reason: "Forbidden", Message: `groups "k9w:ns:team-a:viewer" is forbidden: cannot impersonate resource "groups" in API group "" at the cluster scope`}),
			wantOK:    true,
			wantGroup: "k9w:ns:team-a:viewer",
			wantNS:    "team-a",
			wantRole:  "viewer",
		},
		{
			name:   "non-ns group impersonation refusal ignored",
			err:    &StatusError{Code: http.StatusForbidden, Reason: "Forbidden", Message: `groups "k9w:viewer" is forbidden: cannot impersonate resource "groups" in API group "" at the cluster scope`},
			wantOK: false,
		},
		{
			name:   "invalid role in k9w:ns group ignored",
			err:    &StatusError{Code: http.StatusForbidden, Reason: "Forbidden", Message: `groups "k9w:ns:default:superuser" is forbidden: cannot impersonate resource "groups" in API group "" at the cluster scope`},
			wantOK: false,
		},
		{
			name:   "ordinary pods 403 ignored",
			err:    &StatusError{Code: http.StatusForbidden, Reason: "Forbidden", Message: `pods is forbidden: cannot list resource "pods" in API group "" in the namespace "default"`},
			wantOK: false,
		},
		{
			name:   "non-403 status ignored",
			err:    &StatusError{Code: http.StatusUnauthorized, Reason: "Unauthorized", Message: `groups "k9w:ns:default:viewer" is forbidden: cannot impersonate resource "groups" in API group "" at the cluster scope`},
			wantOK: false,
		},
		{
			name:   "non-status error ignored",
			err:    errors.New(`groups "k9w:ns:default:viewer" is forbidden: cannot impersonate resource "groups"`),
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := AsImpersonationForbidden(tc.err)
			if ok != tc.wantOK {
				t.Fatalf("AsImpersonationForbidden() ok = %v, want %v (got=%+v)", ok, tc.wantOK, got)
			}
			if !ok {
				return
			}
			if got.Group != tc.wantGroup || got.Namespace != tc.wantNS || got.Role != tc.wantRole {
				t.Fatalf("got %+v, want group=%q ns=%q role=%q", got, tc.wantGroup, tc.wantNS, tc.wantRole)
			}
		})
	}
}
