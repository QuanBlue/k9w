package ai

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
)

// r2incl-3: a card the person's RBAC denies is not offered as executable.
func TestCardDeniedByRBACIsNotExecutable(t *testing.T) {
	for name, tc := range map[string]struct {
		input string
		allow func(kube.Access) (bool, error)
		asked []string
		block string
	}{
		"scale denied": {
			input: actionJSON("scale", "apps/v1/deployments", "default", "web", `"replicas":5`),
			allow: func(kube.Access) (bool, error) { return false, nil },
			asked: []string{"patch deployments/scale default web"},
			block: "not allowed: your Kubernetes permissions do not let you patch deployments/scale in namespace default",
		},
		"scale allowed": {
			input: actionJSON("scale", "apps/v1/deployments", "default", "web", `"replicas":5`),
			allow: func(kube.Access) (bool, error) { return true, nil },
			asked: []string{"patch deployments/scale default web"},
		},
		"restart": {
			input: actionJSON("restart", "apps/v1/deployments", "default", "web", ""),
			allow: func(kube.Access) (bool, error) { return false, nil },
			asked: []string{"patch deployments/ default web"},
			block: "patch deployments in namespace default",
		},
		"delete": {
			input: actionJSON("delete", "apps/v1/deployments", "default", "web", ""),
			allow: func(kube.Access) (bool, error) { return false, nil },
			asked: []string{"delete deployments/ default web"},
			block: "delete deployments in namespace default",
		},
		// No answer denies nothing: the write is judged when it is made.
		"no answer": {
			input: actionJSON("restart", "apps/v1/deployments", "default", "web", ""),
			allow: func(kube.Access) (bool, error) { return false, errors.New("timeout") },
			asked: []string{"patch deployments/ default web"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			var asked []string
			e := newEnv(t, func(_ *Config, o *Options) {
				o.Can = func(_ context.Context, id kube.Identity, a kube.Access) (bool, error) {
					if id.Username != idAlice.Username {
						t.Errorf("asked as %q", id.Username)
					}
					asked = append(asked, a.Verb+" "+a.Resource+"/"+a.Subresource+" "+a.Namespace+" "+a.Name)
					return tc.allow(a)
				}
			})
			e.put("apps/v1/deployments", "default", "web", deployment(3))
			c, _ := e.proposal(tc.input)
			if !slices.Equal(asked, tc.asked) {
				t.Errorf("asked %q, want %q", asked, tc.asked)
			}
			if c.Executable != (tc.block == "") || !strings.Contains(c.Blocked, tc.block) || (tc.block == "") != (c.Blocked == "") {
				t.Errorf("card: executable=%v blocked=%q", c.Executable, c.Blocked)
			}
			if _, err := e.svc.BeginProposal(idAlice, c.ID, exOf(c)); (err == nil) != c.Executable {
				t.Errorf("begin: %v", err)
			}
		})
	}
}
