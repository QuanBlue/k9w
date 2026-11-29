// A click on a key hint or toolbar button: the same key, sent through the same keydown
// path as the keyboard, so mouse and keys can never do different things.

export function pressKey(key: string): void {
  const ctrl = key.startsWith("C-");
  const shift = key.startsWith("C-S-");
  const k = ctrl ? key.slice(shift ? 4 : 2) : key;
  document.dispatchEvent(new KeyboardEvent("keydown", { key: k, ctrlKey: ctrl, shiftKey: shift || (k.length === 1 && k !== k.toLowerCase()), bubbles: true, cancelable: true }));
}
