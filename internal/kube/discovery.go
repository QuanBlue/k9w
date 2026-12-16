package kube

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"
)

// APIResource is one entry of /api/resources.
type APIResource struct {
	Group      string   `json:"group"`
	Version    string   `json:"version"`
	Resource   string   `json:"resource"`
	Kind       string   `json:"kind"`
	ShortNames []string `json:"shortNames"`
	Namespaced bool     `json:"namespaced"`
	Verbs      []string `json:"verbs"`
	Categories []string `json:"categories,omitempty"`
	// Scalable: the resource has a scale subresource.
	Scalable bool `json:"scalable,omitempty"`
	// HasStatus: the resource has a status subresource, so an update of the
	// object itself cannot change its status.
	HasStatus bool `json:"-"`
}

const acceptAggregated = "application/json;g=apidiscovery.k8s.io;v=v2;as=APIGroupDiscoveryList," +
	"application/json;g=apidiscovery.k8s.io;v=v2beta1;as=APIGroupDiscoveryList,application/json"

type aggregatedList struct {
	Kind  string `json:"kind"`
	Items []struct {
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
		Versions []struct {
			Version   string `json:"version"`
			Resources []struct {
				Resource     string `json:"resource"`
				ResponseKind struct {
					Kind string `json:"kind"`
				} `json:"responseKind"`
				Scope        string   `json:"scope"`
				ShortNames   []string `json:"shortNames"`
				Verbs        []string `json:"verbs"`
				Categories   []string `json:"categories"`
				Subresources []struct {
					Subresource string `json:"subresource"`
				} `json:"subresources"`
			} `json:"resources"`
		} `json:"versions"`
	} `json:"items"`
}

type discCall struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int // guarded by c.discMu
	rs      []APIResource
	err     error
}

// Resources returns every listable resource type, each once, in the most
// preferred version of its group that serves it (as kubectl api-resources
// does). Subresources are left out. The result is cached for DiscoveryTTL;
// callers must not modify it. Concurrent callers share one in-flight fetch
// without holding a lock across network I/O, and cancelling all waiting
// callers cancels the underlying fetch.
func (c *Client) Resources(ctx context.Context) ([]APIResource, error) {
	if ctx == nil {
		return c.fetchResources(ctx)
	}
	c.discMu.Lock()
	if c.disc != nil && time.Since(c.discAt) < c.discTTL {
		rs := c.disc
		c.discMu.Unlock()
		return rs, nil
	}
	call := c.discCall
	if call == nil {
		fctx, fcancel := context.WithTimeout(context.Background(), DefaultReadTimeout)
		call = &discCall{done: make(chan struct{}), cancel: fcancel, waiters: 1}
		c.discCall = call
		go func() {
			defer fcancel()
			rs, err := c.fetchResources(fctx)
			c.discMu.Lock()
			if err == nil {
				c.disc, c.discAt = rs, time.Now()
			}
			call.rs, call.err = rs, err
			if c.discCall == call {
				c.discCall = nil
			}
			c.discMu.Unlock()
			close(call.done)
		}()
	} else {
		call.waiters++
	}
	c.discMu.Unlock()

	select {
	case <-call.done:
		return call.rs, call.err
	case <-ctx.Done():
		c.discMu.Lock()
		call.waiters--
		if call.waiters == 0 {
			call.cancel()
			if c.discCall == call {
				c.discCall = nil
			}
		}
		c.discMu.Unlock()
		return nil, ctx.Err()
	}
}

// ScopeCached reports whether gvr is namespaced using only the in-memory
// discovery cache, never touching the network. cached is false when discovery
// has not been populated yet.
func (c *Client) ScopeCached(gvr GVR) (namespaced, found, cached bool) {
	c.discMu.Lock()
	rs := c.disc
	c.discMu.Unlock()
	if rs == nil {
		return false, false, false
	}
	for _, r := range rs {
		if r.Group == gvr.Group && r.Resource == gvr.Resource {
			return r.Namespaced, true, true
		}
	}
	return false, false, true
}

// Lookup returns the discovery entry for gvr's group and resource (any
// version). found is false when discovery does not list it.
func (c *Client) Lookup(ctx context.Context, gvr GVR) (APIResource, bool, error) {
	rs, err := c.Resources(ctx)
	if err != nil {
		return APIResource{}, false, err
	}
	for _, r := range rs {
		if r.Group == gvr.Group && r.Resource == gvr.Resource {
			return r, true, nil
		}
	}
	return APIResource{}, false, nil
}

// Scope reports whether gvr is namespaced, according to discovery.
// found is false when discovery does not list the resource.
func (c *Client) Scope(ctx context.Context, gvr GVR) (namespaced, found bool, err error) {
	rs, err := c.Resources(ctx)
	if err != nil {
		return false, false, err
	}
	for _, r := range rs {
		// Scope does not change between versions of a resource.
		if r.Group == gvr.Group && r.Resource == gvr.Resource {
			return r.Namespaced, true, nil
		}
	}
	return false, false, nil
}

func (c *Client) fetchResources(ctx context.Context) ([]APIResource, error) {
	out := []APIResource{} // non-nil, so an empty result is cached too
	for _, root := range []string{"api", "apis"} {
		var list aggregatedList
		if err := getJSON(ctx, c, []string{root}, nil, acceptAggregated, &list); err != nil {
			return nil, err
		}
		if list.Kind != "APIGroupDiscoveryList" {
			// Server without aggregated discovery.
			return c.legacyResources(ctx)
		}
		for _, g := range list.Items {
			seen := map[string]bool{}
			for _, v := range g.Versions { // listed in preference order
				for _, r := range v.Resources {
					if seen[r.Resource] || !listable(r.Verbs) {
						continue
					}
					seen[r.Resource] = true
					scalable, status := false, false
					for _, sr := range r.Subresources {
						scalable = scalable || sr.Subresource == "scale"
						status = status || sr.Subresource == "status"
					}
					out = append(out, APIResource{
						Group: g.Metadata.Name, Version: v.Version, Resource: r.Resource,
						Kind: r.ResponseKind.Kind, ShortNames: nonNil(r.ShortNames),
						Namespaced: r.Scope == "Namespaced", Verbs: nonNil(r.Verbs), Categories: r.Categories,
						Scalable: scalable, HasStatus: status,
					})
				}
			}
		}
	}
	out = append(out, helmResource())
	sortResources(out)
	return out, nil
}

type resourceList struct {
	Resources []struct {
		Name       string   `json:"name"`
		Kind       string   `json:"kind"`
		Namespaced bool     `json:"namespaced"`
		ShortNames []string `json:"shortNames"`
		Verbs      []string `json:"verbs"`
		Categories []string `json:"categories"`
	} `json:"resources"`
}

func (c *Client) legacyResources(ctx context.Context) ([]APIResource, error) {
	type gv struct{ group, version string }
	var groups struct {
		Groups []struct {
			Name     string `json:"name"`
			Versions []struct {
				Version string `json:"version"`
			} `json:"versions"`
			PreferredVersion struct {
				Version string `json:"version"`
			} `json:"preferredVersion"`
		} `json:"groups"`
	}
	if err := getJSON(ctx, c, []string{"apis"}, nil, "application/json", &groups); err != nil {
		return nil, err
	}
	order := [][]gv{{{"", "v1"}}}
	for _, g := range groups.Groups {
		vs := []gv{{g.Name, g.PreferredVersion.Version}}
		for _, v := range g.Versions {
			if v.Version != g.PreferredVersion.Version {
				vs = append(vs, gv{g.Name, v.Version})
			}
		}
		order = append(order, vs)
	}
	out := []APIResource{}
	for _, vs := range order {
		seen := map[string]bool{}
		for _, x := range vs {
			path := []string{"apis", x.group, x.version}
			if x.group == "" {
				path = []string{"api", x.version}
			}
			var rl resourceList
			if err := getJSON(ctx, c, path, nil, "application/json", &rl); err != nil {
				// One broken aggregated API must not hide the rest.
				if _, ok := AsStatus(err); ok {
					continue
				}
				return nil, err
			}
			scalable, status := map[string]bool{}, map[string]bool{}
			for _, r := range rl.Resources {
				if base, ok := strings.CutSuffix(r.Name, "/scale"); ok {
					scalable[base] = true
				}
				if base, ok := strings.CutSuffix(r.Name, "/status"); ok {
					status[base] = true
				}
			}
			for _, r := range rl.Resources {
				if strings.Contains(r.Name, "/") || seen[r.Name] || !listable(r.Verbs) {
					continue
				}
				seen[r.Name] = true
				out = append(out, APIResource{
					Group: x.group, Version: x.version, Resource: r.Name, Kind: r.Kind,
					ShortNames: nonNil(r.ShortNames), Namespaced: r.Namespaced, Verbs: nonNil(r.Verbs),
					Categories: r.Categories, Scalable: scalable[r.Name], HasStatus: status[r.Name],
				})
			}
		}
	}
	out = append(out, helmResource())
	sortResources(out)
	return out, nil
}

func listable(verbs []string) bool { return slices.Contains(verbs, "list") }

func sortResources(rs []APIResource) {
	slices.SortFunc(rs, func(a, b APIResource) int {
		return cmp.Or(cmp.Compare(a.Group, b.Group), cmp.Compare(a.Resource, b.Resource))
	})
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
