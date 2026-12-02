# 0019 — Stored AI conversations are in a backup only when the admin includes them

Status: accepted
Date: 2026-12-02
Supersedes in part: [0016](0016-backup-restore.md) ("conversations are included unless left out", `--no-conversations`) and, for the scheduled backups of [0017](0017-object-storage-backups.md), the chart value `backup.objectStorage.conversations: true`.

## Context

[0016](0016-backup-restore.md) put the stored assistant conversations ([0014](0014-central-conversations.md)) in every backup unless the operator left them out. A conversation holds cluster data a user read (YAML, logs, events, after the credential filter) and what they asked. Every other part of a backup is needed to bring an installation back; conversations are not (they expire after 7 days anyway), and including them by default means every copy of every backup, on a laptop or in a bucket, gives whoever holds it and its passphrase (or an age private key) every user's conversations. The owner decided: the admin chooses at export time, and the default is to leave them out.

## Decisions

### a. Left out unless included

- Admin console: the export dialog has a checkbox **Include stored AI conversations**, unchecked, with one line saying that the file and its passphrase then give every user's conversations. `POST /api/admin/backup/export` takes `"conversations": true`; absent or `false` leaves them out. The server enforces it (the field is the only way to include them).
- CLI: `k9w backup --include-conversations` (default off). `--no-conversations` is gone (it was never released).
- Scheduled backups: `--backup-include-conversations` / `K9W_BACKUP_INCLUDE_CONVERSATIONS`, Helm `backup.objectStorage.includeConversations`, default false. The old chart value `conversations` is refused by the schema, so nobody keeps it believing it still includes them.
- The audit lines of `backup_export` and of a successful `backup_upload` (scheduled, manual or CLI) say `conversations=included` or `conversations=excluded`.

### b. The manifest records the choice

The manifest's `conversations` field (already there) says whether the admin included them, and is covered by the origin MAC. A backup that says it was made without them and still holds a conversation shard is refused (`ErrInvalid`); one made with them may lack a shard (an empty one is not written). So the completeness check knows a missing conversations part is intended.

### c. A restore still replaces everything

Without conversations in the backup, a restore empties the conversation shards: the conversations stored at that time are deleted, as for any part a backup lacks. The preview (console, CLI, bucket) says so in its warnings — "Stored AI conversations: not in this backup; the current ones will be deleted." — sets `noConversations` and shows "not in this backup" in its table against the current count; with them it shows the count as before. Backups made before this change include the conversations (`conversations: true`) and restore as before.

The safety backup a restore writes keeps everything, conversations included: it exists to undo that restore.

## Consequences

- Backups are smaller and give less away; an admin who wants conversations back after a disaster must have checked the box (or set the value) when the backup was made.
- Restoring a backup without conversations deletes them. That is the price of "a restore replaces everything" ([0016](0016-backup-restore.md)): keeping the current conversations would leave records sealed with a `conv-key` the restore replaced.
