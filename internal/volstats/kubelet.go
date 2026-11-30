// Package volstats reads the used space of persistent volumes from the
// kubelets: GET /stats/summary on each node, with a credential that may do
// nothing but read node statistics (RBAC nodes/stats). It never goes through
// the API server's node proxy, whose permission (nodes/proxy) also allows
// running commands in any pod of the node.
package volstats

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"time"
)

// Usage is the used and total space of one volume, in bytes.
type Usage struct{ Used, Capacity int64 }

const (
	// summaryPath is the only path ever requested from a kubelet. It is a
	// constant: nothing a user or a node controls reaches it.
	summaryPath = "/stats/summary"
	// MaxSummaryBytes bounds the response of one kubelet.
	MaxSummaryBytes = 32 << 20
	// maxKeyLen bounds the size of a claim key taken from a response.
	maxKeyLen = 63 + 1 + 253
)

// Kubelet asks kubelets for their statistics. Build it with NewKubelet.
type Kubelet struct {
	hc      *http.Client
	port    int
	maxBody int64
}

// NewKubelet returns a client on port that sends requests through rt (which
// adds the credential and verifies TLS). Redirects are never followed: a
// kubelet that answers with one is refused, so that the credential cannot be
// handed to another address. timeout bounds one node.
func NewKubelet(rt http.RoundTripper, port int, timeout time.Duration) *Kubelet {
	return &Kubelet{
		hc: &http.Client{
			Transport:     rt,
			Timeout:       timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		port:    port,
		maxBody: MaxSummaryBytes,
	}
}

// Summary returns the volumes of the node at ip that belong to a
// PersistentVolumeClaim, keyed "namespace/name". A claim mounted by several
// pods of the node counts once, with the largest figure.
func (k *Kubelet) Summary(ctx context.Context, ip netip.Addr) (map[string]Usage, error) {
	if !ip.IsValid() {
		return nil, errors.New("volstats: invalid node address")
	}
	u := "https://" + net.JoinHostPort(ip.String(), strconv.Itoa(k.port)) + summaryPath
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := k.hc.Do(req)
	if err != nil {
		// The error names the URL (node address and fixed path) and the cause,
		// never a header.
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// A 3xx lands here too (redirects are not followed). The body is not read.
		return nil, fmt.Errorf("kubelet %s answered %d", ip, resp.StatusCode)
	}
	lr := &io.LimitedReader{R: resp.Body, N: k.maxBody + 1}
	out, err := decodeSummary(lr)
	if lr.N <= 0 {
		return nil, fmt.Errorf("kubelet %s: response larger than %d bytes", ip, k.maxBody)
	}
	return out, err
}

// decodeSummary reads a stats summary as a stream, one pod at a time, and keeps
// the volumes that name a claim. Memory use is that of one pod entry, not of the
// whole response.
func decodeSummary(r io.Reader) (map[string]Usage, error) {
	dec := json.NewDecoder(r)
	if err := expectDelim(dec, '{'); err != nil {
		return nil, err
	}
	out := map[string]Usage{}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, err
		}
		if name, _ := t.(string); name == "pods" {
			if err := decodePods(dec, out); err != nil {
				return nil, err
			}
			continue
		}
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return nil, err
		}
	}
	if err := expectDelim(dec, '}'); err != nil {
		return nil, err
	}
	return out, nil
}

type podStats struct {
	Volume []struct {
		PVCRef *struct {
			Name      string `json:"name"`
			Namespace string `json:"namespace"`
		} `json:"pvcRef"`
		UsedBytes     *int64 `json:"usedBytes"`
		CapacityBytes *int64 `json:"capacityBytes"`
	} `json:"volume"`
}

func decodePods(dec *json.Decoder, out map[string]Usage) error {
	t, err := dec.Token()
	if err != nil {
		return err
	}
	if t == nil { // "pods": null
		return nil
	}
	if d, ok := t.(json.Delim); !ok || d != '[' {
		return errors.New("volstats: unexpected stats summary")
	}
	for dec.More() {
		var p podStats
		if err := dec.Decode(&p); err != nil {
			return err
		}
		for _, v := range p.Volume {
			if v.PVCRef == nil || v.UsedBytes == nil || v.CapacityBytes == nil {
				continue
			}
			ref, used, capacity := v.PVCRef, *v.UsedBytes, *v.CapacityBytes
			if ref.Name == "" || ref.Namespace == "" || used < 0 || capacity <= 0 || len(ref.Name)+len(ref.Namespace)+1 > maxKeyLen {
				continue
			}
			key := ref.Namespace + "/" + ref.Name
			if cur, ok := out[key]; !ok || used > cur.Used {
				out[key] = Usage{Used: used, Capacity: capacity}
			}
		}
	}
	return expectDelim(dec, ']')
}

func expectDelim(dec *json.Decoder, want json.Delim) error {
	t, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := t.(json.Delim); !ok || d != want {
		return errors.New("volstats: unexpected stats summary")
	}
	return nil
}
