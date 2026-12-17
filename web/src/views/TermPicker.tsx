// The "+" of the terminal tabs: type to find a pod (shell or debug) or a node (debug) on any cluster
// the user can see; Enter goes on to the container picker or the debug dialog. The rows come from
// a list subscription per cluster, kept while the picker is open.

import { createMemo, createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import type { ClusterInfo } from "../api";
import { BASE } from "../base";
import { lookClass } from "../clusters";
import { Hints, MenuBox } from "../components/MenuBox";
import { candidateKey, rankCandidates, type PickCandidate, type PickMode } from "../term/pick";
import { visible } from "../text/visible";
import { wsURL, WsClient } from "../ws/client";
import type { TableFrame } from "../ws/protocol";

export interface PickSourceEvents {
  rows(cluster: string, kind: PickCandidate["kind"], list: readonly { ns: string; name: string }[]): void;
  error(cluster: string, kind: PickCandidate["kind"], message: string): void;
}
/** Lists the pods and nodes of a cluster until the returned function is called. */
export type PickSource = (cluster: string, ev: PickSourceEvents) => () => void;

/** The page's source: a socket of the cluster with a pods and a nodes subscription. */
export const wsPickSource: PickSource = (cluster, ev) => {
  const c = new WsClient(wsURL(window.location, BASE, cluster));
  c.start();
  const offs = (["pod", "node"] as const).map((kind) => {
    const rows = new Map<string, { ns: string; name: string }>();
    return c.subscribe(kind === "pod" ? "v1/pods" : "v1/nodes", "", (f: TableFrame) => {
      if (f.t === "err") return ev.error(cluster, kind, f.message);
      if (f.t === "cols") rows.clear();
      else if (f.t === "rows") for (const r of f.rows) rows.set(r.uid, { ns: r.ns, name: r.name });
      else if (f.t === "diff") {
        for (const r of [...(f.add ?? []), ...(f.upd ?? [])]) rows.set(r.uid, { ns: r.ns, name: r.name });
        for (const uid of f.del ?? []) rows.delete(uid);
      } else return;
      ev.rows(cluster, kind, [...rows.values()]);
    });
  });
  return () => {
    for (const off of offs) off();
    c.stop();
  };
};

export function TermPicker(props: {
  clusters: readonly ClusterInfo[] | null;
  source?: PickSource;
  initialMode?: PickMode;
  onPick: (c: PickCandidate, mode: PickMode) => void;
  onClose: () => void;
}): JSX.Element {
  const [mode, setMode] = createSignal<PickMode>(props.initialMode ?? "shell");
  const [q, setQ] = createSignal("");
  const [sel, setSel] = createSignal(0);
  const [lists, setLists] = createSignal<ReadonlyMap<string, readonly PickCandidate[]>>(new Map());
  const [errors, setErrors] = createSignal<ReadonlyMap<string, string>>(new Map());
  const source = props.source ?? wsPickSource;
  let input!: HTMLInputElement;
  const offs = new Map<string, () => void>();
  const watch = (ids: readonly string[]) => {
    for (const id of ids) {
      if (offs.has(id)) continue;
      offs.set(
        id,
        source(id, {
          rows: (cluster, kind, list) =>
            setLists((m) => new Map(m).set(`${cluster}/${kind}`, list.map((r) => ({ cluster, kind, ns: kind === "node" ? "" : r.ns, name: r.name })))),
          error: (cluster, kind, message) => setErrors((m) => new Map(m).set(`${cluster}/${kind}`, message)),
        }),
      );
    }
  };
  createMemo(() => watch((props.clusters ?? []).map((c) => c.id)));
  onCleanup(() => {
    for (const off of offs.values()) off();
    offs.clear();
  });
  const all = createMemo(() => [...lists().values()].flat());
  const rows = createMemo(() => rankCandidates(all(), q(), mode()));
  const look = (id: string) => props.clusters?.find((c) => c.id === id);
  const cur = () => rows()[Math.min(sel(), Math.max(0, rows().length - 1))];
  const pick = (c: PickCandidate | undefined) => c && props.onPick(c, mode());
  const toggle = () => {
    setMode((m) => (m === "shell" ? "debug" : "shell"));
    setSel(0);
  };
  function onKey(e: KeyboardEvent) {
    if (e.ctrlKey || e.metaKey || e.altKey) return;
    let handled = true;
    if (e.key === "ArrowDown") setSel((i) => Math.min(rows().length - 1, i + 1));
    else if (e.key === "ArrowUp") setSel((i) => Math.max(0, i - 1));
    else if (e.key === "PageDown") setSel((i) => Math.min(rows().length - 1, i + 10));
    else if (e.key === "PageUp") setSel((i) => Math.max(0, i - 10));
    else if (e.key === "Tab") toggle();
    else if (e.key === "Enter") pick(cur());
    else if (e.key === "Escape") props.onClose();
    else handled = false;
    if (handled) {
      e.preventDefault();
      e.stopPropagation();
      return;
    }
    // Typed into the filter: no key of the app sees it.
    if (e.target === input) e.stopPropagation();
  }
  onMount(() => {
    document.addEventListener("keydown", onKey, true);
    queueMicrotask(() => input?.focus({ preventScroll: true }));
  });
  onCleanup(() => document.removeEventListener("keydown", onKey, true));
  const notes = () => [...errors().entries()].map(([k, msg]) => `${k.replace("/", " ")}s: ${msg}`);
  const loading = () => props.clusters === null || (props.clusters.length > 0 && lists().size + errors().size === 0);
  return (
    <MenuBox
      title="New terminal"
      count={rows().length}
      titleId="term-pick-title"
      modal
      overlay
      class="picker term-picker"
      onClose={props.onClose}
      foot={<Hints items={[["type", "find"], ["↑/↓", "move"], ["tab", "shell / debug"], ["enter", "open"], ["esc", "close"]]} />}
    >
      <div class="term-pick-modes" role="radiogroup" aria-label="What to open">
        <button type="button" class="btn" classList={{ "btn-dim": mode() !== "shell" }} role="radio" aria-checked={mode() === "shell"} tabindex="-1" onMouseDown={(e) => e.preventDefault()} onClick={() => mode() !== "shell" && toggle()}>
          &lt;Shell in a pod&gt;
        </button>{" "}
        <button type="button" class="btn" classList={{ "btn-dim": mode() !== "debug" }} role="radio" aria-checked={mode() === "debug"} tabindex="-1" onMouseDown={(e) => e.preventDefault()} onClick={() => mode() !== "debug" && toggle()}>
          &lt;Debug a pod or node&gt;
        </button>
      </div>
      <input
        ref={input}
        class="theme-filter"
        type="text"
        placeholder={mode() === "shell" ? "pod name, ns/name or cluster" : "pod or node name, ns/name or cluster"}
        aria-label="Find a pod or node"
        autocomplete="off"
        spellcheck={false}
        value={q()}
        onInput={(e) => {
          setQ(e.currentTarget.value);
          setSel(0);
        }}
      />
      <div class="picker-list term-pick-list" role="listbox" aria-labelledby="term-pick-title" aria-activedescendant={cur() ? `term-pick-${sel()}` : undefined}>
        <For each={rows()}>
          {(c, i) => (
            <div
              id={`term-pick-${i()}`}
              role="option"
              class="picker-item term-pick-row"
              classList={{ sel: cur() !== undefined && candidateKey(cur()!) === candidateKey(c) }}
              aria-selected={cur() !== undefined && candidateKey(cur()!) === candidateKey(c)}
              data-term-pick={`${c.cluster}/${c.kind}/${c.ns}/${c.name}`}
              onClick={() => pick(c)}
            >
              <span class={`cl-mark term-tab-cluster ${lookClass(look(c.cluster)?.color)}`}>{visible(look(c.cluster)?.label || c.cluster)}</span>{" "}
              <span class="term-pick-kind">{c.kind}</span> <span class="term-pick-name">{c.kind === "node" ? c.name : `${c.ns}/${c.name}`}</span>
            </div>
          )}
        </For>
        <Show when={loading()}>
          <div class="picker-note"> reading the pods and nodes…</div>
        </Show>
        <Show when={!loading() && rows().length === 0}>
          <div class="picker-note"> {q() ? `nothing matches "${q()}"` : mode() === "shell" ? "no pods" : "no pods or nodes"}</div>
        </Show>
        <For each={notes()}>{(n) => <div class="picker-note cl-dim"> {n}</div>}</For>
      </div>
    </MenuBox>
  );
}
