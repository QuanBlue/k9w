package main

// The object storage side of 'k9w backup' and 'k9w restore' (ADR 0017):
// --to s3://bucket/key, --from s3://bucket/key, age recipients and
// identities, 'k9w backup keygen' and 'k9w backup list'.

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path"
	"runtime"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/backup"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/objbackup"
	"github.com/QuanBlue/k9w/internal/objstore"
)

const s3Usage = `
Object storage (S3-compatible: AWS S3, MinIO, Ceph, R2, GCS with HMAC keys):
  k9w backup  --to s3://BUCKET/[KEY|PREFIX/] [--recipient age1...]... [where]
  k9w restore --from s3://BUCKET/KEY --identity FILE [--dry-run] [where]
  k9w backup list s3://BUCKET/[PREFIX/]
  k9w backup keygen [--out FILE]

--recipient (repeatable; else K9W_BACKUP_RECIPIENTS with --to) encrypts to age
public keys instead of a passphrase; --identity FILE (an age identity file,
AGE-SECRET-KEY-1...) opens such a backup. A restore from the bucket puts its
safety backup in the bucket (PREFIX/safety/), encrypted to the same keys,
unless --safety-out says otherwise.

The storage settings are the server's: K9W_BACKUP_S3_ENDPOINT (default AWS
S3 of the region), K9W_BACKUP_S3_REGION, K9W_BACKUP_S3_PATH_STYLE,
K9W_BACKUP_S3_ALLOW_HTTP, K9W_BACKUP_S3_CA_FILE (not used for STS: that has
K9W_BACKUP_S3_STS_CA_FILE and the system roots), or the --s3-* flags. The
credentials: --s3-credentials-dir (K9W_BACKUP_S3_CREDENTIALS_DIR) with
access-key-id and secret-access-key files, else a web identity
(K9W_BACKUP_S3_ROLE_ARN or AWS_ROLE_ARN, with AWS_WEB_IDENTITY_TOKEN_FILE),
else AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY and AWS_SESSION_TOKEN. In a
k9w pod with scheduled backups on, all of it is already set.
`

// s3Flags are the storage settings of the CLI.
type s3Flags struct {
	endpoint, region, caFile, credsDir, roleARN, tokenFile, sts, stsCAFile string
	pathStyle, allowHTTP                                                   bool
	apiAudiences                                                           string
}

func (s *s3Flags) add(fs *flag.FlagSet, getenv func(string) string) {
	env := func(k, alt string) string {
		if v := getenv(k); v != "" {
			return v
		}
		return getenv(alt)
	}
	region := env("K9W_BACKUP_S3_REGION", "AWS_REGION")
	if region == "" {
		region = "us-east-1"
	}
	isTrue := func(k string) bool { v := strings.ToLower(getenv(k)); return v == "true" || v == "1" }
	fs.StringVar(&s.endpoint, "s3-endpoint", getenv("K9W_BACKUP_S3_ENDPOINT"), "object storage: the URL of the storage (default https://s3.REGION.amazonaws.com)")
	fs.StringVar(&s.region, "s3-region", region, "object storage: the region requests are signed for")
	fs.BoolVar(&s.pathStyle, "s3-path-style", isTrue("K9W_BACKUP_S3_PATH_STYLE"), "object storage: the bucket in the path (MinIO, Ceph)")
	fs.BoolVar(&s.allowHTTP, "s3-allow-http", isTrue("K9W_BACKUP_S3_ALLOW_HTTP"), "object storage: accept an http endpoint")
	fs.StringVar(&s.caFile, "s3-ca-file", getenv("K9W_BACKUP_S3_CA_FILE"), "object storage: PEM certificates that sign the storage's certificate")
	fs.StringVar(&s.credsDir, "s3-credentials-dir", getenv("K9W_BACKUP_S3_CREDENTIALS_DIR"), "object storage: directory with access-key-id and secret-access-key")
	fs.StringVar(&s.roleARN, "s3-role-arn", env("K9W_BACKUP_S3_ROLE_ARN", "AWS_ROLE_ARN"), "object storage: the role to assume with a web identity token")
	fs.StringVar(&s.tokenFile, "s3-web-identity-token-file", env("K9W_BACKUP_S3_WEB_IDENTITY_TOKEN_FILE", "AWS_WEB_IDENTITY_TOKEN_FILE"), "object storage: the web identity token")
	fs.StringVar(&s.apiAudiences, "s3-api-audiences", getenv("K9W_API_AUDIENCES"), "object storage: the audiences of your API server, comma-separated: a web identity token with one is never sent")
	fs.StringVar(&s.sts, "s3-sts-endpoint", getenv("K9W_BACKUP_S3_STS_ENDPOINT"), "object storage: the STS URL (https)")
	fs.StringVar(&s.stsCAFile, "s3-sts-ca-file", getenv("K9W_BACKUP_S3_STS_CA_FILE"), "object storage: PEM certificates added to the system roots for the STS exchange only (--s3-ca-file does not apply to it)")
}

// client is the client of bucket.
func (s *s3Flags) client(bucket string, getenv func(string) string) (*objstore.Client, error) {
	// The region is put in the default endpoint and the STS host.
	if !objstore.ValidRegion(s.region) {
		return nil, errors.New("--s3-region: letters, digits and '-' only (like eu-west-1, or auto)")
	}
	var creds objstore.Provider
	switch {
	case s.credsDir != "":
		creds = objstore.Files{Dir: s.credsDir}
	case s.roleARN != "":
		if s.tokenFile == "" {
			return nil, errors.New("--s3-role-arn needs --s3-web-identity-token-file (or AWS_WEB_IDENTITY_TOKEN_FILE)")
		}
		if s.sts != "" {
			if err := objstore.CheckSTSEndpoint(s.sts, false); err != nil {
				return nil, errors.New("--s3-sts-endpoint: need an https URL (the web identity token and the credentials go through it)")
			}
		}
		creds = &objstore.WebIdentity{RoleARN: s.roleARN, TokenFile: s.tokenFile, STSEndpoint: s.sts, Region: s.region, APIAudiences: config.SplitAudiences(s.apiAudiences)}
	case getenv("AWS_ACCESS_KEY_ID") != "":
		creds = objstore.Env{Getenv: getenv}
	default:
		return nil, errors.New("no credentials for the object storage: --s3-credentials-dir, a web identity (AWS_ROLE_ARN), or AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY")
	}
	endpoint := s.endpoint
	if endpoint == "" {
		endpoint = "https://s3." + s.region + ".amazonaws.com"
	}
	return objstore.New(objstore.Config{
		Endpoint: endpoint, Bucket: bucket, Region: s.region, PathStyle: s.pathStyle,
		CAFile: s.caFile, STSCAFile: s.stsCAFile, AllowHTTP: s.allowHTTP, Creds: creds, UserAgent: "k9w/" + version,
	})
}

// recipientFlag is a repeatable --recipient.
type recipientFlag []string

func (r *recipientFlag) String() string     { return strings.Join(*r, ",") }
func (r *recipientFlag) Set(s string) error { *r = append(*r, s); return nil }

// parseRecipients reads the age public keys (each flag may hold several,
// comma-separated).
func parseRecipients(list []string) ([]backup.Recipient, error) {
	rs, err := backup.ParseRecipients(strings.Join(list, ","))
	if err != nil {
		return nil, err
	}
	out := make([]backup.Recipient, 0, len(rs))
	for _, r := range rs {
		out = append(out, r)
	}
	return out, nil
}

// readIdentities reads an age identity file. Its content never appears in a
// message.
func readIdentities(file string, stderr io.Writer) (backup.Identities, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && runtime.GOOS != "windows" && st.Mode().Perm()&0o077 != 0 {
		fmt.Fprintf(stderr, "k9w: warning: %s can be read by other users (mode %04o); keep an identity file at 0600\n", termSafe(file), st.Mode().Perm())
	}
	return backup.ParseIdentities(io.LimitReader(f, 64<<10))
}

// s3Target is a parsed s3:// URL.
type s3Target struct {
	bucket, key string
	client      *objstore.Client
}

func (t *s3Target) url() string { return "s3://" + t.bucket + "/" + t.key }

func openS3(raw string, sf *s3Flags, getenv func(string) string) (*s3Target, error) {
	bucket, key, err := objstore.ParseURL(raw)
	if err != nil {
		return nil, err
	}
	c, err := sf.client(bucket, getenv)
	if err != nil {
		return nil, err
	}
	return &s3Target{bucket: bucket, key: key, client: c}, nil
}

// uploadBackup writes the backup in buf to the bucket, never over an
// existing object, and records it.
func uploadBackup(ctx context.Context, t *s3Target, res *backup.ExportResult, buf []byte, al audit.Auditor) error {
	meta := map[string]string{"k9w-version": version, "k9w-sha256": res.SHA256}
	if id := res.Manifest.Installation; id != "" {
		meta["k9w-installation"] = id
	}
	// The tag of the scheduler's uploads (ADR 0020): the retention of the
	// scheduled backups counts and removes an upload of the CLI with the
	// default name under its prefix like one of its own.
	if tag := res.OriginTag(t.key, res.SHA256); tag != "" {
		meta["k9w-origin"] = tag
	}
	err := t.client.Put(ctx, t.key, buf, objstore.PutOptions{Meta: meta, IfNoneMatch: true})
	ev := audit.Event{Action: audit.BackupUpload, Resource: "backup", Name: objbackup.AuditName(t.key), Outcome: audit.Success,
		Detail: fmt.Sprintf("trigger=cli bytes=%d sha256=%.16s conversations=%s", res.Bytes, res.SHA256, backup.ConversationsWord(res.Manifest.Conversations))}
	if err != nil {
		ev.Outcome = audit.Failure
		ev.Detail = "trigger=cli error=" + s3ErrorCode(err)
	}
	al.Record(ev)
	if objstore.IsExists(err) {
		return fmt.Errorf("%s exists already; a backup never replaces an object", t.url())
	}
	return err
}

func s3ErrorCode(err error) string {
	var e *objstore.Error
	if errors.As(err, &e) && e.Code != "" {
		return e.Code
	}
	return "error"
}

// bucketPrefix is the "directory" of key, with its slash.
func bucketPrefix(key string) string {
	if d := path.Dir(key); d != "." && d != "/" {
		return d + "/"
	}
	return ""
}

// generateIdentity is backup.GenerateIdentity; a var so a test can make it fail.
var generateIdentity = backup.GenerateIdentity

// keygenCommand runs 'k9w backup keygen': a new age identity, written like
// age-keygen does.
func keygenCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("backup keygen", flag.ContinueOnError)
	fs.SetOutput(stderr)
	out := fs.String("out", "", "write the identity to this new file (mode 0600) instead of standard output")
	if code, ok := parseFlags(fs, args); !ok {
		return code
	}
	id, err := generateIdentity()
	if err != nil {
		fmt.Fprintf(stderr, "k9w backup keygen: %v\n", err)
		return 1
	}
	text := fmt.Sprintf("# created: %s\n# public key: %s\n%s\n", time.Now().UTC().Format(time.RFC3339), id.Recipient(), id)
	if *out == "" {
		if !isTerminal(stdout) {
			fmt.Fprintf(stderr, "Public key: %s\n", id.Recipient())
		}
		_, _ = io.WriteString(stdout, text)
		return 0
	}
	f, err := createFile(*out)
	if err != nil {
		fmt.Fprintf(stderr, "k9w backup keygen: %v\n", err)
		return 1
	}
	_, err = io.WriteString(f, text)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(*out)
		fmt.Fprintf(stderr, "k9w backup keygen: %v\n", err)
		return 1
	}
	fmt.Fprintf(stderr, "Public key: %s\n", id.Recipient())
	return 0
}

// listCommand runs 'k9w backup list s3://bucket/prefix/'.
func listCommand(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	fs := flag.NewFlagSet("backup list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var sf s3Flags
	sf.add(fs, getenv)
	if code, ok := parseFlags(fs, args); !ok {
		return code
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "k9w backup list: need s3://BUCKET/[PREFIX/]")
		return 2
	}
	t, err := openS3(fs.Arg(0), &sf, getenv)
	if err != nil {
		fmt.Fprintf(stderr, "k9w backup list: %s\n", errText(err))
		return 2
	}
	ctx, stop := signalContext()
	defer stop()
	entries, err := objbackup.ListBucket(ctx, t.client, t.key)
	if err != nil {
		fmt.Fprintf(stderr, "k9w backup list: %s\n", errText(err))
		return 1
	}
	var buf bytes.Buffer
	tw := tabwriter.NewWriter(&buf, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "KEY\tKIND\tSIZE\tMODIFIED\tVERSION")
	for _, e := range entries {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", e.Key, e.Kind, objstore.FormatSize(e.Size), e.LastModified.UTC().Format(time.RFC3339), dash(e.Version))
	}
	_ = tw.Flush()
	_, _ = io.WriteString(stdout, termSafe(buf.String()))
	return 0
}

func signalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}
