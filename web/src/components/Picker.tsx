// Small keyboard list used to pick a container (k9s shows a similar dialog).

import { createSignal, For, onCleanup, onMount, type JSX } from "solid-js";
import { isTypingTarget } from "../keys";
import { Hints, MenuBox } from "./MenuBox";

export interface PickItem {
  value: string;
  label: string;
  note?: string;
}

export function Picker(props: { title: string; items: PickItem[]; onPick: (v: string) => void; onCancel: () => void; extra?: JSX.Element }): JSX.Element {
  let el!: HTMLDivElement;
  const [i, setI] = createSignal(0);
  const id = (n: number) => `pick-${n}`;
  // On document, not on the list: a mouse click elsewhere must not leave the keys dead.
  function onKey(e: KeyboardEvent) {
    if (e.defaultPrevented || e.ctrlKey || e.metaKey || e.altKey || (e.key !== "Escape" && isTypingTarget(e.target))) return;
    if (document.querySelector(".overlay")) return; // help or step-up on top
    const n = props.items.length;
    let handled = true;
    if (e.key === "j" || e.key === "ArrowDown") setI((x) => Math.min(n - 1, x + 1));
    else if (e.key === "k" || e.key === "ArrowUp") setI((x) => Math.max(0, x - 1));
    else if (e.key === "g" || e.key === "Home") setI(0);
    else if (e.key === "G" || e.key === "End") setI(n - 1);
    else if (e.key === "Enter") props.onPick(props.items[i()]!.value);
    else if (e.key === "Escape") props.onCancel();
    else if (/^[1-9]$/.test(e.key) && Number(e.key) <= n) props.onPick(props.items[Number(e.key) - 1]!.value);
    else handled = false;
    if (handled) e.preventDefault();
  }
  onMount(() => {
    el.focus();
    document.addEventListener("keydown", onKey);
  });
  onCleanup(() => document.removeEventListener("keydown", onKey));
  return (
    <MenuBox title={props.title} titleId="picker-title" modal onClose={props.onCancel} class="picker" foot={<Hints items={[["enter", "select"], ["esc", "back"]]} />}>
        {props.extra}
        <div
          ref={el}
          class="picker-list"
          role="listbox"
          tabindex="0"
          aria-labelledby="picker-title"
          aria-activedescendant={id(i())}
        >
          <For each={props.items}>
            {(it, n) => (
              <div
                id={id(n())}
                role="option"
                class="picker-item"
                classList={{ sel: i() === n() }}
                aria-selected={i() === n()}
                onClick={() => props.onPick(it.value)}
              >
                <span class="mk mk-num">&lt;{n() + 1}&gt;</span> {it.label}
                {it.note ? <span class="picker-note"> {it.note}</span> : null}
              </div>
            )}
          </For>
        </div>
    </MenuBox>
  );
}
