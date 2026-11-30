// The only "markdown" the assistant's answers get: paragraphs, "-" and "1." lists, fenced
// code blocks (``` or ~~~, also inside list items) and `inline code`. Nothing else is
// interpreted, and the result is a plain data tree that the view turns into text nodes:
// no HTML is ever parsed, no image or link is ever made (a URL is just text, so an answer
// cannot phone home through one).

import { visible } from "./safe";

export type Inline = { t: "text"; s: string } | { t: "code"; s: string } | { t: "b"; s: string };

export type Block =
  | { t: "p"; inl: Inline[] }
  /** `subs[i]` holds the blocks nested under item i (code blocks, paragraphs after a code block); absent when no item has any. */
  | { t: "ul"; items: Inline[][]; subs?: Block[][] }
  | { t: "ol"; start: number; items: Inline[][]; subs?: Block[][] }
  | { t: "code"; lang: string; text: string };

/** An opening fence: indent, marker (``` or ~~~), language. */
const FENCE = /^(\s*)(`{3,}|~{3,})\s*([\w+.-]*)\s*$/;
const BULLET = /^(\s*)-\s+(.*)$/;
const NUMBERED = /^(\s*)(\d{1,4})[.)]\s+(.*)$/;

/** `code` and **bold** spans on one line; an unmatched marker stays as typed. */
export function inline(s: string): Inline[] {
  const out: Inline[] = [];
  let i = 0;
  let text = "";
  const flush = () => {
    if (text) out.push({ t: "text", s: text });
    text = "";
  };
  while (i < s.length) {
    if (s[i] === "`") {
      const end = s.indexOf("`", i + 1);
      const nl = s.indexOf("\n", i + 1);
      if (end > i + 1 && (nl < 0 || end < nl)) {
        flush();
        out.push({ t: "code", s: s.slice(i + 1, end) });
        i = end + 1;
        continue;
      }
    }
    if (s[i] === "*" && s[i + 1] === "*") {
      const end = s.indexOf("**", i + 2);
      const nl = s.indexOf("\n", i + 2);
      const body = end > i + 2 ? s.slice(i + 2, end) : "";
      // Bold only wraps plain text on one line: no padding spaces, no backticks, no nesting.
      if (body && (nl < 0 || end < nl) && !body.includes("`") && !body.includes("*") && body === body.trim()) {
        flush();
        out.push({ t: "b", s: body });
        i = end + 2;
        continue;
      }
    }
    text += s[i];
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
function readFence(lines: string[], at: number, f: RegExpExecArray): { block: Block; end: number } {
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
    body.push(l.slice(k));
    i++;
  }
  return { block: { t: "code", lang: f[3] ?? "", text: body.join("\n") }, end: i };
}

/** The next line that is not blank, from index i. */
function nextFilled(lines: string[], i: number): string | undefined {
  while (i < lines.length && lines[i]!.trim() === "") i++;
  return lines[i];
}

interface Item {
  text: string;
  sub: Block[];
  /** Text lines after a code block, not yet a paragraph. */
  after: string[];
}

/** Parses an answer. A fence that is not closed yet (the answer is still streaming) runs to the end. */
export function parseBlocks(src: string): Block[] {
  const lines = visible(src).replace(/\r\n?/g, "\n").split("\n");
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
      const r = readFence(lines, i, f);
      blocks.push(r.block);
      i = r.end;
      continue;
    }
    const b = BULLET.exec(line);
    const n = b ? null : NUMBERED.exec(line);
    if (b || n) {
      flushPara();
      const ordered = !!n;
      const first = (b ? b[2] : n![3])!;
      const start = n ? Number(n[2]) : 1;
      const items: Item[] = [{ text: first, sub: [], after: [] }];
      const cur = () => items[items.length - 1]!;
      const settle = (it: Item) => {
        if (it.after.length) it.sub.push({ t: "p", inl: inline(it.after.join("\n")) });
        it.after = [];
      };
      // Indented lines continue the item (a fenced block among them is nested under it); a
      // line of the other kind or a blank line ends the list, except a blank line before an
      // indented fence.
      while (i + 1 < lines.length) {
        const next = lines[i + 1]!;
        const nb = BULLET.exec(next);
        const nn = nb ? null : NUMBERED.exec(next);
        const nf = FENCE.exec(next);
        if (!ordered && nb && nb[1]!.length < 2) (settle(cur()), items.push({ text: nb[2]!, sub: [], after: [] }));
        else if (ordered && nn && nn[1]!.length < 2) (settle(cur()), items.push({ text: nn[3]!, sub: [], after: [] }));
        else if (nf && nf[1]!.length >= 2) {
          settle(cur());
          const r = readFence(lines, i + 1, nf);
          cur().sub.push(r.block);
          i = r.end;
          continue;
        } else if (next.trim() === "") {
          const after = nextFilled(lines, i + 1);
          const af = after === undefined ? null : FENCE.exec(after);
          if (!(af && af[1]!.length >= 2)) break;
        } else if (/^\s{2,}\S/.test(next) && !nb && !nn) {
          if (cur().sub.length) cur().after.push(next.trim());
          else cur().text += "\n" + next.trim();
        } else break;
        i++;
      }
      for (const it of items) settle(it);
      const inl = items.map((it) => inline(it.text));
      const subs = items.some((it) => it.sub.length) ? { subs: items.map((it) => it.sub) } : {};
      blocks.push(ordered ? { t: "ol", start, items: inl, ...subs } : { t: "ul", items: inl, ...subs });
      continue;
    }
    if (line.trim() === "") flushPara();
    else para.push(line);
  }
  flushPara();
  return blocks;
}

/** The plain text of a paragraph's spans. */
function plain(inl: Inline[]): string {
  return inl.map((x) => x.s).join("");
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
