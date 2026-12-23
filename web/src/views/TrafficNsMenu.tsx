// The namespaces of the traffic map ("n"): each row shows or hides one. Hiding only tidies the
// map: the choice is this browser's, and rights are the server's business.

import { createMemo, createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { Hints, MenuBox } from "../components/MenuBox";

export interface TrafficNsRow {
  ns: string;
  count: number;
}

export function TrafficNsMenu(props: { rows: readonly TrafficNsRow[]; hidden: readonly string[]; onChange: (hidden: string[]) => void; onClose: () => void }): JSX.Element {
  let list!: HTMLDivElement;
  let filter!: HTMLInputElement;
  const [q, setQ] = createSignal("");
  const rows = createMemo(() => props.rows.filter((r) => r.ns.includes(q().trim().toLowerCase())));
  const [sel, setSel] = createSignal(props.rows[0]?.ns ?? "");
  const cur = () => (rows().some((r) => r.ns === sel()) ? sel() : (rows()[0]?.ns ?? ""));
  const optId = (ns: string) => `tmns-opt-${ns}`;

  const toggle = (ns: string) => ns && props.onChange(props.hidden.includes(ns) ? props.hidden.filter((h) => h !== ns) : [...props.hidden, ns]);
  const only = (ns: string) => ns && props.onChange(props.rows.map((r) => r.ns).filter((n) => n !== ns));
  function move(to: (i: number, n: number) => number) {
    const l = rows();
    if (!l.length) return;
    const next = l[Math.max(0, Math.min(l.length - 1, to(l.findIndex((r) => r.ns === cur()), l.length)))]!.ns;
    setSel(next);
    document.getElementById(optId(next))?.scrollIntoView({ block: "nearest" });
  }

  function onKey(e: KeyboardEvent) {
    if (e.ctrlKey || e.metaKey || e.altKey) return;
    const typing = e.target === filter;
    if (typing && !["Escape", "Enter", "ArrowDown", "ArrowUp"].includes(e.key)) {
      e.stopPropagation(); // typed into the filter: no global key sees it
      return;
    }
    if (e.key === "ArrowDown" || e.key === "j") move((i) => i + 1);
    else if (e.key === "ArrowUp" || e.key === "k") move((i) => i - 1);
    else if (e.key === "Home" || e.key === "g") move(() => 0);
    else if (e.key === "End" || e.key === "G") move((_, n) => n - 1);
    else if (e.key === "Enter" || e.key === " ") toggle(cur());
    else if (e.key === "o") only(cur());
    else if (e.key === "a") props.onChange([]);
    else if (e.key === "/") filter.focus();
    else if (e.key === "Escape" || e.key === "q" || e.key === "n") {
      if (q()) {
        setQ("");
        list.focus({ preventScroll: true });
      } else props.onClose();
    } else return;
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
      title="Namespaces on the map"
      count={`${props.rows.filter((r) => !props.hidden.includes(r.ns)).length}/${props.rows.length}`}
      titleId="tmns-title"
      modal
      overlay
      class="picker ns-picker"
      onClose={props.onClose}
      foot={<Hints items={[["space", "show / hide"], ["o", "only this one"], ["a", "show all"], ["/", "filter"], ["esc", "close"]]} />}
    >
      <input ref={filter} class="theme-filter" type="text" placeholder="/ to filter" aria-label="Filter namespaces" autocomplete="off" spellcheck={false} value={q()} onInput={(e) => setQ(e.currentTarget.value)} />
      <div ref={list} class="picker-list ns-list" role="listbox" aria-multiselectable="true" tabindex="0" aria-labelledby="tmns-title" aria-activedescendant={cur() ? optId(cur()) : undefined}>
        <For each={rows()}>
          {(r) => (
            <div
              id={optId(r.ns)}
              role="option"
              class="picker-item"
              classList={{ sel: cur() === r.ns }}
              aria-selected={!props.hidden.includes(r.ns)}
              onClick={() => {
                setSel(r.ns);
                toggle(r.ns);
              }}
            >
              <span class="cp-mark">{props.hidden.includes(r.ns) ? "[ ]" : "[x]"}</span> {r.ns}
              <span class="picker-note"> {r.count ? `${r.count} workload${r.count === 1 ? "" : "s"}` : "not seen in this window"}</span>
            </div>
          )}
        </For>
        <Show when={!rows().length}>
          <div class="picker-note"> no namespace matches "{q()}"</div>
        </Show>
      </div>
    </MenuBox>
  );
}
