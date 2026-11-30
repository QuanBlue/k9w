// Citing: the person selects text in the transcript and asks about it. The pure parts live here
// (quote formatting, caps, how a quoted message is split again for display); the floating button and
// the chips are in CiteChip.tsx. The quote travels as a Markdown blockquote at the top of the question,
// so the server needs nothing new: it is just text, screened like the rest of the message.

/** At most this many quotes are held for the next question. */
export const MAX_QUOTES = 3;
/** The raw text of all quotes together is cut to this many characters (the server accepts 2500 more than a question). */
export const MAX_QUOTE_CHARS = 2000;
/** The chip shows this much of a quote. */
export const CHIP_CHARS = 60;

/** A selection as one quote: control characters gone, lines trimmed, blank runs squeezed. */
export function cleanQuote(s: string): string {
  return s
    .replace(/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f]/g, "")
    .replace(/\r\n?/g, "\n")
    .split("\n")
    .map((l) => l.replace(/\s+$/, ""))
    .join("\n")
    .replace(/\n{3,}/g, "\n\n")
    .trim();
}

/** Text cut to n characters (by code point), with an ellipsis when it was cut. */
export function truncate(s: string, n: number): string {
  const cp = [...s];
  return cp.length <= n ? s : cp.slice(0, Math.max(0, n - 1)).join("").replace(/\s+$/, "") + "…";
}

/** Adds a quote to the held ones: nothing for empty text, duplicates and a full list. */
export function addQuote(list: readonly string[], text: string): { list: string[]; added: boolean; full: boolean } {
  const q = cleanQuote(text);
  if (!q) return { list: [...list], added: false, full: false };
  if (list.includes(q)) return { list: [...list], added: false, full: false };
  if (list.length >= MAX_QUOTES) return { list: [...list], added: false, full: true };
  return { list: [...list, q], added: true, full: false };
}

/** What a chip says: the first CHIP_CHARS characters on one line. */
export function chipText(q: string): string {
  return truncate(q.replace(/\s+/g, " ").trim(), CHIP_CHARS);
}

/** The quotes with the total capped at MAX_QUOTE_CHARS: each is cut to an equal share. */
export function capQuotes(quotes: readonly string[]): string[] {
  const clean = quotes.map(cleanQuote).filter(Boolean).slice(0, MAX_QUOTES);
  if (clean.length === 0) return [];
  const share = Math.floor(MAX_QUOTE_CHARS / clean.length);
  return clean.map((q) => truncate(q, share));
}

/** The message to send: each quote as a "> " blockquote, a blank line, then the question. */
export function formatQuotes(quotes: readonly string[], question: string): string {
  const qs = capQuotes(quotes);
  if (qs.length === 0) return question;
  const blocks = qs.map((q) =>
    q
      .split("\n")
      .map((l) => (l ? "> " + l : ">"))
      .join("\n"),
  );
  return blocks.join("\n\n") + "\n\n" + question;
}

/** A message split into the blockquote at its top and the rest; quote is "" when it has none. */
export function splitCite(text: string): { quote: string; rest: string } {
  if (!text.startsWith(">")) return { quote: "", rest: text };
  const lines = text.split("\n");
  let i = 0;
  const quoted: string[] = [];
  // A quote block ends at the first blank line that is not followed by another quote line.
  while (i < lines.length) {
    const l = lines[i]!;
    if (l.startsWith(">")) {
      quoted.push(l.replace(/^>\s?/, ""));
      i++;
    } else if (l === "" && lines[i + 1]?.startsWith(">")) {
      quoted.push("");
      i++;
    } else break;
  }
  while (i < lines.length && lines[i] === "") i++;
  const rest = lines.slice(i).join("\n");
  if (rest === "") return { quote: "", rest: text }; // only quotes: nothing to dim
  return { quote: quoted.join("\n").trim(), rest };
}

/** A selection of the page, as the floating button needs it. */
export interface Picked {
  text: string;
  /** Viewport coordinates of the end of the selection. */
  x: number;
  y: number;
}

/** The text selected inside root (every end of the selection must be in it), or null. */
export function pickSelection(root: Element | null | undefined, sel: Selection | null = typeof getSelection === "function" ? getSelection() : null): Picked | null {
  if (!root || !sel || sel.rangeCount === 0 || sel.isCollapsed) return null;
  const a = sel.anchorNode;
  const f = sel.focusNode;
  if (!a || !f || !root.contains(a) || !root.contains(f)) return null;
  const text = cleanQuote(sel.toString()).replace(/^›\s*/, "");
  if (!text) return null;
  const rects = sel.getRangeAt(0).getClientRects();
  const r = rects.length > 0 ? rects[rects.length - 1]! : sel.getRangeAt(0).getBoundingClientRect();
  return { text, x: r.right, y: r.bottom };
}
