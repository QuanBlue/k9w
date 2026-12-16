// k9s-style prompt box for ":" commands and "/" filters, with inline
// ghost-text suggestion: Tab or → accepts, ↑/↓ cycle, Esc cancels.

import { createMemo, createSignal, onMount, Show, type JSX } from "solid-js";

export interface PromptProps {
  kind: ":" | "/";
  label?: string;
  initial: string;
  /** Full-input completions for the current text, best first. */
  suggest?: (v: string) => string[];
  onInput?: (v: string) => void;
  onSubmit: (v: string) => void;
  onCancel: () => void;
  /** Focus moved elsewhere in the page (a mouse click); not called when the window loses focus. */
  onLeave?: (v: string) => void;
}

export function Prompt(props: PromptProps): JSX.Element {
  let input!: HTMLInputElement;
  const [value, setValue] = createSignal(props.initial);
  const [pick, setPick] = createSignal(0);
  onMount(() => {
    input.value = props.initial;
    input.focus();
    input.setSelectionRange(input.value.length, input.value.length);
  });
  const cands = createMemo(() => (props.suggest ? props.suggest(value()) : []));
  const suggestion = createMemo(() => {
    const c = cands();
    if (c.length === 0) return "";
    const s = c[pick() % c.length]!;
    return s.toLowerCase().startsWith(value().toLowerCase()) ? s : "";
  });
  const ghost = () => suggestion().slice(value().length);
  const label = () => props.label ?? (props.kind === ":" ? "Command" : "Filter");
  const hint = () => {
    if (ghost()) {
      const n = cands().length;
      return n > 1 ? `Tab accept · ↑/↓ ${(pick() % n) + 1}/${n}` : "Tab accept";
    }
    if (props.kind === ":" && !value().trim()) return "pods, deploy, ctx, ns, bm, overview · Tab completes";
    return "";
  };

  function set(v: string) {
    input.value = v;
    setValue(v);
    setPick(0);
    props.onInput?.(v);
  }

  return (
    <>
      {/* No dim behind the prompt (unlike the menus): the view stays readable while typing. */}
    <div class={props.kind === ":" ? "prompt prompt-cmd" : "prompt prompt-filter"} role="search">
      <span class="prompt-sigil" aria-hidden="true">
        {props.kind === ":" ? ">" : "/"}
      </span>
      <div class="prompt-field">
        <div class="prompt-ghost" aria-hidden="true">
          <span class="ghost-typed">{value()}</span>
          <span class="ghost-rest">{ghost()}</span>
        </div>
        <input
          ref={input}
          aria-label={label()}
          aria-describedby={ghost() ? "prompt-suggest" : undefined}
          spellcheck={false}
          autocomplete="off"
          autocapitalize="off"
          onBlur={() => {
            // Window blur keeps the input as activeElement; a click elsewhere does not.
            if (document.activeElement !== input && input.isConnected) props.onLeave?.(input.value);
          }}
          onInput={(e) => {
            setValue(e.currentTarget.value);
            setPick(0);
            props.onInput?.(e.currentTarget.value);
          }}
          onKeyDown={(e) => {
            const atEnd = input.selectionStart === input.value.length;
            if (e.key === "Enter") {
              e.preventDefault();
              props.onSubmit(e.currentTarget.value);
            } else if (e.key === "Escape") {
              e.preventDefault();
              props.onCancel();
            } else if ((e.key === "Tab" || (e.key === "ArrowRight" && atEnd)) && ghost()) {
              e.preventDefault();
              set(suggestion());
            } else if ((e.key === "ArrowDown" || e.key === "ArrowUp") && cands().length > 1) {
              e.preventDefault();
              const n = cands().length;
              setPick((p) => (p + (e.key === "ArrowDown" ? 1 : n - 1)) % n);
            } else if (e.key === "Tab") {
              e.preventDefault(); // keep focus in the prompt
            }
          }}
        />
      </div>
      <Show when={hint()}>
        <span class="prompt-hint" aria-hidden="true">
          {hint()}
        </span>
      </Show>
      <Show when={ghost()}>
        <span id="prompt-suggest" class="sr-only">
          suggestion {suggestion()}, Tab to accept
        </span>
      </Show>
    </div>
    </>
  );
}
