package history

// What of an object is stored and compared, and the one-line summary of a
// change.

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

// droppedAnnotations say nothing about what somebody wanted.
var droppedAnnotations = []string{
	"kubectl.kubernetes.io/last-applied-configuration",
	"deployment.kubernetes.io/revision",
	"deprecated.daemonset.template.generation",
	// Rewritten every few seconds by leader election.
	"control-plane.alpha.kubernetes.io/leader",
}

// Bookkeeping reports whether the history leaves the annotation out.
func Bookkeeping(annotation string) bool {
	return slices.Contains(droppedAnnotations, annotation)
}

// droppedMeta are the metadata fields the API server owns.
var droppedMeta = []string{"managedFields", "resourceVersion", "generation", "uid", "creationTimestamp", "selfLink", "deletionTimestamp", "deletionGracePeriodSeconds"}

// Normalize returns the part of obj that is stored and compared; obj is not
// changed. Status and the API server's bookkeeping are left out. The values of
// a Secret are replaced by a hash keyed with hashKey, and so are its
// annotation values, which tools use to keep copies of the data.
func Normalize(k Kind, obj kube.Object, hashKey []byte) kube.Object {
	out := kube.Object{}
	for f, v := range obj {
		switch f {
		case "status", "metadata", "apiVersion", "kind":
		default:
			// Of a Secret only these are copied; the data is hashed below.
			if !k.IsSecret() || f == "type" || f == "immutable" {
				out[f] = clone(v)
			}
		}
	}
	// List items carry no apiVersion and kind.
	av := k.GVR.Version
	if k.GVR.Group != "" {
		av = k.GVR.Group + "/" + av
	}
	out["apiVersion"], out["kind"] = av, k.Name
	meta, _ := clone(obj["metadata"]).(map[string]any)
	if meta == nil {
		meta = map[string]any{}
	}
	for _, f := range droppedMeta {
		delete(meta, f)
	}
	if ann, ok := meta["annotations"].(map[string]any); ok {
		for _, a := range droppedAnnotations {
			delete(ann, a)
		}
		if k.IsSecret() {
			for a, v := range ann {
				ann[a] = hashValue(hashKey, v)
			}
		}
		if len(ann) == 0 {
			delete(meta, "annotations")
		}
	} else if k.IsSecret() {
		delete(meta, "annotations")
	}
	out["metadata"] = meta
	if k.IsSecret() {
		data := map[string]any{}
		for _, f := range []string{"data", "stringData"} {
			m, _ := obj[f].(map[string]any)
			for key, v := range m {
				data[key] = hashValue(hashKey, v)
			}
		}
		if len(data) > 0 {
			out["data"] = data
		}
	}
	return out
}

// hashValue stands for a secret value: it says whether the value changed and,
// being keyed, cannot be used to guess it.
func hashValue(key []byte, v any) string {
	s, ok := v.(string)
	if !ok {
		b, _ := json.Marshal(v)
		s = string(b)
	}
	m := hmac.New(sha256.New, key)
	m.Write([]byte(s))
	return "hmac:" + hex.EncodeToString(m.Sum(nil)[:8])
}

// clone copies the maps and slices of decoded JSON.
func clone(v any) any {
	switch x := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(x))
		for k, e := range x {
			m[k] = clone(e)
		}
		return m
	case []any:
		s := make([]any, len(x))
		for i, e := range x {
			s[i] = clone(e)
		}
		return s
	}
	return v
}

// Canonical is the JSON of a normalized object (keys sorted) and its hash.
func Canonical(o kube.Object) (body, hash string, err error) {
	b, err := json.Marshal(o)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256(b)
	return string(b), hex.EncodeToString(sum[:16]), nil
}

// Manager is the field manager that last changed obj (not its status), a hint
// at who made a change outside k9w; "" when the object does not say.
func Manager(obj kube.Object) string {
	meta, _ := obj["metadata"].(map[string]any)
	fields, _ := meta["managedFields"].([]any)
	var name string
	var at time.Time
	for _, f := range fields {
		e, _ := f.(map[string]any)
		if sub, _ := e["subresource"].(string); sub == "status" {
			continue
		}
		m, _ := e["manager"].(string)
		s, _ := e["time"].(string)
		t, _ := time.Parse(time.RFC3339, s)
		if m != "" && (name == "" || t.After(at)) {
			name, at = m, t
		}
	}
	if len(name) > 64 {
		name = strings.ToValidUTF8(name[:64], "")
	}
	return name
}

const (
	maxChanges   = 6
	maxValueText = 40
)

type differ struct {
	secret bool
	out    []string
	more   int
}

func (d *differ) add(s string) {
	if len(d.out) < maxChanges {
		d.out = append(d.out, s)
	} else {
		d.more++
	}
}

// Changes says what differs between two normalized objects, as lines such as
// "spec.replicas 3→5". secret leaves the values out: they are hashes.
func Changes(prev, cur kube.Object, secret bool) []string {
	d := &differ{secret: secret}
	d.walk("", map[string]any(prev), map[string]any(cur))
	if d.more > 0 {
		d.out = append(d.out, fmt.Sprintf("and %d more", d.more))
	}
	return d.out
}

func join(path, key string) string {
	switch {
	case strings.ContainsAny(key, "./"):
		return path + "[" + key + "]"
	case path == "":
		return key
	}
	return path + "." + key
}

// walk compares two values that are both present.
func (d *differ) walk(path string, a, b any) {
	if reflect.DeepEqual(a, b) {
		return
	}
	if am, ok := a.(map[string]any); ok {
		if bm, ok := b.(map[string]any); ok {
			keys := slices.Collect(maps.Keys(am))
			for k := range bm {
				if _, ok := am[k]; !ok {
					keys = append(keys, k)
				}
			}
			slices.Sort(keys)
			for _, k := range keys {
				av, hasA := am[k]
				bv, hasB := bm[k]
				switch p := join(path, k); {
				case !hasA:
					d.add(p + " added")
				case !hasB:
					d.add(p + " removed")
				default:
					d.walk(p, av, bv)
				}
			}
			return
		}
	}
	if al, ok := a.([]any); ok {
		if bl, ok := b.([]any); ok && d.walkList(path, al, bl) {
			return
		}
	}
	switch {
	case d.secret && (strings.HasPrefix(path, "data") || strings.HasPrefix(path, "metadata.annotations")):
		d.add(path + " changed")
	case short(a) && short(b):
		d.add(fmt.Sprintf("%s %s→%s", path, text(a), text(b)))
	default:
		d.add(path + " changed")
	}
}

// walkList compares lists by the name of their entries (containers, env,
// ports), else entry by entry; false when neither fits.
func (d *differ) walkList(path string, a, b []any) bool {
	an, aNamed := byName(a)
	bn, bNamed := byName(b)
	if aNamed && bNamed && len(a)+len(b) > 0 {
		before := len(d.out) + d.more
		for _, e := range a {
			n := e.(map[string]any)["name"].(string)
			if o, ok := bn[n]; ok {
				d.walk(path+"["+n+"]", e, o)
			} else {
				d.add(path + "[" + n + "] removed")
			}
		}
		for _, e := range b {
			if n := e.(map[string]any)["name"].(string); an[n] == nil {
				d.add(path + "[" + n + "] added")
			}
		}
		if len(d.out)+d.more == before {
			d.add(path + " reordered")
		}
		return true
	}
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		d.walk(fmt.Sprintf("%s[%d]", path, i), a[i], b[i])
	}
	return true
}

// byName indexes a list of objects that all have a different name.
func byName(l []any) (map[string]any, bool) {
	m := make(map[string]any, len(l))
	for _, e := range l {
		o, _ := e.(map[string]any)
		n, _ := o["name"].(string)
		if n == "" || m[n] != nil {
			return nil, false
		}
		m[n] = o
	}
	return m, true
}

func short(v any) bool {
	switch x := v.(type) {
	case string:
		return len(x) <= maxValueText && !strings.ContainsAny(x, "\n\r")
	case json.Number, bool, float64, nil:
		return true
	}
	return false
}

func text(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		if x == "" {
			return `""`
		}
		return x
	}
	return fmt.Sprint(v)
}
