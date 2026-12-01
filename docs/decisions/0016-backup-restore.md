# 0016 — Encrypted backup and restore of the whole state

Status: accepted
Date: 2026-12-02
Builds on: [0015](0015-central-state.md) (the state Secrets), [0014](0014-central-conversations.md) (conversations).
Plan: [central-state-and-backup.md](../plans/central-state-and-backup.md) sections 5.1–5.4 (phase P3).

## Context

Since 0015 every piece of k9w's state is in a fixed set of Secrets (or files next to the users file in local mode). The documented backup was `kubectl get secret ... -o yaml`: the key material in plain text, no check that a copy is complete or still opens, and a restore by hand that a running pod would fight (its anti-rollback check takes an older user record for an attack, and its cached keys do not match the restored ones).

The owner decided (plan section 7): a backup is one passphrase-encrypted file; a restore **replaces everything** and signs everyone out, after a check and a preview, with a safety backup of what it replaces; a backup restores into another environment (local ↔ cluster, another namespace or cluster); conversations are included unless left out. P4 adds Export/Import to the admin console and P5 scheduled backups to object storage, encrypted to a public key.

## Decisions

### a. Content

| Part | Store | Required |
|---|---|---|
| `keys` | `k9w-keys` / `users.keys.json` (without the restore lock and ID) | yes |
| `users` | `k9w-users` / `users.json` | yes |
| `ai` | `k9w-ai` / `ai.json` | yes |
| `clusters` | `k9w-clusters` / `clusters.json` | yes |
| `stats`, `ai-usage` | `k9w-stats` / `stats.json`, `k9w-ai-usage` / `ai-usage.json` | no |
| `conv-0` … `conv-15` | `k9w-conv-N` / `conversations/conv-N.json`; left out with `--no-conversations` | no |
| `settings` | `settings.json`, local mode only | no |

Not included: `k9w-logins`, `k9w-activity`, `k9w-portforwards`, `k9w-challenges` (short-lived) and the audit log (0015 e: it lives outside k9w). A part is the data map of its store, as stored (each value base64 in JSON). A conversation shard's data includes its **deletion markers** (entry `deleted`: a hash of the owner and when their conversations were deleted, see 0014): they are kept with the conversations of the same moment, so a restore writes the backup's markers and drops the installation's own. A deletion removes the conversations and writes the marker in one compare-and-swap, so a backup never holds a conversation its own markers condemn; the hash has no key, so the markers mean the same in another environment. Markers that do not parse refuse the export or the restore. Also: a **manifest** (k9w version, manifest format, mode, namespace, external URL, whether conversations are in, counts of users, admins, clusters, conversations and API keys, time, and per part its format version, entry count, size and SHA-256) and **reference values**: Helm-style values derived from the running configuration (the pod's environment; in local mode the environment and `settings.json`), with no secret (a webhook URL keeps scheme, host and path). A restore never applies them; it shows how they differ.

### b. File format

`k9w-backup-<YYYYMMDD-HHMMSS>.k9wb`:

```
magic    89 'K' '9' 'W' 'B' 0d 0a 1a        (catches a transfer that changed line endings)
version  1 byte                               (FormatVersion, 1)
length   4 bytes, big endian
header   JSON: cipher, chunkSize, nonce (16 random bytes), recipients[]
body     the tar (manifest.json first, parts/<name>.json, reference-values.yaml), encrypted
```

- A random 256-bit **file key** encrypts the body. The header holds it wrapped once per **recipient** (a stanza with a `type`). This release has `passphrase`: argon2id over the passphrase (16-byte salt, t=3, 64 MiB, 4 lanes; parameters in the stanza) gives a key that seals the file key with XChaCha20-Poly1305. P5 adds a public-key stanza (X25519, like age) for the scheduled backups; the body does not change, because it depends only on the file key. P4 calls the same functions (`backup.Export`, `backup.Open`, `backup.MakePreview`, `backup.Restore`) over HTTP.
- **Body: XChaCha20-Poly1305 in 1 MiB chunks, the STREAM construction** (as in age). The chunk key is HKDF-SHA256 of the file key; the nonce of chunk *i* is the header nonce (16 bytes) ‖ *i* (7 bytes) ‖ last-chunk flag (1 byte); the additional data of every chunk is the SHA-256 of everything before the body. So a reordered, dropped or repeated chunk fails (its counter), a file cut after any chunk fails (no chunk sealed as last), bytes after the last chunk fail, and a changed header fails at the first chunk. Reader and writer hold one chunk, never the file.
- **Why XChaCha20-Poly1305 and not AES-256-GCM:** the 24-byte nonce takes a random prefix with no birthday bound to worry about, it is constant-time without AES instructions (ARM boards, older CPUs), and it is already in the binary (`golang.org/x/crypto`, used for session cookies). AES-GCM's 12-byte nonce would need a counter scheme with no room for a random part. No new dependency; no AWS SDK.
- Passphrase: at least 16 characters, at most 1 KiB; asked twice on a terminal, or the first line of `--passphrase-file` (`-`: the first line of standard input). There is no default and it is stored nowhere. A reader refuses argon2 parameters outside 8 MiB–1 GiB, t 1–10, 1–16 lanes, so a crafted file cannot make the server (P4) spend unbounded memory.
- Bounds on the content: 64 entries, 16 MiB an entry, 128 MiB in all.

### c. Export

`k9w backup [--out FILE|-] [--passphrase-file F|-] [--no-conversations]` in local mode (`--users-file`), in a k9w pod (`kubectl exec deploy/k9w -- k9w backup --out - --passphrase-file - < pass > file`), or from outside with a kubeconfig (`--namespace NS`). A **consistent snapshot**: read every store, read them again, and when a version (resourceVersion, file version or hash) changed in between, the second read starts the next round; at most 3 rounds, else "try again". An export runs the restore's checks on what it read: a backup that would be refused is not written. The file is created with mode 0600 and never over an existing one. Audit `backup_export` with the file's SHA-256 (never the passphrase).

### d. Restore

`k9w restore --in FILE|- [--dry-run] [--yes-i-typed WORD] [--safety-out FILE|-]`:

1. **Check, nothing written** (`backup.Open`): magic, format version (newer: refused), every chunk, every entry against the manifest's SHA-256 and nothing unlisted, the four required parts, the format of every part and record against this build (newer: refused with "restore it with k9w ≥ the version that wrote it"), and integrity **with the keys inside the backup**: user MACs (unsigned accepted only while that backup's integrity migration was pending), the settings MAC, every sealed cluster credential (totp-key), API key (ai-key) and conversation summary (conv-key), the statistics and usage documents. An older format is accepted: it is written as is and the next start migrates it exactly as an upgrade would (users are rewritten in this build's record format at once, see 4).
2. **Preview** (`backup.MakePreview`): backup and installation side by side (k9w version, mode, namespace or directory, external URL, users and admins, clusters, conversations, AI providers and keys, settings), what each part does (replace; clear when the backup lacks it; skip when the installation keeps no such part), the reference values that differ, a connection test of the backup's remote clusters (from where the CLI runs, through the cluster network policy of the environment; `--no-cluster-check` skips it), and warnings: **external URL differs → passkeys will not work** (they are bound to the origin; those users use TOTP or a recovery code and register a new passkey), mode differs, settings not used in a cluster / removed in local mode, no conversations in the backup, no admin in the backup, an older k9w wrote it, everyone signs out. `--dry-run` stops here.
3. **Confirm**: type the namespace (in a cluster) or `restore` (local mode), or `--yes-i-typed WORD`. Without a terminal the flag is required.
4. **Write** (`backup.Restore`):
   - **Lock.** A `restore-lock` entry (ID, expiry 10 min, who) is written into the keys store with a compare-and-swap; another active lock refuses the restore. A Lease would need a new RBAC rule and `create` (which cannot be limited to a name); the keys store is already read by every replica (revocations) and writable by k9w. Every server reads the keys every 2 s (`internal/app/restorewatch.go`) and, while the lock is there, answers `503 restore_in_progress` to every request but `/healthz` (the liveness probe keeps the pod alive; readiness fails, so a Service stops sending traffic). The restore waits 6 s after taking the lock.
   - **Safety backup**, before anything is written: the current state, as is (no checks: one restores over a damaged state), encrypted with the same passphrase, mode 0600, never over an existing file. Default place: the data directory in local mode, the current directory when run with a kubeconfig; in a pod there is no file system that survives, so `--safety-out -` (standard output, redirected by `kubectl exec`) is required there.
   - **Renumbering.** Each user record gets `ver` = max(its own, the current record's, now in ms) + 1 and `sessionEpoch` = max(its own, the current one) + 1, is rewritten in this build's format and signed with the restored integrity key. The anti-rollback check of a running process (`seen` per user) therefore accepts it, and every session of every restored account ends, also when the session key did not change (a restore into the same installation). Accounts that only the installation had are gone, and so are their sessions.
   - Every part is written with a compare-and-swap that retries on conflict (a replica's flush), the keys **last**, still holding the lock and carrying a new `restore-id`. Parts the backup lacks are emptied (replace everything). A cluster's statistics are stored compressed and bounded (a local `stats.json` may be larger). A Secret that does not exist in an older chart is skipped for optional parts and reported.
5. **After.** A server that sees a new `restore-id` reloads: the supervisor builds the app again, which reads the restored keys and records (local mode also re-reads the integrity key of `settings.json`). The restore waits 6 s, then removes the lock. Audit `backup_restore` with the file's SHA-256, the counts, the source mode and the safety backup's hash.
6. **Failure.** Before any part is written: the lock is released, nothing changed. After: a `PartialError` names the part that failed and the parts written, and the lock is left to expire (a mixed state must not serve); the message says to restore the safety backup and to run `k9w restore --unlock` if needed.

### e. Who

The CLI is for whoever can exec into the pod, has `get`/`update` on the `k9w-*` Secrets through a kubeconfig, or owns the data directory: they can already read every key. In the admin console (P4) it needs `k9w:admin` and a fresh step-up, behind the usual write gates.

## Consequences

- One file holds **every key** of the installation: session, CSRF, TOTP, integrity, AI and conversation keys, with the data they protect. Whoever has the file and the passphrase can forge sessions and read every TOTP secret, API key, cluster credential and conversation. The passphrase is the only protection: 16 characters at least, a phrase recommended; argon2id makes guessing slow, not impossible.
- A restore signs everyone out, drops port forwards, lockouts, passkey requests in progress and the turn a pod was running, and takes about 15 s with the servers answering 503.
- Counts a replica had not written yet when the lock came may be added to the restored statistics and usage (seconds' worth): its last flush before the reload.
- A restore into another address makes passkeys useless there (WebAuthn binds them to the origin); users keep TOTP and recovery codes.
- Settings saved in a local-mode console do not travel into a cluster; Helm values do not travel at all (only shown).
- The safety backup is as sensitive as any backup and is left where it was written; delete it once the restore is confirmed good.
- A restore that dies leaves a lock for at most 10 minutes; `k9w restore --unlock` removes it.
