// File transfer through a terminal tab (the ⬆ and ⬇ of the tab bar). The server copies the file
// into or out of the container of the terminal named by its session token (the term frame):
//   POST /api/terminal/{session}/upload?dir=<abs dir>&name=<file>   raw body → {path,size}
//   GET  /api/terminal/{session}/download?path=<abs path>           → the bytes
// An upload goes through XMLHttpRequest for its progress; a download is read as a stream (its
// size comes in X-K9w-File-Size). Both repeat once after a step-up, as the other writes do.

import { ApiError, csrfTokenNow, errorText, httpErrorText } from "../api";
import { withStepUp } from "../auth/stepup";
import { withBase } from "../base";

export interface Progress {
  loaded: number;
  /** Absent when the size is not known (a download without X-K9w-File-Size). */
  total?: number;
}

export interface UploadResult {
  path: string;
  size: number;
}

export interface TransferTarget {
  /** The session token of the terminal (term frame). */
  token: string;
  /** The cluster of the terminal ("default" for the primary one); the server reads it from the session. */
  cluster: string;
}

/** The directory an upload goes to unless the user types another. */
export const DEFAULT_UPLOAD_DIR = "/tmp";

const ABS_PATH = /^\/[^\u0000-\u001f\u007f]*$/;

/** "1.5 MiB". */
export function fmtBytes(n: number): string {
  if (n < 1024) return `${n} B`;
  const units = ["KiB", "MiB", "GiB"];
  let v = n / 1024;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v >= 10 || Number.isInteger(v) ? Math.round(v) : v.toFixed(1)} ${units[i]}`;
}

const TOO_LARGE = "File too large";

/** What a file over the limit is told, with the way out. */
export function tooLargeText(maxBytes: number, size?: number): string {
  const max = fmtBytes(maxBytes);
  const own = size === undefined ? "" : fmtBytes(size);
  // fmtBytes writes 1.0 for a size that is not exactly 1: that too reads as the limit itself.
  const is = !own ? "" : own.replace(".0 ", " ") === max ? ` (just over ${max})` : ` (${own})`;
  return `${TOO_LARGE}${is}. The limit is ${max} per file. Compress or split it, or ask an admin to raise the limit in Admin > Server.`;
}

/** Percent of a progress, or null when the total is not known. */
export function percent(p: Progress | null | undefined): number | null {
  if (!p || !p.total) return null;
  return Math.max(0, Math.min(100, Math.round((p.loaded / p.total) * 100)));
}

/** Why the path cannot be used, or "" for an absolute path. */
export function pathProblem(path: string, what: "directory" | "file"): string {
  if (!path.trim()) return `type the ${what === "directory" ? "directory" : "path of the file"}`;
  if (!ABS_PATH.test(path)) return `the ${what === "directory" ? "directory" : "path"} must be absolute (start with /)`;
  if (what === "file" && path.endsWith("/")) return "the path names a directory: add the file name";
  return "";
}

/** Why the server would refuse this file name (it checks the same), or "". */
export function nameProblem(name: string): string {
  if (!name) return "the file needs a name";
  if (name.includes("/")) return "the file name may not contain /";
  if (name.includes("\u0000")) return "the file name may not contain a NUL byte";
  if (name.includes("..")) return "the file name may not contain ..";
  if (new TextEncoder().encode(name).length > 255) return "the file name is longer than 255 bytes: rename the file";
  return "";
}

/** The file name of a path ("/var/log/app.log" → "app.log"), for the browser's download. */
export function baseName(path: string): string {
  const n = path.replace(/\/+$/, "").split("/").pop();
  return n || "download";
}

/** The cluster comes from the session token, so these routes take no X-K9w-Cluster header. */
function headersFor(write: boolean): Record<string, string> {
  const h: Record<string, string> = { Accept: "application/json" };
  if (write) {
    h["Content-Type"] = "application/octet-stream";
    const t = csrfTokenNow();
    if (t) h["X-CSRF-Token"] = t;
  }
  return h;
}

/** The error of an answer: {code,message} or k9w's {error:{code,message}}. */
export function errorOf(status: number, statusText: string, body: string): ApiError {
  let code = String(status);
  let message = "";
  let detail: unknown;
  let fromK9w = false;
  try {
    const v = JSON.parse(body) as { code?: unknown; message?: unknown; error?: { code?: unknown; message?: unknown } };
    detail = v;
    const e = v?.error && typeof v.error === "object" ? v.error : v;
    fromK9w = typeof e?.code === "string";
    if (typeof e?.code === "string") code = e.code;
    if (typeof e?.message === "string") message = e.message;
  } catch {
    // not JSON: the status text says it
  }
  return new ApiError(status, code, message || httpErrorText(status, statusText, fromK9w), undefined, detail);
}

const base = (token: string) => `/api/terminal/${encodeURIComponent(token)}`;

/** Tests swap the transport. */
export interface Transport {
  xhr: () => XMLHttpRequest;
  fetch: typeof fetch;
}
const transport: Transport = {
  xhr: () => new XMLHttpRequest(),
  fetch: (...a) => fetch(...a),
};
export function setTransportForTest(t: Partial<Transport> | undefined): void {
  transport.xhr = t?.xhr ?? (() => new XMLHttpRequest());
  transport.fetch = t?.fetch ?? ((...a) => fetch(...a));
}

function sendUpload(url: string, headers: Record<string, string>, body: Blob, onProgress?: (p: Progress) => void, signal?: AbortSignal): Promise<UploadResult> {
  return new Promise((resolve, reject) => {
    const x = transport.xhr();
    x.open("POST", url);
    x.withCredentials = true;
    for (const [k, v] of Object.entries(headers)) x.setRequestHeader(k, v);
    const onAbort = () => x.abort();
    signal?.addEventListener("abort", onAbort, { once: true });
    const done = () => signal?.removeEventListener("abort", onAbort);
    if (x.upload && onProgress) x.upload.onprogress = (e) => onProgress({ loaded: e.loaded, total: e.lengthComputable ? e.total : body.size });
    x.onload = () => {
      done();
      if (x.status >= 200 && x.status < 300) {
        try {
          const v = JSON.parse(x.responseText || "{}") as Partial<UploadResult>;
          resolve({ path: typeof v.path === "string" ? v.path : "", size: typeof v.size === "number" ? v.size : body.size });
        } catch {
          resolve({ path: "", size: body.size });
        }
        return;
      }
      reject(errorOf(x.status, x.statusText, x.responseText));
    };
    x.onerror = () => {
      done();
      reject(new ApiError(0, "network", "server unreachable"));
    };
    x.onabort = () => {
      done();
      reject(new ApiError(0, "aborted", "upload cancelled"));
    };
    x.send(body);
  });
}

/**
 * Uploads a file into the terminal's container, into dir. A file over maxBytes is refused here,
 * before a byte is sent.
 */
export async function uploadFile(
  t: TransferTarget,
  o: { dir: string; file: Blob; name: string; maxBytes: number; onProgress?: (p: Progress) => void; signal?: AbortSignal },
): Promise<UploadResult> {
  if (o.file.size > o.maxBytes) {
    throw new ApiError(413, "file_too_large", tooLargeText(o.maxBytes, o.file.size));
  }
  const dirProblem = pathProblem(o.dir, "directory");
  if (dirProblem) throw new ApiError(400, "bad_path", dirProblem);
  const badName = nameProblem(o.name);
  if (badName) throw new ApiError(400, "invalid_name", badName);
  const url = withBase(`${base(t.token)}/upload?dir=${encodeURIComponent(o.dir)}&name=${encodeURIComponent(o.name)}`);
  return withStepUp(() => sendUpload(url, headersFor(true), o.file, o.onProgress, o.signal), "upload a file");
}

/** The file name of a Content-Disposition header (filename*=UTF-8''<name>, else filename="<name>"), or "". */
export function fileNameOf(header: string | null | undefined): string {
  if (!header) return "";
  let name = "";
  const star = /filename\*\s*=\s*(?:UTF-8|utf-8)''([^;]+)/.exec(header);
  if (star) {
    try {
      name = decodeURIComponent(star[1]!.trim());
    } catch {
      name = "";
    }
  }
  if (!name) name = /filename\s*=\s*"([^"]*)"/.exec(header)?.[1] ?? /filename\s*=\s*([^;\s]+)/.exec(header)?.[1] ?? "";
  // A name only: never a path, never a control character.
  name = name.replace(/[\u0000-\u001f\u007f]/g, "").split(/[\/\\]/).pop() ?? "";
  return name === "." || name === ".." ? "" : name;
}

/**
 * Downloads a file of the terminal's container; the bytes come back as a Blob. onName gets the
 * file name the server gives (Content-Disposition), when it gives one.
 */
export async function downloadFile(
  t: TransferTarget,
  o: { path: string; onProgress?: (p: Progress) => void; onName?: (name: string) => void; signal?: AbortSignal },
): Promise<Blob> {
  const problem = pathProblem(o.path, "file");
  if (problem) throw new ApiError(400, "bad_path", problem);
  const url = withBase(`${base(t.token)}/download?path=${encodeURIComponent(o.path)}`);
  return withStepUp(async () => {
    let res: Response;
    try {
      res = await transport.fetch(url, { method: "GET", headers: headersFor(false), credentials: "same-origin", cache: "no-store", signal: o.signal });
    } catch {
      if (o.signal?.aborted) throw new ApiError(0, "aborted", "download cancelled");
      throw new ApiError(0, "network", "server unreachable");
    }
    if (!res.ok) throw errorOf(res.status, res.statusText, await res.text().catch(() => ""));
    const served = fileNameOf(res.headers.get("Content-Disposition"));
    if (served) o.onName?.(served);
    const len = Number(res.headers.get("X-K9w-File-Size") ?? res.headers.get("Content-Length"));
    const total = Number.isFinite(len) && len > 0 ? len : undefined;
    if (!res.body || typeof res.body.getReader !== "function") {
      const b = await res.blob();
      o.onProgress?.({ loaded: b.size, total: total ?? b.size });
      return b;
    }
    const reader = res.body.getReader();
    const parts: Uint8Array[] = [];
    let loaded = 0;
    o.onProgress?.({ loaded, total });
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      if (value) {
        parts.push(value);
        loaded += value.byteLength;
        o.onProgress?.({ loaded, total });
      }
    }
    return new Blob(parts as BlobPart[], { type: res.headers.get("Content-Type") ?? "application/octet-stream" });
  }, "download a file");
}

/** Hands a Blob to the browser as a download named name. */
export function saveBlob(blob: Blob, name: string): void {
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.rel = "noopener";
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 30_000);
}

/** What a failed transfer tells the user. */
export function transferErrorText(e: unknown, maxBytes?: number): string {
  if (!(e instanceof ApiError)) return errorText(e);
  switch (e.code) {
    case "file_too_large":
      return e.status === 413 && maxBytes !== undefined && !e.message.startsWith(TOO_LARGE) ? tooLargeText(maxBytes) : e.message;
    case "unknown_session":
      return "the terminal session is gone (it ended, or the server restarted): open the terminal again";
    case "not_found":
      return `not found in the container${e.message && e.message !== "HTTP 404" ? `: ${e.message}` : ""}`;
    case "length_required":
      return "the browser sent the file without its size: try again";
    case "invalid_name":
      return `the server refused the file name${e.message ? `: ${e.message}` : ""}`;
    case "invalid_path":
    case "bad_path":
      return `the server refused the path${e.message ? `: ${e.message}` : ""}`;
    case "incomplete_body":
      return "the upload was cut off before the end: try again";
    case "not_readable":
      return "the file cannot be read in the container (no permission, or it is not a regular file)";
    case "feature_disabled":
      return "file transfer is off on this server";
    case "namespace_protected":
      return "file transfer is not allowed in this protected namespace";
    case "forbidden":
      return "file transfer is not allowed for your role here";
    case "no_tools":
      return "the container image has no shell tools to copy files with (it needs sh and cat); use a debug container with a fuller image";
    case "write_failed":
      return `the file could not be written in the container${e.message ? `: ${e.message}` : ""}`;
    case "read_failed":
      return `the file could not be read in the container${e.message ? `: ${e.message}` : ""}`;
    case "too_many_transfers":
      return "too many file transfers at once (at most 3): wait for one to finish";
    case "exec_failed":
      return "the container did not answer (it may be restarting): try again";
    case "stepup_required":
      return "file transfer needs a recent two-factor verification (step-up cancelled)";
    case "aborted":
      return "cancelled";
    default:
      return e.message || errorText(e);
  }
}
