// A 6-digit one-time code field drawn as six terminal-style boxes. ONE real
// <input> (same id, label, paste, autofill and screen-reader behaviour as
// before) sits transparently over aria-hidden boxes that only render the value.

import { createEffect, createSignal, For, on, onCleanup, Show, type JSX } from "solid-js";

export const CODE_LENGTH = 6;

/** Keep only the digits (drops spaces, dashes and letters), capped at 6. */
export function codeDigits(s: string): string {
  return s.replace(/\D/g, "").slice(0, CODE_LENGTH);
}

export interface CodeEdit {
  /** The digits. */
  v: string;
  /** The active box, 0..min(v.length, 5). */
  i: number;
}

const lastBox = (v: string) => Math.min(v.length, CODE_LENGTH - 1);

/** A caret at the end of `v`. */
export const codeEnd = (v: string): CodeEdit => ({ v, i: lastBox(v) });

/**
 * The pure editing step behind the boxes. `key` is a digit, Backspace, Delete, ArrowLeft, ArrowRight,
 * Home or End; anything else returns the state unchanged. A digit on a filled box replaces it and moves
 * right; on the empty box after the digits it appends. Backspace removes the digit before the caret (the
 * digit under it on a filled last box) and shifts the rest left; Delete removes the digit under the caret.
 */
export function editCode(s: CodeEdit, key: string): CodeEdit {
  const { v, i } = s;
  if (/^\d$/.test(key)) {
    if (i < v.length) {
      const nv = v.slice(0, i) + key + v.slice(i + 1);
      return { v: nv, i: Math.min(i + 1, CODE_LENGTH - 1) };
    }
    if (v.length >= CODE_LENGTH) return s;
    const nv = v + key;
    return { v: nv, i: lastBox(nv) };
  }
  switch (key) {
    case "Backspace": {
      if (v.length === 0) return s;
      if (i >= v.length || (i === CODE_LENGTH - 1 && v.length === CODE_LENGTH)) {
        // The empty box after the digits, or the filled last box.
        const at = i >= v.length ? v.length - 1 : i;
        const nv = v.slice(0, at) + v.slice(at + 1);
        return { v: nv, i: Math.min(at, lastBox(nv)) };
      }
      if (i === 0) return s;
      return { v: v.slice(0, i - 1) + v.slice(i), i: i - 1 };
    }
    case "Delete":
      if (i >= v.length) return s;
      return { v: v.slice(0, i) + v.slice(i + 1), i };
    case "ArrowLeft":
      return { v, i: Math.max(0, i - 1) };
    case "ArrowRight":
      return { v, i: Math.min(lastBox(v), i + 1) };
    case "Home":
      return { v, i: 0 };
    case "End":
      return codeEnd(v);
    default:
      return s;
  }
}

export interface CodeInputProps {
  id: string;
  /** Current digits (controlled). */
  value: string;
  onValue: (v: string) => void;
  /** Enter pressed with fewer than 6 digits. */
  onShort?: () => void;
  /** Red boxes (the server rejected the last code). */
  invalid?: boolean;
  /** Read-only while a request is in flight. */
  busy?: boolean;
  disabled?: boolean;
  name?: string;
  ref?: (el: HTMLInputElement) => void;
}

export function CodeInput(props: CodeInputProps): JSX.Element {
  const [focused, setFocused] = createSignal(false);
  const [hint, setHint] = createSignal(false);
  let hintTimer: ReturnType<typeof setTimeout> | undefined;
  onCleanup(() => clearTimeout(hintTimer));

  function flashHint() {
    setHint(true);
    clearTimeout(hintTimer);
    hintTimer = setTimeout(() => setHint(false), 2000);
  }

  function apply(el: HTMLInputElement, raw: string) {
    if (props.busy) {
      el.value = props.value;
      return;
    }
    const v = codeDigits(raw);
    if (raw.replace(/[\s-]/g, "").length > 0 && /[^\d\s-]/.test(raw)) flashHint();
    el.value = v;
    emitted = v;
    setPos(codeEnd(v).i);
    if (v !== props.value) props.onValue(v);
  }

  // The active box. A value that changes from outside (paste, autofill, a cleared field) puts it at the end.
  const [pos, setPos] = createSignal(codeEnd(props.value).i);
  let emitted = props.value;
  createEffect(
    on(
      () => props.value,
      (v) => {
        if (v !== emitted) setPos(codeEnd(v).i);
        emitted = v;
      },
      { defer: true },
    ),
  );
  const caret = () => Math.min(pos(), lastBox(props.value));

  function step(el: HTMLInputElement, key: string): boolean {
    if (props.busy) return false;
    const cur = { v: props.value, i: caret() };
    const next = editCode(cur, key);
    if (next.v !== cur.v) {
      emitted = next.v;
      el.value = next.v;
      props.onValue(next.v);
    }
    setPos(next.i);
    return true;
  }

  return (
    <div class="code-input" classList={{ invalid: !!props.invalid, focused: focused(), disabled: !!props.disabled }}>
      <div class="code-boxes" aria-hidden="true">
        <For each={Array.from({ length: CODE_LENGTH }, (_, i) => i)}>
          {(i) => (
            <span class="code-box" classList={{ cur: focused() && !props.disabled && i === caret(), filled: i < props.value.length }}>
              <Show
                when={i < props.value.length}
                fallback={focused() && !props.disabled && i === caret() ? <i class="code-caret" /> : <span class="code-dot">·</span>}
              >
                {props.value[i]}
              </Show>
            </span>
          )}
        </For>
      </div>
      <input
        ref={props.ref}
        id={props.id}
        name={props.name ?? "code"}
        class="code-field"
        value={props.value}
        inputmode="numeric"
        autocomplete="one-time-code"
        maxlength={CODE_LENGTH}
        pattern="[0-9]{6}"
        spellcheck={false}
        autocapitalize="off"
        required
        disabled={props.disabled}
        readOnly={props.busy}
        aria-invalid={props.invalid ? "true" : undefined}
        onInput={(e) => apply(e.currentTarget, e.currentTarget.value)}
        onPaste={(e) => {
          // maxlength would cut "123 456" to "123 45"; filter the clipboard ourselves.
          e.preventDefault();
          apply(e.currentTarget, e.clipboardData?.getData("text") ?? "");
        }}
        onKeyDown={(e) => {
          if (!e.ctrlKey && !e.metaKey && !e.altKey && !e.isComposing) {
            if (/^\d$/.test(e.key) || ["Backspace", "Delete", "ArrowLeft", "ArrowRight", "Home", "End"].includes(e.key)) {
              if (step(e.currentTarget, e.key)) e.preventDefault();
              return;
            }
            if (e.key.length === 1 && !/\s|-/.test(e.key)) {
              e.preventDefault();
              if (!props.busy) flashHint();
              return;
            }
          }
          if (e.key === "Enter" && !props.busy && props.value.length < CODE_LENGTH) {
            e.preventDefault();
            props.onShort?.();
          }
        }}
        onClick={(e) => {
          // The input lies over the boxes: the click's x position says which box was meant.
          if (props.busy || props.disabled) return;
          const r = e.currentTarget.getBoundingClientRect();
          if (r.width <= 0) return;
          const box = Math.min(CODE_LENGTH - 1, Math.max(0, Math.floor(((e.clientX - r.left) / r.width) * CODE_LENGTH)));
          setPos(Math.min(box, lastBox(props.value)));
        }}
        onFocus={() => setFocused(true)}
        onBlur={() => setFocused(false)}
      />
      <div class="code-hint" aria-live="polite">
        {hint() ? "digits only" : ""}
      </div>
    </div>
  );
}
