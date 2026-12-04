// A dialog (or the assistant panel) that is its own chunk is not there yet when the next key is
// typed. Until it is on screen and has the focus, the keys are held here, away from the table and
// the global keys: text, Backspace and Enter are typed into its field once it is there, Esc
// cancels the opening. components/Lazy.tsx starts and ends a hold.

import { BINDINGS, keyName } from "./keys";

/** How often the focus is looked at after the chunk's component mounted. */
const STEP_MS = 20;
/** The focus is on something that takes no text: how long a text field may still follow. */
const GRACE_MS = 150;
/** The component never takes the focus: the keys are given back. */
const WAIT_MS = 1500;
const TEXT_TYPES = new Set(["", "text", "search", "password", "url", "tel", "email", "number"]);

interface Hold {
  keys: string[];
  /** What had the focus when the hold began: the dialog has it once that changed. */
  before: Element | null;
  cancel: () => void;
  mounted: boolean;
  timer?: ReturnType<typeof setTimeout>;
}

let current: Hold | null = null;

type Field = HTMLInputElement;

function textField(el: Element | null): el is Field {
  const f = el as Field | null;
  if (!f || f.disabled || f.readOnly) return false;
  if (f.tagName === "TEXTAREA") return true;
  return f.tagName === "INPUT" && TEXT_TYPES.has((f.getAttribute("type") ?? "").toLowerCase());
}

function onKey(e: KeyboardEvent): void {
  const h = current;
  if (!h || e.isComposing) return;
  e.stopImmediatePropagation();
  if (e.key === "Escape") {
    e.preventDefault();
    end(h);
    h.cancel();
    return;
  }
  const modified = e.ctrlKey || e.metaKey || e.altKey;
  // AltGr reads as ctrl+alt and still types a character.
  const printable = e.key.length === 1 && !e.metaKey && (!e.ctrlKey || e.altKey);
  if (printable || (!modified && (e.key === "Enter" || e.key === "Backspace"))) {
    e.preventDefault();
    h.keys.push(e.key);
    return;
  }
  // The browser keeps its own chords (reload, close tab) and function keys.
  if (modified) {
    const name = keyName(e);
    if (name !== null && BINDINGS.some((b) => b.keys.includes(name))) e.preventDefault();
  } else if (!/^F\d+$/.test(e.key)) e.preventDefault();
}

/** A click is a new intent: what was typed before it is not replayed. */
function onPointer(): void {
  dropHold();
}

function end(h: Hold): void {
  if (current !== h) return;
  current = null;
  clearTimeout(h.timer);
  window.removeEventListener("keydown", onKey, true);
  window.removeEventListener("pointerdown", onPointer, true);
}

/** Starts holding the keys; `cancel` is what Esc does. Returns the release, which drops them. */
export function holdKeys(cancel: () => void): () => void {
  dropHold();
  const h: Hold = { keys: [], before: document.activeElement, cancel, mounted: false };
  current = h;
  window.addEventListener("keydown", onKey, true);
  window.addEventListener("pointerdown", onPointer, true);
  return () => end(h);
}

/** Gives the keys back and forgets what was typed (the chunk failed, or its place was closed). */
export function dropHold(): void {
  if (current) end(current);
}

/** The awaited component mounted: once it has the focus, type the held keys into it. */
export function overlayMounted(): void {
  const h = current;
  if (!h || h.mounted) return;
  h.mounted = true;
  let waited = 0;
  const look = () => {
    const at = document.activeElement;
    const moved = !!at && at !== h.before && at !== document.body;
    if ((moved && (h.keys.length === 0 || textField(at) || waited >= GRACE_MS)) || waited >= WAIT_MS) {
      end(h);
      if (moved) replay(h.keys);
      return;
    }
    waited += STEP_MS;
    h.timer = setTimeout(look, STEP_MS);
  };
  // After the component's own mount effects and the microtasks they queue.
  h.timer = setTimeout(look, 0);
}

/**
 * Types `keys` into the focused field, up to the first Enter. Only into a field that is empty or
 * wholly selected: appending blind typing to a value that is already there (an image, a replica
 * count) would change it into something nobody saw.
 */
function replay(keys: readonly string[]): void {
  const first = document.activeElement;
  if (!textField(first)) return;
  if (first.value !== "" && !(first.selectionStart === 0 && first.selectionEnd === first.value.length)) return;
  for (const key of keys) {
    const el = document.activeElement;
    if (!textField(el)) return;
    if (key === "Enter") return enter(el);
    const from = el.selectionStart ?? el.value.length;
    const to = el.selectionEnd ?? el.value.length;
    const start = key === "Backspace" && from === to ? Math.max(0, from - 1) : from;
    const text = key === "Backspace" ? "" : key;
    el.value = el.value.slice(0, start) + text + el.value.slice(to);
    // Number and email fields have no caret to set.
    if (el.selectionStart !== null) el.setSelectionRange(start + text.length, start + text.length);
    el.dispatchEvent(new Event("input", { bubbles: true }));
  }
}

/** Enter in a field: its own key handler first, else the form's default button, as a browser does. */
function enter(el: Field): void {
  if (!el.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }))) return;
  const form = el.tagName === "INPUT" ? el.form : null;
  if (!form) return;
  const button = form.querySelector<HTMLButtonElement>('button[type="submit"], button:not([type]), input[type="submit"]');
  if (!button?.disabled) form.requestSubmit(button ?? undefined);
}
