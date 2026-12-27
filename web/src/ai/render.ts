// The Markdown the assistant's answers get: paragraphs, headings (#..####), lists (-, *, +, 1.,
// nested, task lists), GFM tables, blockquotes, rules, fenced code blocks (``` or ~~~, also
// inside list items), and inline `code`, **bold**, *italic* / _italic_, ***both***,
// ~~strike~~, <u>underline</u> and [text](https://url). The result is a plain data tree that
// the view turns into text nodes and elements made by JSX: no HTML is ever parsed, no image is
// ever made, and a link is shown as its text and its address (never an <a>), so an answer
// cannot phone home through one.
//
// Underline: GFM has no underline (__x__ is bold). The one safe spelling is the literal pair
// <u>...</u> around text, parsed here as a token and drawn as a <u> element by the view; any
// other tag in the model's text stays literal text.

import { visible } from "./safe";

export type Inline =
  | { t: "text"; s: string }
  | { t: "code"; s: string }
  /** Bold made of plain text. */
  | { t: "b"; s: string }
  /** Bold, italic, strike and underline around more spans. */
  | { t: "strong" | "i" | "del" | "u"; c: Inline[] }
  /** Only http(s) targets. The view shows the address next to the text; it is not clickable. */
  | { t: "link"; c: Inline[]; url: string };

export type Align = "l" | "c" | "r" | null;
export type Tone = "ok" | "warn" | "err";
export interface Cell {
  inl: Inline[];
  /** A whole body cell that is a status word (Running, CrashLoopBackOff, ...) gets a colour. */
  tone?: Tone;
}

export type Block =
  | { t: "p"; inl: Inline[] }
  | { t: "h"; level: 1 | 2 | 3 | 4; inl: Inline[] }
  | { t: "hr" }
  /**
   * `subs[i]` holds the blocks nested under item i (code, paragraphs, nested lists, tables);
   * absent when no item has any. `checks[i]` is true/false for a task item (- [x]), null otherwise.
   */
  | { t: "ul"; items: Inline[][]; subs?: Block[][]; checks?: (boolean | null)[] }
  | { t: "ol"; start: number; items: Inline[][]; subs?: Block[][]; checks?: (boolean | null)[] }
  | { t: "code"; lang: string; text: string }
  | { t: "quote"; blocks: Block[] }
  /** `align` is final: a numeric column without a colon in the delimiter row is "r". `partial`: the table is still streaming in. */
  | { t: "table"; head: Cell[]; align: Align[]; rows: Cell[][]; partial?: boolean };

/** An opening fence: indent, marker (``` or ~~~), language. */
const FENCE = /^(\s*)(`{3,}|~{3,})\s*([\w+.-]*)\s*$/;
const BULLET = /^(\s*)[-*+]\s+(.*)$/;
const NUMBERED = /^(\s*)(\d{1,4})[.)]\s+(.*)$/;
const HEADING = /^ {0,3}(#{1,6})\s+(.*?)(?:\s+#+)?\s*$/;
const HR = /^ {0,3}([-*_])(?:\s*\1){2,}\s*$/;
const QUOTE = /^ {0,3}>/;
const LINK = /\[([^\]\n]+)\]\((https?:\/\/[^\s)]+)\)/y;
const ESCAPABLE = "*_~`[]<>#|";

const isWord = (c: string | undefined) => !!c && /[\p{L}\p{N}]/u.test(c);
const isSpace = (c: string | undefined) => c === undefined || /\s/.test(c);

/** The plain text of spans (no markers). */
export function plain(inl: Inline[]): string {
  return inl.map((x) => (x.t === "text" || x.t === "code" || x.t === "b" ? x.s : plain(x.c))).join("");
}

/**
 * The index of the closing delimiter run `delim` (exactly that many of its character, with a
 * non-space before it) on the same line, or -1. Code spans and escaped characters are skipped.
 */
function findCloser(s: string, from: number, delim: string): number {
  const c = delim[0]!;
  const n = delim.length;
  for (let k = from; k < s.length; k++) {
    const ch = s[k]!;
    if (ch === "\n") return -1;
    if (ch === "\\") {
      k++;
      continue;
    }
    if (ch === "`") {
      const e = s.indexOf("`", k + 1);
      const nl = s.indexOf("\n", k + 1);
      if (e > k && (nl < 0 || e < nl)) k = e;
      continue;
    }
    if (ch === c && k > from && s.startsWith(delim, k) && s[k - 1] !== c && s[k + n] !== c && !isSpace(s[k - 1])) {
      if (c === "_" && isWord(s[k + n])) continue;
      return k;
    }
  }
  return -1;
}

/** Spans on one line (a paragraph's lines are joined with "\n"); a marker that does not close stays as typed. */
export function inline(s: string, depth = 0): Inline[] {
  const out: Inline[] = [];
  let i = 0;
  let text = "";
  const flush = () => {
    if (text) out.push({ t: "text", s: text });
    text = "";
  };
  const bold = (body: string): Inline => {
    const c = inline(body, depth + 1);
    return c.length === 1 && c[0]!.t === "text" ? { t: "b", s: body } : { t: "strong", c };
  };
  while (i < s.length) {
    const ch = s[i]!;
    if (ch === "\\" && i + 1 < s.length && ESCAPABLE.includes(s[i + 1]!)) {
      text += s[i + 1];
      i += 2;
      continue;
    }
    if (ch === "`") {
      const end = s.indexOf("`", i + 1);
      const nl = s.indexOf("\n", i + 1);
      if (end > i + 1 && (nl < 0 || end < nl)) {
        flush();
        out.push({ t: "code", s: s.slice(i + 1, end) });
        i = end + 1;
        continue;
      }
    }
    if (depth < 4) {
      if (ch === "<" && s.startsWith("<u>", i)) {
        const end = s.indexOf("</u>", i + 3);
        const nl = s.indexOf("\n", i + 3);
        if (end > i + 3 && (nl < 0 || end < nl)) {
          flush();
          out.push({ t: "u", c: inline(s.slice(i + 3, end), depth + 1) });
          i = end + 4;
          continue;
        }
      }
      if (ch === "[" && s[i - 1] !== "!") {
        LINK.lastIndex = i;
        const m = LINK.exec(s);
        if (m) {
          flush();
          out.push({ t: "link", c: inline(m[1]!, depth + 1), url: m[2]! });
          i += m[0].length;
          continue;
        }
      }
      if (ch === "*" || ch === "_" || ch === "~") {
        let n = 1;
        while (s[i + n] === ch) n++;
        const ok = ch === "~" ? n === 2 : n <= 3 && (ch !== "_" || !isWord(s[i - 1]));
        if (ok && !isSpace(s[i + n])) {
          const j = findCloser(s, i + n, ch.repeat(n));
          if (j > i + n) {
            const body = s.slice(i + n, j);
            flush();
            if (ch === "~") out.push({ t: "del", c: inline(body, depth + 1) });
            else if (n === 1) out.push({ t: "i", c: inline(body, depth + 1) });
            else if (n === 2) out.push(bold(body));
            else out.push({ t: "i", c: [bold(body)] });
            i = j + n;
            continue;
          }
        }
        text += s.slice(i, i + n);
        i += n;
        continue;
      }
    }
    text += ch;
    i++;
  }
  flush();
  return out;
}

/**
 * Reads the body of a fence whose opening line is lines[at]. Returns the code block and the
 * index of the closing line (or the last line when the fence is not closed: the answer is
 * still streaming, so it runs to the end). The closer is the same marker, at least as long.
 */
function readFence(lines: string[], at: number, f: RegExpExecArray, endings?: string[]): { block: Block; end: number } {
  const indent = f[1]!.length;
  const marker = f[2]!;
  const closer = new RegExp("^\\s*" + (marker[0] === "`" ? "`" : "~") + "{" + marker.length + ",}\\s*$");
  const body: string[] = [];
  let i = at + 1;
  while (i < lines.length && !closer.test(lines[i]!)) {
    // The fence's own indent is not part of the code.
    const l = lines[i]!;
    let k = 0;
    while (k < indent && k < l.length && (l[k] === " " || l[k] === "\t")) k++;
    if (i > at + 1) body.push(endings?.[i - 1] ?? "\n");
    body.push(l.slice(k));
    i++;
  }
  return { block: { t: "code", lang: f[3] ?? "", text: body.join("") }, end: i };
}

// ---- tables ----

/** Cells of a table row. `\|` and a `|` inside a code span do not split. */
export function splitRow(line: string): string[] {
  let s = line.trim();
  if (s.startsWith("|")) s = s.slice(1);
  const cells: string[] = [];
  let cur = "";
  let closed = false;
  for (let i = 0; i < s.length; i++) {
    const c = s[i]!;
    closed = false;
    if (c === "\\" && s[i + 1] === "|") {
      cur += "|";
      i++;
    } else if (c === "`") {
      const e = s.indexOf("`", i + 1);
      if (e > i + 1) {
        cur += s.slice(i, e + 1).replace(/\\\|/g, "|");
        i = e;
      } else cur += c;
    } else if (c === "|") {
      cells.push(cur.trim());
      cur = "";
      closed = true;
    } else cur += c;
  }
  if (!closed || cur.trim() !== "") cells.push(cur.trim());
  return cells;
}

const DELIM = /^\s*\|?\s*:?-+:?\s*(?:\|\s*:?-+:?\s*)*\|?\s*$/;
const isDelim = (l: string) => l.includes("|") && DELIM.test(l);
const NUM = /^[~≈<>≥≤+-]?\s*\d[\d.,_]*\s*(?:%|[a-zA-Zµ]{0,3})$/;

const TONES: [Tone, RegExp][] = [
  ["ok", /^(running|ready|active|bound|succeeded|completed|healthy|available)$/i],
  ["err", /^(error|failed|failing|crashloopbackoff|oomkilled|imagepullbackoff|errimagepull|evicted|notready|unhealthy|createcontainerconfigerror)$/i],
  ["warn", /^(pending|containercreating|terminating|waiting|init:\S+|podinitializing|progressing)$/i],
];
/** Subtle status colouring: only a cell that is entirely one status word, never prose. */
function toneOf(inl: Inline[]): Tone | undefined {
  const w = plain(inl).trim();
  return TONES.find(([, re]) => re.test(w))?.[0];
}

function mkCell(src: string, status: boolean): Cell {
  const inl = inline(src);
  const tone = status ? toneOf(inl) : undefined;
  return tone ? { inl, tone } : { inl };
}

/** A table starting at lines[i], or null. Returns the block and the last line it used. */
function readTable(lines: string[], i: number): { block: Block; end: number } | null {
  const head = lines[i]!;
  const hc = splitRow(head);
  const onlyBlankAfter = (k: number) => lines.slice(k + 1).every((l) => l.trim() === "");
  const d = lines[i + 1];
  let align: Align[];
  let partial = false;
  let end = i + 1;
  const arriving = () => {
    align = hc.map(() => null);
    partial = true;
  };
  if (d !== undefined && isDelim(d)) {
    const dc = splitRow(d);
    if (dc.length === hc.length) align = dc.map((c) => (c.startsWith(":") ? (c.endsWith(":") ? "c" : "l") : c.endsWith(":") ? "r" : null));
    else if (dc.length < hc.length && onlyBlankAfter(i + 1)) arriving(); // the delimiter row is still being typed
    else return null;
  } else if (d !== undefined && d.trim() !== "" && onlyBlankAfter(i + 1) && /^\s*\|[\s:|-]*$/.test(d) && head.trim().startsWith("|")) {
    arriving();
  } else if ((d === undefined || d.trim() === "") && onlyBlankAfter(i) && head.trim().startsWith("|") && hc.length >= 2) {
    // only the header so far
    arriving();
    end = i;
  } else return null;
  const rows: string[][] = [];
  if (!partial) {
    let j = i + 2;
    while (j < lines.length && lines[j]!.trim() !== "" && lines[j]!.includes("|") && !FENCE.test(lines[j]!)) {
      rows.push(splitRow(lines[j]!));
      end = j;
      j++;
    }
  }
  const n = hc.length;
  const body = rows.map((r) => Array.from({ length: n }, (_, k) => mkCell(r[k] ?? "", true)));
  const resolved = align!.map((a, k) => {
    if (a) return a;
    const col = rows.map((r) => plain(inline(r[k] ?? "")).trim()).filter((x) => x !== "");
    return col.length > 0 && col.every((x) => NUM.test(x)) ? ("r" as const) : null;
  });
  const block: Block = { t: "table", head: hc.map((c) => mkCell(c, false)), align: resolved, rows: body };
  if (partial) block.partial = true;
  return { block, end };
}

// ---- blocks ----

const leading = (l: string) => /^[ \t]*/.exec(l)![0].length;

/** A line that starts a block of its own (it ends the text of a list item). */
function startsBlock(l: string): boolean {
  return FENCE.test(l) || BULLET.test(l) || NUMBERED.test(l) || HEADING.test(l) || HR.test(l) || QUOTE.test(l) || /^\s*\|/.test(l);
}

function parseLines(lines: string[], endings?: string[]): Block[] {
  const blocks: Block[] = [];
  let para: string[] = [];
  const flushPara = () => {
    if (para.length) blocks.push({ t: "p", inl: inline(para.join("\n")) });
    para = [];
  };
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]!;
    const f = FENCE.exec(line);
    if (f && f[1]!.length <= 3) {
      flushPara();
      const r = readFence(lines, i, f, endings);
      blocks.push(r.block);
      i = r.end;
      continue;
    }
    if (line.trim() === "") {
      flushPara();
      continue;
    }
    const h = HEADING.exec(line);
    if (h) {
      flushPara();
      blocks.push({ t: "h", level: Math.min(h[1]!.length, 4) as 1 | 2 | 3 | 4, inl: inline(h[2]!) });
      continue;
    }
    if (HR.test(line)) {
      flushPara();
      blocks.push({ t: "hr" });
      continue;
    }
    if (QUOTE.test(line)) {
      flushPara();
      const inner: string[] = [];
      const start = i;
      while (i < lines.length && QUOTE.test(lines[i]!)) inner.push(lines[i++]!.replace(/^ {0,3}>\s?/, ""));
      blocks.push({ t: "quote", blocks: parseLines(inner, endings?.slice(start, i)) });
      i--;
      continue;
    }
    if (line.includes("|")) {
      const tb = readTable(lines, i);
      if (tb) {
        flushPara();
        blocks.push(tb.block);
        i = tb.end;
        continue;
      }
    }
    if (BULLET.test(line) || NUMBERED.test(line)) {
      flushPara();
      i = readList(lines, i, blocks, endings);
      continue;
    }
    para.push(line);
  }
  flushPara();
  return blocks;
}

interface Item {
  text: string;
  check: boolean | null;
  body: string[];
  endings: string[];
}

/** Reads the list that starts at lines[at] into `blocks`; returns the index of its last line. */
function readList(lines: string[], at: number, blocks: Block[], endings?: string[]): number {
  const first = lines[at]!;
  const fb = BULLET.exec(first);
  const fn = fb ? null : NUMBERED.exec(first);
  const ordered = !!fn;
  const base = (fb ? fb[1] : fn![1])!.length;
  const start = fn ? Number(fn[2]) : 1;
  const marker = (l: string): { indent: number; text: string } | null => {
    const m = ordered ? NUMBERED.exec(l) : BULLET.exec(l);
    return m ? { indent: m[1]!.length, text: ordered ? m[3]! : m[2]! } : null;
  };
  const mkItem = (text: string): Item => {
    const t = /^\[( |x|X)\](?:\s+(.*))?$/.exec(text);
    return { text: t ? t[2] ?? "" : text, check: t ? t[1] !== " " : null, body: [], endings: [] };
  };
  const appendBody = (item: Item, line: string, index: number) => {
    item.body.push(line);
    if (endings) item.endings.push(endings[index] ?? "\n");
  };
  const items: Item[] = [mkItem(marker(first)!.text)];
  // Lines indented to the item's text belong to it (nested lists, fences, tables, paragraphs).
  const cut = base + 2;
  let i = at;
  while (i + 1 < lines.length) {
    const next = lines[i + 1]!;
    const cur = items[items.length - 1]!;
    if (next.trim() === "") {
      let k = i + 1;
      while (k < lines.length && lines[k]!.trim() === "") k++;
      if (k >= lines.length) break;
      const nl = lines[k]!;
      const m = marker(nl);
      if (m && m.indent <= base + 1 && !HR.test(nl)) {
        items.push(mkItem(m.text));
      } else if (leading(nl) >= cut) {
        for (let q = i + 1; q < k; q++) appendBody(cur, endings ? lines[q]!.slice(cut) : "", q);
        appendBody(cur, nl.slice(cut), k);
      } else break;
      i = k;
      continue;
    }
    const m = marker(next);
    if (m && m.indent <= base + 1 && !HR.test(next)) items.push(mkItem(m.text));
    else if (leading(next) >= cut) appendBody(cur, next.slice(cut), i + 1);
    else break;
    i++;
  }
  const inl: Inline[][] = [];
  const subs: Block[][] = [];
  for (const it of items) {
    // Plain lines right under the item's first line continue its text; the rest are blocks.
    let k = 0;
    const text = [it.text];
    while (k < it.body.length && it.body[k]!.trim() !== "" && !startsBlock(it.body[k]!)) text.push(it.body[k++]!.trim());
    inl.push(inline(text.join("\n")));
    subs.push(parseLines(it.body.slice(k), endings ? it.endings.slice(k) : undefined));
  }
  const extra = {
    ...(subs.some((s) => s.length) ? { subs } : {}),
    ...(items.some((it) => it.check !== null) ? { checks: items.map((it) => it.check) } : {}),
  };
  blocks.push(ordered ? { t: "ol", start, items: inl, ...extra } : { t: "ul", items: inl, ...extra });
  return i;
}

/** Parses an answer. A fence or table that is not finished yet (the answer is still streaming) is drawn as far as it goes. */
export function parseBlocks(src: string, { preserveFenceLineEndings = false } = {}): Block[] {
  const text = visible(src);
  if (!preserveFenceLineEndings) return parseLines(text.split(/\r\n?|\n/));
  const parts = text.split(/(\r\n?|\n)/);
  return parseLines(parts.filter((_, i) => i % 2 === 0), parts.filter((_, i) => i % 2 === 1));
}

/**
 * A finished answer that ends by asking the person something: its last paragraph ends with
 * "?". Returns the answer without that paragraph and the paragraph itself (null when the
 * answer does not end with a question). The question is a callout in the view, so it is
 * obvious that the assistant is waiting.
 */
export function splitQuestion(blocks: Block[]): { rest: Block[]; ask: Inline[] | null } {
  const last = blocks[blocks.length - 1];
  if (last && last.t === "p" && /[?？][)"'”’*_\s]*$/.test(plain(last.inl))) return { rest: blocks.slice(0, -1), ask: last.inl };
  return { rest: blocks, ask: null };
}
