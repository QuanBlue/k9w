// The edit modal of an admin table row (Admin > Users, Admin > Clusters): one "edit" button on the
// row opens it, and it holds every action of the row as a button with its key. A button, or its key
// pressed inside the modal, closes the modal and runs the same code as the key on the table, so the
// step-up, the confirmations and the errors are those of the table. Tab and the arrows move between
// the buttons; Esc or a click outside closes it.

import { For, onMount, Show, type JSX } from "solid-js";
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
const keyText = (k: string) => (k.startsWith("^") && k.length > 1 ? `ctrl-${k.slice(1)}` : k);

export interface EditModalProps {
  title: string;
  /** The short facts at the top: [label, value]. */
  head: readonly (readonly [string, JSX.Element])[];
  /** The row's actions, as the row buttons were. */
  items: BarItem[];
  /** A line under the buttons, e.g. why they are off. */
  note?: string;
  onClose: () => void;
}

export function EditModal(props: EditModalProps): JSX.Element {
  let box!: HTMLDivElement;
  const shown = () => props.items.filter((i) => !i.hidden);
  /** Closes, then runs the action once the focus went back to the table (its dialogs take it from there). */
  function run(it: BarItem) {
    if (it.disabled) return;
    props.onClose();
    setTimeout(() => it.onClick(), 0);
  }
  onMount(() => {
    const first = box.querySelector<HTMLButtonElement>("button.edit-act:not(:disabled)");
    (first ?? box).focus();
  });
  return (
    <Modal title={props.title} onCancel={props.onClose} class="dialog-edit" foot={<Hints items={[["tab", "next"], ["enter", "run"], ["key", "run"], ["esc", "close"]]} />}>
      <div
        ref={box}
        class="edit-modal"
        tabindex="-1"
        onKeyDown={(e) => {
          const it = shown().find((i) => keyMatches(i.key, e));
          if (!it) return;
          e.preventDefault();
          e.stopPropagation();
          run(it);
        }}
      >
        <dl class="edit-head">
          <For each={props.head}>
            {(h) => (
              <>
                <dt>{h[0]}</dt>
                <dd>{h[1]}</dd>
              </>
            )}
          </For>
        </dl>
        <div class="edit-acts" role="group" aria-label="Actions">
          <For each={shown()}>
            {(it) => (
              <button
                type="button"
                class="btn edit-act"
                classList={{ "btn-danger": !!it.danger }}
                disabled={it.disabled}
                title={it.title ?? it.label}
                aria-keyshortcuts={it.key}
                onClick={() => run(it)}
              >
                <Show when={it.key}>{(k) => <kbd>{keyText(k())}</kbd>}</Show> {it.label}
              </button>
            )}
          </For>
        </div>
        <Show when={props.note}>
          <p class="edit-note" role="note">
            {props.note}
          </p>
        </Show>
      </div>
    </Modal>
  );
}
