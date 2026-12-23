package backup

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/store"
	"sigs.k8s.io/yaml"
)

// Summary describes one side of a restore: the backup or the installation.
type Summary struct {
	Mode        string    `json:"mode"`
	Namespace   string    `json:"namespace,omitempty"`
	Dir         string    `json:"dir,omitempty"`
	ExternalURL string    `json:"externalURL,omitempty"`
	Version     string    `json:"version,omitempty"`
	Created     time.Time `json:"created,omitzero"`
	// Installation is the installation ID ("" when unknown).
	Installation string `json:"installation,omitempty"`
	Counts
	AIProviders []string `json:"aiProviders"`
	Settings    bool     `json:"settings"`
}

// PartPlan is what a restore does with one part.
type PartPlan struct {
	Name string `json:"name"`
	// Action is "replace", "clear" (the backup has no such part: the
	// installation's is emptied) or "skip" (the installation keeps no such
	// part).
	Action string `json:"action"`
	Note   string `json:"note,omitempty"`
}

// Preview is step 2 of a restore: what would change. Nothing is written.
type Preview struct {
	Backup  Summary    `json:"backup"`
	Current Summary    `json:"current"`
	Parts   []PartPlan `json:"parts"`
	// Warnings are shown before the confirmation.
	Warnings []string `json:"warnings"`
	// ValuesDiff lists the reference values that differ ("key: current ->
	// backup"). They are never applied.
	ValuesDiff []string `json:"valuesDiff"`
	// Reach is the connection test of the backup's remote clusters, at most
	// MaxReachChecks of them; ReachNotChecked counts the others (more records
	// than that, or the deadline ran out).
	Reach           []Reach `json:"reach,omitempty"`
	ReachNotChecked int     `json:"reachNotChecked,omitempty"`
	// SameInstallation: the backup was made by this installation: same
	// installation ID, and its origin MAC verifies with this installation's
	// integrity key (the ID alone is public). A backup of another one
	// installs keys and credentials someone else chose: see the warning.
	SameInstallation bool `json:"sameInstallation"`
	// OriginUnproven: the backup names this installation but does not prove
	// it (no origin MAC: an older k9w; or one this installation's keys do not
	// verify). It is treated like a backup of another installation.
	OriginUnproven bool `json:"originUnproven,omitempty"`
	// NoConversations: the backup was made without the stored assistant
	// conversations (the admin did not include them). A restore still
	// replaces everything: the conversations stored here are deleted.
	NoConversations bool `json:"noConversations,omitempty"`
	// Safety: the file is a safety backup; Problems are what its checks
	// found (OpenSafety).
	Safety   bool     `json:"safety,omitempty"`
	Problems []string `json:"problems,omitempty"`
	// Confirm is what the operator types to go ahead.
	Confirm string `json:"confirm"`
}

// NoConversationsWarning is the preview's line for a backup made without the
// stored assistant conversations.
const NoConversationsWarning = "Stored AI conversations: not in this backup; the current ones will be deleted."

// PreviewOptions are the choices of a preview.
type PreviewOptions struct {
	// CheckClusters tests the connection to the remote clusters of the backup.
	CheckClusters bool
	UserAgent     string
	// NetPolicy is applied to those connections (nil: the strictest).
	NetPolicy *clusters.NetPolicy
	// Version is the release of this binary.
	Version string
	// reachMax and reachDeadline replace MaxReachChecks and ReachDeadline (tests).
	reachMax      int
	reachDeadline time.Duration
}

// MakePreview compares a verified bundle with env.
func MakePreview(ctx context.Context, b *Bundle, env *Env, opts PreviewOptions) (*Preview, error) {
	cur := map[string]map[string][]byte{}
	for _, p := range parts() {
		be := env.Backends[p.name]
		if be == nil {
			continue
		}
		s, err := be.Load(ctx)
		if err != nil {
			if !p.required {
				continue
			}
			return nil, fmt.Errorf("reading the current %s: %w", p.name, err)
		}
		cur[p.name] = s.Data
	}
	m := b.Manifest
	pv := &Preview{
		Backup:  summarize(b.Parts),
		Current: summarize(cur),
		Confirm: env.ConfirmWord(),
	}
	pv.Backup.Mode, pv.Backup.Namespace, pv.Backup.ExternalURL, pv.Backup.Version, pv.Backup.Created = m.Mode, m.Namespace, m.ExternalURL, m.K9WVersion, m.Created
	pv.Backup.Counts = m.Counts
	pv.Current.Mode, pv.Current.Namespace, pv.Current.ExternalURL, pv.Current.Version = env.Mode, env.Namespace, env.ExternalURL, opts.Version
	pv.Backup.Installation = m.Installation
	pv.Current.Installation = store.InstallationID(cur[PartKeys])
	named := m.Installation != "" && m.Installation == pv.Current.Installation
	pv.SameInstallation = named && provenOrigin(&m, cur[PartKeys])
	pv.OriginUnproven = named && !pv.SameInstallation
	pv.Safety, pv.Problems = m.Safety, b.Problems
	pv.NoConversations = !m.Conversations
	if env.Mode == ModeLocal {
		pv.Current.Dir = env.Dir
	}

	for _, p := range parts() {
		_, inBackup := b.Parts[p.name]
		_, kept := env.Backends[p.name]
		switch {
		case !kept && inBackup:
			pv.Parts = append(pv.Parts, PartPlan{p.name, "skip", "this installation keeps no " + p.name})
		case !kept:
		case inBackup:
			pv.Parts = append(pv.Parts, PartPlan{Name: p.name, Action: "replace"})
		case isEvents(p.name) && keepsEvents(b, cur[PartKeys]):
			pv.Parts = append(pv.Parts, PartPlan{p.name, "skip", keptEventsNote})
		case p.cluster:
			pv.Parts = append(pv.Parts, PartPlan{p.name, "skip", "the backup has none: what is set here stays"})
		default:
			pv.Parts = append(pv.Parts, PartPlan{p.name, "clear", "the backup has none"})
		}
	}

	w := &pv.Warnings
	if len(b.Problems) > 0 {
		*w = append(*w, "This safety backup does not pass the checks ("+strings.Join(b.Problems, "; ")+"): it is restored as it was; user records that do not verify stay refused.")
	}
	if !pv.SameInstallation {
		from := "another installation"
		switch {
		case pv.OriginUnproven:
			from = "an installation k9w cannot prove is this one: it names this installation, but the installation ID is public and the file carries no proof made with this installation's keys (an older k9w did not sign its backups)"
		case m.Installation == "":
			from = "an installation that did not record its ID (an older k9w), maybe another one"
		}
		*w = append(*w, "This backup comes from "+from+". A restore installs every key in the file (sessions, integrity, TOTP, assistant and conversation keys) and its cluster credentials: whoever made the file, or can change it and knows its passphrase, could then sign in here as anyone. Restore only a file you trust.")
	}
	if m.ExternalURL != "" && env.ExternalURL != "" && !sameOrigin(m.ExternalURL, env.ExternalURL) {
		*w = append(*w, fmt.Sprintf("The external URL differs (backup %s, here %s): passkeys are bound to the old address and will not work here; those users sign in with their password and TOTP or a recovery code, then register a new passkey.", m.ExternalURL, env.ExternalURL))
	}
	if m.Mode != env.Mode {
		*w = append(*w, fmt.Sprintf("The backup comes from %s mode and is restored in %s mode.", m.Mode, env.Mode))
	}
	if _, ok := b.Parts[PartSettings]; ok && env.Backends[PartSettings] == nil {
		*w = append(*w, "The backup holds settings saved in a local-mode admin console (settings.json); a cluster does not use them: the Helm values decide. They are not restored.")
	}
	if _, ok := b.Parts[PartSettings]; !ok && env.Backends[PartSettings] != nil && pv.Current.Settings {
		*w = append(*w, "The backup has no settings.json: the local settings saved in the admin console are removed, so the flags and environment apply.")
	}
	if !m.Conversations {
		*w = append(*w, NoConversationsWarning)
	}
	if b.Manifest.Counts.Admins == 0 {
		*w = append(*w, "The backup has no enabled account in "+auth.AdminGroup+": nobody can use the admin console afterwards (create one with 'k9w user add').")
	}
	if _, pending := store.IntegrityKeyOf(b.Parts[PartKeys]); pending {
		*w = append(*w, "The backup's records are not all signed yet (made before the integrity migration finished); the next start signs them.")
	}
	if opts.Version != "" && m.K9WVersion != "" && m.K9WVersion != opts.Version {
		*w = append(*w, fmt.Sprintf("The backup was written by k9w %s and is restored by %s; older records are migrated at the next start, as in an upgrade.", m.K9WVersion, opts.Version))
	}
	*w = append(*w, "Statistics go back to what the backup holds. AI tokens already used today are kept: a restore gives no budget back.")
	*w = append(*w, "Every session ends: everyone signs in again. Port forwards, sign-in lockouts and passkey requests in progress are dropped.")

	pv.ValuesDiff = valuesDiff(env.Values, b.Values)

	if opts.CheckClusters && m.Counts.Clusters > 0 {
		pv.Reach, pv.ReachNotChecked = checkReach(ctx, b.Parts[PartClusters], store.KeyOf(b.Parts[PartKeys], store.DataKeyTOTP), opts.UserAgent, opts.NetPolicy, opts)
		for _, r := range pv.Reach {
			if !r.OK {
				*w = append(*w, fmt.Sprintf("Remote cluster %s (%s) does not answer from here: %s.", r.ID, r.Name, r.Error))
			}
		}
		if pv.ReachNotChecked > 0 {
			*w = append(*w, reachNote(pv.ReachNotChecked))
		}
	}
	return pv, nil
}

// summarize counts what a set of parts holds without checking it (the
// current installation may use other keys than the backup).
func summarize(p map[string]map[string][]byte) Summary {
	var s Summary
	for _, raw := range p[PartUsers] {
		var u struct {
			Groups   []string `json:"groups"`
			Disabled bool     `json:"disabled"`
		}
		if json.Unmarshal(raw, &u) != nil {
			continue
		}
		s.Users++
		if !u.Disabled && slices.Contains(u.Groups, auth.AdminGroup) {
			s.Admins++
		}
	}
	for k := range p[PartClusters] {
		if strings.HasPrefix(k, "cluster.") {
			s.Clusters++
		}
	}
	for name, d := range p {
		if isConv(name) {
			s.Conversations += ai.CountConversations(d)
		}
	}
	if raw, ok := p[PartAI]["config"]; ok {
		if ov, err := ai.DecodeOverride(raw); err == nil && ov.Providers != nil {
			for _, pr := range *ov.Providers {
				s.AIProviders = append(s.AIProviders, pr.ID+" ("+pr.Type+")")
			}
		}
	}
	if s.AIProviders == nil {
		s.AIProviders = []string{}
	}
	for k := range p[PartAI] {
		if strings.HasPrefix(k, "key.") || strings.HasPrefix(k, "ukey.") {
			s.AIKeys++
		}
	}
	s.Settings = len(p[PartSettings]) > 0
	return s
}

func sameOrigin(a, b string) bool {
	return strings.TrimRight(strings.ToLower(a), "/") == strings.TrimRight(strings.ToLower(b), "/")
}

// valuesDiff compares two reference values files key by key.
func valuesDiff(cur, bak []byte) []string {
	if bak == nil {
		return []string{}
	}
	a, b := flatValues(cur), flatValues(bak)
	out := []string{}
	keys := slices.Sorted(maps.Keys(a))
	for k := range b {
		if _, ok := a[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	for _, k := range slices.Compact(keys) {
		va, oka := a[k]
		vb, okb := b[k]
		switch {
		case oka && okb && va == vb:
		case !oka:
			out = append(out, fmt.Sprintf("%s: (not set) -> %s", k, vb))
		case !okb:
			out = append(out, fmt.Sprintf("%s: %s -> (not set)", k, va))
		default:
			out = append(out, fmt.Sprintf("%s: %s -> %s", k, va, vb))
		}
	}
	return out
}

func flatValues(b []byte) map[string]string {
	out := map[string]string{}
	if b == nil {
		return out
	}
	var v any
	if yaml.Unmarshal(b, &v) != nil {
		return out
	}
	var walk func(prefix string, v any)
	walk = func(prefix string, v any) {
		if m, ok := v.(map[string]any); ok && len(m) > 0 {
			for k, x := range m {
				p := k
				if prefix != "" {
					p = prefix + "." + k
				}
				walk(p, x)
			}
			return
		}
		j, _ := json.Marshal(v)
		out[prefix] = string(j)
	}
	walk("", v)
	return out
}
