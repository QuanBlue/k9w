// The only "markdown" the assistant's answers get: paragraphs, "-" and "1." lists, fenced
// code blocks and `inline code`. Nothing else is interpreted, and the result is a plain
// data tree that the view turns into text nodes: no HTML is ever parsed, no image or
// link is ever made (a URL is just text, so an answer cannot phone home through one).

import { visible } from "./safe";

export type Inline = { t: "text"; s: string } | { t: "code"; s: string } | { t: "b"; s: string };

export type Block =
  | { t: "p"; inl: Inline[] }
  | { t: "ul"; items: Inline[][] }
  | { t: "ol"; start: number; items: Inline[][] }
  | { t: "code"; lang: string; text: string };

const FENCE = /^\s{0,3}```\s*([\w+.-]*)\s*$/;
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
    if (f) {
      flushPara();
      const body: string[] = [];
      i++;
      while (i < lines.length && !FENCE.test(lines[i]!)) body.push(lines[i++]!);
      blocks.push({ t: "code", lang: f[1] ?? "", text: body.join("\n") });
      continue;
    }
    const b = BULLET.exec(line);
    const n = b ? null : NUMBERED.exec(line);
    if (b || n) {
      flushPara();
      const ordered = !!n;
      const items: string[] = [(b ? b[2] : n![3])!];
      const start = n ? Number(n[2]) : 1;
      // Indented lines continue the item; a line of the other kind or a blank line ends the list.
      while (i + 1 < lines.length) {
        const next = lines[i + 1]!;
        const nb = BULLET.exec(next);
        const nn = nb ? null : NUMBERED.exec(next);
        if (!ordered && nb && nb[1]!.length < 2) items.push(nb[2]!);
        else if (ordered && nn && nn[1]!.length < 2) items.push(nn[3]!);
        else if (/^\s{2,}\S/.test(next) && !nb && !nn) items[items.length - 1] += "\n" + next.trim();
        else break;
        i++;
      }
      const inl = items.map(inline);
      blocks.push(ordered ? { t: "ol", start, items: inl } : { t: "ul", items: inl });
      continue;
    }
    if (line.trim() === "") flushPara();
    else para.push(line);
  }
  flushPara();
  return blocks;
}
