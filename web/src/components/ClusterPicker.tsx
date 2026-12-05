// ":ctx" picker, like the contexts view of k9s: the clusters with their status and version.
// j/k and the arrows move, Enter switches, Esc closes, "/" filters; a click on a row switches
// too. The list is read when the picker opens (the status is the server's cached health check).

import { createEffect, createMemo, createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import type { ClusterInfo } from "../api";
import { matchClusters, SHARED_AUDIT_NOTE, SHARED_IDENTITY, statusLabel } from "../clusters";
import { ClusterMark } from "./ClusterMark";
import { Hints, MenuBox } from "./MenuBox";
import { visible } from "../text/visible";

export function ClusterPicker(props: {
  /** null while the list is being read. */
  clusters: readonly ClusterInfo[] | null;
  /** Why the list could not be read. */
  error?: string | null;
  /** The cluster in use. */
  current: string;
  onPick: (id: string) => void;
  onClose: () => void;
}): JSX.Element {
  let list!: HTMLDivElement;
  let filterInput!: HTMLInputElement;
  const [q, setQ] = createSignal("");
  const rows = createMemo(() => matchClusters(props.clusters ?? [], q()));
  const [sel, setSel] = createSignal(props.current);
  const idx = () => rows().findIndex((c) => c.id === sel());
  const cur = () => (idx() >= 0 ? sel() : (rows()[0]?.id ?? ""));
  const move = (to: (i: number, n: number) => number) => {
    const l = rows();
    if (l.length) setSel(l[Math.max(0, Math.min(l.length - 1, to(Math.max(0, idx()), l.length)))]!.id);
  };

  createEffect(() => {
    const id = cur();
    queueMicrotask(() => document.getElementById(`cluster-opt-${id}`)?.scrollIntoView({ block: "nearest" }));
  });

  function pick(id: string) {
    if (id) props.onPick(id);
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
      if (typing) list.focus({ preventScroll: true });
      else pick(cur());
    } else if (e.key === "Escape" || (!typing && e.key === "q")) escape();
    else if (e.key === "/" && !typing) filterInput.focus();
    else handled = false;
    if (!handled) return;
    e.preventDefault();
    e.stopPropagation();
  }
  onMount(() => {
    document.addEventListener("keydown", onKey, true);
    queueMicrotask(() => list.focus({ preventScroll: true })); // after the prompt hands focus back
  });
  onCleanup(() => document.removeEventListener("keydown", onKey, true));

  return (
    <MenuBox
      title="Clusters"
      count={rows().length}
      titleId="cluster-title"
      modal
      overlay
      class="picker cluster-picker"
      onClose={props.onClose}
      foot={<Hints items={[["j/k", "move"], ["/", "filter"], ["enter", "switch"], ["esc", "close"], ["click", "a row"]]} />}
    >
        <input
          ref={filterInput}
          class="theme-filter"
          type="text"
          placeholder="/ to filter"
          aria-label="Filter clusters"
          autocomplete="off"
          spellcheck={false}
          value={q()}
          onInput={(e) => setQ(e.currentTarget.value)}
        />
        <div class="cp-row cp-head" aria-hidden="true">
          <span />
          <span>ID</span>
          <span>NAME</span>
          <span>MODE</span>
          <span>STATUS</span>
          <span>VERSION</span>
          <span>SERVER</span>
        </div>
        <div ref={list} class="picker-list cp-list" role="listbox" tabindex="0" aria-labelledby="cluster-title" aria-activedescendant={rows().length ? `cluster-opt-${cur()}` : undefined}>
          <For each={rows()}>
            {(c) => (
              <div
                id={`cluster-opt-${c.id}`}
                role="option"
                class="picker-item cp-row"
                classList={{ sel: cur() === c.id }}
                aria-selected={cur() === c.id}
                title={`Switch to ${visible(c.displayName)} (${c.id})`}
                onClick={() => {
                  setSel(c.id);
                  pick(c.id);
                }}
              >
                <span class="cp-mark">{c.id === props.current ? "*" : ""}</span>
                <span class="cp-id">{c.id}</span>
                <span class="cp-name" title={visible(c.displayName)}>
                  <ClusterMark cluster={c} />
                  <span class="cp-dname">{visible(c.displayName)}</span>
                </span>
                <span class="cp-mode">
                  <Show when={c.sharedIdentity} fallback={<span class="cl-dim">-</span>}>
                    <span class="cl-warnc cp-shared" title={`Shared identity: ${SHARED_AUDIT_NOTE}`}>
                      {SHARED_IDENTITY}
                    </span>
                  </Show>
                </span>
                <span class={`cp-status cl-${c.status === "ok" ? "ok" : c.status === "unreachable" ? "bad" : "dim"}`}>{statusLabel(c.status)}</span>
                <span class="cp-ver">{c.version ?? "-"}</span>
                <span class="cp-server" title={c.server}>{c.server}</span>
              </div>
            )}
          </For>
          <Show when={props.clusters === null && !props.error}>
            <div class="picker-note"> reading the clusters…</div>
          </Show>
          <Show when={props.error}>
            <div class="picker-note cl-bad"> cannot read the clusters: {props.error}</div>
          </Show>
          <Show when={props.clusters !== null && rows().length === 0}>
            <div class="picker-note"> no cluster matches "{q()}"</div>
          </Show>
        </div>
    </MenuBox>
  );
}
