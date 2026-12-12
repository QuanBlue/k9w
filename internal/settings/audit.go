package settings

import (
	"strings"

	"github.com/QuanBlue/k9w/internal/config"
)

// Change is one setting and its value before and after. None of the settings
// is a secret.
type Change struct{ Key, Old, New string }

const (
	// maxAuditDetail is the longest detail the audit log takes.
	maxAuditDetail = 160
	maxAuditValue  = 48
)

// auditValueFor formats v for key in an audit detail note. Structured debug
// image JSON lists are summarised as comma-joined image names so the log stays
// human-readable within maxAuditValue.
func auditValueFor(key, v string) string {
	if key == "debug-images" && v != "" {
		if imgs, err := config.ParseDebugImages(v); err == nil {
			return auditValue(strings.Join(config.DebugImageNames(imgs), ","))
		}
	}
	return auditValue(v)
}

// auditValue makes v fit a detail note: the log refuses a detail with any
// other character as a whole. An empty value is "-".
func auditValue(v string) string {
	if v == "" {
		return "-"
	}
	var b strings.Builder
	for i := 0; i < len(v) && b.Len() < maxAuditValue; i++ {
		switch c := v[i]; {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', strings.IndexByte("-_.:/,", c) >= 0:
			b.WriteByte(c)
		default:
			b.WriteByte('.')
		}
	}
	return b.String()
}

// AuditDetails renders changes as audit details, "key=<new> was=<old>", as
// many to a line as fit. There is at least one line when there is a change.
func AuditDetails(changes []Change) []string {
	var out []string
	cur := ""
	for _, c := range changes {
		note := c.Key + "=" + auditValueFor(c.Key, c.New) + " was=" + auditValueFor(c.Key, c.Old)
		switch {
		case cur == "":
			cur = note
		case len(cur)+1+len(note) <= maxAuditDetail:
			cur += " " + note
		default:
			out, cur = append(out, cur), note
		}
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}
