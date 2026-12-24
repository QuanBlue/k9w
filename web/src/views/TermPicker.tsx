// The "+" of the terminal tabs: collapsible tree grouped by cluster -> namespace -> pod -> container
// (collapsed by default, except the cluster when there is only one). Three distinct modes separate everyday pod shells, ephemeral pod debug
// containers, and sensitive host-level node debug (which requires 2FA/OTP step-up).

import { createEffect, createMemo, createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { errorText, getObjectJson, objectPath, type ClusterInfo } from "../api";
import { BASE } from "../base";
import { lookClass } from "../clusters";
import { Hints, MenuBox } from "../components/MenuBox";
import { containerRefs, type PodLike } from "../containers";
import {
  buildPickTree,
  clusterNodeKey,
  podNodeKey,
  rankCandidates,
  type PickCandidate,
  type PickMode,
  type PickTreeRow,
  type PodContainersState,
} from "../term/pick";
import { visible } from "../text/visible";
import { wsURL, WsClient } from "../ws/client";
import type { TableFrame } from "../ws/protocol";

export interface PickSourceEvents {
  rows(cluster: string, kind: PickCandidate["kind"], list: readonly { ns: string; name: string }[]): void;
  error(cluster: string, kind: PickCandidate["kind"], message: string): void;
}
/** Lists the pods and nodes of a cluster until the returned function is called. */
export type PickSource = (cluster: string, ev: PickSourceEvents) => () => void;

export type ContainerLoader = (cluster: string, ns: string, pod: string) => Promise<readonly { name: string; ephemeral?: boolean }[]>;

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

const defaultLoadContainers: ContainerLoader = async (cluster, ns, pod) => {
  const { object } = await getObjectJson<PodLike>(objectPath({ group: "", version: "v1", resource: "pods" }, ns, pod), { cluster });
  return containerRefs(object)
    .filter((r) => !r.init)
    .map((r) => ({ name: r.name, ephemeral: r.ephemeral }));
};

const MODES: readonly PickMode[] = ["shell", "debug-pod", "debug-node"];

export function TermPicker(props: {
  clusters: readonly ClusterInfo[] | null;
  source?: PickSource;
  loadContainers?: ContainerLoader;
  initialMode?: PickMode;
  onPick: (c: PickCandidate, mode: PickMode) => void;
  onClose: () => void;
}): JSX.Element {
  const [mode, setMode] = createSignal<PickMode>(props.initialMode ?? "shell");
  const [q, setQ] = createSignal("");
  const [sel, setSel] = createSignal(0);
  const [expanded, setExpanded] = createSignal<ReadonlySet<string>>(new Set());
  const [containers, setContainers] = createSignal<ReadonlyMap<string, PodContainersState>>(new Map());
  const [lists, setLists] = createSignal<ReadonlyMap<string, readonly PickCandidate[]>>(new Map());
  const [errors, setErrors] = createSignal<ReadonlyMap<string, string>>(new Map());
  /** The only cluster starts open: folding it would hide nothing but the list itself. */
  const onlyCluster = createMemo(() => (props.clusters?.length === 1 ? clusterNodeKey(props.clusters[0]!.id) : null));
  const startOpen = (): ReadonlySet<string> => new Set(onlyCluster() ? [onlyCluster()!] : []);
  createEffect(() => {
    if (onlyCluster()) setExpanded(startOpen());
  });
  const source = props.source ?? wsPickSource;
  const loadContainers = props.loadContainers ?? defaultLoadContainers;
  let input!: HTMLInputElement;
  let alive = true;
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
    alive = false;
    for (const off of offs.values()) off();
    offs.clear();
  });

  const all = createMemo(() => [...lists().values()].flat());
  const matched = createMemo(() => rankCandidates(all(), q(), mode()));
  const autoExpand = () => q().trim().length > 0;
  const rows = createMemo(() => buildPickTree(matched(), mode(), expanded(), autoExpand(), containers()));
  const look = (id: string) => props.clusters?.find((c) => c.id === id);
  const curIdx = () => Math.min(sel(), Math.max(0, rows().length - 1));
  const cur = (): PickTreeRow | undefined => rows()[curIdx()];

  function ensureContainers(c: PickCandidate) {
    const pKey = podNodeKey(c.cluster, c.ns, c.name);
    const existing = containers().get(pKey);
    if (existing && (existing.state === "loading" || existing.state === "ready")) return;
    setContainers((m) => new Map(m).set(pKey, { state: "loading" }));
    void loadContainers(c.cluster, c.ns, c.name).then(
      (items) => {
        if (!alive) return;
        setContainers((m) => new Map(m).set(pKey, { state: "ready", items }));
      },
      (e) => {
        if (!alive) return;
        setContainers((m) => new Map(m).set(pKey, { state: "err", message: errorText(e) }));
      },
    );
  }

  function setOpen(key: string, open: boolean, pod?: PickCandidate) {
    setExpanded((prev) => {
      const next = new Set(prev);
      if (open) next.add(key);
      else next.delete(key);
      return next;
    });
    if (open && pod) ensureContainers(pod);
  }

  function isBranch(r: PickTreeRow): boolean {
    return r.kind === "cluster" || r.kind === "ns" || (r.kind === "pod" && r.expandable);
  }

  function activate(r: PickTreeRow | undefined) {
    if (!r || r.kind === "note") return;
    if (r.kind === "cluster" || r.kind === "ns") {
      setOpen(r.key, !r.expanded);
      return;
    }
    if (r.kind === "pod") {
      if (r.expandable) {
        setOpen(r.key, !r.expanded, r.candidate);
        return;
      }
      props.onPick(r.candidate, mode());
      return;
    }
    if (r.kind === "container" || r.kind === "node") {
      props.onPick(r.candidate, mode());
    }
  }

  function switchMode(next: PickMode) {
    if (next === mode()) return;
    setMode(next);
    setSel(0);
    setExpanded(startOpen());
  }

  function stepMode(delta: number) {
    const i = MODES.indexOf(mode());
    switchMode(MODES[(i + delta + MODES.length) % MODES.length]!);
  }

  function onKey(e: KeyboardEvent) {
    if (e.ctrlKey || e.metaKey || e.altKey) return;
    let handled = true;
    const list = rows();
    const r = cur();
    if (e.key === "ArrowDown") setSel((i) => Math.min(list.length - 1, i + 1));
    else if (e.key === "ArrowUp") setSel((i) => Math.max(0, i - 1));
    else if (e.key === "PageDown") setSel((i) => Math.min(list.length - 1, i + 10));
    else if (e.key === "PageUp") setSel((i) => Math.max(0, i - 10));
    else if (e.key === "Tab") stepMode(e.shiftKey ? -1 : 1);
    else if (e.key === "Enter") activate(r);
    else if (e.key === "ArrowRight" && q() === "" && r && isBranch(r)) {
      if (!("expanded" in r && r.expanded)) {
        setOpen(r.key, true, r.kind === "pod" ? r.candidate : undefined);
      } else if (curIdx() + 1 < list.length) {
        setSel(curIdx() + 1);
      }
    } else if (e.key === "ArrowLeft" && q() === "" && r) {
      if (isBranch(r) && "expanded" in r && r.expanded) {
        setOpen(r.key, false);
      } else if ("parentKey" in r) {
        const pi = list.findIndex((x) => x.key === r.parentKey);
        if (pi >= 0) setSel(pi);
      }
    } else if (e.key === "Escape") props.onClose();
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

  const placeholder = () =>
    mode() === "debug-node" ? "node name or cluster" : "pod name, ns/name or cluster";

  const emptyText = () =>
    q() ? `nothing matches "${q()}"` : mode() === "debug-node" ? "no nodes" : "no pods";

  return (
    <MenuBox
      title="New terminal"
      count={matched().length}
      titleId="term-pick-title"
      modal
      overlay
      class="picker term-picker"
      onClose={props.onClose}
      foot={<Hints items={[["type", "find"], ["↑/↓", "move"], ["←/→", "fold"], ["tab", "mode"], ["enter", "open"], ["esc", "close"]]} />}
    >
      <div class="term-pick-modes" role="radiogroup" aria-label="What to open">
        <button
          type="button"
          class="btn"
          classList={{ "btn-dim": mode() !== "shell" }}
          role="radio"
          aria-checked={mode() === "shell"}
          tabindex="-1"
          title="Open an interactive shell inside an existing container of a pod"
          onMouseDown={(e) => e.preventDefault()}
          onClick={() => switchMode("shell")}
        >
          &lt;Shell in a pod&gt;
        </button>
        <button
          type="button"
          class="btn"
          classList={{ "btn-dim": mode() !== "debug-pod" }}
          role="radio"
          aria-checked={mode() === "debug-pod"}
          tabindex="-1"
          title="Attach a temporary ephemeral debug container to a pod"
          onMouseDown={(e) => e.preventDefault()}
          onClick={() => switchMode("debug-pod")}
        >
          &lt;Debug a pod&gt;
        </button>
        <button
          type="button"
          class="btn term-pick-mode-node"
          classList={{ "btn-dim": mode() !== "debug-node" }}
          role="radio"
          aria-checked={mode() === "debug-node"}
          tabindex="-1"
          title="Privileged host-level node debugger (requires 2FA / OTP)"
          onMouseDown={(e) => e.preventDefault()}
          onClick={() => switchMode("debug-node")}
        >
          &lt;Debug a node&gt; <span class="term-pick-otp">OTP</span>
        </button>
      </div>
      <Show when={mode() === "debug-node"}>
        <div class="term-pick-hint">Privileged host-level node debug — requires 2FA/OTP verification.</div>
      </Show>
      <input
        ref={input}
        class="theme-filter"
        type="text"
        placeholder={placeholder()}
        aria-label={mode() === "debug-node" ? "Find a node" : "Find a pod"}
        autocomplete="off"
        spellcheck={false}
        value={q()}
        onInput={(e) => {
          setQ(e.currentTarget.value);
          setSel(0);
        }}
      />
      <div class="picker-list term-pick-list" role="tree" aria-labelledby="term-pick-title" aria-activedescendant={cur() ? `term-pick-${curIdx()}` : undefined}>
        <For each={rows()}>
          {(r, i) => {
            const selected = () => cur()?.key === r.key;
            const branch = isBranch(r);
            return (
              <div
                id={`term-pick-${i()}`}
                role="treeitem"
                aria-level={r.depth + 1}
                aria-expanded={branch ? ("expanded" in r && r.expanded) : undefined}
                aria-selected={selected()}
                class={`picker-item term-pick-row term-pick-d${r.depth} term-pick-t-${r.kind}`}
                classList={{ sel: selected(), "term-pick-err": r.kind === "note" && !!r.err }}
                data-term-pick={
                  r.kind === "pod" || r.kind === "node"
                    ? `${r.candidate.cluster}/${r.candidate.kind}/${r.candidate.ns}/${r.candidate.name}`
                    : r.kind === "container"
                      ? `${r.candidate.cluster}/container/${r.candidate.ns}/${r.candidate.name}/${r.container}`
                      : r.key
                }
                onClick={() => {
                  setSel(i());
                  activate(r);
                }}
              >
                <Show when={r.kind === "cluster"}>
                  {(() => {
                    const cr = r as Extract<PickTreeRow, { kind: "cluster" }>;
                    const unit = mode() === "debug-node" ? (cr.count === 1 ? "node" : "nodes") : cr.count === 1 ? "pod" : "pods";
                    return (
                      <>
                        <span class="term-tree-caret" aria-hidden="true">
                          {cr.expanded ? "▾" : "▸"}
                        </span>
                        <span class={`cl-mark term-tab-cluster ${lookClass(look(cr.cluster)?.color)}`}>{visible(look(cr.cluster)?.label || cr.cluster)}</span>
                        <span class="term-tree-count">
                          {cr.count} {unit}
                        </span>
                      </>
                    );
                  })()}
                </Show>
                <Show when={r.kind === "ns"}>
                  {(() => {
                    const nr = r as Extract<PickTreeRow, { kind: "ns" }>;
                    return (
                      <>
                        <span class="term-tree-caret" aria-hidden="true">
                          {nr.expanded ? "▾" : "▸"}
                        </span>
                        <span class="term-tree-ns">{nr.ns}</span>
                        <span class="term-tree-count">{nr.count}</span>
                      </>
                    );
                  })()}
                </Show>
                <Show when={r.kind === "pod"}>
                  {(() => {
                    const pr = r as Extract<PickTreeRow, { kind: "pod" }>;
                    return (
                      <>
                        <span class="term-tree-caret" aria-hidden="true">
                          {pr.expandable ? (pr.expanded ? "▾" : "▸") : "•"}
                        </span>
                        <span class="term-pick-kind">pod</span>
                        <span class="term-pick-name">{pr.candidate.name}</span>
                      </>
                    );
                  })()}
                </Show>
                <Show when={r.kind === "container"}>
                  {(() => {
                    const kr = r as Extract<PickTreeRow, { kind: "container" }>;
                    return (
                      <>
                        <span class="term-tree-caret" aria-hidden="true">
                          └
                        </span>
                        <span class="term-pick-kind">ctr</span>
                        <span class="term-pick-name">{kr.container}</span>
                        <Show when={kr.ephemeral}>
                          <span class="term-tree-tag">ephemeral</span>
                        </Show>
                      </>
                    );
                  })()}
                </Show>
                <Show when={r.kind === "node"}>
                  {(() => {
                    const dr = r as Extract<PickTreeRow, { kind: "node" }>;
                    return (
                      <>
                        <span class="term-tree-caret" aria-hidden="true">
                          •
                        </span>
                        <span class="term-pick-kind">node</span>
                        <span class="term-pick-name">{dr.candidate.name}</span>
                      </>
                    );
                  })()}
                </Show>
                <Show when={r.kind === "note"}>
                  {(() => {
                    const tr = r as Extract<PickTreeRow, { kind: "note" }>;
                    return (
                      <>
                        <span class="term-tree-caret" aria-hidden="true">
                          └
                        </span>
                        <span class="term-tree-note">{tr.text}</span>
                      </>
                    );
                  })()}
                </Show>
              </div>
            );
          }}
        </For>
        <Show when={loading()}>
          <div class="picker-note"> reading the pods and nodes…</div>
        </Show>
        <Show when={!loading() && rows().length === 0}>
          <div class="picker-note"> {emptyText()}</div>
        </Show>
        <For each={notes()}>{(n) => <div class="picker-note cl-dim"> {n}</div>}</For>
      </div>
    </MenuBox>
  );
}
