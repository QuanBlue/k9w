package store

import (
	"context"
	"maps"
	"slices"

	"github.com/QuanBlue/k9w/internal/roles"
)

// GroupMigration is what MigrateGroupNames did: the accounts that were in
// k9w:admin (now k9w:super-admin) and those that lost k9w:app-admin.
type GroupMigration struct {
	SuperAdmins []string
	AppAdmins   []string
}

// MigrateGroupNames rewrites, in one compare-and-swap, every record that still
// has a group name of an older release (roles.MigrateGroups): k9w:admin becomes
// k9w:super-admin and k9w:app-admin is dropped. Reads migrate the names anyway;
// this stores them, so that the record, its MAC and a backup made from it carry
// the new names. A record that does not verify is left as it is. Call it once at
// start.
func (s *UserStore) MigrateGroupNames(ctx context.Context) (GroupMigration, error) {
	var out GroupMigration
	snap, err := s.b.Load(ctx)
	if err != nil {
		return out, err
	}
	if !slices.ContainsFunc(slices.Collect(maps.Keys(snap.Data)), func(name string) bool {
		u, bad, err := s.decodeRaw(name, snap.Data[name])
		_, changed := roles.MigrateGroups(u.Groups)
		return err == nil && !bad && changed
	}) {
		return out, nil // nothing to write
	}
	var vers map[string]uint64
	err = s.mutate(ctx, func(data map[string][]byte) error {
		out, vers = GroupMigration{}, map[string]uint64{}
		for name, raw := range data {
			u, bad, err := s.decodeRaw(name, raw)
			if err != nil {
				return err
			}
			groups, changed := roles.MigrateGroups(u.Groups)
			if bad || !changed {
				continue
			}
			if slices.Contains(u.Groups, roles.LegacyAdmin) {
				out.SuperAdmins = append(out.SuperAdmins, name)
			}
			if slices.Contains(u.Groups, roles.LegacyAppAdmin) {
				out.AppAdmins = append(out.AppAdmins, name)
			}
			u.Groups = groups
			if s.in != nil {
				u.Ver++
			}
			enc, err := s.encodeUser(u)
			if err != nil {
				return err
			}
			data[name] = enc
			vers[name] = u.Ver
		}
		return nil
	})
	if err != nil {
		return GroupMigration{}, err
	}
	if s.in != nil {
		for name, v := range vers {
			s.in.advance(name, v)
		}
	}
	slices.Sort(out.SuperAdmins)
	slices.Sort(out.AppAdmins)
	return out, nil
}
