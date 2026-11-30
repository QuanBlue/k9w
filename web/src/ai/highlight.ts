// Light syntax colouring for fenced code: a handful of token rules per language, tried in
// order at each position. It only splits text into [kind, text] pieces; the view draws each
// piece as a text node in a <span>, so nothing here can produce markup.

export type Kind = "c" | "s" | "n" | "k" | "key" | "cmd" | "v" | "flag";
export interface Tok {
  /** Absent for plain text. */
  k?: Kind;
  s: string;
}

type Rule = [Kind, RegExp];
const sticky = (src: string, flags = "") => new RegExp(src, "y" + flags);

const YAML: Rule[] = [
  ["c", sticky("(?<=^|\\s)#.*", "m")],
  ["key", sticky("(?<=^[ \\t-]*)[A-Za-z_][\\w./-]*(?=:(?:\\s|$))", "m")],
  ["s", sticky("\"(?:[^\"\\\\\\n]|\\\\.)*\"|'[^'\\n]*'")],
  ["n", sticky("(?<![\\w.-])(?:-?\\d+(?:\\.\\d+)?|true|false|null)(?![\\w.-])")],
];

const JSON_: Rule[] = [
  ["key", sticky("\"(?:[^\"\\\\\\n]|\\\\.)*\"(?=\\s*:)")],
  ["s", sticky("\"(?:[^\"\\\\\\n]|\\\\.)*\"")],
  ["n", sticky("-?\\d+(?:\\.\\d+)?(?:[eE][+-]?\\d+)?|\\b(?:true|false|null)\\b")],
];

const SH: Rule[] = [
  ["c", sticky("(?<=^|\\s)#.*", "m")],
  ["s", sticky("\"(?:[^\"\\\\]|\\\\[\\s\\S])*\"|'[^']*'")],
  ["v", sticky("\\$(?:\\{[^}\\n]*\\}|\\w+|[@#?$!*])")],
  ["flag", sticky("(?<=\\s)--?[A-Za-z][\\w-]*")],
  ["k", sticky("\\b(?:if|then|else|elif|fi|for|do|done|while|case|esac|in|function|export|return)\\b")],
  ["cmd", sticky("(?<=^[ \\t]*(?:\\$ )?|[|&;]\\s*|\\$\\(\\s*)[A-Za-z_./][\\w./-]*", "m")],
];

const GO: Rule[] = [
  ["c", sticky("//.*|/\\*[\\s\\S]*?\\*/")],
  ["s", sticky("\"(?:[^\"\\\\\\n]|\\\\.)*\"|`[^`]*`|'(?:[^'\\\\\\n]|\\\\.)+'")],
  ["k", sticky("\\b(?:break|case|chan|const|continue|default|defer|else|fallthrough|for|func|go|goto|if|import|interface|map|package|range|return|select|struct|switch|type|var)\\b")],
  ["n", sticky("\\b(?:\\d[\\w.]*|nil|true|false)\\b")],
];

const LANGS: Record<string, Rule[]> = {
  yaml: YAML,
  yml: YAML,
  json: JSON_,
  jsonc: JSON_,
  sh: SH,
  bash: SH,
  shell: SH,
  zsh: SH,
  console: SH,
  go: GO,
  golang: GO,
};

/** Above this size the colouring is skipped (a huge paste should not stall the page). */
const MAX = 20000;

export function highlight(lang: string, text: string): Tok[] {
  const rules = LANGS[lang.toLowerCase()];
  if (!rules || text.length > MAX) return [{ s: text }];
  const out: Tok[] = [];
  let plain = "";
  const flush = () => {
    if (plain) out.push({ s: plain });
    plain = "";
  };
  let i = 0;
  while (i < text.length) {
    let hit = false;
    for (const [k, re] of rules) {
      re.lastIndex = i;
      const m = re.exec(text);
      if (m && m[0].length > 0) {
        flush();
        out.push({ k, s: m[0] });
        i += m[0].length;
        hit = true;
        break;
      }
    }
    if (!hit) {
      plain += text[i];
      i++;
    }
  }
  flush();
  return out;
}
