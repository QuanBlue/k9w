// :overview, the page k9w opens on (and after :ctx): four framed blocks, each a small table.
// 1 what needs attention, 2 the namespaces, 3 the cluster and its nodes, 4 the Warning events
// and the changed workloads of the last hour. Keys: 1-4 and Tab / Shift-Tab pick the block,
// j k (and the other nav keys) move in it, Enter opens what the row names, d describes it,
// / filters the block. The report (GET /api/overview) is read every 10 s while the page is
// visible, not while the tab is hidden. Rendering helpers are in overview.ts.

import { createEffect, createMemo, createSignal, For, Index, onCleanup, onMount, Show, type JSX } from "solid-js";
import { errorText, type ClusterInfo } from "../api";
import { ClusterMark } from "../components/ClusterMark";
import { Banner, Frame } from "../components/Frame";
import type { Binding } from "../keys";
import {
  BLOCKS,
  blocksOf,
  filterRows,
  getOverview,
  objectDescribe,
  objectList,
  REFRESH_MS,
  selectable,
  stepBlock,
  type BlockData,
  type OverviewReport,
  type OvRow,
  type Target,
} from "../overview";
import { pressKey } from "../pressKey";
import { CLUSTER_NS, formatRoute, type Route } from "../router";
import { visible } from "../text/visible";
import { useEnv } from "./env";
import "./overview.css";

/** cluster: the cluster shown, for its mark on the cluster block (the label and colour an administrator gave it). */
export default function OverviewView(props: { route: Route; cluster?: Pick<ClusterInfo, "label" | "color"> }): JSX.Element {
  const env = useEnv();
  const path = formatRoute(props.route);
  const [report, setReport] = createSignal<OverviewReport | null>(null);
  const [err, setErr] = createSignal<string | null>(null);
  const [now, setNow] = createSignal(Date.now());
  // The block with the cursor (0-3), the selected row's key in each block, and each block's filter.
  const saved = env.recallCursor(path);
  const [block, setBlock] = createSignal(Math.min(Math.max(Number(saved?.ns) || 0, 0), BLOCKS.length - 1));
  const [sel, setSel] = createSignal<string[]>(["", "", "", ""]);
  const [filters, setFilters] = createSignal<string[]>(["", "", "", ""]);
  if (saved?.name) setSel((s) => s.map((v, i) => (i === block() ? saved.name : v)));
  let root!: HTMLDivElement;

  // ---- reading the report ----
  let alive = true;
  let busy = false;
  async function refresh() {
    if (busy) return;
    busy = true;
    try {
      const r = await getOverview();
      if (!alive) return;
      setReport(r);
      setErr(null);
    } catch (e) {
      if (alive) setErr(errorText(e));
    } finally {
      busy = false;
      setNow(Date.now());
    }
  }
  void refresh();
  let timer: ReturnType<typeof setInterval> | undefined;
  const start = () => {
    clearInterval(timer);
    timer = setInterval(() => void refresh(), REFRESH_MS);
  };
  const onVisibility = () => {
    if (document.visibilityState === "hidden") return clearInterval(timer);
    void refresh();
    start();
  };
  if (document.visibilityState !== "hidden") start();
  document.addEventListener("visibilitychange", onVisibility);
  // The ages move on between reads.
  const tick = setInterval(() => setNow(Date.now()), 5_000);
  onCleanup(() => {
    alive = false;
    clearInterval(timer);
    clearInterval(tick);
    document.removeEventListener("visibilitychange", onVisibility);
  });

  // ---- the blocks ----
  const all = createMemo<BlockData[] | null>(() => {
    const r = report();
    return r ? blocksOf(r, now()) : null;
  });
  const hidden = () => (all() ?? []).map((b) => !!b.hidden);
  const shown = (i: number): OvRow[] => {
    const b = all()?.[i];
    return b ? filterRows(b.rows, filters()[i] ?? "") : [];
  };
  /** The selected row of block i: the remembered one, else the first that can be. */
  const current = (i: number): OvRow | undefined => {
    const rows = selectable(shown(i));
    return rows.find((r) => r.key === sel()[i]) ?? rows[0];
  };
  // A hidden block (the cluster, for a user who may not read the nodes) gives its turn away.
  createEffect(() => {
    if (hidden()[block()]) setBlock(stepBlock(block(), 1, hidden()));
  });

  function pick(i: number, key?: string) {
    if (hidden()[i]) {
      env.flash("you may not read the nodes of this cluster: the cluster block is not shown", "warn");
      return;
    }
    setBlock(i);
    if (key !== undefined) setSel((s) => s.map((v, j) => (j === i ? key : v)));
    queueMicrotask(scrollToCursor);
  }
  function move(by: number | "top" | "bottom") {
    const i = block();
    const rows = selectable(shown(i));
    if (!rows.length) return;
    const at = Math.max(0, rows.indexOf(current(i)!));
    const to = by === "top" ? 0 : by === "bottom" ? rows.length - 1 : Math.min(rows.length - 1, Math.max(0, at + by));
    pick(i, rows[to]!.key);
  }
  function scrollToCursor() {
    if (typeof root?.querySelector === "function") root.querySelector(`[data-block="${BLOCKS[block()]!.id}"] .ov-tr.sel`)?.scrollIntoView({ block: "nearest" });
  }

  // ---- what Enter and d do ----
  function remember() {
    env.rememberCursor(path, String(block()), current(block())?.key ?? "");
  }
  function open(t: Target | undefined, describe: boolean) {
    if (!t) return;
    const cluster = env.router.route().cluster;
    switch (t.to) {
      case "diag":
        return pressKey("!");
      case "nodes": {
        const res = env.reg.byGroupResource("", "nodes");
        if (!res) return env.flash("this cluster does not serve nodes", "warn");
        remember();
        return env.router.navigate({ ns: CLUSTER_NS, resource: res.urlName }, { child: true });
      }
      case "namespace": {
        const res = env.reg.byGroupResource("", "pods");
        if (!res) return;
        remember();
        return env.router.navigate({ ns: t.ns, resource: res.urlName }, { child: true });
      }
      case "object": {
        if (describe) {
          const r = objectDescribe(t.object, env.reg);
          if (!r) return env.flash(`k9w has no view of ${t.object.kind} objects`, "warn");
          remember();
          return env.router.navigate(r, { child: true });
        }
        const l = objectList(t.object, env.reg);
        if (!l) return env.flash(`k9w has no list of ${t.object.kind} objects`, "warn");
        remember();
        // The list puts its cursor on the object (TableView reads the cursor memory of its address).
        env.rememberCursor(formatRoute({ ...(cluster ? { cluster } : {}), ns: l.route.ns, resource: l.route.resource }), l.cursor.ns, l.cursor.name);
        return env.router.navigate(l.route, { child: true });
      }
    }
  }
  const act1 = (describe: boolean) => {
    const row = current(block());
    if (!row) return;
    if (describe && row.target?.to !== "object") return env.flash("d describes an object: pick a row of blocks 1 or 4", "warn");
    open(row.target, describe);
  };

  function act(b: Binding, e: KeyboardEvent) {
    switch (b.action) {
      case "ovBlock":
        return pick(Number(e.key) - 1);
      case "ovNext":
        return pick(stepBlock(block(), e.shiftKey ? -1 : 1, hidden()));
      case "ovRefresh":
        env.flash("reading the overview again");
        return void refresh();
      case "down":
        return move(1);
      case "up":
        return move(-1);
      case "pageDown":
        return move(10);
      case "pageUp":
        return move(-10);
      case "top":
        return move("top");
      case "bottom":
        return move("bottom");
      case "select":
        return act1(false);
      case "describe":
        return act1(true);
      case "escape":
        if (filters()[block()]) return setFilters((f) => f.map((v, i) => (i === block() ? "" : v)));
        return env.back();
    }
  }

  createEffect(() => {
    const i = block();
    const title = BLOCKS[i]!.title;
    env.setView({
      ctxs: ["global", "nav", "overview"],
      labels: { select: "Open" },
      helpTitle: "Overview",
      act,
      filter: {
        label: `Filter ${title.toLowerCase()}`,
        value: () => filters()[block()] ?? "",
        set: (v) => setFilters((f) => f.map((x, j) => (j === block() ? v : x))),
      },
      numHints: BLOCKS.map((bl, j) => ({ key: String(j + 1), label: bl.title, num: true, press: String(j + 1), active: j === i })),
    });
  });

  onMount(() => {
    root.focus({ preventScroll: true });
  });

  const scope = () => env.me.cluster || env.router.cluster();
  return (
    <Frame title={{ name: "Overview", scope: scope(), extra: report()?.limited ? "your namespaces" : undefined }}>
      <Show when={err()}>
        <Banner level={report() ? "warn" : "err"}>
          {report() ? `could not read the overview again (${visible(err()!)}): showing the last one` : `cannot read the overview: ${visible(err()!)}`}
        </Banner>
      </Show>
      <div ref={root} id="main-grid" class="ov-grid" classList={{ "ov-no-cluster": hidden()[2] }} tabindex="0" role="group" aria-label="Cluster overview">
        <Show when={all()} fallback={<Show when={!err()}><div class="ov-loading">Reading the cluster…</div></Show>}>
          <Index each={BLOCKS}>
            {(bl, i) => (
              <Show when={!hidden()[i]}>
                <Block
                  n={i + 1}
                  title={bl().title}
                  mark={props.cluster}
                  data={all()![i]!}
                  rows={shown(i)}
                  filter={filters()[i] ?? ""}
                  active={block() === i}
                  selected={current(i)?.key}
                  onPick={(key) => pick(i, key)}
                  onOpen={(key) => {
                    pick(i, key);
                    act1(false);
                  }}
                />
              </Show>
            )}
          </Index>
        </Show>
      </div>
      <div class="ov-foot" role="status">
        <Show when={report()}>
          {(r) => (
            <>
              <span>updated {Math.max(0, Math.round((now() - Date.parse(r().at)) / 1000))}s ago</span>
              <Show when={r().limited}>
                <span> · counted over your namespaces only</span>
              </Show>
              <For each={r().notes}>{(n) => <span class="ov-note"> · {visible(n)}</span>}</For>
              <Show when={r().attentionTruncated || r().namespacesTruncated}>
                <span class="ov-note"> · the lists are cut: filter with / or open the resource lists</span>
              </Show>
            </>
          )}
        </Show>
      </div>
    </Frame>
  );
}

function Block(props: {
  n: number;
  title: string;
  data: BlockData;
  rows: OvRow[];
  filter: string;
  active: boolean;
  selected?: string;
  onPick: (key: string) => void;
  onOpen: (key: string) => void;
  /** The mark of the cluster, on the cluster block. */
  mark?: Pick<ClusterInfo, "label" | "color">;
}): JSX.Element {
  const count = () => {
    const n = props.rows.filter((r) => !r.heading).length;
    return props.data.id === "cluster" ? "" : `[${n}]`;
  };
  const kv = () => props.data.id === "cluster";
  return (
    <section class={`ov-block ov-${props.data.id}`} classList={{ "ov-active": props.active }} data-block={props.data.id} aria-label={props.title}>
      <div class="ov-title" onMouseDown={(e) => e.preventDefault()} onClick={() => props.onPick(props.selected ?? "")}>
        <span class="ov-num">{props.n}</span> <span class="t-name">{props.title}</span>
        <Show when={props.data.id === "cluster"}>
          {" "}
          <ClusterMark cluster={props.mark} />
        </Show>
        <span class="t-count">{count()}</span>
        <Show when={props.filter}>
          <span class="t-filter"> &lt;/{props.filter}&gt;</span>
        </Show>
      </div>
      <div class="ov-body">
        <Show when={!kv() && props.data.header.some((h) => h)}>
          <div class="ov-tr ov-th" aria-hidden="true">
            <For each={props.data.header}>{(h, i) => <span class="ov-td" classList={{ num: props.data.num?.includes(i()) }}>{h}</span>}</For>
          </div>
        </Show>
        <For each={props.rows} fallback={<div class="ov-empty">{props.filter ? "No row matches the filter." : props.data.empty}</div>}>
          {(row) => (
            <div
              class={`ov-tr lv-${row.level}`}
              classList={{ sel: props.active && row.key === props.selected && !row.heading, "ov-head": !!row.heading, "ov-kv": kv(), "ov-link": !!row.target }}
              role={row.heading ? "presentation" : "row"}
              aria-selected={row.heading ? undefined : props.active && row.key === props.selected}
              data-key={row.key}
              onMouseDown={(e) => e.preventDefault()}
              onClick={() => !row.heading && row.target && props.onPick(row.key)}
              onDblClick={() => !row.heading && row.target && props.onOpen(row.key)}
            >
              <For each={row.cells}>{(c, i) => <span class="ov-td" classList={{ num: !kv() && props.data.num?.includes(i()) }}>{visible(c)}</span>}</For>
            </div>
          )}
        </For>
      </div>
    </section>
  );
}
