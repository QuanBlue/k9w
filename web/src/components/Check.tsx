// Shared k9s-style boolean checkbox (`[x]` / `[ ]`), backed by a native `<input type="checkbox">`
// so forms, screen readers, keyboard Space/Enter toggling, and e2e `.check()` / `toBeChecked()`
// work identically across every admin section and dialog.
//
// Without children it renders `[x] on` / `[ ] off` (the SettingsView toggle style).
// With children it renders `[x]` / `[ ]` followed by the label text.

import type { JSX } from "solid-js";

export interface CheckProps {
  checked: boolean;
  onChange?: (checked: boolean) => void;
  /** Optional label after `[x]` / `[ ]`. When omitted, shows `on` / `off`. */
  children?: JSX.Element;
  id?: string;
  class?: string;
  inputClass?: string;
  title?: string;
  disabled?: boolean;
  tabIndex?: number;
  /** Allow Enter to toggle in addition to Space (use outside `<form>` dialogs where Enter submits). */
  enterToggles?: boolean;
  inputRef?: (el: HTMLInputElement) => void;
  "aria-label"?: string;
  "aria-labelledby"?: string;
  "aria-describedby"?: string;
  /** Forwarded as `data-group` on the underlying `<input type="checkbox">`. */
  dataGroup?: string;
  onMouseDown?: (e: MouseEvent) => void;
  onFocus?: () => void;
}

export function Check(props: CheckProps): JSX.Element {
  return (
    <label
      class={props.class ? `k-check ${props.class}` : "k-check"}
      classList={{ "k-check-on": props.checked, "k-check-off": !props.checked, "k-check-disabled": !!props.disabled }}
      title={props.title}
      onMouseDown={props.onMouseDown}
    >
      <input
        ref={props.inputRef}
        id={props.id}
        type="checkbox"
        class={props.inputClass ? `k-check-in ${props.inputClass}` : "k-check-in"}
        tabindex={props.tabIndex}
        checked={props.checked}
        disabled={props.disabled}
        aria-label={props["aria-label"]}
        aria-labelledby={props["aria-labelledby"]}
        aria-describedby={props["aria-describedby"]}
        data-group={props.dataGroup}
        onFocus={props.onFocus}
        onChange={(e) => props.onChange?.(e.currentTarget.checked)}
        onKeyDown={(e) => {
          if (props.enterToggles && e.key === "Enter" && !props.disabled) {
            e.preventDefault();
            props.onChange?.(!props.checked);
          }
        }}
      />
      <span class="k-check-box" aria-hidden="true">
        {props.checked ? "[x]" : "[ ]"}
      </span>
      {" "}
      {props.children !== undefined ? (
        <span class="k-check-label">{props.children}</span>
      ) : (
        <span class="k-check-state">{props.checked ? "on" : "off"}</span>
      )}
    </label>
  );
}
