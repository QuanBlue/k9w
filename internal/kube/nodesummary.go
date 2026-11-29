package kube

import (
	"context"
	"encoding/json"
	"strings"
)

// NodeSummary is what a cluster monitor needs of the nodes: how many there
// are, how many are Ready, and each one's allocatable CPU and memory.
type NodeSummary struct {
	Total, Ready int
	Alloc        map[string]Usage
}

// NodeSummary lists the nodes as a Table (its Status column says Ready or
// NotReady) and sums them up. It reads every page.
func (c *Client) NodeSummary(ctx context.Context) (NodeSummary, error) {
	s := NodeSummary{Alloc: map[string]Usage{}}
	cont := ""
	for {
		t, err := c.ListTable(ctx, nodesGVR, "", Selectors{}, cont)
		if err != nil {
			return NodeSummary{}, err
		}
		status := -1
		for i, col := range t.Columns {
			if col.Name == "Status" {
				status = i
			}
		}
		for _, r := range t.Rows {
			s.Total++
			if status >= 0 && status < len(r.Cells) {
				var v string
				if json.Unmarshal(r.Cells[status], &v) == nil && strings.HasPrefix(v, "Ready") {
					s.Ready++
				}
			}
			if r.Node != nil && r.Node.CPUAlloc != Unset && r.Node.MemAlloc != Unset {
				s.Alloc[r.Meta().Name] = Usage{CPU: r.Node.CPUAlloc, Mem: r.Node.MemAlloc}
			}
		}
		if cont = t.Metadata.Continue; cont == "" {
			return s, nil
		}
	}
}

// Own returns a client with the factory's own credentials, not an identity's:
// nothing is impersonated. It is for what k9w itself reads of a cluster, such
// as the monitor's node and metrics reads. The result is read-only.
func (f *Factory) Own() (*Client, error) {
	c, err := f.probeClient()
	if err != nil {
		return nil, err
	}
	return c.ReadOnly(), nil
}
