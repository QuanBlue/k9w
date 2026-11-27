// k9s-style prompt line used for both ":" commands and "/" filters.

import { onMount, type JSX } from "solid-js";

export interface PromptProps {
  kind: ":" | "/";
  initial: string;
  onInput?: (v: string) => void;
  onSubmit: (v: string) => void;
  onCancel: () => void;
}

export function Prompt(props: PromptProps): JSX.Element {
  let input!: HTMLInputElement;
  onMount(() => input.focus());
  const label = props.kind === ":" ? "Command" : "Filter";
  return (
    <div class={props.kind === ":" ? "prompt prompt-cmd" : "prompt prompt-filter"}>
      <span class="prompt-sigil" aria-hidden="true">
        {props.kind === ":" ? ":" : "/"}
      </span>
      <input
        ref={input}
        aria-label={label}
        value={props.initial}
        spellcheck={false}
        autocomplete="off"
        autocapitalize="off"
        onInput={(e) => props.onInput?.(e.currentTarget.value)}
        onKeyDown={(e) => {
          if (e.key === "Enter") {
            e.preventDefault();
            props.onSubmit(e.currentTarget.value);
          } else if (e.key === "Escape") {
            e.preventDefault();
            props.onCancel();
          }
        }}
      />
    </div>
  );
}
