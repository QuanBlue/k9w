package config

import (
	"errors"
	"flag"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/objstore"
)

// ObjectBackup configures the scheduled backups to S3-compatible object
// storage (docs/decisions/0017-object-storage-backups.md). Off while Bucket is
// empty. The schedule and the recipients are parsed by the app
// (internal/objbackup, internal/backup), which refuses to start with bad ones.
type ObjectBackup struct {
	Endpoint  string
	Bucket    string
	Prefix    string
	Region    string
	PathStyle bool
	AllowHTTP bool
	CAFile    string
	// CredentialsDir holds access-key-id and secret-access-key (a mounted
	// Secret). Exclusive with RoleARN.
	CredentialsDir string
	// RoleARN and WebIdentityTokenFile: temporary credentials from STS for a
	// projected ServiceAccount token (IRSA). AWS_ROLE_ARN and
	// AWS_WEB_IDENTITY_TOKEN_FILE, which the EKS pod identity webhook sets,
	// are used when neither the flags nor CredentialsDir are set: an
	// explicit Secret wins over the webhook's role (IgnoredAWSRole).
	RoleARN              string
	WebIdentityTokenFile string
	STSEndpoint          string
	// STSCAFile holds PEM certificates added to the system roots for the STS
	// exchange only (an STS endpoint with a private CA). The storage's CAFile
	// does not apply to STS.
	STSCAFile string
	// APIAudiences are the audiences of the cluster's API server beyond the
	// known ones, comma-separated: a web identity token with one is never sent.
	APIAudiences string
	// IgnoredAWSRole: AWS_ROLE_ARN is set but CredentialsDir is used.
	IgnoredAWSRole bool
	// awsRoleARN and awsTokenFile are AWS_ROLE_ARN and
	// AWS_WEB_IDENTITY_TOKEN_FILE (resolveAWS).
	awsRoleARN, awsTokenFile string
	// Schedule is a five-field cron line in UTC.
	Schedule string
	// Keep is how many scheduled backups stay.
	Keep int
	// Recipients are the age public keys (age1...), comma-separated.
	Recipients string
	// IncludeConversations puts the stored assistant conversations in the
	// scheduled backups (off by default).
	IncludeConversations bool
	// Catchup is how late a missed slot may still run.
	Catchup time.Duration
	// Disabled (--backup-enabled=false) turns the scheduled backups off
	// while the rest of the configuration stays: an administrator pauses them
	// from the admin console without losing the bucket and keys.
	Disabled bool
}

// invertedBool is a bool flag that stores its negation: --backup-enabled
// (default true) sets ObjectBackup.Disabled, whose zero value keeps them on.
type invertedBool struct{ p *bool }

func (b invertedBool) String() string {
	if b.p == nil {
		return "true"
	}
	return strconv.FormatBool(!*b.p)
}

func (b invertedBool) Set(s string) error {
	v, err := strconv.ParseBool(s)
	if err != nil {
		return err
	}
	*b.p = !v
	return nil
}

func (invertedBool) IsBoolFlag() bool { return true }

// APIAudienceList is APIAudiences, split.
func (o ObjectBackup) APIAudienceList() []string { return SplitAudiences(o.APIAudiences) }

// SplitAudiences splits a comma-separated list of audiences.
func SplitAudiences(s string) []string {
	var out []string
	for _, a := range strings.Split(s, ",") {
		if a = strings.TrimSpace(a); a != "" {
			out = append(out, a)
		}
	}
	return out
}

// Enabled reports whether scheduled backups are configured and on.
func (o ObjectBackup) Enabled() bool { return o.Bucket != "" && !o.Disabled }

// WebIdentity reports whether the credentials come from STS.
func (o ObjectBackup) WebIdentity() bool { return o.RoleARN != "" }

// Defaults of ObjectBackup.
const (
	DefaultBackupPrefix   = "k9w/"
	DefaultBackupRegion   = "us-east-1"
	DefaultBackupSchedule = "0 2 * * *"
	DefaultBackupKeep     = 14
	DefaultBackupCatchup  = 6 * time.Hour
	maxBackupKeep         = 1000
)

// objectBackupFlags registers the --backup-* flags.
func objectBackupFlags(fs *flag.FlagSet, getenv func(string) string) (*ObjectBackup, error) {
	env := func(k, def string) string {
		if v := getenv(k); v != "" {
			return v
		}
		return def
	}
	o := &ObjectBackup{
		Endpoint: env("K9W_BACKUP_S3_ENDPOINT", ""), Bucket: env("K9W_BACKUP_S3_BUCKET", ""),
		Prefix: env("K9W_BACKUP_S3_PREFIX", DefaultBackupPrefix), Region: env("K9W_BACKUP_S3_REGION", DefaultBackupRegion),
		CAFile: env("K9W_BACKUP_S3_CA_FILE", ""), CredentialsDir: env("K9W_BACKUP_S3_CREDENTIALS_DIR", ""),
		RoleARN:              env("K9W_BACKUP_S3_ROLE_ARN", ""),
		WebIdentityTokenFile: env("K9W_BACKUP_S3_WEB_IDENTITY_TOKEN_FILE", ""),
		awsRoleARN:           getenv("AWS_ROLE_ARN"), awsTokenFile: getenv("AWS_WEB_IDENTITY_TOKEN_FILE"),
		STSEndpoint: env("K9W_BACKUP_S3_STS_ENDPOINT", ""), STSCAFile: env("K9W_BACKUP_S3_STS_CA_FILE", ""),
		Schedule:     env("K9W_BACKUP_SCHEDULE", DefaultBackupSchedule),
		Recipients:   env("K9W_BACKUP_RECIPIENTS", ""),
		APIAudiences: env("K9W_API_AUDIENCES", ""),
		Keep:         DefaultBackupKeep, Catchup: DefaultBackupCatchup,
	}
	var err error
	for _, b := range []struct {
		k string
		v *bool
	}{{"K9W_BACKUP_S3_PATH_STYLE", &o.PathStyle}, {"K9W_BACKUP_S3_ALLOW_HTTP", &o.AllowHTTP}, {"K9W_BACKUP_INCLUDE_CONVERSATIONS", &o.IncludeConversations}} {
		if s := getenv(b.k); s != "" {
			if *b.v, err = strconv.ParseBool(s); err != nil {
				return nil, fmt.Errorf("%s: invalid boolean %q", b.k, s)
			}
		}
	}
	if s := getenv("K9W_BACKUP_ENABLED"); s != "" {
		v, err := strconv.ParseBool(s)
		if err != nil {
			return nil, fmt.Errorf("K9W_BACKUP_ENABLED: invalid boolean %q", s)
		}
		o.Disabled = !v
	}
	if s := getenv("K9W_BACKUP_KEEP"); s != "" {
		if o.Keep, err = strconv.Atoi(s); err != nil {
			return nil, fmt.Errorf("K9W_BACKUP_KEEP: invalid number %q", s)
		}
	}
	if s := getenv("K9W_BACKUP_CATCHUP"); s != "" {
		if o.Catchup, err = time.ParseDuration(s); err != nil {
			return nil, fmt.Errorf("K9W_BACKUP_CATCHUP: invalid duration %q", s)
		}
	}
	fs.Var(invertedBool{&o.Disabled}, "backup-enabled", "scheduled backups: on while a bucket is set; false pauses them and keeps the rest of the configuration (env K9W_BACKUP_ENABLED)")
	fs.StringVar(&o.Endpoint, "backup-s3-endpoint", o.Endpoint, "scheduled backups: the URL of the S3-compatible storage, e.g. https://s3.eu-west-1.amazonaws.com or http://minio.minio:9000 (env K9W_BACKUP_S3_ENDPOINT)")
	fs.StringVar(&o.Bucket, "backup-s3-bucket", o.Bucket, "scheduled backups: the bucket; setting it turns the scheduled backups on (env K9W_BACKUP_S3_BUCKET)")
	fs.StringVar(&o.Prefix, "backup-s3-prefix", o.Prefix, "scheduled backups: the key prefix in the bucket, ending with '/'; / for none (env K9W_BACKUP_S3_PREFIX)")
	fs.StringVar(&o.Region, "backup-s3-region", o.Region, "scheduled backups: the region the requests are signed for (\"auto\" for Cloudflare R2) (env K9W_BACKUP_S3_REGION)")
	fs.BoolVar(&o.PathStyle, "backup-s3-path-style", o.PathStyle, "scheduled backups: put the bucket in the path (MinIO, Ceph) instead of the host name (env K9W_BACKUP_S3_PATH_STYLE)")
	fs.BoolVar(&o.AllowHTTP, "backup-s3-allow-http", o.AllowHTTP, "scheduled backups: accept an http endpoint (requests signed, not encrypted; the backups themselves are encrypted) (env K9W_BACKUP_S3_ALLOW_HTTP)")
	fs.StringVar(&o.CAFile, "backup-s3-ca-file", o.CAFile, "scheduled backups: PEM certificates that sign the storage's certificate, instead of the system roots (env K9W_BACKUP_S3_CA_FILE)")
	fs.StringVar(&o.CredentialsDir, "backup-s3-credentials-dir", o.CredentialsDir, "scheduled backups: directory with the files access-key-id and secret-access-key (a mounted Secret), read for every request (env K9W_BACKUP_S3_CREDENTIALS_DIR)")
	fs.StringVar(&o.RoleARN, "backup-s3-role-arn", o.RoleARN, "scheduled backups: the role to assume with a web identity token (IRSA) instead of access keys (env K9W_BACKUP_S3_ROLE_ARN, else AWS_ROLE_ARN)")
	fs.StringVar(&o.WebIdentityTokenFile, "backup-s3-web-identity-token-file", o.WebIdentityTokenFile, "scheduled backups: the projected ServiceAccount token exchanged with STS (env K9W_BACKUP_S3_WEB_IDENTITY_TOKEN_FILE, else AWS_WEB_IDENTITY_TOKEN_FILE)")
	fs.StringVar(&o.APIAudiences, "api-audiences", o.APIAudiences, "the audiences of your API server (its --api-audiences), comma-separated: a web identity token with one of them is never sent to STS; the common defaults are always refused (env K9W_API_AUDIENCES)")
	fs.StringVar(&o.STSEndpoint, "backup-s3-sts-endpoint", o.STSEndpoint, "scheduled backups: the STS URL (default https://sts.<region>.amazonaws.com, .com.cn for cn- regions) (env K9W_BACKUP_S3_STS_ENDPOINT)")
	fs.StringVar(&o.STSCAFile, "backup-s3-sts-ca-file", o.STSCAFile, "scheduled backups: PEM certificates added to the system roots for the STS exchange only; --backup-s3-ca-file does not apply to STS (env K9W_BACKUP_S3_STS_CA_FILE)")
	fs.StringVar(&o.Schedule, "backup-schedule", o.Schedule, "scheduled backups: when, as a five-field cron line in UTC (default daily at 02:00) (env K9W_BACKUP_SCHEDULE)")
	fs.IntVar(&o.Keep, "backup-keep", o.Keep, "scheduled backups: how many to keep; older ones are removed after a new one is uploaded (env K9W_BACKUP_KEEP)")
	fs.StringVar(&o.Recipients, "backup-recipients", o.Recipients, "scheduled backups: the age public keys (age1..., comma-separated) the backups are encrypted to; the private keys stay outside the cluster (env K9W_BACKUP_RECIPIENTS)")
	fs.BoolVar(&o.IncludeConversations, "backup-include-conversations", o.IncludeConversations, "scheduled backups: include the stored assistant conversations; whoever holds a backup and an age private key it is encrypted to then reads every user's conversations (env K9W_BACKUP_INCLUDE_CONVERSATIONS)")
	fs.DurationVar(&o.Catchup, "backup-catchup", o.Catchup, "scheduled backups: how late a slot missed while k9w was down may still run (env K9W_BACKUP_CATCHUP)")
	return o, nil
}

// resolveAWS applies AWS_ROLE_ARN and AWS_WEB_IDENTITY_TOKEN_FILE after the
// flags: only when no credentials are configured, so a Secret given with
// the chart (credentials.existingSecret) wins over a role the EKS webhook
// injects for the ServiceAccount.
func (o *ObjectBackup) resolveAWS() {
	if o.WebIdentityTokenFile == "" {
		o.WebIdentityTokenFile = o.awsTokenFile
	}
	if o.RoleARN != "" || o.awsRoleARN == "" {
		return
	}
	if o.CredentialsDir != "" {
		o.IgnoredAWSRole = true
		return
	}
	o.RoleARN = o.awsRoleARN
}

// validate checks the settings that do not need the backup packages, and turns
// the prefix "/" into no prefix.
func (o *ObjectBackup) validate(mode Mode) error {
	if !o.Enabled() {
		return nil
	}
	if mode == ModeDev {
		return errors.New("--backup-s3-bucket: dev mode has no state to back up")
	}
	u, err := url.Parse(o.Endpoint)
	if o.Endpoint == "" || err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return errors.New("--backup-s3-endpoint: need the URL of the storage, e.g. https://s3.eu-west-1.amazonaws.com")
	}
	if u.Scheme == "http" && !o.AllowHTTP {
		return errors.New("--backup-s3-endpoint: an http endpoint needs --backup-s3-allow-http (the requests are signed, not encrypted)")
	}
	if o.Region != "" && !objstore.ValidRegion(o.Region) {
		return errors.New("--backup-s3-region: letters, digits and '-' only (like eu-west-1, or auto)")
	}
	// "/" is how the chart says "no prefix": an empty variable is an unset one.
	if o.Prefix == "/" {
		o.Prefix = ""
	}
	if o.Prefix != "" && !strings.HasSuffix(o.Prefix, "/") {
		return errors.New("--backup-s3-prefix must end with '/' (or be empty)")
	}
	switch {
	case o.CredentialsDir != "" && o.RoleARN != "":
		return errors.New("--backup-s3-credentials-dir and --backup-s3-role-arn exclude each other")
	case o.CredentialsDir == "" && o.RoleARN == "" && mode == ModeInCluster:
		// In local mode the access key may also be stored from the admin
		// console (sealed next to the users file): the app checks that one
		// is there when it builds the scheduler.
		return errors.New("scheduled backups need credentials: --backup-s3-credentials-dir (a Secret with the access key) or --backup-s3-role-arn with a web identity token (IRSA)")
	case o.RoleARN != "" && o.WebIdentityTokenFile == "":
		return errors.New("--backup-s3-role-arn needs --backup-s3-web-identity-token-file (or AWS_WEB_IDENTITY_TOKEN_FILE)")
	}
	if o.RoleARN != "" && o.STSEndpoint != "" {
		if objstore.CheckSTSEndpoint(o.STSEndpoint, false) != nil {
			return errors.New("--backup-s3-sts-endpoint: need an https URL (the web identity token and the credentials go through it)")
		}
	}
	if o.RoleARN != "" {
		if err := objstore.CheckTokenFileAudience(o.WebIdentityTokenFile, "", o.APIAudienceList()); err != nil {
			return fmt.Errorf("--backup-s3-web-identity-token-file: %w", err)
		}
	}
	if o.STSCAFile != "" && o.RoleARN == "" {
		return errors.New("--backup-s3-sts-ca-file needs --backup-s3-role-arn: it is the CA of the STS endpoint of a web identity")
	}
	if strings.TrimSpace(o.Recipients) == "" {
		return errors.New("scheduled backups need --backup-recipients: the age public keys (age1...) the backups are encrypted to")
	}
	if o.Keep < 1 || o.Keep > maxBackupKeep {
		return fmt.Errorf("--backup-keep must be from 1 to %d", maxBackupKeep)
	}
	if o.Catchup < time.Minute || o.Catchup > 7*24*time.Hour {
		return errors.New("--backup-catchup must be between 1m and 168h")
	}
	return nil
}
