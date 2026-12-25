// Text files dropped on the assistant (or picked, or pasted): read here in the browser, checked,
// cut to what a message can carry and sent with the next question. The checks for key material are
// the server's (internal/ai/files.go), run here first so that such a file never leaves the browser;
// the server checks again and hides what looks secret before the model or the store has the text.

import type { ClientFile } from "./wire";

export const MAX_FILES = 3;
/** What the files of one message may take in it, counted as JSON. */
export const MAX_FILE_BYTES = 32 * 1024;
/** Bigger files are not read at all. */
export const MAX_READ_BYTES = 20 * 1024 * 1024;

const KEY_FILE = /^id_(rsa|dsa|ecdsa|ed25519)|\.(pem|key|p12|pfx|jks|keystore|kdbx|ppk|asc|gpg|kubeconfig|ovpn)$|^kubeconfig|^\.?(pgpass|netrc|htpasswd|my\.cnf|git-credentials|dockerconfigjson)$/i;
const PRIVATE_KEY = /-----(BEGIN|END) [A-Z0-9 ]*PRIVATE KEY|PuTTY-User-Key-File/;
const KUBECONFIG = /["']?\bclient-key-data["']?\s*:|^\s*["']?current-context["']?\s*:/m;
const SECRET_KIND = /(^|[{,])[\s-]*["']?kind["']?\s*:\s*["']?Secret["']?\s*(#.*)?($|[,}])/m;
// eslint-disable-next-line no-control-regex
const BINARY = /[\x00-\x08\x0b\x0e-\x1a\x1c-\x1f\x7f-\x9f]/;

/** Why a file may not be sent, or "". */
export function fileRefusal(name: string, text: string): string {
  if (KEY_FILE.test(name)) return "looks like a key or credentials file: not attached. Paste only the part you want to ask about, without the secret";
  if (PRIVATE_KEY.test(text)) return "holds a private key: not attached. Remove the key from the file first";
  if (KUBECONFIG.test(text)) return "looks like a kubeconfig: not attached, because it gives access to a cluster";
  if (SECRET_KIND.test(text)) return "holds a Kubernetes Secret: not attached. Remove the Secret from the file first";
  if (BINARY.test(text)) return "is not a plain text file";
  return "";
}

/** The text of a file: UTF-8, or UTF-16 with its byte order mark (Windows); null when it is neither. */
export function decodeFile(buf: ArrayBuffer): string | null {
  const b = new Uint8Array(buf);
  const enc = b[0] === 0xff && b[1] === 0xfe ? "utf-16le" : b[0] === 0xfe && b[1] === 0xff ? "utf-16be" : "utf-8";
  try {
    return new TextDecoder(enc, { fatal: true }).decode(b);
  } catch {
    return null;
  }
}

const enc = new TextEncoder();
/** The bytes a text takes inside the JSON of a message. */
export const jsonBytes = (s: string): number => enc.encode(JSON.stringify(s)).length;

/** The longest run of whole lines from the start (or the end) that takes at most `max` bytes. */
function lines(ls: string[], max: number, fromEnd: boolean): string[] {
  let n = 0;
  let i = 0;
  for (; i < ls.length; i++) {
    n += jsonBytes(ls[fromEnd ? ls.length - 1 - i : i]!);
    if (n > max) break;
  }
  return fromEnd ? ls.slice(ls.length - i) : ls.slice(0, i);
}

/**
 * A text cut to `max` bytes: the first third and the end (where a log has its error), whole lines,
 * with a line that says how much is missing. null when not even that fits.
 */
export function cutFile(text: string, max: number): { text: string; cut: boolean } | null {
  if (jsonBytes(text) <= max) return { text, cut: false };
  const ls = text.split("\n");
  const room = max - 80;
  const head = lines(ls, Math.floor(room / 3), false);
  const tail = lines(ls.slice(head.length), room - Math.floor(room / 3), true);
  if (head.length + tail.length === 0) return null;
  const gone = ls.length - head.length - tail.length;
  return { text: [...head, `[... ${gone} lines left out ...]`, ...tail].join("\n"), cut: true };
}

/** A file held for the next question. */
export interface HeldFile {
  name: string;
  /** All of it, already checked; cut when it is sent. */
  text: string;
}

/** Reads one file; `error` says why it is not attached. */
export async function readFile(f: File, folder?: boolean): Promise<{ file: HeldFile } | { error: string }> {
  if (folder) return { error: `${f.name} is a folder: drop files` };
  if (KEY_FILE.test(f.name)) return { error: `${f.name} ${fileRefusal(f.name, "")}` };
  if (f.size > MAX_READ_BYTES) return { error: `${f.name} is too large (at most ${MAX_READ_BYTES / 1024 / 1024} MB): attach a part of it` };
  let text: string | null;
  try {
    text = decodeFile(await f.arrayBuffer());
  } catch {
    return { error: `${f.name} cannot be read` };
  }
  if (text === null) return { error: `${f.name} is not a plain text file` };
  if (!text.trim()) return { error: `${f.name} is empty` };
  const why = fileRefusal(f.name, text);
  return why ? { error: `${f.name} ${why}` } : { file: { name: f.name, text } };
}

/** The files as they go in the message: each gets an equal share, a small one leaves its rest to the others. */
export function filesToSend(held: readonly HeldFile[]): (ClientFile & { cut: boolean })[] | null {
  let left = MAX_FILE_BYTES;
  const out = new Map<HeldFile, { text: string; cut: boolean }>();
  [...held]
    .sort((a, b) => a.text.length - b.text.length)
    .forEach((f, i) => {
      const c = cutFile(f.text, Math.floor(left / (held.length - i)));
      if (!c) return;
      left -= jsonBytes(c.text);
      out.set(f, c);
    });
  return out.size === held.length ? held.map((f) => ({ name: f.name, ...out.get(f)! })) : null;
}

/** "1.2 KB" */
export const sizeLabel = (n: number): string => (n < 1024 ? `${n} B` : n < 1024 * 1024 ? `${(n / 1024).toFixed(1)} KB` : `${(n / 1024 / 1024).toFixed(1)} MB`);
export const textBytes = (s: string): number => enc.encode(s).length;
