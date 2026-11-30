// "Is this form changed?" for the add/edit dialogs: a structural comparison of the form's
// values with the ones it started with, and the decision a close request leads to.

/** Deep equality of plain form data: strings, numbers, booleans, null, arrays, objects, Sets. Key order does not matter, Set and array order do not either for Sets. */
export function sameValue(a: unknown, b: unknown): boolean {
  if (Object.is(a, b)) return true;
  if (a instanceof Set || b instanceof Set) {
    if (!(a instanceof Set) || !(b instanceof Set) || a.size !== b.size) return false;
    for (const v of a) if (!b.has(v)) return false;
    return true;
  }
  if (Array.isArray(a) || Array.isArray(b)) {
    if (!Array.isArray(a) || !Array.isArray(b) || a.length !== b.length) return false;
    return a.every((v, i) => sameValue(v, b[i]));
  }
  if (typeof a === "object" && typeof b === "object" && a !== null && b !== null) {
    const ka = Object.keys(a);
    const kb = Object.keys(b);
    if (ka.length !== kb.length) return false;
    return ka.every((k) => k in b && sameValue((a as Record<string, unknown>)[k], (b as Record<string, unknown>)[k]));
  }
  return false;
}

/** True when the form's current values differ from its initial ones. */
export function isDirty(initial: unknown, current: unknown): boolean {
  return !sameValue(initial, current);
}

/** What a request to close a form dialog (Esc, the backdrop, Cancel) does: close at once (clean), ask first (dirty), or nothing (the question is already open). */
export function closeAction(dirty: boolean, asking: boolean): "close" | "ask" | "ignore" {
  if (asking) return "ignore";
  return dirty ? "ask" : "close";
}
