# Backup and Restore

> Encrypted backups of everything k9w stores, by hand or on a schedule to object storage.

**On this page:** [What a backup holds](#what-a-backup-holds) · [Manual backup](#manual-backup) · [Restore](#restore) · [Scheduled backups to object storage](#scheduled-backups-to-object-storage)

Everything k9w knows is in its Secrets (in a cluster) or in files next to the users file (local mode). A deleted namespace or Secret is only recovered from a backup. Set one up right after the install.

Full runbook: [docs/deploy.md](https://github.com/QuanBlue/k9w/blob/master/docs/deploy.md#backup-and-restore).

## What a backup holds

Keys, accounts, AI settings and keys, remote clusters (with access tables, metrics sources, per-cluster right-sizing switches and per-cluster AI policies), per-cluster Telegram alerts configuration and sealed bot tokens, statistics, usage counts and UI preferences. **AI conversations only if you include them.** The audit log, object change history and right-sizing samples are not included. Backups made by 0.1.5 still restore cleanly.

> [!CAUTION]
> A backup and its passphrase give every key k9w has. Store it like cluster credentials.

## Manual backup

In the console: Backup section (`:backup`), **Export** (`e`). The passphrase needs at least 16 characters and is stored nowhere.

From a cluster:

```sh
kubectl -n k9w exec -i deploy/k9w -- k9w backup --out - --passphrase-file - < pass.txt > k9w-backup.k9wb
```

Local mode:

```sh
k9w backup --users-file users.json
```

## Restore

Always look first. `--dry-run` writes nothing.

```sh
k9w restore --namespace k9w --in k9w-backup-<time>.k9wb --dry-run
k9w restore --namespace k9w --in k9w-backup-<time>.k9wb     # asks you to type the namespace
```

Or use **Import** (`i`) in the console (files up to 64 MiB).

What happens:

- A safety backup of the current state is saved first.
- The restore **replaces everything**, and **signs everyone out**.
- For about 15 seconds every pod answers `503 restore_in_progress`.
- A backup without conversations deletes the stored conversations.
- A different external URL makes passkeys unusable; users sign in with TOTP or a recovery code.
- Deleted accounts or revoked credentials that were in the backup come back: rotate such credentials.

> [!WARNING]
> **A restore trusts the file completely.** Restore only files you made or trust.

If a restore fails halfway, restore the safety backup. `k9w restore --namespace k9w --unlock` removes a leftover lock.

## Scheduled backups to object storage

<p align="center">
<img src="images/backup.webp" alt="Scheduled backup settings in the Backup section" width="800"><br>
<em>Open <code>:backup</code> for manual export, restore and scheduled backups.</em>
</p>

Off by default. Works with S3-compatible storage (AWS S3, MinIO, Ceph, R2, GCS interoperability). Backups are encrypted to **age public keys**, so k9w can write them but not read them. So far this has run against MinIO and a fake server only.

1. Make two keys and keep the private ones **outside the cluster**:

   ```sh
   k9w backup keygen --out k9w-backup-1.txt
   k9w backup keygen --out k9w-backup-2.txt
   ```

2. Set the values (MinIO example):

   ```yaml
   backup:
     objectStorage:
       enabled: true
       endpoint: https://minio.example.com
       pathStyle: true
       bucket: k9w-backups
       recipients: [age1..., age1...]
       credentials:
         existingSecret: k9w-backup-s3   # keys access-key-id, secret-access-key
   ```

3. Check it:

   ```sh
   k9w backup list s3://k9w-backups/k9w/
   ```

Default: daily at 02:00 UTC, keep 14. AWS IRSA is supported through `webIdentity.roleArn`. Turn on bucket versioning or Object Lock.

Restore from the bucket:

```sh
k9w restore --namespace k9w --from s3://k9w-backups/k9w/<file>.k9wb --identity k9w-backup-1.txt --dry-run
```

> [!CAUTION]
> Losing every identity loses every backup.

In local mode, super-admins can edit these settings in the console (Backup, `c`). In a cluster they come from Helm values.

---

<div align="center">

[← Admin Console](Admin-Console) &nbsp;|&nbsp; [Troubleshooting and FAQ →](Troubleshooting-and-FAQ)

</div>
