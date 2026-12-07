package kube

// What the right-sizing sampler reads of its own cluster (the usage of every
// container and which workload owns each pod), and the patch that applies a
// suggestion.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
)

// ContainerUsage is the current usage of one container of a pod.
type ContainerUsage struct {
	Namespace, Pod, Container string
	Usage                     Usage
}

// ContainerMetrics returns the usage of every container from metrics.k8s.io.
func (c *Client) ContainerMetrics(ctx context.Context) ([]ContainerUsage, error) {
	var out []ContainerUsage
	err := getItems(ctx, c, []string{"apis", "metrics.k8s.io", "v1beta1", "pods"}, nil, "application/json", func(dec *json.Decoder) error {
		var it struct {
			Metadata struct {
				Name      string `json:"name"`
				Namespace string `json:"namespace"`
			} `json:"metadata"`
			Containers []struct {
				Name  string `json:"name"`
				Usage usageQ `json:"usage"`
			} `json:"containers"`
		}
		if err := dec.Decode(&it); err != nil {
			return err
		}
		for _, ct := range it.Containers {
			out = append(out, ContainerUsage{it.Metadata.Namespace, it.Metadata.Name, ct.Name, ct.Usage.usage()})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Workload is the Deployment, StatefulSet or DaemonSet that owns a pod.
type Workload struct{ Kind, Name string }

// PodWorkloads maps "namespace/pod" to its workload, from the metadata of the
// pods only. Pods of anything else (Jobs, bare pods) are left out.
func (c *Client) PodWorkloads(ctx context.Context) (map[string]Workload, error) {
	out := map[string]Workload{}
	const metadataOnly = "application/json;as=PartialObjectMetadataList;g=meta.k8s.io;v=v1,application/json"
	err := getItems(ctx, c, []string{"api", "v1", "pods"}, nil, metadataOnly, func(dec *json.Decoder) error {
		var it struct {
			Metadata struct {
				Name            string            `json:"name"`
				Namespace       string            `json:"namespace"`
				Labels          map[string]string `json:"labels"`
				OwnerReferences []struct {
					Kind       string `json:"kind"`
					Name       string `json:"name"`
					Controller bool   `json:"controller"`
				} `json:"ownerReferences"`
			} `json:"metadata"`
		}
		if err := dec.Decode(&it); err != nil {
			return err
		}
		m := it.Metadata
		for _, ref := range m.OwnerReferences {
			if !ref.Controller {
				continue
			}
			var w Workload
			switch ref.Kind {
			case "StatefulSet", "DaemonSet":
				w = Workload{ref.Kind, ref.Name}
			case "ReplicaSet":
				// A Deployment names its ReplicaSets <name>-<pod-template-hash>.
				hash := m.Labels["pod-template-hash"]
				if name, ok := strings.CutSuffix(ref.Name, "-"+hash); ok && hash != "" {
					w = Workload{"Deployment", name}
				}
			}
			if w.Name != "" {
				out[m.Namespace+"/"+m.Name] = w
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ResourceChange sets requests and limits of one container; a key that is not
// given keeps its value.
type ResourceChange struct {
	Name     string            `json:"name"`
	Init     bool              `json:"init,omitempty"`
	Requests map[string]string `json:"requests,omitempty"`
	Limits   map[string]string `json:"limits,omitempty"`
}

// ResourcesPatch is a JSON patch that sets the resources of the named
// containers of a workload, guarded by the container's name like ImagePatch.
func ResourcesPatch(obj Object, changes []ResourceChange) ([]byte, error) {
	spec, ok := nested(obj, "spec", "template", "spec")
	if !ok {
		return nil, fmt.Errorf("%w: the object has no pod template", ErrUnknownContainer)
	}
	var ops []map[string]any
	for _, ch := range changes {
		field := "containers"
		if ch.Init {
			field = "initContainers"
		}
		list, _ := spec[field].([]any)
		at := -1
		var cur map[string]any
		for i, e := range list {
			if m, _ := e.(map[string]any); m["name"] == ch.Name {
				at, cur = i, m
				break
			}
		}
		if at < 0 {
			return nil, fmt.Errorf("%w: %q", ErrUnknownContainer, ch.Name)
		}
		old, _ := cur["resources"].(map[string]any)
		next := maps.Clone(old)
		if next == nil {
			next = map[string]any{}
		}
		for key, set := range map[string]map[string]string{"requests": ch.Requests, "limits": ch.Limits} {
			if len(set) == 0 {
				continue
			}
			was, _ := next[key].(map[string]any)
			m := maps.Clone(was)
			if m == nil {
				m = map[string]any{}
			}
			for k, v := range set {
				m[k] = v
			}
			next[key] = m
		}
		p := "/spec/template/spec/" + field + "/" + strconv.Itoa(at)
		ops = append(ops,
			map[string]any{"op": "test", "path": p + "/name", "value": ch.Name},
			map[string]any{"op": "add", "path": p + "/resources", "value": next})
	}
	if len(ops) == 0 {
		return nil, errors.New("no changes")
	}
	return json.Marshal(ops)
}

// SetResources sends the patch ResourcesPatch made.
func (c *Client) SetResources(ctx context.Context, gvr GVR, ns, name string, patch []byte) error {
	return c.patch(ctx, gvr, ns, name, jsonPatch, patch)
}
