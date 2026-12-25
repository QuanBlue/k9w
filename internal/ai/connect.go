package ai

import (
	"context"
	"fmt"
	"net/netip"
	"strings"

	"github.com/QuanBlue/k9w/internal/kube"
)

// ValidProbeHost reports whether host is a syntactically valid, safe probe
// target: either an IP address (rejecting link-local unicast such as cloud
// metadata 169.254.169.254/fe80::, unspecified, multicast, or zoned IPs) or a
// strict ASCII DNS hostname (RFC 1123 labels, no leading/trailing dot, final
// label containing at least one letter so octal/hex/integer IPs cannot bypass
// IP checks).
func ValidProbeHost(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if addr.Zone() != "" || addr.IsLinkLocalUnicast() || addr.IsUnspecified() || addr.IsMulticast() {
			return false
		}
		return true
	}
	if strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") {
		return false
	}
	labels := strings.Split(host, ".")
	for i, lbl := range labels {
		if len(lbl) == 0 || len(lbl) > 63 {
			return false
		}
		hasLetter := false
		for j := 0; j < len(lbl); j++ {
			c := lbl[j]
			isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
			isDigit := c >= '0' && c <= '9'
			if isAlpha {
				hasLetter = true
			}
			if !isAlpha && !isDigit && c != '-' {
				return false
			}
			if (j == 0 || j == len(lbl)-1) && c == '-' {
				return false
			}
		}
		// Reject all-numeric final labels (e.g. "2130706433" or "169.254.169.254"
		// variants in octal/hex) so every IP address goes through netip.ParseAddr.
		if i == len(labels)-1 && !hasLetter {
			return false
		}
	}
	return true
}

// connectCard checks a connectivity probe proposal against the live pod and
// populates card. It returns a problem string when the model must fix its
// arguments (for example, choosing a container on a multi-container pod).
func (s *Service) connectCard(ctx context.Context, r Reader, act Action, card *Card) string {
	gvr := kube.GVR{Version: "v1", Resource: "pods"}
	card.GVR = gvr.String()
	card.Host = act.Host
	card.Port = act.Port
	card.TLS = act.TLS

	live, err := r.GetObject(ctx, gvr, act.Namespace, act.Name)
	if err != nil {
		card.Blocked = readBlock(err)
		return ""
	}
	if why := policyLiveObject(live); why != "" {
		return refusal(why)
	}

	// Check pod phase.
	status, _ := live["status"].(map[string]any)
	phase, _ := status["phase"].(string)
	if phase != "Running" {
		if phase == "" {
			phase = "Unknown"
		}
		card.Blocked = fmt.Sprintf("the pod is not running (phase: %s)", phase)
	}

	// Resolve container name from spec.containers.
	spec, _ := live["spec"].(map[string]any)
	rawContainers, _ := spec["containers"].([]any)
	names := make([]string, 0, len(rawContainers))
	for _, entry := range rawContainers {
		if m, ok := entry.(map[string]any); ok {
			if n, _ := m["name"].(string); n != "" {
				names = append(names, n)
			}
		}
	}
	if len(names) == 0 {
		card.Blocked = "the pod has no containers"
		return ""
	}
	chosen := act.Container
	if chosen == "" {
		if len(names) == 1 {
			chosen = names[0]
		} else {
			return fmt.Sprintf("the pod has multiple containers (%s); specify container", strings.Join(names, ", "))
		}
	} else {
		found := false
		for _, n := range names {
			if n == chosen {
				found = true
				break
			}
		}
		if !found {
			return fmt.Sprintf("container %q not found in pod; available: %s", chosen, strings.Join(names, ", "))
		}
	}
	card.Container = chosen

	proto := "DNS and TCP"
	if card.TLS {
		proto = "DNS, TCP and TLS"
	}
	card.Impact = fmt.Sprintf("runs a read-only %s probe from container %s to %s:%d (no login, no credentials)", proto, card.Container, card.Host, card.Port)
	return ""
}
