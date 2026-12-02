# 0020 — CLI uploads are tagged and pruned; the STS exchange trusts its own roots

Status: accepted
Date: 2026-12-02
Supersedes in part: [0017](0017-object-storage-backups.md) (item 5: objects "uploaded by the CLI" are kept; item 3: the STS exchange uses "the storage's transport and CA").

## Context

[0017](0017-object-storage-backups.md) kept the objects of `k9w backup --to` out of the retention: retention counts and deletes only objects whose `k9w-origin` tag verifies (the tag is a MAC only the installation can make), and the CLI uploaded without it. A prefix that an operator, a cron job or a pre-upgrade habit fills with CLI backups then grows without bound.

[0017](0017-object-storage-backups.md) also had the STS exchange of a web identity reuse the storage's HTTP transport, whose trusted roots are the storage's CA file. With a private storage CA (MinIO, Ceph) the exchange then trusted only that CA, so an AWS STS endpoint could not be reached, and the private CA vouched for the endpoint that receives the ServiceAccount token.

## Decisions

### a. CLI uploads carry the origin tag and follow the same keep rules

`k9w backup --to` sets `k9w-origin` (the same `ExportResult.OriginTag` of the object key and file hash, from the integrity key of the installation it exported) next to `k9w-installation` and `k9w-sha256`. The CLI has the keys when it exports (in a pod, with a kubeconfig, or in local mode), so it needs nothing more.

**CLI uploads count toward `keep`.** The scheduler's retention keeps the newest `keep` objects directly under its prefix that are named `k9w-backup-YYYYMMDD-HHMMSS.k9wb` and carry a tag that verifies. A CLI upload with the default name (`--to s3://BUCKET/PREFIX/`) under the scheduler's prefix is such an object: it is counted with the scheduled ones, and removed once it falls beyond the newest `keep`. We chose this over a separate tag value that retention would count but never delete, or one it would ignore, because "the newest `keep` backups of this installation" is then true for the operator who reads the bucket, and the bucket does not grow. The consequence is that frequent CLI uploads under the scheduler's prefix push older scheduled ones out. To keep a CLI backup, give it a key that is not a default name (`--to s3://BUCKET/PREFIX/before-upgrade.k9wb`) or another prefix: retention never touches those, tag or not.

Objects uploaded before this change have no tag and stay kept until someone removes them.

### b. The STS exchange has its own trust

The HTTP client of the web identity exchange has its own transport: the system roots, never the storage's CA file. An STS endpoint with a private CA is trusted through `K9W_BACKUP_S3_STS_CA_FILE` (`--backup-s3-sts-ca-file`, CLI `--s3-sts-ca-file`, chart `backup.objectStorage.webIdentity.stsCaConfigMap`, a ConfigMap with `ca.crt`): PEM certificates added to the system roots for the STS exchange only. A separate setting was needed, not only the system roots: an STS that is MinIO's or an internal gateway has a private CA, and the old behaviour (the storage's CA) worked for it by accident. The setting is refused without a role. The endpoint must be https, checked by the exchange itself and not only by the server's configuration and the chart (the CLI passes `--s3-sts-endpoint` unchecked before); http is accepted for a loopback address in tests only. There are still no redirects and a 30 s timeout. The region, which is put in the STS host and in the default S3 endpoint, must match `^[a-z0-9-]+$` in the configuration, the CLI and the client.

## Consequences

- A prefix shared by the scheduler and the CLI stays bounded. An operator who wants a permanent CLI backup names it.
- A storage with a private CA and AWS STS both work; the private CA no longer vouches for the endpoint that receives the token. A STS with a private CA needs its own CA setting.
