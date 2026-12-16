package kube

// Helm releases, read side (docs/api.md appendix E, ADR 0007).
//
// Helm's default storage driver keeps every revision of a release in a Secret
// named sh.helm.release.v1.<name>.v<revision> (type helm.sh/release.v1,
// labels name, owner=helm, status, version). data.release holds
// base64(base64(gzip(JSON))): the API's own base64 around Helm's.
//
// k9w reads those Secrets with the user's identity, decodes them here, and
// hands out only derived fields. The raw Secret never leaves this package.

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/util/duration"
	"sigs.k8s.io/yaml"
)

// HelmGroup is the group of the virtual "helm" resource. It does not exist on
// the API server: the hub and the HTTP API serve it from release Secrets.
const HelmGroup = "helm.k9w.io"

// HelmGVR is the wire gvr of the release list: "helm.k9w.io/v1/helm".
var HelmGVR = GVR{Group: HelmGroup, Version: "v1", Resource: "helm"}

var secretsGVR = GVR{Version: "v1", Resource: "secrets"}

const (
	helmSecretPrefix = "sh.helm.release.v1."
	helmSecretType   = "helm.sh/release.v1"
	helmLabelOwner   = "owner=helm"

	// maxReleaseBytes bounds a decoded release (Secrets are limited to ~1 MiB
	// compressed; this stops a gzip bomb).
	maxReleaseBytes = 64 << 20
	maxRevisions    = 1000
	fetchWorkers    = 8
)

// helmResource is the discovery entry of the virtual resource: aliases as in k9s.
func helmResource() APIResource {
	return APIResource{
		Group: HelmGroup, Version: "v1", Resource: "helm", Kind: "Helm",
		ShortNames: []string{"chart", "charts"}, Namespaced: true,
		Verbs: []string{"get", "list", "watch", "delete"},
	}
}

var reReleaseName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`)

// ValidReleaseName reports whether s is a usable Helm release name (at most 53 characters).
func ValidReleaseName(s string) bool { return len(s) <= 53 && reReleaseName.MatchString(s) }

func releaseSecretName(name string, rev int) string {
	return helmSecretPrefix + name + ".v" + strconv.Itoa(rev)
}

// HelmInfo is one revision of a release, as shown in lists.
type HelmInfo struct {
	Namespace, Name string
	Revision        int
	Status          string
	Chart           string // name-version
	AppVersion      string
	Description     string
	Updated         time.Time
}

// helmSecret is the part of a release Secret k9w reads.
type helmSecret struct {
	Metadata struct {
		Name            string            `json:"name"`
		Namespace       string            `json:"namespace"`
		ResourceVersion string            `json:"resourceVersion"`
		Labels          map[string]string `json:"labels"`
	} `json:"metadata"`
	Data map[string]string `json:"data"`
}

// releaseDoc is the JSON inside the Secret, the fields we read.
type releaseDoc struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	Version   int    `json:"version"`
	Manifest  string `json:"manifest"`
	Info      struct {
		LastDeployed string `json:"last_deployed"`
		Description  string `json:"description"`
		Status       string `json:"status"`
		Notes        string `json:"notes"`
	} `json:"info"`
	Chart  chartDoc       `json:"chart"`
	Config map[string]any `json:"config"`
}

type chartDoc struct {
	Metadata struct {
		Name       string `json:"name"`
		Version    string `json:"version"`
		AppVersion string `json:"appVersion"`
	} `json:"metadata"`
	Values       map[string]any `json:"values"`
	Dependencies []chartDoc     `json:"dependencies"`
}

// summaryDoc skips the large fields when only the list columns are needed.
type summaryDoc struct {
	Version int `json:"version"`
	Info    struct {
		LastDeployed string `json:"last_deployed"`
		Description  string `json:"description"`
		Status       string `json:"status"`
	} `json:"info"`
	Chart struct {
		Metadata struct {
			Name       string `json:"name"`
			Version    string `json:"version"`
			AppVersion string `json:"appVersion"`
		} `json:"metadata"`
	} `json:"chart"`
}

// decodeReleaseJSON turns data.release into the release JSON:
// base64, base64, gzip (when it has the gzip magic), JSON.
func decodeReleaseJSON(b64 string) ([]byte, error) {
	outer, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, errors.New("release data is not base64")
	}
	inner, err := base64.StdEncoding.DecodeString(string(outer))
	if err != nil {
		return nil, errors.New("release payload is not base64")
	}
	if len(inner) > 3 && inner[0] == 0x1f && inner[1] == 0x8b && inner[2] == 0x08 {
		zr, err := gzip.NewReader(bytes.NewReader(inner))
		if err != nil {
			return nil, errors.New("release payload is not gzip")
		}
		defer zr.Close()
		out, err := io.ReadAll(io.LimitReader(zr, maxReleaseBytes+1))
		if err != nil {
			return nil, errors.New("release payload is not valid gzip")
		}
		if len(out) > maxReleaseBytes {
			return nil, errors.New("release payload too large")
		}
		return out, nil
	}
	return inner, nil
}

// encodeReleaseJSON is the inverse: gzip, base64 (Helm's part). The caller
// base64-encodes the result once more as the Secret's data value.
func encodeReleaseJSON(j []byte) string {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write(j)
	_ = zw.Close()
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func labelVersion(l map[string]string) int {
	n, err := strconv.Atoi(l["version"])
	if err != nil || n < 1 {
		return 0
	}
	return n
}

func parseHelmTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// summarize derives the list fields of a revision from its Secret. A payload
// that cannot be decoded still yields the label fields, so the release shows up.
func summarize(ns string, s *helmSecret) HelmInfo {
	l := s.Metadata.Labels
	h := HelmInfo{Namespace: ns, Name: l["name"], Revision: labelVersion(l), Status: l["status"]}
	j, err := decodeReleaseJSON(s.Data["release"])
	if err != nil {
		h.Description = "cannot decode this revision: " + err.Error()
		return h
	}
	var d summaryDoc
	if json.Unmarshal(j, &d) != nil {
		h.Description = "cannot decode this revision"
		return h
	}
	if d.Version > 0 {
		h.Revision = d.Version
	}
	if d.Info.Status != "" {
		h.Status = d.Info.Status
	}
	h.Chart = d.Chart.Metadata.Name
	if v := d.Chart.Metadata.Version; v != "" {
		h.Chart += "-" + v
	}
	h.AppVersion = d.Chart.Metadata.AppVersion
	h.Description = d.Info.Description
	h.Updated = parseHelmTime(d.Info.LastDeployed)
	return h
}

// forbiddenHint rewrites a 403 so the user learns that releases live in Secrets.
func forbiddenHint(err error) error {
	if se, ok := AsStatus(err); ok && se.Code == http.StatusForbidden {
		return &StatusError{Code: http.StatusForbidden, Reason: "Forbidden", Message: "Helm releases are stored in Secrets, and Kubernetes refused reading them: " + se.Message}
	}
	return err
}

// revMeta is a revision known from labels alone.
type revMeta struct {
	ns, name string // release
	secret   string // Secret name
	version  int
	status   string
}

type metaList struct {
	Metadata struct {
		Continue        string `json:"continue"`
		ResourceVersion string `json:"resourceVersion"`
	} `json:"metadata"`
	Items []struct {
		Metadata struct {
			Name      string            `json:"name"`
			Namespace string            `json:"namespace"`
			Labels    map[string]string `json:"labels"`
		} `json:"metadata"`
	} `json:"items"`
}

// listRevisionMeta lists release Secrets by labels only (no payloads).
// name "" lists every release in ns ("" = all namespaces).
func (c *Client) listRevisionMeta(ctx context.Context, ns, name string) ([]revMeta, string, error) {
	sel := helmLabelOwner
	if name != "" {
		sel += ",name=" + name
	}
	var out []revMeta
	rv, cont := "", ""
	for {
		q := url.Values{"labelSelector": {sel}, "limit": {"500"}}
		if cont != "" {
			q.Set("continue", cont)
		}
		var l metaList
		if err := getJSON(ctx, c, secretsGVR.path(ns), q, acceptMetaList, &l); err != nil {
			return nil, "", forbiddenHint(err)
		}
		for _, it := range l.Items {
			m := it.Metadata
			if !strings.HasPrefix(m.Name, helmSecretPrefix) || !ValidReleaseName(m.Labels["name"]) || labelVersion(m.Labels) == 0 {
				continue
			}
			ons := m.Namespace
			if ons == "" {
				ons = ns
			}
			out = append(out, revMeta{ns: ons, name: m.Labels["name"], secret: m.Name, version: labelVersion(m.Labels), status: m.Labels["status"]})
		}
		rv, cont = l.Metadata.ResourceVersion, l.Metadata.Continue
		if cont == "" || len(out) > 100_000 {
			return out, rv, nil
		}
	}
}

func (c *Client) getHelmSecret(ctx context.Context, ns, secret string) (*helmSecret, error) {
	var s helmSecret
	if err := getJSON(ctx, c, append(secretsGVR.path(ns), secret), nil, "application/json", &s); err != nil {
		return nil, forbiddenHint(err)
	}
	return &s, nil
}

// latestRevisions picks the highest revision of each release.
func latestRevisions(ms []revMeta) []revMeta {
	best := map[string]revMeta{}
	for _, m := range ms {
		k := m.ns + "/" + m.name
		if b, ok := best[k]; !ok || m.version > b.version {
			best[k] = m
		}
	}
	out := make([]revMeta, 0, len(best))
	for _, m := range best {
		out = append(out, m)
	}
	return out
}

// HelmReleases returns the latest revision of every release in ns ("" = all)
// and the resourceVersion to watch from. Only labels are listed; the payloads
// of the winners are read one by one.
func (c *Client) HelmReleases(ctx context.Context, ns string) ([]HelmInfo, string, error) {
	metas, rv, err := c.listRevisionMeta(ctx, ns, "")
	if err != nil {
		return nil, "", err
	}
	winners := latestRevisions(metas)
	out := make([]HelmInfo, len(winners))
	ok := make([]bool, len(winners))
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		firstErr error
		sem      = make(chan struct{}, fetchWorkers)
	)
	for i, w := range winners {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			s, err := c.getHelmSecret(ctx, w.ns, w.secret)
			if err != nil {
				if se, isStatus := AsStatus(err); isStatus && se.Code == http.StatusNotFound {
					return // deleted since the listing
				}
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
				return
			}
			out[i], ok[i] = summarize(w.ns, s), true
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return nil, "", firstErr
	}
	res := out[:0]
	for i, h := range out {
		if ok[i] {
			res = append(res, h)
		}
	}
	return res, rv, nil
}

// HelmColumns are the columns of the release list (k9s :helm without VALID).
func HelmColumns() []Column {
	return []Column{
		{Name: "Name", Type: "string"},
		{Name: "Revision", Type: "integer"},
		{Name: "Status", Type: "string"},
		{Name: "Chart", Type: "string"},
		{Name: "App Version", Type: "string"},
		{Name: "Age", Type: "string"},
	}
}

func raw(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func helmRow(h HelmInfo, now time.Time) Row {
	age := "<unknown>"
	if !h.Updated.IsZero() {
		age = duration.HumanDuration(now.Sub(h.Updated))
	}
	var r Row
	r.Cells = []json.RawMessage{raw(h.Name), raw(h.Revision), raw(h.Status), raw(h.Chart), raw(h.AppVersion), raw(age)}
	r.Object.Metadata = ObjectMeta{UID: h.Namespace + "/" + h.Name, Namespace: h.Namespace, Name: h.Name}
	return r
}

// HelmTable lists the releases in ns as a Table, for the hub. Everything
// comes in one page.
func (c *Client) HelmTable(ctx context.Context, ns string) (*Table, error) {
	rels, rv, err := c.HelmReleases(ctx, ns)
	if err != nil {
		return nil, err
	}
	t := &Table{Kind: "Table", Columns: HelmColumns()}
	t.Metadata.ResourceVersion = rv
	now := time.Now()
	for _, h := range rels {
		t.Rows = append(t.Rows, helmRow(h, now))
	}
	return t, nil
}

// HelmWatcher turns a watch on release Secrets into row events of the
// release list: one event per release whose latest revision changed.
type HelmWatcher struct {
	c    *Client
	ctx  context.Context
	body io.ReadCloser
	dec  *json.Decoder
	last map[string]string // release -> encoded cells of the last row sent
}

// WatchHelm watches release Secrets in ns from resourceVersion rv.
func (c *Client) WatchHelm(ctx context.Context, ns, rv string) (*HelmWatcher, error) {
	q := url.Values{"labelSelector": {helmLabelOwner}, "watch": {"1"}, "resourceVersion": {rv}, "allowWatchBookmarks": {"true"}}
	q.Set("timeoutSeconds", strconv.Itoa(300+int(time.Now().UnixNano()%300)))
	resp, err := c.getStream(ctx, secretsGVR.path(ns), q, "application/json")
	if err != nil {
		return nil, forbiddenHint(err)
	}
	return &HelmWatcher{c: c, ctx: ctx, body: resp.Body, dec: json.NewDecoder(resp.Body), last: map[string]string{}}, nil
}

// Close stops the watch.
func (w *HelmWatcher) Close() error { return w.body.Close() }

// Next returns the next change. It returns io.EOF when the server ends the
// watch and a *StatusError for ERROR events (410 Gone makes the hub re-list).
func (w *HelmWatcher) Next() (Event, error) {
	for {
		var ev struct {
			Type   string          `json:"type"`
			Object json.RawMessage `json:"object"`
		}
		if err := w.dec.Decode(&ev); err != nil {
			if errors.Is(err, io.ErrUnexpectedEOF) {
				return Event{}, fmt.Errorf("watch stream cut: %w", err)
			}
			return Event{}, err
		}
		switch ev.Type {
		case "ERROR":
			var st struct {
				Code    int    `json:"code"`
				Reason  string `json:"reason"`
				Message string `json:"message"`
			}
			_ = json.Unmarshal(ev.Object, &st)
			if st.Code == 0 {
				st.Code = http.StatusInternalServerError
			}
			return Event{}, &StatusError{Code: st.Code, Reason: st.Reason, Message: st.Message}
		case "ADDED", "MODIFIED", "DELETED":
		default:
			continue
		}
		var s helmSecret
		if json.Unmarshal(ev.Object, &s) != nil || !strings.HasPrefix(s.Metadata.Name, helmSecretPrefix) || !ValidReleaseName(s.Metadata.Labels["name"]) {
			continue
		}
		out, ok, err := w.resync(s, ev.Type == "DELETED")
		if err != nil {
			return Event{}, err
		}
		if ok {
			return out, nil
		}
	}
}

// resync recomputes the row of the release the event is about. It asks which
// revisions exist (labels only) instead of tracking them, so a delete of the
// latest revision, a rollback or a missed event all converge.
func (w *HelmWatcher) resync(s helmSecret, deleted bool) (Event, bool, error) {
	ns, name := s.Metadata.Namespace, s.Metadata.Labels["name"]
	key := ns + "/" + name
	metas, _, err := w.c.listRevisionMeta(w.ctx, ns, name)
	if err != nil {
		return Event{}, false, err
	}
	meta := ObjectMeta{UID: key, Namespace: ns, Name: name, ResourceVersion: s.Metadata.ResourceVersion}
	if len(metas) == 0 {
		delete(w.last, key)
		r := Row{}
		r.Object.Metadata = meta
		return Event{Type: Deleted, Rows: []Row{r}}, true, nil
	}
	best := latestRevisions(metas)[0]
	sec := &s
	if deleted || best.secret != s.Metadata.Name {
		if sec, err = w.c.getHelmSecret(w.ctx, ns, best.secret); err != nil {
			if se, ok := AsStatus(err); ok && se.Code == http.StatusNotFound {
				return Event{}, false, nil // gone again; its own event follows
			}
			return Event{}, false, err
		}
	}
	row := helmRow(summarize(ns, sec), time.Now())
	row.Object.Metadata.ResourceVersion = meta.ResourceVersion
	// The age changes by itself and is not part of the comparison.
	var encb []byte
	for _, c := range row.Cells[:5] {
		encb = append(append(encb, c...), 0)
	}
	enc := string(encb)
	typ := Modified
	if prev, ok := w.last[key]; ok {
		if prev == enc {
			return Event{}, false, nil
		}
	} else {
		typ = Added
	}
	w.last[key] = enc
	return Event{Type: typ, Rows: []Row{row}}, true, nil
}

// HelmHistory returns every revision of a release, oldest first.
func (c *Client) HelmHistory(ctx context.Context, ns, name string) ([]HelmInfo, error) {
	metas, _, err := c.listRevisionMeta(ctx, ns, name)
	if err != nil {
		return nil, err
	}
	if len(metas) == 0 {
		return nil, releaseNotFound(ns, name)
	}
	slices.SortFunc(metas, func(a, b revMeta) int { return a.version - b.version })
	if len(metas) > maxRevisions {
		metas = metas[len(metas)-maxRevisions:]
	}
	out := make([]HelmInfo, len(metas))
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		firstErr error
		sem      = make(chan struct{}, fetchWorkers)
	)
	for i, m := range metas {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			s, err := c.getHelmSecret(ctx, ns, m.secret)
			if err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
				return
			}
			out[i] = summarize(ns, s)
		}()
	}
	wg.Wait()
	if firstErr != nil {
		if se, ok := AsStatus(firstErr); ok && se.Code == http.StatusNotFound {
			return nil, releaseNotFound(ns, name)
		}
		return nil, firstErr
	}
	return out, nil
}

func releaseNotFound(ns, name string) error {
	return &StatusError{Code: http.StatusNotFound, Reason: "NotFound", Message: fmt.Sprintf("release %q not found in namespace %q", name, ns)}
}

// HelmRelease is one decoded revision with its content.
type HelmRelease struct {
	HelmInfo
	Manifest string
	Notes    string
	config   map[string]any
	chart    chartDoc
}

// HelmGet reads a revision (0 = the latest) with manifest, notes and values.
func (c *Client) HelmGet(ctx context.Context, ns, name string, revision int) (*HelmRelease, error) {
	secret := ""
	if revision > 0 {
		secret = releaseSecretName(name, revision)
	} else {
		metas, _, err := c.listRevisionMeta(ctx, ns, name)
		if err != nil {
			return nil, err
		}
		if len(metas) == 0 {
			return nil, releaseNotFound(ns, name)
		}
		secret = latestRevisions(metas)[0].secret
	}
	s, err := c.getHelmSecret(ctx, ns, secret)
	if err != nil {
		if se, ok := AsStatus(err); ok && se.Code == http.StatusNotFound {
			if revision > 0 {
				return nil, &StatusError{Code: http.StatusNotFound, Reason: "NotFound", Message: fmt.Sprintf("revision %d of release %q not found in namespace %q", revision, name, ns)}
			}
			return nil, releaseNotFound(ns, name)
		}
		return nil, err
	}
	return decodeRelease(ns, s)
}

func decodeRelease(ns string, s *helmSecret) (*HelmRelease, error) {
	j, err := decodeReleaseJSON(s.Data["release"])
	if err != nil {
		return nil, &StatusError{Code: http.StatusUnprocessableEntity, Reason: "Invalid", Message: "cannot decode the release: " + err.Error()}
	}
	var d releaseDoc
	if err := json.Unmarshal(j, &d); err != nil {
		return nil, &StatusError{Code: http.StatusUnprocessableEntity, Reason: "Invalid", Message: "cannot decode the release: invalid JSON"}
	}
	h := summarize(ns, s)
	return &HelmRelease{HelmInfo: h, Manifest: d.Manifest, Notes: d.Info.Notes, config: d.Config, chart: d.Chart}, nil
}

// ValuesYAML renders the user-supplied values, or with all the chart defaults
// merged in, as `helm get values [--all]` does. The result is sensitive.
func (r *HelmRelease) ValuesYAML(all bool) (string, error) {
	v := r.config
	if all {
		v = coalesce(&r.chart, r.config)
	}
	if v == nil {
		v = map[string]any{}
	}
	y, err := yaml.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(y), nil
}

// coalesce merges chart defaults under the user values (user wins, null
// deletes), then does the same for each dependency under its chart name.
func coalesce(ch *chartDoc, user map[string]any) map[string]any {
	out := mergeValues(ch.Values, user)
	for i := range ch.Dependencies {
		d := &ch.Dependencies[i]
		name := d.Metadata.Name
		if name == "" {
			continue
		}
		sub, _ := out[name].(map[string]any)
		if _, present := out[name]; present && sub == nil {
			continue // set to a non-map by the user
		}
		out[name] = coalesce(d, sub)
	}
	return out
}

func mergeValues(defaults, user map[string]any) map[string]any {
	out := make(map[string]any, len(defaults)+len(user))
	for k, v := range defaults {
		out[k] = deepCopy(v)
	}
	for k, v := range user {
		if v == nil {
			delete(out, k)
			continue
		}
		if um, ok := v.(map[string]any); ok {
			if dm, ok := out[k].(map[string]any); ok {
				out[k] = mergeValues(dm, um)
				continue
			}
		}
		out[k] = deepCopy(v)
	}
	return out
}

func deepCopy(v any) any {
	switch x := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(x))
		for k, e := range x {
			m[k] = deepCopy(e)
		}
		return m
	case []any:
		s := make([]any, len(x))
		for i, e := range x {
			s[i] = deepCopy(e)
		}
		return s
	}
	return v
}

var (
	// reManifestSep is a YAML document boundary: "---" with or without a
	// trailing comment or tag, or the "..." end marker. A document left joined
	// to the next would be parsed as the first one only.
	reManifestSep = regexp.MustCompile(`(?m)^(?:---(?:[ \t].*)?|\.\.\.[ \t]*)$`)
	reSecretKind  = regexp.MustCompile(`(?mi)^\s*["']?kind["']?\s*:\s*["']?Secret(List)?["']?\s*$|"kind"\s*:\s*"Secret`)
)

// MaskManifest hides the values of every Secret in a release manifest, as the
// object view does: data and stringData values become ********. A Secret
// document that cannot be parsed is replaced by a note, never shown. It
// reports whether anything was hidden.
func MaskManifest(manifest string) (string, bool) {
	parts := reManifestSep.Split(manifest, -1)
	masked := false
	for i, p := range parts {
		// Every document is parsed and decided by its decoded kind: the text
		// "Secret" need not appear in it (a YAML escape spells "Secr\x65t").
		if np, hit := maskDoc(p); hit {
			parts[i], masked = np, true
		}
	}
	return strings.Join(parts, "---"), masked
}

func maskDoc(doc string) (string, bool) {
	var obj Object
	if err := yaml.Unmarshal([]byte(doc), &obj); err != nil || obj == nil {
		if reSecretKind.MatchString(doc) {
			return "\n# (a Secret document is hidden here: it could not be parsed)\n", true
		}
		return doc, false
	}
	hit := false
	kind, _ := obj["kind"].(string)
	if kind == "Secret" {
		// Whatever apiVersion says (or omits): hiding too much is safe.
		Sanitize(secretsGVR, obj)
		hit = true
	} else if items, ok := obj["items"].([]any); ok {
		// The items of a SecretList may leave out their own kind.
		list := kind == "SecretList"
		for _, it := range items {
			if m, ok := it.(map[string]any); ok {
				if k, _ := m["kind"].(string); list || k == "Secret" {
					Sanitize(secretsGVR, m)
					hit = true
				}
			}
		}
	}
	if !hit {
		return doc, false
	}
	y, err := ToYAML(obj)
	if err != nil {
		return "\n# (a Secret document is hidden here)\n", true
	}
	return "\n" + leadingComments(doc) + y, true
}

// leadingComments keeps the "# Source:" lines Helm puts above a document.
func leadingComments(doc string) string {
	var b strings.Builder
	for _, l := range strings.Split(doc, "\n") {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "#") {
			b.WriteString(t + "\n")
		} else if t != "" {
			break
		}
	}
	return b.String()
}

var reSensitiveKey = regexp.MustCompile(`(?i)pass|secret|token|credential|api[-_]?key|private[-_]?key|access[-_]?key|auth|key$`)

// MaskedNotes returns the release notes with the values of the release's
// sensitive-looking settings (a password, token or key, from the user values
// and the chart defaults) replaced by the mask. Chart notes often print such
// a value; the notes view is not behind the reveal gates, so it must not.
func (r *HelmRelease) MaskedNotes() string {
	notes := r.Notes
	if notes == "" {
		return notes
	}
	var vals []string
	collectSensitive(coalesce(&r.chart, r.config), false, &vals)
	// Longest first, so a value that holds another is replaced whole.
	slices.SortFunc(vals, func(a, b string) int { return len(b) - len(a) })
	for _, v := range vals {
		notes = strings.ReplaceAll(notes, v, MaskedValue)
	}
	return notes
}

// collectSensitive gathers the scalar values under sensitive-looking keys.
func collectSensitive(v any, sensitive bool, out *[]string) {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			collectSensitive(e, sensitive || reSensitiveKey.MatchString(k), out)
		}
	case []any:
		for _, e := range x {
			collectSensitive(e, sensitive, out)
		}
	case string:
		if sensitive && len(x) >= 4 {
			*out = append(*out, x)
		}
	case json.Number:
		if sensitive && len(x) >= 4 {
			*out = append(*out, x.String())
		}
	case float64:
		if sensitive {
			if t := strconv.FormatFloat(x, 'f', -1, 64); len(t) >= 4 {
				*out = append(*out, t)
			}
		}
	}
}
