package alerts

import (
	"net/url"
	"strings"
)

// Addresses of the k9w pages an alert is about (web/src/router.ts):
// ns/<namespace>/<resource>/<name>/describe, or the list of the resource when
// one message is about several objects.

// maxLinkFilter bounds the names put in the filter of a list: a longer address
// is not taken by every client, and the list without a filter still helps.
const maxLinkFilter = 900

// kindResource is the resource the objects of an alert kind are. A suspected
// attack is not about an object.
var kindResource = map[string]string{
	KindCrashLoop:    "pods",
	KindOOM:          "pods",
	KindPodFailed:    "pods",
	KindNodeNotReady: "nodes",
	KindPVCUsage:     "persistentvolumeclaims",
	KindCertExpiry:   "secrets",
}

// objectPath is the page of one object, relative to its cluster; "" when the
// alert has none.
func objectPath(kind, ns, name string) string {
	res := kindResource[kind]
	if res == "" || name == "" {
		return ""
	}
	if ns == "" {
		ns = "_"
	}
	return "ns/" + url.PathEscape(ns) + "/" + res + "/" + url.PathEscape(name) + "/describe"
}

// alertPath is the page of everything in one message: the object itself, or
// the list of its resource filtered to the names.
func alertPath(kind string, items []alertItem) string {
	res := kindResource[kind]
	if res == "" || len(items) == 0 {
		return ""
	}
	if len(items) == 1 {
		return objectPath(kind, items[0].ns, items[0].name)
	}
	ns := items[0].ns
	names := make([]string, len(items))
	for i, it := range items {
		names[i] = it.name
		if it.ns != ns {
			ns = "_all"
		}
	}
	if ns == "" {
		ns = "_"
	}
	p := "ns/" + url.PathEscape(ns) + "/" + res
	// "a|b" is a regular expression for the filter of a list.
	if f := strings.Join(names, "|"); len(f) <= maxLinkFilter {
		p += "?filter=" + url.QueryEscape(f)
	}
	return p
}

// pageFor is the address of a page of cluster; the start page when path is "".
func (s *Service) pageFor(cluster, path string) string {
	u := s.linkFor(cluster)
	if u == "" || path == "" {
		return u
	}
	return strings.TrimRight(u, "/") + "/" + path
}
