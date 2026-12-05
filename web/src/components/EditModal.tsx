// The edit modal of an admin table row (Admin > Users, Admin > Clusters): one "edit" button on the
// row opens it. The top is the row's facts, drawn like the header's info block ("Name:" in the
// info-label colour, the value coloured as the table colours it). Under it the row's actions are a
// k9s-style menu: one row per action, "<e>  Edit connection", a cursor bar moved with j/k, the
// arrows, Tab or the mouse; Enter runs the row under the cursor and an action's key runs it
// directly. Running one closes the modal and runs the same code as the key on the table, so the
// step-up, the confirmations and the errors are those of the table. Delete and other dangerous
// actions come last, under a faint rule. Esc or a click outside closes it.

import { createMemo, createSignal, For, onMount, Show, type JSX } from "solid-js";
import type { BarItem } from "./AdminBar";
import { Modal } from "./Dialogs";
import { Hints } from "./MenuBox";

/** Does a key event press the key of an item ("x", "D", "-", "^d" for ctrl-d)? */
export function keyMatches(key: string | undefined, e: Pick<KeyboardEvent, "key" | "ctrlKey" | "metaKey" | "altKey">): boolean {
  if (!key || e.altKey || e.metaKey) return false;
  if (key.startsWith("^") && key.length > 1) return e.ctrlKey && e.key.toLowerCase() === key.slice(1).toLowerCase();
  return !e.ctrlKey && e.key === key;
}

/** The key as the modal shows it: ctrl-d for ^d. */
export const keyText = (k: string): string => (k.startsWith("^") && k.length > 1 ? `ctrl-${k.slice(1)}` : k);

/** A label as a menu row shows it: "Edit connection" for "edit connection". */
export const rowLabel = (s: string): string => s.charAt(0).toUpperCase() + s.slice(1);

/** The order of the menu: the actions as given, the dangerous ones last. */
export function menuOrder(items: readonly BarItem[]): BarItem[] {
  const shown = items.filter((i) => !i.hidden);
  return [...shown.filter((i) => !i.danger), ...shown.filter((i) => i.danger)];
}

/** The next row of the cursor: step rows on, wrapping. */
export const stepCursor = (at: number, step: number, n: number): number => (n === 0 ? 0 : (((at + step) % n) + n) % n);

export interface EditModalProps {
  title: string;
  /** The short facts at the top: [label, value]; the value is coloured by the caller like the table. */
  head: readonly (readonly [string, JSX.Element])[];
  /** The row's actions, as the row buttons were. */
  items: BarItem[];
  /** A line under the menu, e.g. why the actions are off. */
  note?: string;
  onClose: () => void;
}

const MOVE: Record<string, number> = { j: 1, ArrowDown: 1, k: -1, ArrowUp: -1 };

export function EditModal(props: EditModalProps): JSX.Element {
  let list!: HTMLDivElement;
  const rows = createMemo(() => menuOrder(props.items));
  const [at, setAt] = createSignal(0);
  const cur = () => rows()[Math.min(at(), rows().length - 1)];
  /** Closes, then runs the action once the focus went back to the table (its dialogs take it from there). */
  function run(it: BarItem | undefined) {
    if (!it || it.disabled) return;
    props.onClose();
    setTimeout(() => it.onClick(), 0);
  }
  onMount(() => {
    const first = rows().findIndex((i) => !i.disabled);
    setAt(Math.max(0, first));
    list.focus();
  });
  const firstDanger = () => rows().findIndex((i) => i.danger);
  return (
    <Modal
      title={props.title}
      onCancel={props.onClose}
      class="dialog-edit"
      foot={
        <Hints
          items={[
            ["j/k", "move"],
            ["enter", "run"],
            ["key", "run"],
            ["esc", "close"],
          ]}
        />
      }
    >
      <dl class="edit-head">
        <For each={props.head}>
          {(h) => (
            <>
              <dt>{h[0]}:</dt>
              <dd>{h[1]}</dd>
            </>
          )}
        </For>
      </dl>
      <div
        ref={list}
        class="edit-menu"
        role="menu"
        tabindex="0"
        aria-label="Actions"
        aria-activedescendant={rows().length ? `edit-act-${at()}` : undefined}
        onKeyDown={(e) => {
          const it = rows().find((i) => keyMatches(i.key, e));
          const step = e.ctrlKey || e.metaKey || e.altKey ? 0 : e.key === "Tab" ? (e.shiftKey ? -1 : 1) : (MOVE[e.key] ?? 0);
          if (it) run(it);
          else if (step) setAt(stepCursor(at(), step, rows().length));
          else if (e.key === "Home") setAt(0);
          else if (e.key === "End") setAt(rows().length - 1);
          else if (e.key === "Enter" || e.key === " ") run(cur());
          else return;
          e.preventDefault();
          e.stopPropagation();
        }}
      >
        <For each={rows()}>
          {(it, i) => (
            <>
              <Show when={i() > 0 && i() === firstDanger()}>
                <div class="edit-rule" role="separator" />
              </Show>
              <div
                id={`edit-act-${i()}`}
                role="menuitem"
                class="edit-act"
                classList={{
                  sel: at() === i(),
                  danger: !!it.danger,
                  off: !!it.disabled,
                }}
                data-action={it.key ?? it.label}
                aria-disabled={it.disabled || undefined}
                aria-keyshortcuts={it.key}
                title={it.title ?? it.label}
                onMouseEnter={() => setAt(i())}
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => {
                  setAt(i());
                  run(it);
                }}
              >
                <span class="ea-key">{it.key ? `<${keyText(it.key)}>` : ""}</span>
                <span class="ea-label">{rowLabel(it.label)}</span>
              </div>
            </>
          )}
        </For>
      </div>
      <Show when={cur()?.disabled && cur()?.title}>
        <p class="edit-why" role="status">
          {cur()!.title}
        </p>
      </Show>
      <Show when={props.note}>
        <p class="edit-note" role="note">
          {props.note}
        </p>
      </Show>
    </Modal>
  );
}
