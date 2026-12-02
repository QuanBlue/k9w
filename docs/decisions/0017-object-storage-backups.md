# 0017. Scheduled backups to object storage, encrypted to age keys

Status: Accepted (2026-12-02; the conversations of scheduled backups: see [0019](0019-backup-conversations-opt-in.md), `includeConversations`, default false). Builds on [0016](0016-backup-restore.md) (the `.k9wb` format,
restore and its safety backup) and [0015](0015-central-state.md) (the state in Secrets).

## Context

ADR 0016 gives an operator `k9w backup` and `k9w restore`, run by hand, with a passphrase. A
backup that depends on someone remembering to run it is usually missing on the day it is needed.
A scheduled backup needs three things the manual one does not:

- **A key the server can encrypt with but cannot decrypt with.** A passphrase that k9w can use
  every night is a passphrase stored next to the data it protects. Whoever reads the cluster's
  Secrets would read the backups too, which removes most of the reason to keep backups apart.
- **A destination outside the cluster** that keeps working when the cluster is gone.
- **Exactly one writer per scheduled slot** among several replicas, and no lost slot when k9w
  was down at 02:00.

## Decision

1. **Destination: S3-compatible object storage**, with a client written for k9w
   (`internal/objstore`, about 900 lines). It covers SigV4 (tested against the AWS published
   vectors), `PutObject`, `GetObject`, `HeadObject`, `DeleteObject` and `ListObjectsV2`. It
   supports path-style and virtual-hosted addressing, https with an optional CA bundle, and http
   only when explicitly allowed. AWS S3, MinIO, Ceph RGW, Cloudflare R2 and GCS (interoperability
   API with HMAC keys) all speak this subset. We do not use the AWS SDK (several MB and a large dependency tree to audit, for six
   calls): the whole of P5 (client, X25519, scheduler, API, CLI) adds 356 KiB (+1.0 %) to the
   38 MB stripped binary.
   - **One PUT, no multipart.** A backup is built in memory anyway: export takes a consistent
     snapshot of Secrets, and those Secrets total at most a few tens of MiB, since each Secret is
     at most 1 MiB and there are about 30 of them. A single PUT allows up to 5 GiB, is atomic (no
     half-uploaded object to clean up), and can carry `If-None-Match: *`. The client refuses
     bodies above 512 MiB.
   - **Never over an existing object.** Every upload sends `If-None-Match: *`. A storage that
     answers 501 (older MinIO, some Ceph releases) gets the request again without the header.
     Names carry the UTC second and the slot is claimed (point 4), so a collision is already
     unlikely.
2. **Encryption: X25519 recipients in the `.k9wb` header, the design of
   [age](https://age-encryption.org/v1).**
   - A backup is encrypted to one or more `age1…` public keys and opened with the matching
     `AGE-SECRET-KEY-1…` identity. Keys made by `age-keygen` work, and so do keys made by
     `k9w backup keygen`.
   - Each recipient's stanza holds an ephemeral X25519 share. The wrap key is
     HKDF-SHA256(shared secret, salt = share ‖ recipient, info = `k9w-backup/v1 X25519`), and
     ChaCha20-Poly1305 with a zero nonce wraps the 32-byte file key. The body is unchanged from
     ADR 0016.
   - The header has either one passphrase stanza alone, or 1 to 16 X25519 stanzas. Unknown
     stanza types, a second passphrase, or a passphrase mixed with keys are refused as tampering
     (a mix would let the weakest secret open the file).
   - The code uses only the standard library (`crypto/ecdh`, `crypto/hkdf`) and
     `x/crypto/chacha20poly1305`, which is already a dependency, plus a 120-line bech32. We do not
     depend on `filippo.io/age`: that would bring a second file format and its plugin and
     armor code, for one stanza type.
   - The `.k9wb` file is not an age file (the body format differs): the age CLI cannot open it.
     Only the keys are shared with age.
   - **The server only has public keys.** The identities stay with the operators, offline. A
     cluster compromise does not expose old backups.
3. **Credentials**, one of the following, never in a log or an error message:
   - an access key in a Secret, mounted as a directory and read on every request, so a rotated
     key is used without a restart;
   - a web identity: the chart projects a ServiceAccount token with the STS audience, and k9w
     exchanges it for temporary credentials with `AssumeRoleWithWebIdentity`, cached until
     5 minutes before they expire. This is AWS IRSA; the EKS webhook is not needed;
   - for the CLI only, the `AWS_*` environment.

   The server uses `AWS_ROLE_ARN` and `AWS_WEB_IDENTITY_TOKEN_FILE`, which the EKS webhook
   injects, only when no credentials Secret is configured. With both, the Secret is used and
   the server logs that the role is ignored. The STS endpoint must be https; the chart's STS
   egress port comes from it (443 by default). The STS exchange has its own HTTP client: the
   storage's transport and CA, a 30 s timeout, no redirects, and the credential cache's lock is
   not held during the call.

   GKE Workload Identity does not issue S3 credentials. On GCS, use HMAC keys.
4. **Scheduler: in process, one writer per slot.**
   - The schedule is a five-field cron line in UTC (default `0 2 * * *`), checked every 30 s.
   - The slot is claimed with a compare-and-swap on the entry `backup-schedule` of the existing
     Secret `k9w-activity`. In local mode it is a file next to `users.json`.
   - The claim names the slot and a TTL (30 min). The TTL is measured by each replica's own clock
     from when it first saw that claim ID, the rule of the restore lock in ADR 0016. A replica
     whose clock is off cannot steal a running slot or hold one forever.
   - The same entry keeps the last run, the last successful run, and the retry plan: 3 attempts,
     15 min apart.
   - A slot missed while k9w was down runs once after the start if it is less than `catchup`
     late (default 6 h). Older missed slots are skipped, not queued.
   - "Run now" uses the same claim. It is refused while a run or a restore is in progress.
   - **One backup slot per process.** The scheduled export, the admin console's export, check
     and restore (ADR 0016) and the bucket's preview and restore take the same slot, so they
     never run at the same time in one pod. A scheduled run waits up to 10 min for it; the
     admin routes answer `429 backup_busy` at once.
   - A scheduled export refuses to run while a restore holds its lock (it does not strip the
     lock from the copy), and checks again right before it reads the state that no restore
     started meanwhile.
   - Stopping the scheduler (shutdown, the reload after a restore) cancels a running manual
     run as well as a scheduled one.
   - A manual run in the same second as another gets the next second's name (3 tries), never
     a refused upload.

   We considered a Lease object and chose this. A Lease would need a new RBAC rule and the
   coordination API. `k9w-activity` already exists, every replica already reads and writes it,
   it is not part of backups, and a restore does not fence it, so the schedule state survives a
   restore.
5. **Retention.**
   - The newest `keep` (default 14) objects matching `PREFIX/k9w-backup-YYYYMMDD-HHMMSS.k9wb`
     stay.
   - Older ones are deleted **only after the new upload succeeded**, and never the object just
     uploaded, even when a replica's clock named it older than the rest.
   - Objects of other names, including `PREFIX/safety/`, are never deleted.
   - A failed deletion is recorded and retried at the next run. It does not fail the backup.
   - **Retention is per installation, and only for objects it can prove it wrote.** Each upload
     carries the installation ID in the object metadata `k9w-installation` (for people: it is
     public and proves nothing), its file's SHA-256 in `k9w-sha256`, and in `k9w-origin` an
     HMAC of the object key and that SHA-256 keyed from the installation's integrity key.
     Pruning counts and deletes only objects whose `k9w-origin` verifies. The storage does not
     sign metadata, so an object someone else put under the prefix, with this installation's ID
     or with the metadata of a real backup copied (the tag is bound to its key), is neither
     counted nor deleted: a later-dated planted object cannot push real backups out. Objects
     without a tag that verifies (uploaded by the CLI or by hand, written before the tag
     existed, or with keys this installation no longer has after a restore of another
     installation's backup) and those of another installation are kept: remove them by hand.
     Two installations may share a bucket and prefix without deleting each other's backups,
     but `keep` then applies to each, and the list in the admin API shows both: a separate
     prefix per installation is clearer.
   - A listing is bounded: a page with more entries than asked for, or more than 50,000
     objects in all, is refused, so a hostile endpoint cannot exhaust the pod's memory.
6. **Restore from the bucket** reuses ADR 0016's verify, preview, confirm and safety-backup
   path.
   - CLI: `k9w restore --from s3://BUCKET/KEY --identity FILE`.
   - Admin API: `POST /api/admin/backup/bucket/preview` and `/restore`. They require `k9w:admin`,
     CSRF, and a step-up within 5 minutes, and allow 5 previews and restores a minute per admin.
   - **The identity travels in the request body only.** It is parsed, used, and dropped with the
     request. It is never stored, logged or audited.
   - The restore is bound to its preview, as the restore of an upload (ADR 0016 f): the preview
     answers a token for this login, key and SHA-256, used once, for 10 minutes, and the restore
     needs a step-up made after the preview. The server keeps only that, not the backup: the
     restore downloads and opens the object again, and refuses it unless its SHA-256 is the one
     the preview showed.
   - The safety backup goes to `PREFIX/safety/` in the bucket. It is encrypted to the one key
     of the identity file that opened the backup, then to the configured recipients, without
     duplicates, so the same key undoes the restore. A file takes at most 16 keys: with 16
     configured recipients and an opening key that is not one of them, the last configured
     one is left out, the server logs it, and the response's `safetyNote` says so. The CLI
     encrypts its safety backup to the opening key only.
   - The server reads at most 64 MiB from the bucket (the bound of an upload, ADR 0016);
     a larger backup answers `413 backup_too_large` and is restored with the CLI, which reads
     up to 128 MiB. The download has 2 minutes; the response's write deadline is the sum of
     the bounded steps (download, the settle after the lock, the safety backup's upload, which
     has 3 minutes, and 2 minutes for the writes), so the browser gets the result.
   - **Memory.** The object is streamed from the storage into the decryption: the server never
     holds the ciphertext and the decrypted copy together. The bounds, estimated from the code
     and not measured: a restore from the bucket holds the decrypted backup (at most 64 MiB,
     in practice the size of the state, about 30 MiB at most in a cluster: some 30 Secrets of
     at most 1 MiB) plus the safety backup (the current state read, and its encrypted copy
     buffered for the single PUT: about twice the state). That is at most about 125 MiB, and
     about 90 MiB for a full cluster state, next to the server's own baseline, inside the
     chart's 192 MiB limit. A scheduled export holds about twice the state. The shared slot
     keeps any two of these from running together; a checked upload of the admin console
     waiting for its confirmation (at most one, 64 MiB) can sit next to a scheduled export,
     and the bucket routes refuse with `429 backup_busy` while another administrator's one
     waits.
7. **Visibility.**
   - Each run is audited as `backup_upload` (trigger, size, hash prefix, deletions, or the error
     code). A preview is audited as `backup_bucket_preview`. A restore is audited as
     `backup_restore` with `source=s3`.
   - A failed run, or no success for two periods plus the catch-up, is shown in the status
     endpoint, logged, and added as a `k9w` warning section to the header diagnostic, for admins
     only.
8. **Off by default.** It is turned on by `--backup-s3-bucket` (Helm
   `backup.objectStorage.enabled`). It is refused in dev mode, which has no state.

## Consequences

- An operator sets the feature up once (bucket, key, credentials) and gets daily backups that
  someone who compromises the cluster cannot read. Losing every identity loses the backups:
  keep two, apart.
- Whoever can write to the bucket can delete backups, or add a backup encrypted to the
  configured public keys with any content. Restoring such a file installs its keys (ADR 0016:
  a restore trusts the file). Bucket versioning or object lock protects against the deletion,
  and the preview shows whether this installation made a backup (its origin MAC, ADR 0016; the
  installation ID in the metadata is public). See docs/security.md.
- The chart opens egress to the storage. Its default port comes from the endpoint URL, so a
  rule without a port, which would allow any port, is never rendered. It also opens egress to
  STS for a web identity.
- One more writer to `k9w-activity`: a backup run causes a handful of CAS updates.
- The admin console (P4) gets the API, and its Backup section an Object storage panel on it: status, run now,
  the list of backups, and a restore from one (the identity is typed for the preview and again for the
  restore, and kept by the page only while those dialogs are open).
