// Colours of the user guide: what a piece of inline code or a table cell is (a key, a command,
// a value, a resource) decides its class. Pure, so tests can pin the rules.

export type Kind = "key" | "cmd" | "val" | "res" | "sep";

const KEY_NAME = /^(esc|enter|return|tab|space|backspace|delete|del|home|end|pgup|pgdn|pageup|pagedown|exit|up|down|left|right|ctrl-\S+|shift-\S+|alt-\S+|f\d{1,2})$/i;

/** The kind of one word (no spaces): ":rbac" is a command, "Esc" and "shift-n" are keys. */
export function classify(tok: string): Kind {
  const t = tok.replace(/[,;.]+$/, "");
  if (t === "") return "sep";
  if (/^:\S/.test(t)) return "cmd";
  if (KEY_NAME.test(t) || /^[←→↑↓]$/.test(t) || /^\d(-\d)?$/.test(t) || /^\S$/.test(t)) return "key";
  if (/^--?[a-z]/i.test(t) || t.includes("=") || /^<.+>$/.test(t) || /^\d+(\.\d+)?(ms|s|m|h|%)?$/.test(t) || /^(["']).*\1$/.test(t)) return "val";
  return "res";
}

export interface Part {
  text: string;
  kind: Kind | "gap";
}

/**
 * Splits a table cell or an inline code span into its words with their kinds; the white space
 * between them is kept as "gap". A lone "/" between words is a separator, but a cell that is only
 * "/" is the key.
 */
export function parts(text: string): Part[] {
  const words = text.split(/(\s+)/).filter((w) => w !== "");
  const lone = words.filter((w) => !/^\s+$/.test(w)).length === 1;
  return words.map((w) => {
    if (/^\s+$/.test(w)) return { text: w, kind: "gap" as const };
    if (w === "/" || w === "or") return { text: w, kind: lone ? ("key" as const) : ("sep" as const) };
    return { text: w, kind: classify(w) };
  });
}
