// The one place a typed API key is handled. The key lives in an uncontrolled password
// input, is read once when the request starts, and the input is emptied when the request
// ends, whether it worked or not. It is never put in a signal, a store, a URL, storage or
// a log; the closure that sends it (and may repeat it after a step-up) is the only copy.

import { keyProblem } from "./admin/form";

/** What a password input offers: its text. */
export interface KeyField {
  value: string;
}

/** The trimmed key from a field, or the reason it cannot be sent. */
export type TakenKey = { key: string } | { problem: string };

export function takeKey(el: KeyField): TakenKey {
  const key = el.value.trim();
  const problem = keyProblem(key);
  return problem ? { problem } : { key };
}

/**
 * Sends the key in `el` with `send`, which may be called twice (a step-up repeats the call).
 * The field is cleared afterwards in every case. A refusal before sending (an empty or odd
 * key) is returned, not thrown.
 */
export async function sendKey(el: KeyField, send: (key: string) => Promise<unknown>): Promise<{ problem?: string }> {
  const t = takeKey(el);
  if ("problem" in t) return { problem: t.problem };
  try {
    await send(t.key);
    return {};
  } finally {
    el.value = "";
  }
}
