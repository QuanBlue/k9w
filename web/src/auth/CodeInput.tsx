// A 6-digit one-time code field drawn as six terminal-style boxes. ONE real
// <input> (same id, label, paste, autofill and screen-reader behaviour as
// before) sits transparently over aria-hidden boxes that only render the value.

import { createSignal, For, onCleanup, Show, type JSX } from "solid-js";

export const CODE_LENGTH = 6;

/** Keep only the digits (drops spaces, dashes and letters), capped at 6. */
export function codeDigits(s: string): string {
  return s.replace(/\D/g, "").slice(0, CODE_LENGTH);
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
    if (v !== props.value) props.onValue(v);
  }

  const caret = () => Math.min(props.value.length, CODE_LENGTH - 1);

  return (
    <div class="code-input" classList={{ invalid: !!props.invalid, focused: focused(), disabled: !!props.disabled }}>
      <div class="code-boxes" aria-hidden="true">
        <For each={Array.from({ length: CODE_LENGTH }, (_, i) => i)}>
          {(i) => (
            <span class="code-box" classList={{ cur: focused() && !props.disabled && i === caret(), filled: i < props.value.length }}>
              <Show
                when={i < props.value.length}
                fallback={focused() && !props.disabled && i === props.value.length ? <i class="code-caret" /> : <span class="code-dot">·</span>}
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
          if (e.key === "Enter" && !props.busy && props.value.length < CODE_LENGTH) {
            e.preventDefault();
            props.onShort?.();
          }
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
