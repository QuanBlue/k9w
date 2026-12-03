// What to do when a save is refused because the object changed meanwhile (409):
// work on the YAML text of "base" (what the editor was loaded with), "mine"
// (the buffer) and "theirs" (the live object now). The server writes YAML
// deterministically (sorted keys, two-space indent), so lines compare.

/** The lines of text without the blocks whose first line matches start (and every
 * line below it that belongs to it, by indent). */
function without(text: string, section: "metadata" | null, start: RegExp, inside: RegExp): string[] {
  const out: string[] = [];
  let top = "";
  let skipping = false;
  for (const line of text.split("\n")) {
    if (skipping && inside.test(line)) continue;
    skipping = false;
    const m = /^([^\s-][^:]*):/.exec(line);
    if (m) top = m[1]!;
    if ((section === null || top === section) && start.test(line)) {
      skipping = true;
      continue;
    }
    out.push(line);
  }
  return out;
}

/** The text without the fields that change on every write. */
export function withoutNoise(text: string): string {
  const a = without(text, "metadata", /^ {2}(resourceVersion|generation):/, /^ {4}/).join("\n");
  return without(a, "metadata", /^ {2}managedFields:/, /^( {2}-| {3})/).join("\n");
}

const topStatus = /^status:/;
const nested = /^(\s|-|$)/;

/** The text without noise and without the top-level status: what the user edits. */
function editable(text: string): string {
  return without(withoutNoise(text), null, topStatus, nested).join("\n").replace(/\n+$/, "");
}

function statusBlock(text: string): string[] {
  const lines = text.split("\n");
  const i = lines.findIndex((l) => topStatus.test(l));
  if (i < 0) return [];
  let j = i + 1;
  while (j < lines.length && nested.test(lines[j]!) && lines[j] !== "") j++;
  return lines.slice(i, j);
}

/** The index of the metadata.resourceVersion line, -1 when there is none. */
function versionLine(lines: string[]): number {
  let top = "";
  return lines.findIndex((l) => {
    const m = /^([^\s-][^:]*):/.exec(l);
    if (m) top = m[1]!;
    return top === "metadata" && /^ {2}resourceVersion:/.test(l);
  });
}

/** text with the resourceVersion line of from, or null when either has none. */
export function withVersionOf(text: string, from: string): string | null {
  const src = from.split("\n");
  const out = text.split("\n");
  const i = versionLine(src);
  const j = versionLine(out);
  if (i < 0 || j < 0) return null;
  out[j] = src[i]!;
  return out.join("\n");
}

/** When only the status or bookkeeping fields changed between base and theirs (a
 * controller at work), the buffer moved onto theirs' version, which can be saved
 * without overwriting anything. Otherwise null: the person must decide. */
export function rebase(base: string, mine: string, theirs: string): string | null {
  if (editable(base) !== editable(theirs)) return null;
  let out = withVersionOf(mine, theirs);
  if (out === null) return null;
  const was = statusBlock(base).join("\n");
  const now = statusBlock(theirs).join("\n");
  if (was !== now) {
    // A status the user edited is theirs to decide about.
    const cur = statusBlock(out).join("\n");
    if (cur !== was || cur === "" || now === "") return null;
    out = out.replace(cur, () => now);
  }
  return out;
}

export interface DiffLine {
  /** " " both, "-" only in a, "+" only in b, "…" lines left out. */
  op: " " | "-" | "+" | "…";
  text: string;
}

const MAX_CELLS = 4_000_000;

/** A line diff of a and b with context lines around the changes. */
export function lineDiff(a: string, b: string, context = 3): DiffLine[] {
  const x = a.replace(/\n$/, "").split("\n");
  const y = b.replace(/\n$/, "").split("\n");
  let head = 0;
  while (head < x.length && head < y.length && x[head] === y[head]) head++;
  let tail = 0;
  while (tail < x.length - head && tail < y.length - head && x[x.length - 1 - tail] === y[y.length - 1 - tail]) tail++;
  const p = x.slice(head, x.length - tail);
  const q = y.slice(head, y.length - tail);
  const all: DiffLine[] = x.slice(0, head).map((text) => ({ op: " ", text }));
  const n = p.length;
  const m = q.length;
  // Longest common subsequence of the middle; a huge one is shown as replaced whole.
  const lcs = n * m <= MAX_CELLS ? new Uint32Array((n + 1) * (m + 1)) : null;
  const w = m + 1;
  if (lcs) {
    for (let i = n - 1; i >= 0; i--)
      for (let j = m - 1; j >= 0; j--) lcs[i * w + j] = p[i] === q[j] ? lcs[(i + 1) * w + j + 1]! + 1 : Math.max(lcs[(i + 1) * w + j]!, lcs[i * w + j + 1]!);
  }
  let i = 0;
  let j = 0;
  while (i < n || j < m) {
    if (lcs && i < n && j < m && p[i] === q[j]) {
      all.push({ op: " ", text: p[i]! });
      i++;
      j++;
    } else if (i < n && (j >= m || !lcs || lcs[(i + 1) * w + j]! >= lcs[i * w + j + 1]!)) {
      all.push({ op: "-", text: p[i++]! });
    } else {
      all.push({ op: "+", text: q[j++]! });
    }
  }
  for (const text of x.slice(x.length - tail)) all.push({ op: " ", text });

  const keep = new Array<boolean>(all.length).fill(false);
  all.forEach((l, k) => {
    if (l.op === " ") return;
    for (let c = Math.max(0, k - context); c <= Math.min(all.length - 1, k + context); c++) keep[c] = true;
  });
  const out: DiffLine[] = [];
  all.forEach((l, k) => {
    if (keep[k]) out.push(l);
    else if (out.length === 0 || out[out.length - 1]!.op !== "…") out.push({ op: "…", text: "" });
  });
  return out;
}
