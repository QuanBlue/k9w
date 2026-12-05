// What a key does inside the assistant. The global dispatcher (keys.ts bindingFor) ignores
// every key typed in a text field, but the assistant lives around a text field: Enter sends,
// Esc leaves, digits answer a question when nothing is typed. So the assistant reads its
// own keys with this function, from the same binding table, and only the plain-letter keys
// wait for the input to lose focus.

import { BINDINGS, keyName, type Action, type KeyEventLike } from "../keys";

export interface KeyState {
  /** The text box has focus (the event came from it). */
  typing: boolean;
  /** The text box holds nothing. */
  empty: boolean;
  /** Something is selected in the text box: Ctrl-c copies then. */
  selection: boolean;
  /** A turn is in flight. */
  running: boolean;
  /** What the conversation waits for. */
  waiting: "" | "question" | "proposal";
  /** Options of the pending question. */
  options: number;
}

export type AiCmd =
  | { cmd: "send" }
  | { cmd: "newline" }
  | { cmd: "leave" }
  | { cmd: "close" }
  | { cmd: "stop" }
  | { cmd: "clear" }
  | { cmd: "pick"; n: number }
  | { cmd: "yes" }
  | { cmd: "no" }
  | { cmd: "force" }
  | { cmd: "new" }
  | { cmd: "model" }
  | { cmd: "size" }
  | { cmd: "chip" }
  | { cmd: "cite" }
  | { cmd: "tools" }
  | { cmd: "input" }
  | { cmd: "view" }
  | { cmd: "scroll"; by: "down" | "up" | "top" | "bottom" | "pageDown" | "pageUp" };

const AI_CTXS = ["ai", "nav"] as const;

/** Keys that mean something while typing; the plain letters only count once the box lost focus. */
const WHILE_TYPING: ReadonlySet<string> = new Set(["Enter", "Escape", "Tab", "C-c", "C-l", "C-o", "C-e", "1", "2", "3", "4"]);

function find(name: string): Action | null {
  for (const b of BINDINGS) if ((AI_CTXS as readonly string[]).includes(b.ctx) && b.keys.includes(name)) return b.action;
  return null;
}

/** The command for a key event, or null when the key is not the assistant's (it types, or the page handles it). */
export function aiKey(e: KeyEventLike, s: KeyState): AiCmd | null {
  const name = keyName(e);
  if (name === null) return null;
  const action = find(name);
  if (!action) return null;
  // Ctrl-c copies a selection; else it stops what runs, else empties the input, else closes
  // the assistant (like a terminal program). Esc never closes it: it is too easy to hit.
  if (action === "aiStop") {
    if (s.selection) return null;
    if (s.running) return { cmd: "stop" };
    if (s.typing && !s.empty) return { cmd: "clear" };
    return { cmd: "close" };
  }
  if (s.typing && !WHILE_TYPING.has(name)) return null;
  switch (action) {
    case "aiSend":
      if (!s.typing) return { cmd: "input" };
      return e.shiftKey ? null : { cmd: "send" }; // shift-enter: the box inserts a new line itself
    case "escape":
      // Out of the input; outside it, Esc does nothing (it is still the assistant's, so it
      // does not reach the view behind and go back there either).
      return { cmd: "leave" };
    case "aiPick": {
      const n = Number(name);
      // A digit answers only a pending question, and only when no answer is being typed.
      if (s.waiting !== "question" || n < 1 || n > s.options) return null;
      if (s.typing && !s.empty) return null;
      return { cmd: "pick", n };
    }
    case "aiYes":
      return s.waiting === "proposal" ? { cmd: "yes" } : null;
    case "aiNo":
      return s.waiting === "proposal" ? { cmd: "no" } : null;
    case "aiForce":
      return s.waiting === "proposal" ? { cmd: "force" } : null;
    case "aiNew":
      return { cmd: "new" };
    case "aiModel":
      return { cmd: "model" };
    case "aiSize":
      return { cmd: "size" };
    case "aiTools":
      return { cmd: "tools" };
    case "aiChip":
      return { cmd: "chip" };
    case "aiCite":
      return { cmd: "cite" };
    case "aiInput":
      return { cmd: "input" };
    case "aiView":
      return { cmd: "view" };
    case "ai":
      return { cmd: "close" };
    case "down":
    case "up":
    case "top":
    case "bottom":
    case "pageDown":
    case "pageUp":
      return { cmd: "scroll", by: action };
  }
  /* v8 ignore next -- every binding in AI_CTXS is handled above */
  return null;
}

/** Key shown for a digit option of a question, "1" to "4". */
export const optionKey = (i: number): string => String(i + 1);
