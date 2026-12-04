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
		// A check that gets no answer blocks the card.
		"no answer": {
			input: actionJSON("restart", "apps/v1/deployments", "default", "web", ""),
			allow: func(kube.Access) (bool, error) { return false, errors.New("timeout") },
			asked: []string{"patch deployments/ default web"},
			block: "could not check permission, try again",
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

// A rollback card needs every write of the rollback, the objects included, and a
// check without an answer blocks it.
func TestHelmRollbackCardChecksTheObjects(t *testing.T) {
	objects := []kube.Access{
		{Verb: "patch", Group: "apps", Version: "v1", Resource: "deployments", Namespace: "prod", Name: "web"},
		{Verb: "patch", Group: "apps", Version: "v1", Resource: "deployments", Namespace: "prod", Name: "api"},
		{Verb: "delete", Version: "v1", Resource: "services", Namespace: "prod", Name: "web"},
	}
	for name, tc := range map[string]struct {
		deny    string
		listErr error
		canErr  string
		block   string
	}{
		"allowed":                {},
		"an object refused":      {deny: "delete services", block: "delete services in namespace prod"},
		"a Secret write refused": {deny: "update secrets", block: "update secrets in namespace prod"},
		"objects not listed":     {listErr: errors.New("discovery"), block: cannotCheck},
		"no answer":              {canErr: "patch deployments", block: cannotCheck},
	} {
		t.Run(name, func(t *testing.T) {
			var asked []string
			e := newEnv(t, func(_ *Config, o *Options) {
				o.Can = func(_ context.Context, _ kube.Identity, a kube.Access) (bool, error) {
					q := a.Verb + " " + a.Resource
					asked = append(asked, q+" "+a.Name)
					if q == tc.canErr {
						return false, errors.New("timeout")
					}
					return q != tc.deny, nil
				}
			})
			e.rd.helmHist = func(_ context.Context, ns, name string) ([]kube.HelmInfo, error) {
				return []kube.HelmInfo{helmInfo(ns, name, 1), helmInfo(ns, name, 2)}, nil
			}
			e.rd.rollbackAccess = func(context.Context, string, string, string) ([]kube.Access, error) {
				return objects, tc.listErr
			}
			c, _ := e.proposal(`{"kind":"helm_rollback","gvr":"","namespace":"prod","name":"rel","revision":1,"reason":"","risk":"","undo":""}`)
			if c.Executable != (tc.block == "") || !strings.Contains(c.Blocked, tc.block) || (tc.block == "") != (c.Blocked == "") {
				t.Errorf("card: executable=%v blocked=%q (asked %q)", c.Executable, c.Blocked, asked)
			}
			// One question covers the objects of a kind when the answer is yes.
			if want := []string{"create secrets ", "update secrets ", "patch deployments ", "delete services "}; tc.block == "" && !slices.Equal(asked, want) {
				t.Errorf("asked %q, want %q", asked, want)
			}
		})
	}
}
