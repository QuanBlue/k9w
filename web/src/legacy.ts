// k9w was called w9s. Browser settings saved under the old "w9s." keys move to "k9w."
// once, before ./theme reads them, so a renamed install keeps its theme and preferences.

const OLD = "w9s.";
const NEW = "k9w.";

/** Copies every "w9s.*" key to "k9w.*" (an existing "k9w.*" value wins) and removes the old key. */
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
}

try {
  migrateStorage(window.localStorage);
} catch {
  // storage blocked: nothing to move
}
