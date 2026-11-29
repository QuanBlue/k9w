// The admin console's mouse controls, in the terminal look of the app: a toolbar of
// <key> Label buttons at the top of a section, and small action buttons on a table row.
// Every button runs the same code as its key. None of them takes the keyboard focus
// (tabindex -1, no focus on mouse down), so the section's key handling keeps working.

import { For, Show, type JSX } from "solid-js";

export interface BarItem {
  /** The key hint shown as <k>; left out for an action without a key. */
  key?: string;
  label: string;
  onClick: () => void;
  disabled?: boolean;
  /** Why it is disabled, or what it does. */
  title?: string;
  danger?: boolean;
  /** Left out entirely. */
  hidden?: boolean;
  /** Shown pressed (a mode that is on). */
  active?: boolean;
}

const noFocus = (e: MouseEvent) => e.preventDefault();

function Btn(props: { it: BarItem; cls: string; keys?: boolean }): JSX.Element {
  const it = () => props.it;
  return (
    <button
      type="button"
      class={props.cls}
      classList={{ "adm-danger": !!it().danger, "adm-on": !!it().active }}
      tabindex="-1"
      disabled={it().disabled}
      title={it().title ?? (it().key ? `${it().label} (${it().key})` : it().label)}
      aria-pressed={it().active}
      onMouseDown={noFocus}
      onClick={(e) => {
        e.stopPropagation();
        it().onClick();
      }}
      onDblClick={(e) => e.stopPropagation()}
    >
      <Show when={props.keys && it().key}>
        <kbd>&lt;{it().key}&gt;</kbd>{" "}
      </Show>
      {it().label}
    </button>
  );
}

/** A compact toolbar at the top of a section's frame. */
export function AdminBar(props: { label: string; items: BarItem[]; children?: JSX.Element }): JSX.Element {
  return (
    <div class="adm-bar" role="toolbar" aria-label={props.label}>
      <For each={props.items.filter((i) => !i.hidden)}>{(it) => <Btn it={it} cls="tool adm-btn" keys />}</For>
      {props.children}
    </div>
  );
}

/** Small buttons inside a table row, shown on the selected or hovered row. */
export function RowActions(props: { label: string; items: BarItem[] }): JSX.Element {
  return (
    <span class="adm-row-acts" role="group" aria-label={props.label}>
      <For each={props.items.filter((i) => !i.hidden)}>{(it) => <Btn it={it} cls="adm-ra" />}</For>
    </span>
  );
}
