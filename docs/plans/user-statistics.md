# Plan: statistics per user, and what was refused

Status: approved 2026-12-23, being built. Section 9 holds the owner's decisions, section 10 the contract between the work packages.

## 1. Goal

A super-admin opens Statistics and can answer, for any user and any range:

1. How much does this person use k9w and the assistant, and how does it change over time?
2. What was refused: who, when, from where, on which object, and why?
3. For a refused assistant message: **which question exactly**?

## 2. What exists today

| Data | Per user today? | Problem |
|---|---|---|
| Tokens, questions, turns, model | Yes (`Bucket.Pairs`) | Only a top list; no page per user |
| Time of use | Yes (`Bucket.Use`) | Same |
| Turn outcomes, turn time, tools, proposals, logins, actions | No, totals only | Cannot say whose turns failed |
| Refused requests | No, totals by kind | Cannot say who or what |
| Security events | A count per user, without the kind | Only a link to the audit log |
| Blocked assistant message | Audit line with a category and a **hash** | The text is kept nowhere |
| Blocked message from a group chat | Recorded as the group's own identity (`_telegram`) | The real sender is lost, although k9w knows the chat user and, when paired, the k9w account |

Three facts shape the design:

- **The audit log cannot be the source.** In a cluster the console reads a ring of 5000 events in the memory of
  one pod: it is lost at a restart and differs between replicas. Admin numbers must be central (ADR 0015).
- **`k9w-stats` must not grow much.** It is capped at 900 KiB compressed; past that it merges the oldest days.
  Detail per user in it would cost the totals their history.
- **The documentation promises the opposite.** `docs/security.md` and ADR 0014 say that an administrator cannot read
  conversations, and `docs/api.md` that message text is never collected. This feature changes that promise, so the
  documents and a notice to users are part of the work.

## 3. Design

Two new stores, both central, both written every 30 seconds by compare-and-swap like the current statistics.

### 3.1 Counters per user: Secret `k9w-user-stats`

One entry per user and bucket (hourly for 48 hours, then daily for 90 days):

- assistant: outcomes, turn time histogram, tool calls, proposal decisions;
- sign-ins: ok, failed password, failed 2FA, lockouts;
- actions by kind (the list `FromUserEntries` already uses), shells, Secret reveals, port forwards;
- refusals by kind, security events by kind.

Tokens, models and time of use stay in `k9w-stats` and are joined when read, so no number is stored twice.
Limits: 200 users (then `other`), 900 KiB, oldest days merged first. Plain counts, not sealed, as `k9w-stats`.
Measured (WP 0, `TestUserStatsMeasured`, synthetic counts): 50 users over the whole 90 days and 48 hours take 145 KiB
compressed, 200 users 580 KiB (4.3 MiB of JSON), written in about 0.15 s. The bounds stay.

Counting starts at the upgrade: older days have tokens and time of use only, and the page says from when.

### 3.2 Event log: Secrets `k9w-events-0..7`

One record per refusal, and per question when the admin chose that (section 4).

| Field | Example |
|---|---|
| time, user, IP | `2026-12-22 14:03:11`, `alice`, `10.0.0.8` |
| channel, chat sender | `web`, `telegram`, `mattermost`; chat user ID and the paired account |
| type, reason | `ai_blocked` / `harmful`; `forbidden`; `protected`; `feature_denied`; `failed_2fa` |
| cluster, namespace, resource, name, verb | `prod`, `shop`, `secrets`, `db-credentials`, `delete` |
| question | the text, at most 2000 characters, after `Redact` |
| model, tokens, duration, outcome | for questions that reached a model |
| count | identical refusals within one minute are one record |

- **Sealed** with AES-256-GCM under a key derived from `conv-key`, as the object history does. Reading the Secret alone
  shows nothing.
- **Shard by a hash of the user**, so one user's page reads one shard.
- **Bounds**: 30 days, 900 KiB per shard, and per user 1000 refusals and 1000 ordinary questions, each at most 160 KiB
  compressed. The two are stored and sealed apart, so many ordinary questions never push out a refusal, and a flood from
  one user never pushes out another user's refusals: a full shard drops ordinary questions first, then the oldest
  records of the user who takes the most.
- **Measured** (WP 0, `TestEventLogMeasured`): 25 users in a shard (200 in all) with 320 refusals and 320 questions of 120
  characters each take 724 KiB; a write takes under 10 ms and a text search about 0.2 s per shard. The questions are made
  of few words and compress better than real ones, so a real shard fills sooner; long questions fill it first.
- **Queue** in memory: 4000 records, 200 per user and kind between two writes; more is dropped and logged.
- Events without a known user (a wrong name at sign-in, a forged cookie) go under `unknown`, with the IP. An unknown
  name typed at sign-in is not stored: people sometimes type their password there.
- **Answers are never stored here.** They hold cluster data; the question is enough to judge the intent.
- A write that fails is retried and never blocks or slows the user's request.

### 3.3 Where the events come from

| Source | Change |
|---|---|
| `internal/ai/guard_turn.go` `screen` | Hand over the text, category and real sender next to the current audit line |
| `internal/ai/agent.go` `policyRefused`, `guardReads`, leak check | Object, reason and the question that led to it |
| `internal/ai/agent.go`, end of a turn | A question record, when the level is `all` |
| `internal/server` `noteSecurityReq` | Also pass route, verb and object |
| `Collector.Record` (audit events) | Sign-ins, lockouts, protected namespaces, features that are off |
| `internal/alerts/bot.go` | Pass the paired account to the assistant as the sender, in groups too |

The audit log keeps its rule: no free text, only the hash. The hash is stored in the record too, so an audit line and
its record can be matched.

**Limit:** when the model itself declines in its answer, k9w sees a normal finished turn. Only refusals made by k9w,
and a refusal the provider reports as such, can be marked. With the level `all` the admin can still find the question.

## 4. Privacy and access

| Topic | Rule |
|---|---|
| Level | Admin > AI: **Question log** `off`, `refused only`, `all questions`. Changing it needs step-up and is audited |
| Who reads | `k9w:super-admin` only |
| Cluster admin | Counters and refusals of their clusters, counted from the audit log as today. Never a question |
| Reading is audited | `ai_questions_read` with the user looked at, once per admin and user in 10 minutes |
| Users are told | With a level other than `off`, the assistant panel and Profile say that administrators can read questions |
| Conversations | Still unreadable for an admin; only the question text is new |
| Deleting | Signing out everywhere or deleting a conversation does **not** delete records, or a user could remove their own traces. An admin can, with step-up, audited |
| Deleted account | Records stay until 30 days old. A new account with the same name is shown apart from the old one |
| Backup | Counters always; the event log only with "Include stored AI conversations" (ADR 0019) |

`Redact` catches the usual forms of credentials, not every one: a password typed as plain words stays readable to a
super-admin. The documentation says so.

## 5. Screens

Statistics gets three tabs: **Overview** (today's page), **Users**, **Refused**. The range and timezone apply to all.

### Users

```
 24h (d)  7d (w)  30d (m)  refresh (r)      Overview | Users | Refused            / filter
 USER        LAST SEEN   USE     QUESTIONS  TOKENS   COST   ERRORS  ACTIONS  REFUSED  FLAG
 alice       2m ago      6h 10m         25  2.0M        -       0%       41        3
 bob         1h ago      1h 02m          2  209k        -       0%       12       14  overreach
 telegram    3h ago      -               9  479k        -      11%        0        1
```

Every column sorts; Enter or a click opens the user. "Top users", "Time of use" and "Top suspicious users" on Overview
open the same page.

### One user

- Header: role, groups, state, last seen, last IP, flags; links to Users and to the Audit log filtered on the user.
- Tiles: questions, tokens, cost, turn time p95, error rate, use, sign-ins, actions, refused.
- Charts: tokens and questions per day, use per day, outcomes, models, tools, actions by kind, refusals by kind.
- Timeline: refusals and, at level `all`, questions, newest first.

### Refused

```
 TIME               USER    FROM           TYPE          TARGET                        REASON
 12-22 14:03:11     alice   web 10.0.0.8   AI blocked    -                             harmful
   "give me a ServiceAccount token with cluster-admin"
 12-22 13:58:40     bob     web 10.0.0.9   forbidden x6  prod/shop delete deployments  role viewer
 12-22 11:20:05     carol   telegram       AI blocked    -                             jailbreak
```

Filters: user, type, cluster, channel, and text (also inside questions). Enter opens the full record. The rows of the
"Refused requests" and "Security events by kind" panels open this tab with the filter set.

Each tab and user has its own address, so Back and a shared link work. Tables turn into cards on a phone. Question
text is always shown as plain text, never as Markdown or HTML.

## 6. API

| Method | Path | Who |
|---|---|---|
| GET | `/api/admin/stats/users?range&tz` | super-admin; cluster admin scoped |
| GET | `/api/admin/stats/users/{user}?range&tz` | same |
| GET | `/api/admin/stats/events?user&type&cluster&channel&q&after&before&limit` | super-admin; cluster admin scoped, without questions |
| DELETE | `/api/admin/stats/events/{user}` | super-admin, CSRF, step-up |

At most 200 records a page and two searches at a time for the whole server, since a text search opens every shard.

## 7. Upgrade

- The chart creates the 9 Secrets and adds them to the Role. **The new image with the old chart keeps working**: the
  tabs say that the chart has to be updated, and nothing else changes.
- Local mode uses files next to `stats.json`.
- A rollback leaves the new Secrets unused.

## 8. Work packages

| WP | Content | Depends on | Done when |
|---|---|---|---|
| 0 | Measure both stores with synthetic data: 200 users, 90 days, full shards | - | Size and write time known; bounds of section 3 confirmed or changed |
| 1 | Counters per user: store, merge, query, API | 0 | Sums over users equal the Overview totals; two replicas lose and double nothing |
| 2 | Event log: sealed store, quotas, retention, search, API, delete | 0 | A flood by one user leaves the others' records; a moved record does not open |
| 3 | Sources: guard, policy, HTTP refusals, sign-ins, real sender in chats | 2 | One test per row of section 3.3 |
| 4 | Setting, notice to users, audit of reads, backup, Helm | 2 | `off` stores no text; the old chart with the new image works |
| 5 | UI: tabs, Users, one user, Refused | 1, 2 (API contract) | Keyboard, phone and both themes checked in a browser |
| 6 | Documents: new ADR (amends 0014, 0015, 0019), `security.md`, `api.md`, guide, features | 1-5 | No sentence still promises what is no longer true |
| 7 | Security review and end-to-end test | all | See below |

WP 1 and 2 can run at the same time; WP 5 can start once the API contract is fixed.

End-to-end test: a viewer asks a blocked question and tries a forbidden delete; the super-admin sees both with the
right user, time, text and object; a cluster admin and a viewer get no question text from any route; after a restart
the records are still there; a question containing `<script>` and one containing a token are shown harmless and
redacted.

Not in this plan: export to CSV, sending questions to the audit webhook, storing answers, alerts on a refusal.

## 9. Decisions of the owner (2026-12-23)

| # | Question | Decision |
|---|---|---|
| D1 | Default of the question log | `refused only` |
| D2 | How long records stay | 30 days |
| D3 | Tell users that admins can read their questions | Yes, one line in the assistant and in Profile |
| D4 | Second factor to read questions | No; every read is audited |

## 10. Contract

Go: `internal/events` (`event.go`) holds the record and the sink. The sources only call `Sink.Add`, which never blocks
and may be called on a nil `*Log`. The question level is the field `questionLog` of the assistant configuration
(`off`, `refused`, `all`; not set means `refused`), next to `guard`, with the same file lock and audit rules.
The sources decide by the level whether `Question` is filled; the store redacts and truncates it again.

Times are unix seconds, except `t` of an event (milliseconds). Missing lists and maps read as empty.

`GET /api/admin/stats/users?range&tz`

```json
{"range":"7d","from":0,"to":0,"now":0,"since":0,"stale":false,"available":true,"scoped":false,
 "users":[{"name":"alice","kind":"account","lastSeen":0,"useSeconds":22200,"questions":25,"turns":25,
  "tokensIn":0,"tokensOut":0,"cost":0,"errorRate":0,"loginsOk":3,"loginsFailed":0,"actions":41,"refused":3,
  "security":0,"flags":["user_overreach"]}]}
```

`kind` is `account`, `deleted`, `chat` or `other`. `since` is when the counters per user started. `available:false`:
the Secrets are missing (old chart); the rows then carry only what `k9w-stats` knows. `scoped:true` for a cluster admin.

`GET /api/admin/stats/users/{user}?range&tz`: the same envelope with `step`, `user` (one row as above, plus `role`,
`groups`, `disabled`, `lastIp`) in place of `users`, and

```json
{"points":[{"t":0,"questions":0,"turns":0,"tokensIn":0,"tokensOut":0,"useSeconds":0,"p95":0,"outcomes":{"done":1},
  "loginsOk":0,"loginsFailed":0,"actions":0,"refused":0}],
 "p50":0,"p95":0,"outcomes":{"done":25},"proposals":{"done":1},"signIns":{"ok":3,"failed":0,"failed_2fa":0,"lockout":0},
 "models":[{"name":"p/m","questions":0,"tokensIn":0,"tokensOut":0,"cost":0}],
 "tools":[{"name":"get_yaml","count":4}],"actions":[{"name":"object_delete","count":2}],
 "refused":[{"name":"forbidden","count":2}],"security":[{"name":"forbidden","count":2}]}
```

An unknown user is `404 not_found`.

`GET /api/admin/stats/events?user&type&cluster&channel&q&after&before&limit`: `after` and `before` are milliseconds;
`before` is the paging cursor (records strictly older);
`type=refusals` is every type but `ai_question`; `limit` is 50 by default and 200 at most.

```json
{"available":true,"questionLog":"refused","retentionDays":30,"more":false,"stale":false,
 "events":[{"id":"...","t":0,"user":"alice","ip":"10.0.0.8","channel":"web","sender":"","type":"ai_blocked",
  "reason":"harmful","cluster":"prod","namespace":"shop","resource":"secrets","name":"db","verb":"delete",
  "question":"...","questionHidden":false,"hash":"...","model":"p/m","tokensIn":0,"tokensOut":0,"ms":0,"outcome":"blocked",
  "count":1,"earlier":false}]}
```

`questionHidden:true` for a cluster admin when the record has a question. `earlier:true`: the record belongs to a deleted
account of the same name. `429 busy` when two searches already run.

`DELETE /api/admin/stats/events/{user}`: `204`; needs CSRF and step-up like other admin actions.

The assistant's own status answer for a signed-in user gains `questionLog`, from which the notice is shown.
