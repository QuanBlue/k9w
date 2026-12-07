// Renaming and deleting one conversation: the title check (the same rules as the server's
// 1..80 characters, no control characters) and the list updates that follow.

import type { ConversationSummary } from "./wire";

export const MAX_TITLE = 80;

// C0, DEL and C1 control characters.
const CONTROL = /[\u0000-\u001f\u007f-\u009f]/;

export type TitleCheck = { ok: true; title: string } | { ok: false; error: string };

/** The title as it would be sent (trimmed), or why it cannot be. */
export function checkTitle(raw: string): TitleCheck {
  const title = raw.trim();
  const n = [...title].length;
  if (n === 0) return { ok: false, error: "the title cannot be empty" };
  if (n > MAX_TITLE) return { ok: false, error: `the title is ${n} characters; at most ${MAX_TITLE}` };
  if (CONTROL.test(title)) return { ok: false, error: "the title cannot have control characters" };
  return { ok: true, title };
}

/** The list without conversation id. */
export const withoutConv = (list: ConversationSummary[], id: string): ConversationSummary[] => list.filter((c) => c.id !== id);

/** The list with the title of conversation id changed (same array when it is not in it). */
export const withTitle = (list: ConversationSummary[], id: string, title: string): ConversationSummary[] =>
  list.some((c) => c.id === id) ? list.map((c) => (c.id === id ? { ...c, title } : c)) : list;

/** The row to select after the row at `at` (0 is the "new" row of the side list) left a list of n rows. */
export const clampAfterDelete = (at: number, rows: number, first = 0): number => Math.max(first, Math.min(at, rows - 1 + first));
