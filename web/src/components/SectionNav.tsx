// Sub-sidebar of a long tab (Admin > Clusters > Edit: General, Alerts): one entry per section of
// the tab; the tab shows only the selected section. Looks like the admin sidebar (side-list).
//
// Keys with the focus in the sidebar: j / k / ↑ / ↓ move (and show that section), g / G or
// Home / End the first / last entry, Enter / → / Tab go into the section. Save, Discard and the
// dirty count stay the modal's: an entry only marks its section's unsaved changes (*) or error (!).

import { For, Show, type JSX } from "solid-js";

export interface SectionNavItem {
  id: string;
  label: string;
  /** Drawn one step in (a channel under Channels). */
  sub?: boolean;
  dirty?: boolean;
  err?: boolean;
}

/** The sidebar's keys, for the `?` list of a tab that has one. */
export const SECTION_NAV_KEYS: readonly (readonly [string, string])[] = [
  ["j / k / ↑ / ↓", "Sidebar: previous / next section"],
  ["Enter / → / Tab", "Sidebar: go into the section"],
];

export function SectionNav(props: {
  label: string;
  items: readonly SectionNavItem[];
  active: string;
  onSelect: (id: string) => void;
  /** Move the focus into the section (Enter, →, Tab). */
  onEnter: () => void;
  ref?: (el: HTMLUListElement) => void;
}): JSX.Element {
  const step = (d: number) => {
    const list = props.items;
    if (!list.length) return;
    const i = Math.max(0, list.findIndex((x) => x.id === props.active));
    const next = list[Math.min(Math.max(i + d, 0), list.length - 1)]!;
    props.onSelect(next.id);
  };
  function onKeyDown(e: KeyboardEvent) {
    if (e.ctrlKey || e.metaKey || e.altKey) return;
    const take = () => {
      e.preventDefault();
      e.stopPropagation();
    };
    switch (e.key) {
      case "j":
      case "ArrowDown":
        take();
        return step(1);
      case "k":
      case "ArrowUp":
        take();
        return step(-1);
      case "g":
      case "Home":
        take();
        return step(-props.items.length);
      case "G":
      case "End":
        take();
        return step(props.items.length);
      case "Enter":
      case "ArrowRight":
        take();
        return props.onEnter();
      case "Tab":
        if (e.shiftKey) return;
        take();
        return props.onEnter();
    }
  }
  return (
    <ul
      ref={props.ref}
      class="side-list ce-subnav"
      tabindex="0"
      role="listbox"
      aria-label={props.label}
      aria-activedescendant={`ce-sub-${props.active}`}
      onKeyDown={onKeyDown}
    >
      <For each={props.items}>
        {(s) => (
          <li
            id={`ce-sub-${s.id}`}
            role="option"
            aria-selected={s.id === props.active}
            class="side-item"
            classList={{ active: s.id === props.active, "ce-subnav-sub": !!s.sub, "ce-subnav-dirty": !!s.dirty, "ce-subnav-err": !!s.err }}
            data-section={s.id}
            onClick={() => props.onSelect(s.id)}
          >
            <span class="side-mark" aria-hidden="true">
              ▶
            </span>
            <span class="side-name">{s.label}</span>
            <Show when={s.err}>
              <span class="ce-subnav-flag ce-subnav-flag-err" aria-label="has an error">
                !
              </span>
            </Show>
            <Show when={s.dirty && !s.err}>
              <span class="ce-subnav-flag" aria-label="unsaved changes">
                *
              </span>
            </Show>
          </li>
        )}
      </For>
    </ul>
  );
}

/** Focuses the first control of a section body (Enter / → / Tab from the sidebar). */
export function focusFirstIn(el: HTMLElement | undefined): void {
  const target = el?.querySelector?.<HTMLElement>(
    'input:not([disabled]), select:not([disabled]), textarea:not([disabled]), button:not([disabled]), [tabindex="0"]',
  );
  target?.focus?.({ preventScroll: false });
}
