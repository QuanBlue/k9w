# 0020 — CLI uploads are tagged and pruned

Status: accepted
Date: 2026-12-02
Supersedes in part: [0017](0017-object-storage-backups.md) (item 5: objects "uploaded by the CLI" are kept).

## Context

[0017](0017-object-storage-backups.md) kept the objects of `k9w backup --to` out of the retention: retention counts and deletes only objects whose `k9w-origin` tag verifies (the tag is a MAC only the installation can make), and the CLI uploaded without it. A prefix that an operator, a cron job or a pre-upgrade habit fills with CLI backups then grows without bound.

## Decisions

### a. CLI uploads carry the origin tag and follow the same keep rules

`k9w backup --to` sets `k9w-origin` (the same `ExportResult.OriginTag` of the object key and file hash, from the integrity key of the installation it exported) next to `k9w-installation` and `k9w-sha256`. The CLI has the keys when it exports (in a pod, with a kubeconfig, or in local mode), so it needs nothing more.

**CLI uploads count toward `keep`.** The scheduler's retention keeps the newest `keep` objects directly under its prefix that are named `k9w-backup-YYYYMMDD-HHMMSS.k9wb` and carry a tag that verifies. A CLI upload with the default name (`--to s3://BUCKET/PREFIX/`) under the scheduler's prefix is such an object: it is counted with the scheduled ones, and removed once it falls beyond the newest `keep`. We chose this over a separate tag value that retention would count but never delete, or one it would ignore, because "the newest `keep` backups of this installation" is then true for the operator who reads the bucket, and the bucket does not grow. The consequence is that frequent CLI uploads under the scheduler's prefix push older scheduled ones out. To keep a CLI backup, give it a key that is not a default name (`--to s3://BUCKET/PREFIX/before-upgrade.k9wb`) or another prefix: retention never touches those, tag or not.

Objects uploaded before this change have no tag and stay kept until someone removes them.

## Consequences

- A prefix shared by the scheduler and the CLI stays bounded. An operator who wants a permanent CLI backup names it.
