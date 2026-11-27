// Single source of truth for key bindings; the "?" overlay is generated from it.

export type Action =
  | "down"
  | "up"
  | "top"
  | "bottom"
  | "pageDown"
  | "pageUp"
  | "filter"
  | "command"
  | "select"
  | "escape"
  | "wide"
  | "help";

export interface Binding {
  /** Normalized key names, see keyName(). */
  keys: string[];
  action: Action;
  help: string;
}

export const BINDINGS: readonly Binding[] = [
  { keys: ["j", "ArrowDown"], action: "down", help: "Down" },
  { keys: ["k", "ArrowUp"], action: "up", help: "Up" },
  { keys: ["g", "Home"], action: "top", help: "Top" },
  { keys: ["G", "End"], action: "bottom", help: "Bottom" },
  { keys: ["C-f", "PageDown"], action: "pageDown", help: "Page down" },
  { keys: ["C-b", "PageUp"], action: "pageUp", help: "Page up" },
  { keys: ["/"], action: "filter", help: "Filter (! inverts)" },
  { keys: [":"], action: "command", help: "Command (:pods, :ns [name])" },
  { keys: ["Enter"], action: "select", help: "Select" },
  { keys: ["Escape"], action: "escape", help: "Back / clear" },
  // k9s uses Ctrl-w, which browsers reserve for closing the tab.
  { keys: ["w"], action: "wide", help: "Toggle wide columns" },
  { keys: ["?"], action: "help", help: "Help" },
];

export interface KeyEventLike {
  key: string;
  ctrlKey: boolean;
  metaKey: boolean;
  altKey: boolean;
  target: EventTarget | null;
}

/** "j", "G", "C-f", "ArrowDown"... null for combos we leave to the browser. */
export function keyName(e: KeyEventLike): string | null {
  if (e.metaKey || e.altKey) return null;
  if (e.ctrlKey) return e.key.length === 1 ? "C-" + e.key.toLowerCase() : null;
  return e.key;
}

interface ElementLike {
  tagName?: string;
  type?: string;
  isContentEditable?: boolean;
}

const NON_TEXT_INPUTS = new Set(["button", "checkbox", "radio", "submit", "reset", "range", "color", "file", "image"]);

/** True when keystrokes belong to a text field rather than to the app. */
export function isTypingTarget(t: EventTarget | null): boolean {
  const el = t as ElementLike | null;
  if (!el || typeof el.tagName !== "string") return false;
  if (el.isContentEditable) return true;
  const tag = el.tagName.toUpperCase();
  if (tag === "TEXTAREA" || tag === "SELECT") return true;
  if (tag === "INPUT") return !NON_TEXT_INPUTS.has((el.type ?? "text").toLowerCase());
  return false;
}

const BY_KEY = new Map<string, Action>(BINDINGS.flatMap((b) => b.keys.map((k) => [k, b.action] as const)));

/** Maps an event to an action, or null if the app must not handle it. */
export function actionFor(e: KeyEventLike): Action | null {
  if (isTypingTarget(e.target)) return null;
  const name = keyName(e);
  return name === null ? null : (BY_KEY.get(name) ?? null);
}

/** Display form for the help overlay: "C-f" -> "Ctrl-f". */
export function displayKey(k: string): string {
  const arrows: Record<string, string> = { ArrowDown: "↓", ArrowUp: "↑", Escape: "Esc" };
  if (k.startsWith("C-")) return "Ctrl-" + k.slice(2);
  return arrows[k] ?? k;
}
