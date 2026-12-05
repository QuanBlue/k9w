// k9w was called w9s. Browser settings saved under the old "w9s." keys move to "k9w."
// once, before ./theme reads them, so a renamed install keeps its theme and preferences. Keys
// of settings that are gone (STALE) are removed.

const OLD = "w9s.";
const NEW = "k9w.";
/** Settings k9w no longer reads: the guide's language (the guide is English only). */
const STALE = ["k9w.guide.lang"];

/** Copies every "w9s.*" key to "k9w.*" (an existing "k9w.*" value wins), removes the old key and the STALE ones. */
export function migrateStorage(s: Storage): void {
  const old: string[] = [];
  for (let i = 0; i < s.length; i++) {
    const k = s.key(i);
    if (k?.startsWith(OLD)) old.push(k);
  }
  for (const k of old) {
    const to = NEW + k.slice(OLD.length);
    const v = s.getItem(k);
    if (v !== null && s.getItem(to) === null) s.setItem(to, v.replaceAll("w9s-light", "k9w-light"));
    s.removeItem(k);
  }
  for (const k of STALE) s.removeItem(k);
}

try {
  migrateStorage(window.localStorage);
} catch {
  // storage blocked: nothing to move
}
