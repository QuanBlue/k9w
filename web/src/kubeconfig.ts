// A minimal read of a pasted kubeconfig, for the context dropdown of the Add cluster dialog.
// Only contexts[].name and current-context are needed, so this is not a YAML parser: it reads
// the block style kubectl writes (and JSON). Anything else gives null and the user types the
// context name. The server parses the real file; nothing here is trusted or sent anywhere.

export interface KubeconfigInfo {
  /** contexts[].name, in file order. */
  contexts: string[];
  /** current-context, or "". */
  current: string;
}

/** A scalar value: quotes removed, a trailing " # comment" cut off. */
function scalar(raw: string): string {
  const v = raw.trim();
  const q = v[0];
  if (q === '"' || q === "'") {
    const end = v.indexOf(q, 1);
    return end > 0 ? v.slice(1, end) : v.slice(1);
  }
  return v.replace(/\s+#.*$/, "").trim();
}

const indentOf = (line: string): number => line.length - line.trimStart().length;

function fromJson(text: string): KubeconfigInfo | null {
  try {
    const o = JSON.parse(text) as { contexts?: { name?: unknown }[]; "current-context"?: unknown };
    const names = (o.contexts ?? []).map((c) => c?.name).filter((n): n is string => typeof n === "string" && n !== "");
    return { contexts: names, current: typeof o["current-context"] === "string" ? o["current-context"] : "" };
  } catch {
    return null;
  }
}

const NAME_KEY = /^name:(?:\s+(.*))?$/;

/** The contexts of a kubeconfig, or null when the text does not look like one this reader understands. */
export function parseKubeconfig(text: string): KubeconfigInfo | null {
  const src = text.replace(/\r\n?/g, "\n");
  if (src.trimStart().startsWith("{")) return fromJson(src);
  const lines = src.split("\n");
  let current = "";
  const contexts: string[] = [];
  let seen = false;
  let i = 0;
  while (i < lines.length) {
    const line = lines[i]!;
    i++;
    if (line.trim() === "" || line.trimStart().startsWith("#") || line.startsWith("---")) continue;
    const top = /^([A-Za-z][\w-]*):(?:\s+(.*))?$/.exec(line);
    if (!top) continue;
    if (top[1] === "current-context") {
      current = scalar(top[2] ?? "");
      continue;
    }
    if (top[1] !== "contexts") continue;
    seen = true;
    const rest = (top[2] ?? "").trim();
    if (rest.startsWith("[")) {
      if (rest.replace(/\s+#.*$/, "") === "[]") continue; // an empty list
      return null; // flow style: not read
    }
    if (rest !== "" && !rest.startsWith("#")) return null;
    // The list: items start with "- " at one indentation; their keys sit two columns deeper.
    let dash = -1;
    let keyAt = -1;
    for (; i < lines.length; i++) {
      const l = lines[i]!;
      if (l.trim() === "" || l.trimStart().startsWith("#")) continue;
      const ind = indentOf(l);
      const t = l.trimStart();
      if (ind === 0 && !t.startsWith("-")) break; // the next top-level key
      if ((t === "-" || /^-\s/.test(t)) && (dash < 0 || ind === dash)) {
        dash = ind;
        const after = t.slice(1);
        keyAt = ind + 1 + (after.length - after.trimStart().length);
        const m = NAME_KEY.exec(after.trimStart());
        if (m) contexts.push(scalar(m[1] ?? ""));
        continue;
      }
      if (keyAt >= 0 && ind === keyAt) {
        const m = NAME_KEY.exec(t);
        if (m) contexts.push(scalar(m[1] ?? ""));
      }
    }
  }
  if (!seen && current === "") return null;
  return { contexts: contexts.filter((c) => c !== ""), current };
}
