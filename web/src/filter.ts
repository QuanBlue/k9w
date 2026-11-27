// k9s-style table filter: case-insensitive substring, a leading "!" inverts.

export interface ParsedFilter {
  needle: string;
  invert: boolean;
}

export function parseFilter(raw: string): ParsedFilter | null {
  let s = raw.trim();
  let invert = false;
  if (s.startsWith("!")) {
    invert = true;
    s = s.slice(1).trim();
  }
  if (s === "") return null;
  return { needle: s.toLowerCase(), invert };
}

/** `text` must already be lower-cased. */
export function matches(text: string, f: ParsedFilter | null): boolean {
  if (!f) return true;
  return text.includes(f.needle) !== f.invert;
}

export function filterKeys(order: readonly string[], text: ReadonlyMap<string, string>, raw: string): readonly string[] {
  const f = parseFilter(raw);
  if (!f) return order;
  return order.filter((k) => matches(text.get(k) ?? "", f));
}
