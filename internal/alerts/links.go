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
	KindCrashLoop:          "pods",
	KindOOM:                "pods",
	KindPodFailed:          "pods",
	KindImagePull:          "pods",
	KindPodPending:         "pods",
	KindHPAMaxed:           "horizontalpodautoscalers",
	KindJobFailed:          "jobs",
	KindCronJobMissed:      "cronjobs",
	KindNodeNotReady:       "nodes",
	KindNodePressure:       "nodes",
	KindPVCUsage:           "persistentvolumeclaims",
	KindPVCPending:         "persistentvolumeclaims",
	KindCertExpiry:         "secrets",
	KindRolloutStuck:       "deployments",
	KindServiceNoEndpoints: "services",
	KindDiskFillForecast:   "persistentvolumeclaims",
}

func (it alertItem) resourceFor(kind string) string {
	if it.resource != "" {
		return it.resource
	}
	if kind == KindDiskFillForecast && it.ns == "" {
		return "nodes"
	}
	return kindResource[kind]
}

// objectPath is the page of this alert item, relative to its cluster.
func (it alertItem) objectPath(kind string) string {
	res := it.resourceFor(kind)
	if res == "" || it.name == "" {
		return ""
	}
	ns := it.ns
	if ns == "" {
		ns = "_"
	}
	return "ns/" + url.PathEscape(ns) + "/" + res + "/" + url.PathEscape(it.name) + "/describe"
}

// alertPath is the page of everything in one message: the object itself, or
// the list of its resource filtered to the names.
func alertPath(kind string, items []alertItem) string {
	if len(items) == 0 {
		return ""
	}
	switch kind {
	case KindClusterUnreachable, KindAlertSourceSilent:
		return pathAdminClusters
	case KindBackupFailed:
		return pathAdminBackup
	case KindSecurityFinding:
		return pathSecurityCheck
	}
	if len(items) == 1 {
		return items[0].objectPath(kind)
	}
	res := items[0].resourceFor(kind)
	if res == "" {
		return ""
	}
	ns := items[0].ns
	names := make([]string, len(items))
	for i, it := range items {
		if it.resourceFor(kind) != res {
			return ""
		}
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

// Canonical cluster-independent k9w web routes (web/src/profile.ts, admin.ts).
const (
	pathProfileTelegram = "ns/_/k9w-profile/telegram"
	pathProfileSecurity = "ns/_/k9w-profile/security"
	pathAdminClusters   = "ns/_/admin/clusters"
	pathSecurityCheck   = "ns/_/security"
	pathAdminBackup     = "ns/_/admin/backup"
)

// pageFor is the address of a page of cluster; the start page when path is "".
func (s *Service) pageFor(cluster, path string) string {
	u := s.linkFor(cluster)
	if u == "" || path == "" {
		return u
	}
	return strings.TrimRight(u, "/") + "/" + path
}

// appPageURL builds an absolute k9w URL for a cluster-independent page (such as
// Profile > Telegram or Profile > Security). buttonOK reports whether Telegram
// accepts the host in an inline keyboard URL button; when false, the returned
// href is still valid for an <a href> link inside the message text.
func (s *Service) appPageURL(path string) (href string, buttonOK bool) {
	base := s.baseURL()
	if base == "" {
		return "", false
	}
	if p := strings.TrimLeft(path, "/"); p != "" {
		href = base + "/" + p
	} else {
		href = base
	}
	return href, s.link() != ""
}
