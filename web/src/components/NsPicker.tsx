// Namespace picker of the Pulses view ("n"): "all" first, then the namespaces. j/k and the
// arrows move, Enter picks, Esc closes, "/" filters; a click on a row picks too. When the
// namespaces cannot be listed the favourites stand in, and a name typed in the filter is a row.

import { createEffect, createMemo, createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { nsChoices } from "../pulses";
import { Hints, MenuBox } from "./MenuBox";

export function NsPicker(props: {
  /** null: could not be listed; undefined: still being read. */
  names: readonly string[] | null | undefined;
  favs: readonly string[];
  /** Offer the "all" row; false for a user limited to some namespaces. */
  all?: boolean;
  /** The namespace in use, "" for all. */
  current: string;
  onPick: (ns: string) => void;
  onClose: () => void;
}): JSX.Element {
  let list!: HTMLDivElement;
  let filterInput!: HTMLInputElement;
  const [q, setQ] = createSignal("");
  const rows = createMemo(() => nsChoices(props.names === undefined ? [] : props.names, props.favs, q(), props.all !== false));
  const [sel, setSel] = createSignal(props.current);
  const idx = () => rows().findIndex((r) => r.value === sel());
  const cur = () => (idx() >= 0 ? sel() : (rows()[0]?.value ?? ""));
  const optId = (v: string) => `nspick-opt-${v === "" ? "_all" : v}`;
  const move = (to: (i: number, n: number) => number) => {
    const l = rows();
    if (l.length) setSel(l[Math.max(0, Math.min(l.length - 1, to(Math.max(0, idx()), l.length)))]!.value);
  };

  createEffect(() => {
    const id = optId(cur());
    queueMicrotask(() => document.getElementById(id)?.scrollIntoView({ block: "nearest" }));
  });

  function pick() {
    if (rows().length) props.onPick(cur());
  }
  /** Esc: the filter first, then the picker. */
  function escape() {
    if (q()) {
      setQ("");
      filterInput.blur();
      list.focus({ preventScroll: true });
    } else props.onClose();
  }
  function onKey(e: KeyboardEvent) {
    if (e.ctrlKey || e.metaKey || e.altKey) return;
    const typing = e.target === filterInput;
    if (typing && e.key !== "Escape" && e.key !== "Enter" && e.key !== "ArrowDown" && e.key !== "ArrowUp") {
      e.stopPropagation(); // typed into the filter: no global key sees it
      return;
    }
    let handled = true;
    if (e.key === "ArrowDown" || (!typing && e.key === "j")) move((i) => i + 1);
    else if (e.key === "ArrowUp" || (!typing && e.key === "k")) move((i) => i - 1);
    else if (e.key === "Home" || (!typing && e.key === "g")) move(() => 0);
    else if (e.key === "End" || (!typing && e.key === "G")) move((_, n) => n - 1);
    else if (e.key === "Enter") {
      // Enter in the filter picks the first match, as the typist expects.
      if (typing) setSel(rows()[0]?.value ?? "");
      pick();
    } else if (e.key === "Escape" || (!typing && e.key === "q")) escape();
    else if (e.key === "/" && !typing) filterInput.focus();
    else handled = false;
    if (!handled) return;
    e.preventDefault();
    e.stopPropagation();
  }
  onMount(() => {
    document.addEventListener("keydown", onKey, true);
    queueMicrotask(() => list.focus({ preventScroll: true }));
  });
  onCleanup(() => document.removeEventListener("keydown", onKey, true));

  return (
    <MenuBox
      title="Namespace"
      count={rows().length}
      titleId="nspick-title"
      modal
      overlay
      class="picker ns-picker"
      onClose={props.onClose}
      foot={<Hints items={[["j/k", "move"], ["/", "filter"], ["enter", "pick"], ["esc", "close"], ["click", "a row"]]} />}
    >
      <input
        ref={filterInput}
        class="theme-filter"
        type="text"
        placeholder="/ to filter"
        aria-label="Filter namespaces"
        autocomplete="off"
        spellcheck={false}
        value={q()}
        onInput={(e) => setQ(e.currentTarget.value)}
      />
      <div ref={list} class="picker-list ns-list" role="listbox" tabindex="0" aria-labelledby="nspick-title" aria-activedescendant={rows().length ? optId(cur()) : undefined}>
        <For each={rows()}>
          {(r) => (
            <div
              id={optId(r.value)}
              role="option"
              class="picker-item"
              classList={{ sel: cur() === r.value }}
              aria-selected={cur() === r.value}
              onClick={() => {
                setSel(r.value);
                props.onPick(r.value);
              }}
            >
              <span class="cp-mark">{r.value === props.current ? "*" : " "}</span> {r.label}
              {r.note ? <span class="picker-note"> {r.note}</span> : null}
            </div>
          )}
        </For>
        <Show when={props.names === undefined}>
          <div class="picker-note"> reading the namespaces…</div>
        </Show>
        <Show when={props.names === null}>
          <div class="picker-note"> cannot list namespaces: showing your recent ones; type a name to use another</div>
        </Show>
        <Show when={rows().length === 0 && props.names !== undefined}>
          <div class="picker-note"> no namespace matches "{q()}"</div>
        </Show>
      </div>
    </MenuBox>
  );
}
