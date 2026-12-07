// The link between the modules that keep a UI preference in localStorage (theme, wrap,
// splitters, ...) and the sync with the account (prefs.ts). It imports nothing, so that
// theme.ts, which runs before the first paint, stays free of the API client.

let onChange: (() => void) | undefined;
const appliedListeners = new Set<() => void>();

/** Called after a preference was written to localStorage: the sync sends it to the server. */
export function prefChanged(): void {
  onChange?.();
}

/** Installed by the sync while an account is signed in; undefined stops it. */
export function setPrefChangedHandler(fn: (() => void) | undefined): void {
  onChange = fn;
}

/** Runs fn when the account's preferences were written to localStorage (after sign-in). */
export function onPrefsApplied(fn: () => void): () => void {
  appliedListeners.add(fn);
  return () => appliedListeners.delete(fn);
}

export function notifyPrefsApplied(): void {
  for (const fn of [...appliedListeners]) {
    try {
      fn();
    } catch {
      // one listener does not stop the others
    }
  }
}
