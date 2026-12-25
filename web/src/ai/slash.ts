// Slash commands of the assistant input: what "/" at the start of the message means.
// Pure functions only (the parser and the completion), so the popup and the keys can be
// tested without a browser. A slash command is never sent to the model.

export interface Cmd {
  name: string;
  aliases?: readonly string[];
  /** Shown after the name: "[name]", "<namespace>". */
  args?: string;
  /** The command needs an argument to do its job: Enter on its name completes it first. */
  required?: boolean;
  desc: string;
}

export const COMMANDS: readonly Cmd[] = [
  { name: "help", desc: "List the commands" },
  { name: "model", args: "[name]", desc: "Choose the model" },
  { name: "new", desc: "Start a new conversation (the old one stays in /history)" },
  { name: "history", desc: "Reopen, rename or delete an earlier conversation" },
  { name: "stop", desc: "Stop the running answer" },
  { name: "compact", desc: "Summarise the older turns now, to free the model's context window" },
  { name: "full", desc: "Show the assistant full screen" },
  { name: "panel", desc: "Show the assistant next to the view" },
  { name: "keys", desc: "My API keys" },
  { name: "context", args: "[on|off]", desc: "Show, drop (off) or restore (on) the context chip" },
  { name: "ns", args: "<namespace|all>", required: true, desc: "Scope this conversation to one namespace" },
  { name: "goal", args: "<text|clear>", required: true, desc: "Pin a goal for this conversation" },
  { name: "file", desc: "Attach text files to your next question (or drop them here)" },
  { name: "copy", desc: "Copy the last answer (markdown)" },
  { name: "export", desc: "Download the conversation as Markdown" },
  { name: "quit", aliases: ["close", "q"], desc: "Close the assistant" },
];

export type Parsed =
  /** Not a slash command: send it as it is. */
  | { kind: "none" }
  /** "//text": the person wants a message that starts with a slash; `text` is what to send ("/text"). */
  | { kind: "escape"; text: string }
  | { kind: "run"; cmd: Cmd; arg: string }
  | { kind: "unknown"; name: string };

/** The command called `word` (its name or an alias), or undefined. */
export function findCmd(word: string): Cmd | undefined {
  const w = word.toLowerCase();
  return COMMANDS.find((c) => c.name === w || c.aliases?.includes(w));
}

/** What a submitted input means. */
export function parseSlash(input: string): Parsed {
  const t = input.replace(/^\s+/, "");
  if (!t.startsWith("/")) return { kind: "none" };
  if (t.startsWith("//")) return { kind: "escape", text: t.slice(1) };
  const m = /^\/(\S*)\s*([\s\S]*)$/.exec(t)!;
  const cmd = findCmd(m[1]!);
  if (!cmd) return { kind: "unknown", name: m[1]! };
  return { kind: "run", cmd, arg: m[2]!.trim() };
}

/** What the completion needs to know about the session. */
export interface SlashCtx {
  models: readonly { ref: string; label: string }[];
  namespaces: readonly string[];
  /** "My API keys" is offered in this session. */
  keys: boolean;
}

export interface Suggestion {
  /** The first column of the popup: "/model" or the value of an argument. */
  label: string;
  /** Dim text after the label: the argument hint. */
  hint: string;
  desc: string;
  /** The whole input after completing with this entry. */
  insert: string;
  /** Enter runs it right away (false: Enter completes it and waits for the argument). */
  run: boolean;
}

/** Entries by how well `q` matches: a prefix first, then a substring; shorter first, then by table order. */
function rank<T>(items: readonly T[], q: string, text: (t: T) => string[]): T[] {
  if (q === "") return [...items];
  const scored: { it: T; score: number; len: number; at: number }[] = [];
  items.forEach((it, at) => {
    let best: { score: number; len: number } | null = null;
    for (const s of text(it)) {
      const l = s.toLowerCase();
      const score = l.startsWith(q) ? 0 : l.includes(q) ? 1 : -1;
      if (score < 0) continue;
      if (!best || score < best.score || (score === best.score && s.length < best.len)) best = { score, len: s.length };
    }
    if (best) scored.push({ it, ...best, at });
  });
  scored.sort((a, b) => a.score - b.score || a.len - b.len || a.at - b.at);
  return scored.map((s) => s.it);
}

/** The commands to offer for a name typed so far ("mo" -> model). */
function nameSuggestions(q: string, ctx: SlashCtx): Suggestion[] {
  const list = COMMANDS.filter((c) => c.name !== "keys" || ctx.keys);
  return rank(list, q.toLowerCase(), (c) => [c.name, ...(c.aliases ?? [])]).map((c) => ({
    label: "/" + c.name,
    hint: c.args ?? "",
    desc: c.desc,
    insert: "/" + c.name + (c.required ? " " : ""),
    run: !c.required,
  }));
}

/** The values of an argument typed so far, for the commands that complete theirs. */
function argSuggestions(cmd: Cmd, arg: string, ctx: SlashCtx): Suggestion[] {
  const q = arg.trim().toLowerCase();
  const mk = (value: string, desc: string, insert = value): Suggestion => ({ label: value, hint: "", desc, insert: `/${cmd.name} ${insert}`, run: true });
  switch (cmd.name) {
    case "model":
      return rank(ctx.models, q, (m) => [m.label, m.ref]).map((m) => mk(m.label, m.ref));
    case "ns": {
      const base = [{ v: "all", d: "No namespace scope" }, ...ctx.namespaces.map((n) => ({ v: n, d: "" }))];
      return rank(base, q, (b) => [b.v]).map((b) => mk(b.v, b.d));
    }
    case "context":
      return rank(["on", "off"], q, (s) => [s]).map((s) => mk(s, s === "on" ? "Send the context again" : "Do not send the context"));
    case "goal":
      return "clear".startsWith(q) && q !== "" ? [mk("clear", "Remove the goal")] : [];
  }
  return [];
}

/** The popup entries for the input, empty when it is not a slash command being typed. */
export function suggest(input: string, ctx: SlashCtx): Suggestion[] {
  if (!input.startsWith("/") || input.startsWith("//")) return [];
  const m = /^\/(\S*)(\s[\s\S]*)?$/.exec(input)!;
  if (m[2] === undefined) return nameSuggestions(m[1]!, ctx);
  const cmd = findCmd(m[1]!);
  if (!cmd) return [];
  // The argument is the rest of the first line.
  return argSuggestions(cmd, m[2].replace(/^\s+/, ""), ctx);
}

/** The model whose label or ref is `name` (exactly, then by prefix, then by substring), or undefined. */
export function matchModel<T extends { ref: string; label: string }>(models: readonly T[], name: string): T | undefined {
  const q = name.trim().toLowerCase();
  if (!q) return undefined;
  const exact = models.find((m) => m.label.toLowerCase() === q || m.ref.toLowerCase() === q);
  return exact ?? rank(models, q, (m) => [m.label, m.ref])[0];
}

const NS_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;

/** A namespace name for /ns: "" for all/off (no scope), null when it cannot be a namespace. */
export function parseNs(arg: string): string | null {
  const a = arg.trim().toLowerCase();
  if (a === "all" || a === "off" || a === "-") return "";
  return a.length <= 63 && NS_RE.test(a) ? a : null;
}

export const MAX_GOAL = 300;

/** A goal as it is pinned: one line, at most MAX_GOAL characters. */
export function cleanGoal(s: string): string {
  const one = s.replace(/[\u0000-\u001f\u007f]+/g, " ").replace(/\s+/g, " ").trim();
  return [...one].slice(0, MAX_GOAL).join("");
}
