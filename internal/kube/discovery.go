package kube

import (
	"cmp"
	"context"
	"slices"
	"strings"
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
				Scope      string   `json:"scope"`
				ShortNames []string `json:"shortNames"`
				Verbs      []string `json:"verbs"`
			} `json:"resources"`
		} `json:"versions"`
	} `json:"items"`
}

// Resources returns the preferred version of every resource type the API
// server serves. Subresources are left out.
func (c *Client) Resources(ctx context.Context) ([]APIResource, error) {
	var out []APIResource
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
			if len(g.Versions) == 0 {
				continue
			}
			v := g.Versions[0] // versions are listed in preference order
			for _, r := range v.Resources {
				out = append(out, APIResource{
					Group: g.Metadata.Name, Version: v.Version, Resource: r.Resource,
					Kind: r.ResponseKind.Kind, ShortNames: nonNil(r.ShortNames),
					Namespaced: r.Scope == "Namespaced", Verbs: nonNil(r.Verbs),
				})
			}
		}
	}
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
	} `json:"resources"`
}

func (c *Client) legacyResources(ctx context.Context) ([]APIResource, error) {
	type gv struct{ group, version string }
	gvs := []gv{{"", "v1"}}
	var groups struct {
		Groups []struct {
			Name             string `json:"name"`
			PreferredVersion struct {
				Version string `json:"version"`
			} `json:"preferredVersion"`
		} `json:"groups"`
	}
	if err := getJSON(ctx, c, []string{"apis"}, nil, "application/json", &groups); err != nil {
		return nil, err
	}
	for _, g := range groups.Groups {
		gvs = append(gvs, gv{g.Name, g.PreferredVersion.Version})
	}
	var out []APIResource
	for _, x := range gvs {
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
		for _, r := range rl.Resources {
			if strings.Contains(r.Name, "/") {
				continue
			}
			out = append(out, APIResource{
				Group: x.group, Version: x.version, Resource: r.Name, Kind: r.Kind,
				ShortNames: nonNil(r.ShortNames), Namespaced: r.Namespaced, Verbs: nonNil(r.Verbs),
			})
		}
	}
	sortResources(out)
	return out, nil
}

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
