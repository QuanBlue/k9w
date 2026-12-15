package alerts

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/kube"
)

// ClusterHealth is the latest monitor snapshot of one cluster known to k9w,
// supplied by internal/app for the cluster-unreachable alert rule.
type ClusterHealth struct {
	ID               string
	DisplayName      string
	Primary          bool
	Status           string
	LastError        string
	LastErrorAt      time.Time
	CheckedAt        time.Time
	UnreachableSince time.Time
}

// BackupStatus is the state of k9w's scheduled backups to object storage,
// supplied by internal/app for the backup-failed alert rule.
type BackupStatus struct {
	Configured bool
	Scheduled  bool
	LastFailed bool
	LastError  string
	LastAt     time.Time
	LastOKAt   time.Time
}

const (
	backupAlertName        = "object-storage"
	backupsNotConfigured   = "backups are not configured"
	defaultUnreachableText = "cluster did not answer"
)

func isPrimaryCluster(cluster string) bool {
	return cluster == "" || cluster == clusters.DefaultID
}

var (
	internalIdentityRE = regexp.MustCompile(`(?i)\b(?:system:serviceaccount|k9w:install):[^\s"',;)]+`)
	urlUserInfoRE      = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)([^/\s@]+)@`)
	authSchemeRE       = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{6,}`)
	credParamRE        = regexp.MustCompile(`(?i)\b(authorization|x-amz-security-token|x-amz-signature|x-amz-credential|aws_secret_access_key|aws_access_key_id|secret_?access_?key|access_?key_?id|secret_?key|password|passwd|token)\s*[:=]\s*(?:"[^"]*"|'[^']*'|[^\s,&;]+)`)
	awsKeyIDRE         = regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)
)

// scrubAlertError removes internal identity names and credential-like values
// from an error string before putting it in an alert detail, then clips it.
func scrubAlertError(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return ""
	}
	s = kube.ScrubForbidden(s)
	s = internalIdentityRE.ReplaceAllString(s, "[redacted]")
	s = urlUserInfoRE.ReplaceAllString(s, "${1}[redacted]@")
	s = credParamRE.ReplaceAllString(s, "${1}=[redacted]")
	s = authSchemeRE.ReplaceAllString(s, "${1} [redacted]")
	s = awsKeyIDRE.ReplaceAllString(s, "[redacted]")
	return clipRunes(strings.TrimSpace(s), 200)
}

func (c checker) collectSelf(ctx context.Context, s Settings, record func(Finding), addTimed func(Finding, time.Time), failed map[string]string) {
	if !isPrimaryCluster(c.cluster) {
		return
	}
	if s.Rules[KindClusterUnreachable].Enabled && c.clusterHealth != nil {
		for _, ch := range c.clusterHealth() {
			if ch.ID == "" || ch.Status != clusters.StatusUnreachable {
				continue
			}
			// If the cluster answered after its last error, it recovered.
			if !ch.CheckedAt.IsZero() && !ch.LastErrorAt.IsZero() && ch.CheckedAt.After(ch.LastErrorAt) {
				continue
			}
			detail := scrubAlertError(ch.LastError)
			if detail == "" {
				detail = defaultUnreachableText
			}
			addTimed(Finding{
				Kind:   KindClusterUnreachable,
				Name:   ch.ID,
				Detail: detail,
			}, ch.UnreachableSince)
		}
	}
	if s.Rules[KindBackupFailed].Enabled {
		c.collectBackup(ctx, s.Rules[KindBackupFailed].Threshold, record, failed)
	}
}

func (c checker) collectBackup(ctx context.Context, thresholdHours int, record func(Finding), failed map[string]string) {
	if c.backupStatus == nil {
		failed[KindBackupFailed] = backupsNotConfigured
		return
	}
	bs, err := c.backupStatus(ctx)
	if err != nil {
		failed[KindBackupFailed] = readError(err)
		return
	}
	if !bs.Configured {
		failed[KindBackupFailed] = backupsNotConfigured
		return
	}
	if bs.LastFailed {
		detail := scrubAlertError(bs.LastError)
		switch {
		case detail == "":
			detail = "the last backup failed"
		case !bs.LastAt.IsZero():
			detail = fmt.Sprintf("last backup failed at %s: %s", bs.LastAt.UTC().Format("2006-01-02 15:04 MST"), detail)
		}
		record(Finding{Kind: KindBackupFailed, Name: backupAlertName, Detail: detail})
		return
	}
	if !bs.Scheduled || thresholdHours <= 0 {
		return
	}
	maxAge := time.Duration(thresholdHours) * time.Hour
	if bs.LastOKAt.IsZero() {
		record(Finding{
			Kind:     KindBackupFailed,
			Name:     backupAlertName,
			Detail:   fmt.Sprintf("no successful backup in the last %d hours", thresholdHours),
			Wait:     maxAge,
			Instance: "no-ok",
		})
		return
	}
	if c.now.Sub(bs.LastOKAt) >= maxAge {
		record(Finding{
			Kind:   KindBackupFailed,
			Name:   backupAlertName,
			Detail: fmt.Sprintf("last successful backup was at %s (older than %d hours)", bs.LastOKAt.UTC().Format("2006-01-02 15:04 MST"), thresholdHours),
		})
	}
}
