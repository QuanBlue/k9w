package clusters

// The look of a cluster: a short label and a colour an administrator gives it, shown in the
// header so that "prod" does not look like the lab cluster. Each is its own entry of the
// clusters store (look.<id>, the primary one look.default), sealed under the cluster id, so
// that the cluster records keep their format: an older k9w ignores these entries.

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/QuanBlue/k9w/internal/store"
)

const lookPrefix = "look."

// LookColors are the colours a cluster may have, "" for none. They are names of the
// theme, never CSS.
var LookColors = []string{"", "red", "orange", "yellow", "lime", "green", "teal", "cyan", "blue", "indigo", "purple", "magenta", "pink", "brown", "gray"}

// reLabel keeps a label to plain ASCII: it cannot read as something else.
var reLabel = regexp.MustCompile(`^[A-Za-z0-9._ -]{0,16}$`)

// Look is the label and colour of a cluster.
type Look struct {
	Label string `json:"label,omitempty"`
	Color string `json:"color,omitempty"`
}

// cleanLook validates l and trims its label.
func cleanLook(l Look) (Look, error) {
	l.Label = strings.TrimSpace(l.Label)
	if !reLabel.MatchString(l.Label) {
		return Look{}, invalid("label", "at most 16 of the characters A-Z, a-z, 0-9, space, '.', '_' and '-'")
	}
	if !slices.Contains(LookColors, l.Color) {
		return Look{}, invalid("color", "one of %s, or empty", strings.Join(LookColors[1:], ", "))
	}
	return l, nil
}

// apply is l with the fields the spec carries.
func (l Look) apply(spec Spec) Look {
	if spec.Label != nil {
		l.Label = *spec.Label
	}
	if spec.Color != nil {
		l.Color = *spec.Color
	}
	return l
}

func lookAAD(id string) []byte { return []byte("k9w/cluster-look/v1\x00" + id) }

// saveLook writes the look of cluster id; an empty one removes the entry.
func (s *Store) saveLook(ctx context.Context, id string, l Look) error {
	var sealed []byte
	if l != (Look{}) {
		plain, _ := json.Marshal(l)
		var err error
		if sealed, err = store.Seal(s.key, lookAAD(id), plain); err != nil {
			return err
		}
	}
	return s.mutate(ctx, func(data map[string][]byte) error {
		if sealed == nil {
			delete(data, lookPrefix+id)
		} else {
			data[lookPrefix+id] = sealed
		}
		return nil
	})
}

// parseLooks reads the looks of one snapshot. One that does not open (edited, or moved to
// another id) is left out with a warning: it is only decoration.
func (s *Store) parseLooks(snap store.Snapshot) map[string]Look {
	out := map[string]Look{}
	for name, raw := range snap.Data {
		id, ok := strings.CutPrefix(name, lookPrefix)
		if !ok {
			continue
		}
		var l Look
		plain, err := store.Open(s.key, lookAAD(id), raw)
		if err == nil {
			err = json.Unmarshal(plain, &l)
		}
		if err == nil {
			l, err = cleanLook(l)
		}
		if err != nil {
			s.log.Warn("clusters store: skipping an unusable entry", "entry", name)
			continue
		}
		out[id] = l
	}
	return out
}

func (e *entry) lookNow() Look {
	if l := e.look.Load(); l != nil {
		return *l
	}
	return Look{}
}

// setLooks gives every entry the look the snapshot holds. Call it with wmu held.
func (r *Registry) setLooks(snap store.Snapshot) {
	looks := r.store.parseLooks(snap)
	for _, e := range append([]*entry{r.primary}, r.sorted()...) {
		if e.managed {
			continue
		}
		l := looks[e.id]
		e.look.Store(&l)
	}
}

// setLookLocked stores the look of e and serves it. Call it with wmu held.
func (r *Registry) setLookLocked(ctx context.Context, e *entry, l Look) error {
	if r.store == nil {
		return ErrNoStore
	}
	if err := r.store.saveLook(ctx, e.id, l); err != nil {
		return err
	}
	e.look.Store(&l)
	return nil
}

// SetLook changes the label and colour of a cluster (the primary one included); a field
// the spec leaves out is kept. Nothing is connected to.
func (r *Registry) SetLook(ctx context.Context, id string, spec Spec) (AdminInfo, error) {
	e, _, err := r.changeLook(ctx, id, spec)
	if err != nil {
		return AdminInfo{}, err
	}
	return r.adminInfo(e), nil
}

// StoreLook is SetLook for the command line, which has no connection to the primary
// cluster and so cannot describe it: it returns the look alone.
func (r *Registry) StoreLook(ctx context.Context, id string, spec Spec) (Look, error) {
	_, l, err := r.changeLook(ctx, id, spec)
	return l, err
}

// LookOf returns the label and colour of a cluster, ErrUnknown if there is none.
func (r *Registry) LookOf(id string) (Look, error) {
	e := r.lookup(id)
	if e == nil {
		return Look{}, ErrUnknown
	}
	return e.lookNow(), nil
}

func (r *Registry) changeLook(ctx context.Context, id string, spec Spec) (*entry, Look, error) {
	if e := r.lookup(id); e != nil && e.managed {
		return nil, Look{}, ErrManaged
	}
	if r.store == nil {
		return nil, Look{}, ErrNoStore
	}
	r.wmu.Lock()
	defer r.wmu.Unlock()
	if err := r.freshLocked(ctx); err != nil {
		return nil, Look{}, err
	}
	e := r.lookup(id)
	if e == nil {
		return nil, Look{}, ErrUnknown
	}
	if e.managed {
		return nil, Look{}, ErrManaged
	}
	l, err := cleanLook(e.lookNow().apply(spec))
	if err != nil {
		return nil, Look{}, err
	}
	if err := r.setLookLocked(ctx, e, l); err != nil {
		return nil, Look{}, err
	}
	return e, l, nil
}
