// The Backup section's calls (docs/api.md, "Backup"): export a backup, upload one for a preview,
// confirm the restore. Part of the section's chunk. Passphrases go out in the request and are
// kept nowhere.

import { ApiError, request } from "../../api";
import { withBase } from "../../base";

export const MIN_PASSPHRASE = 16;

export interface BackupInfo {
  mode: "local" | "in-cluster";
  namespace?: string;
  dir?: string;
  externalURL: string;
  /** What the admin types to confirm a restore: the namespace, or "restore" in local mode. */
  confirm: string;
  maxUpload: number;
  previewTTL: number;
  minPassphrase: number;
  /** A local installation also keeps the safety backup of a restore in its data directory. */
  safetyOnDisk: boolean;
  restoreLock?: { by: string; until: string };
  pending?: { token: string; expiresAt: string };
}

export interface Counts {
  users: number;
  admins: number;
  clusters: number;
  conversations: number;
  aiKeys: number;
}

export interface Summary extends Counts {
  mode: string;
  namespace?: string;
  dir?: string;
  externalURL?: string;
  version?: string;
  created?: string;
  /** The installation ID ("" or absent when unknown: an older k9w). */
  installation?: string;
  aiProviders: string[];
  settings: boolean;
}

export interface Preview {
  backup: Summary;
  current: Summary;
  parts: { name: string; action: "replace" | "clear" | "skip"; note?: string }[];
  warnings: string[];
  valuesDiff: string[];
  reach?: { id: string; name: string; ok: boolean; error?: string }[];
  /** Clusters of the backup that were not tested (at most 20 are, within 20 s). */
  reachNotChecked?: number;
  /** The backup was made by this installation: the same installation ID, and proof made with its keys. */
  sameInstallation: boolean;
  /** The backup names this installation but does not prove it (an older k9w did not sign its backups): treated as another one. */
  originUnproven?: boolean;
  /** The backup was made without the stored AI conversations: a restore deletes the current ones. */
  noConversations?: boolean;
  /** A safety backup, written by an earlier restore. */
  safety?: boolean;
  /** What the checks found in a damaged safety backup (only the CLI opens one). */
  problems?: string[];
  confirm: string;
  [k: string]: unknown;
}

export interface PreviewAnswer {
  token: string;
  expiresAt: string;
  file: { name: string; size: number; sha256: string };
  preview: Preview;
  /** Where the safety backup is also kept ("" when only downloaded). */
  safetyDir: string;
}

export const getBackupInfo = (o: { background?: boolean } = {}) => request<BackupInfo>("/api/admin/backup", o);

/** The file name of a Content-Disposition header, or a default. */
export function dispositionName(h: string | null, fallback: string): string {
  const m = h?.match(/filename="([^"]+)"/);
  return m?.[1] ?? fallback;
}

export async function exportBackup(passphrase: string, conversations: boolean): Promise<{ blob: Blob; name: string }> {
  const res = await request<Response>("/api/admin/backup/export", { method: "POST", body: { passphrase, conversations }, raw: true });
  const blob = await res.blob();
  return { blob, name: dispositionName(res.headers.get("Content-Disposition"), "k9w-backup.k9wb") };
}

/** Uploads a backup with its passphrase (the passphrase field first: the server reads them in order). */
export function previewBackup(file: File, passphrase: string): Promise<PreviewAnswer> {
  const form = new FormData();
  form.append("passphrase", passphrase);
  form.append("file", file, file.name);
  return request<PreviewAnswer>("/api/admin/backup/preview", { method: "POST", form });
}

export const cancelPreview = (token: string) => request<object>(`/api/admin/backup/preview/${encodeURIComponent(token)}`, { method: "DELETE" });

export interface RestoreOutcome {
  ok: boolean;
  /** No result line came: the connection ended; what happened is unknown here. */
  unknown?: boolean;
  written: string[];
  skipped?: string[];
  part?: string;
  message?: string;
  lockReleased: boolean;
  safety?: Blob;
  /** The server marked the safety backup complete ({"safetyDone"}). */
  safetyComplete?: boolean;
  safetyName: string;
  safetyPath?: string;
  safetySHA256?: string;
}

function fromBase64(s: string): Uint8Array {
  const bin = atob(s);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

/**
 * Reads the JSON lines of a restore: {"start"}, {"safety":"<base64>"}..., then {"done"} or
 * {"failed"}. The safety backup comes before anything is written.
 */
/** The safety backup, complete: the server sends {"safetyDone"} before it writes anything. */
export interface SafetyFile {
  blob: Blob;
  name: string;
  /** The server's SHA-256 of what it sent. */
  sha256: string;
}

export async function readRestore(res: Response, onProgress: (safetyBytes: number) => void, onSafety?: (s: SafetyFile) => void): Promise<RestoreOutcome> {
  const parts: Uint8Array<ArrayBuffer>[] = [];
  let got = 0;
  let name = "k9w-safety.k9wb";
  let path: string | undefined;
  let end: Partial<RestoreOutcome> | undefined;
  let ok = false;
  let safetyDone = false;
  const handle = (line: string) => {
    if (!line.trim()) return;
    const m = JSON.parse(line) as {
      start?: { name: string; path?: string };
      safety?: string;
      safetyDone?: { name?: string; size?: number; sha256?: string };
      done?: Partial<RestoreOutcome>;
      failed?: Partial<RestoreOutcome>;
    };
    if (m.start) {
      name = m.start.name;
      path = m.start.path;
    } else if (m.safety !== undefined) {
      const b = fromBase64(m.safety) as Uint8Array<ArrayBuffer>;
      parts.push(b);
      got += b.length;
      onProgress(got);
    } else if (m.safetyDone) {
      safetyDone = true;
      onSafety?.({ blob: new Blob(parts, { type: "application/octet-stream" }), name, sha256: m.safetyDone.sha256 ?? "" });
    } else if (m.done) {
      ok = true;
      end = m.done;
    } else if (m.failed) {
      end = m.failed;
    }
  };
  const reader = res.body?.getReader();
  const dec = new TextDecoder();
  let buf = "";
  try {
    for (;;) {
      if (!reader) break;
      const { done, value } = await reader.read();
      if (value) buf += dec.decode(value, { stream: true });
      let i: number;
      while ((i = buf.indexOf("\n")) >= 0) {
        handle(buf.slice(0, i));
        buf = buf.slice(i + 1);
      }
      if (done) break;
    }
    handle(buf);
  } catch {
    // the connection broke; end stays unset
  }
  const safety = parts.length ? new Blob(parts, { type: "application/octet-stream" }) : undefined;
  if (!end) {
    return { ok: false, unknown: true, written: [], lockReleased: false, safety, safetyComplete: safetyDone, safetyName: name, safetyPath: path, message: "the connection ended before the restore's result came" };
  }
  return { written: [], lockReleased: false, ...end, ok, safety, safetyComplete: safetyDone, safetyName: name, safetyPath: path || end.safetyPath || undefined };
}

export async function startRestore(token: string, confirm: string): Promise<Response> {
  return request<Response>("/api/admin/backup/restore", { method: "POST", body: { token, confirm }, raw: true });
}

/** Hands a file to the browser as a download. */
export function saveBlob(blob: Blob, name: string) {
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.rel = "noopener";
  a.style.display = "none";
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 60_000);
}

/** The SHA-256 of a blob in hex, or "" where the browser has no WebCrypto (plain http). */
export async function sha256Hex(blob: Blob): Promise<string> {
  if (!globalThis.crypto?.subtle) return "";
  const d = await crypto.subtle.digest("SHA-256", await blob.arrayBuffer());
  return [...new Uint8Array(d)].map((b) => b.toString(16).padStart(2, "0")).join("");
}

export interface Strength {
  /** 0: too short, 1: weak, 2: fair, 3: strong. */
  level: 0 | 1 | 2 | 3;
  text: string;
}

/**
 * A rough strength hint for a passphrase: its length against the kinds of characters in it,
 * less for long runs of one character or few distinct ones. Only a hint; the server checks the
 * length (at least 16 characters) and argon2id slows guessing down.
 */
export function strength(p: string): Strength {
  const chars = [...p];
  const n = chars.length;
  if (n === 0) return { level: 0, text: `at least ${MIN_PASSPHRASE} characters` };
  if (n < MIN_PASSPHRASE) return { level: 0, text: `${MIN_PASSPHRASE - n} more character${MIN_PASSPHRASE - n === 1 ? "" : "s"} needed` };
  let pool = 0;
  if (/[a-z]/.test(p)) pool += 26;
  if (/[A-Z]/.test(p)) pool += 26;
  if (/[0-9]/.test(p)) pool += 10;
  if (/[^A-Za-z0-9]/.test(p)) pool += 33;
  if (chars.some((c) => c.codePointAt(0)! > 0x7f)) pool += 100;
  let bits = n * Math.log2(Math.max(pool, 2));
  const distinct = new Set(chars).size;
  if (distinct < 8) bits = Math.min(bits, distinct * 6);
  if (/(.)\1{3,}/u.test(p)) bits *= 0.6;
  // A phrase of words: each common word is worth about 11 bits, whatever its letters.
  const words = p.trim().split(/\s+/).filter(Boolean).length;
  if (words >= 3) bits = Math.min(bits, Math.max(words * 11, bits * 0.6));
  const b = Math.round(bits);
  if (b < 60) return { level: 1, text: `weak (~${b} bits): add words or other characters` };
  if (b < 90) return { level: 2, text: `fair (~${b} bits)` };
  return { level: 3, text: `strong (~${b} bits)` };
}

/** The parts of a restore for people: the 16 conversation shards as one item. */
export function partsText(parts: string[]): string {
  const conv = parts.filter((p) => p.startsWith("conv-")).length;
  const out: string[] = [];
  for (const p of parts) {
    if (!p.startsWith("conv-")) out.push(p);
    else if (!out.some((x) => x.startsWith("conversations"))) out.push(`conversations (${conv} shard${conv === 1 ? "" : "s"})`);
  }
  return out.join(", ");
}

/** A byte count for people. */
export function sizeText(n: number): string {
  if (n >= 1 << 20) return `${(n / (1 << 20)).toFixed(1)} MiB`;
  if (n >= 1024) return `${Math.round(n / 1024)} KiB`;
  return `${n} B`;
}

/** After a restore the servers answer 503 until the lock is gone and they reloaded: waits until /api/me answers anything else (at most 2 minutes). */
export async function waitForServer(alive: () => boolean = () => true, wait: (ms: number) => Promise<void> = (ms) => new Promise((ok) => setTimeout(ok, ms))): Promise<void> {
  const start = Date.now();
  while (alive()) {
    try {
      const res = await fetch(withBase("/api/me"), { credentials: "same-origin", cache: "no-store", headers: { "X-K9w-Background": "1" } });
      if (res.status !== 503) break;
    } catch {
      // reloading
    }
    if (Date.now() - start > 120_000) break;
    await wait(2000);
  }
}

// ---- scheduled backups to object storage (docs/api.md, Appendix J) ----

/** A run that is going on (the shared entry's claim). */
export interface BucketClaim {
  id: string;
  trigger: "schedule" | "manual";
  slot?: string;
  by?: string;
  at: string;
  ttlSeconds: number;
}

/** A finished run. */
export interface BucketRun {
  id: string;
  trigger: "schedule" | "manual";
  slot?: string;
  by?: string;
  started: string;
  finished: string;
  ok: boolean;
  key?: string;
  bytes?: number;
  sha256?: string;
  error?: string;
  deleted?: number;
  pruneError?: string;
}

/** GET /api/admin/backup/bucket. Only `enabled` is there when the feature is not configured. */
export interface BucketStatus {
  enabled: boolean;
  endpoint?: string;
  bucket?: string;
  prefix?: string;
  credentials?: string;
  schedule?: string;
  keep?: number;
  conversations?: boolean;
  /** Public keys only. */
  recipients?: string[];
  nextRun?: string;
  running?: BucketClaim;
  last?: BucketRun;
  lastOK?: BucketRun;
  warning?: string;
}

export interface BucketObject {
  key: string;
  size: number;
  lastModified: string;
  kind: "scheduled" | "safety" | "other";
  version?: string;
}

export interface BucketObjects {
  bucket: string;
  prefix: string;
  objects: BucketObject[];
}

export interface BucketPreviewAnswer {
  key: string;
  sha256: string;
  /** For the restore: this login only, once, 10 minutes (docs/api.md J.5). */
  token: string;
  expiresAt: string;
  safetyPrefix: string;
  preview: Preview;
}

/** The answer of a restore from the bucket. */
export interface BucketRestored {
  written: string[];
  skipped: string[];
  lockReleased: boolean;
  safety: string;
  safetySHA256: string;
  /** Only when some recipients were left out of the safety backup. */
  safetyNote?: string;
}

export const getBucketStatus = (o: { background?: boolean } = {}) => request<BucketStatus>("/api/admin/backup/bucket", o);
export const getBucketObjects = (o: { background?: boolean } = {}) => request<BucketObjects>("/api/admin/backup/bucket/objects", o);
export const runBucketBackup = () => request<{ id: string; trigger: string; started: string }>("/api/admin/backup/bucket/run", { method: "POST" });
export const previewBucket = (key: string, identity: string) => request<BucketPreviewAnswer>("/api/admin/backup/bucket/preview", { method: "POST", body: { key, identity } });
export const restoreBucket = (key: string, identity: string, token: string, sha256: string, confirm: string) =>
  request<BucketRestored>("/api/admin/backup/bucket/restore", { method: "POST", body: { key, identity, token, sha256, confirm } });

const KEY_RE = /AGE-SECRET-KEY-1[QPZRY9X8GF2TVDW0S3JN54KHCE6MUA7L]{58}/g;

/**
 * The age secret keys in what was pasted: the key alone, or a whole identity file (comments and
 * all). A password field takes one line, so a pasted file arrives with its lines run together:
 * the keys are found by their shape. Empty when there is none.
 */
export function identityKeys(text: string): string[] {
  return [...new Set(text.match(KEY_RE) ?? [])];
}

/** The body's identity: the keys, one per line. */
export const identityText = (keys: string[]) => keys.join("\n");

/** The last part of an object key: the file name. */
export const keyName = (key: string) => key.slice(key.lastIndexOf("/") + 1);

/** The server's message of a refusal, with the wait it asks for (a 429 with Retry-After). */
export function refusalText(e: unknown, fallback: string): string {
  if (!(e instanceof ApiError)) return fallback;
  const wait = e.retryAfter && !/try again/.test(e.message) ? ` (try again in ${e.retryAfter} s)` : "";
  return `${e.message}${wait}`;
}

/** A restore that failed part way: the 500 body carries what was written and the safety backup. */
export interface BucketFailure {
  message: string;
  part?: string;
  written: string[];
  lockReleased: boolean;
  safety?: string;
  safetySHA256?: string;
  safetyNote?: string;
}

/** The failure of a restore that started, from its 500 `restore_failed` answer; undefined for any other error. */
export function bucketFailure(e: unknown): BucketFailure | undefined {
  if (!(e instanceof ApiError) || e.status !== 500) return undefined;
  const d = e.detail as { error?: unknown; message?: string; part?: string; written?: string[]; lockReleased?: boolean; safety?: string; safetySHA256?: string; safetyNote?: string } | undefined;
  if (!d || d.error !== "restore_failed") return undefined;
  return { message: d.message ?? e.message, part: d.part, written: d.written ?? [], lockReleased: !!d.lockReleased, safety: d.safety, safetySHA256: d.safetySHA256, safetyNote: d.safetyNote };
}

export type RunProgress = "waiting" | "running" | "ok" | "failed";

/** Where the manual run `id` is, from the status: its result is `last`, its claim `running`. */
export function runProgress(st: BucketStatus, id: string): RunProgress {
  if (st.last?.id === id) return st.last.ok ? "ok" : "failed";
  if (st.running?.id === id) return "running";
  return "waiting";
}

/** The bucket as people name it: s3://bucket/prefix. */
export const bucketURL = (st: { bucket?: string; prefix?: string }) => `s3://${st.bucket ?? ""}/${st.prefix ?? ""}`;
