// :overview, the page k9w opens on (and after :ctx). A summary first: a strip of tiles (nodes,
// pods, failing pods, warnings, CPU and memory) and up to four cards that fill the frame (a grid
// that reflows when one is hidden), each list showing the rows that fit: 1 what needs attention
// (counts by reason, the worst rows), 2 the namespaces, 3 the cluster (gauges, the pods by phase,
// the health as badges), 4 the Warning events and the changes of the last hour (columns per 5
// minutes, the totals, the newest rows). Opening a card
// (a click, Enter on the focused card, or its key 1-4) shows its detail, the full list, at its own
// address /ns/_/overview/<block>, so Esc, Back and Forward work as for any child view; a tile or
// a reason chip opens the detail with a preset (?only=failing, ?only=<reason>).
//
// Summary keys: 1-4 open a detail, Tab / Shift-Tab and j k move between the cards, Enter opens
// the focused one, c opens Needs attention with the next reason. Detail keys: j k (and the other
// nav keys) move, Enter opens what the row names, d describes it, / filters, c cycles the reason
// (Needs attention), 1-4 and Tab switch to another detail, Esc clears the filter, else goes back
// to the summary with the card still focused. The report (GET /api/overview) is read every 10 s
// while the page is visible, not while the tab is hidden; summary and detail share it. Rendering
// helpers are in overview.ts, the charts in OverviewCharts.tsx.

import { createEffect, createMemo, createSignal, For, Index, onCleanup, onMount, Show, type JSX } from "solid-js";
import { errorText, type ClusterInfo } from "../api";
import { ClusterMark } from "../components/ClusterMark";
import { Banner, Frame } from "../components/Frame";
import type { Binding } from "../keys";
import { OVERVIEW_RES } from "../names";
import {
  BLOCKS,
  blockIndex,
  blocksOf,
  byReason,
  changeTimeline,
  filterRows,
  getOverview,
  kpis,
  nextReason,
  objectDescribe,
  objectList,
  ONLY_FAILING,
  onlyLabel,
  reasonCounts,
  REFRESH_MS,
  selectable,
  stepBlock,
  fitRows,
  summaryLayout,
  type BlockData,
  type Kpi,
  type OverviewReport,
  type OvRow,
  type Target,
  warningTimeline,
} from "../overview";
import { pressKey } from "../pressKey";
import { CLUSTER_NS, formatRoute, type Route } from "../router";
import { visible } from "../text/visible";
import { useEnv } from "./env";
import { Badges, Columns, Gauge, KpiStrip, MiniBar, ReasonChips, StackBar } from "./OverviewCharts";
import "./overview.css";

/** How many rows the summary cards of blocks 1 and 2 show. */
const TOP_ATTENTION = 3;
const TOP_NAMESPACES = 5;

/** cluster: the cluster shown, for its mark on the cluster block (the label and colour an administrator gave it). */
export default function OverviewView(props: { route: Route; cluster?: Pick<ClusterInfo, "label" | "color"> }): JSX.Element {
  const env = useEnv();
  const [report, setReport] = createSignal<OverviewReport | null>(null);
  const [err, setErr] = createSignal<string | null>(null);
  const [now, setNow] = createSignal(Date.now());

  // ---- where we are: the summary (-1) or the detail of a block, and its preset ----
  const detail = () => blockIndex(props.route.name);
  const only = () => (detail() === 0 ? (props.route.only ?? "") : "");
  const base = (): Route => ({ ...(props.route.cluster ? { cluster: props.route.cluster } : {}), ns: CLUSTER_NS, resource: OVERVIEW_RES });
  const summaryPath = () => formatRoute(base());
  const detailPath = (i: number) => formatRoute({ ...base(), name: BLOCKS[i]!.id });

  // The focused card of the summary, the selected row's key in each detail, each detail's filter.
  const [card, setCard] = createSignal(Math.min(Math.max(Number(env.recallCursor(summaryPath())?.ns) || 0, 0), BLOCKS.length - 1));
  const [sel, setSel] = createSignal<string[]>(["", "", "", ""]);
  const [filters, setFilters] = createSignal<string[]>(["", "", "", ""]);
  if (detail() >= 0) {
    const saved = env.recallCursor(detailPath(detail()));
    if (saved?.name) setSel((s) => s.map((v, i) => (i === detail() ? saved.name : v)));
  }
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
  const reasons = createMemo(() => {
    const r = report();
    return r ? reasonCounts(r) : [];
  });
  // The grid of the summary for the cards shown: no empty slot when one is hidden.
  // The namespaces card asks for its lines: its rows, the header, the note, the title and padding.
  const layout = createMemo(() => {
    const ns = all()?.[1];
    const need = ns && !ns.hidden ? { namespaces: ns.rows.length + 1 + (ns.note ? 1 : 0) + 3 } : {};
    return summaryLayout(
      BLOCKS.filter((_, i) => !hidden()[i]).map((bl) => bl.id),
      need,
    );
  });
  const failingCount = () => byReason(all()?.[0]?.rows ?? [], ONLY_FAILING).length;
  const shown = (i: number): OvRow[] => {
    const b = all()?.[i];
    if (!b) return [];
    return filterRows(i === 0 ? byReason(b.rows, only()) : b.rows, filters()[i] ?? "");
  };
  /** The selected row of detail i: the remembered one, else the first that can be. */
  const current = (i: number): OvRow | undefined => {
    const rows = selectable(shown(i));
    return rows.find((r) => r.key === sel()[i]) ?? rows[0];
  };
  // A hidden card (the cluster, for a user who may not read the nodes) gives its focus away.
  createEffect(() => {
    if (hidden()[card()]) setCard(stepBlock(card(), 1, hidden()));
  });

  // ---- summary and detail ----
  /** Opens the detail of block i (from the summary as a child view; from a detail in its place). */
  function openDetail(i: number, opts: { only?: string; key?: string } = {}) {
    if (hidden()[i]) {
      env.flash("you may not read the nodes of this cluster: the cluster block is not shown", "warn");
      return;
    }
    if (opts.key !== undefined) setSel((s) => s.map((v, j) => (j === i ? opts.key! : v)));
    setCard(i);
    env.rememberCursor(summaryPath(), String(i), "");
    const to: Route = { ...base(), name: BLOCKS[i]!.id, ...(i === 0 && opts.only ? { only: opts.only } : {}) };
    env.router.navigate(to, detail() >= 0 ? { replace: true } : { child: true });
    queueMicrotask(() => {
      root?.focus?.({ preventScroll: true });
      scrollToCursor();
    });
  }
  function pickRow(key: string) {
    const i = detail();
    if (i < 0) return;
    setSel((s) => s.map((v, j) => (j === i ? key : v)));
    queueMicrotask(scrollToCursor);
  }
  function move(by: number | "top" | "bottom") {
    const i = detail();
    if (i < 0) {
      // The summary: the cards, in their order.
      if (by === "top" || by === "bottom") return setCard(stepBlock(by === "top" ? BLOCKS.length - 1 : 0, by === "top" ? 1 : -1, hidden()));
      return setCard(stepBlock(card(), by > 0 ? 1 : -1, hidden()));
    }
    const rows = selectable(shown(i));
    if (!rows.length) return;
    const at = Math.max(0, rows.indexOf(current(i)!));
    const to = by === "top" ? 0 : by === "bottom" ? rows.length - 1 : Math.min(rows.length - 1, Math.max(0, at + by));
    pickRow(rows[to]!.key);
  }
  function scrollToCursor() {
    if (typeof root?.querySelector === "function") root.querySelector(".ov-detail-block .ov-tr.sel")?.scrollIntoView({ block: "nearest" });
  }

  // ---- what Enter and d do in a detail ----
  function remember() {
    const i = detail();
    env.rememberCursor(detailPath(i), String(i), current(i)?.key ?? "");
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
    const row = current(detail());
    if (!row) return;
    if (describe && row.target?.to !== "object") return env.flash("d describes an object: pick a row of Needs attention or Warning events & changes", "warn");
    open(row.target, describe);
  };
  const setFilter = (v: string) => setFilters((f) => f.map((x, j) => (j === detail() ? v : x)));

  function act(b: Binding, e: KeyboardEvent) {
    const d = detail();
    switch (b.action) {
      case "ovBlock":
        return openDetail(Number(e.key) - 1);
      case "ovNext":
        if (d < 0) return setCard(stepBlock(card(), e.shiftKey ? -1 : 1, hidden()));
        return openDetail(stepBlock(d, e.shiftKey ? -1 : 1, hidden()));
      case "ovReason": {
        const to = nextReason(
          reasons().map((r) => r.reason),
          only(),
        );
        env.flash(to ? `needs attention: ${to} only (c: the next reason)` : "needs attention: every reason");
        return openDetail(0, { only: to });
      }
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
        return d < 0 ? openDetail(card()) : act1(false);
      case "describe":
        if (d < 0) return env.flash("d describes a row: open a card first (Enter)", "warn");
        return act1(true);
      case "escape":
        if (d >= 0 && filters()[d]) return setFilter("");
        return env.back();
    }
  }

  createEffect(() => {
    const d = detail();
    const i = d < 0 ? card() : d;
    env.setView({
      ctxs: ["global", "nav", "overview"],
      labels: { select: "Open" },
      helpTitle: "Overview",
      act,
      filter:
        d < 0
          ? undefined
          : {
              label: `Filter ${BLOCKS[d]!.title.toLowerCase()}`,
              value: () => filters()[detail()] ?? "",
              set: setFilter,
            },
      numHints: BLOCKS.map((bl, j) => ({ key: String(j + 1), label: bl.title, num: true, press: String(j + 1), active: j === i })),
    });
  });

  onMount(() => {
    root.focus({ preventScroll: true });
  });

  const scope = () => env.me.cluster || env.router.cluster();
  const kpiOpen = (k: Kpi) => k.block !== undefined && openDetail(k.block, { only: k.only });
  return (
    <Frame title={{ name: "Overview", scope: scope(), extra: report()?.limited ? "your namespaces" : undefined }}>
      <Show when={err()}>
        <Banner level={report() ? "warn" : "err"}>
          {report() ? `could not read the overview again (${visible(err()!)}): showing the last one` : `cannot read the overview: ${visible(err()!)}`}
        </Banner>
      </Show>
      <Show when={report()}>{(r) => <KpiStrip items={kpis(r())} onPick={kpiOpen} />}</Show>
      <div
        ref={root}
        id="main-grid"
        class="ov-grid"
        classList={{ "ov-summary": detail() < 0, "ov-detail": detail() >= 0 }}
        style={detail() < 0 ? { "--ov-gcols": layout().cols, "--ov-grows": layout().rows, "--ov-areas": layout().areas } : undefined}
        tabindex="0"
        role="group"
        aria-label={detail() < 0 ? "Cluster overview" : `Cluster overview: ${BLOCKS[detail()]!.title}`}
      >
        <Show when={all()} fallback={<Show when={!err()}><div class="ov-loading">Reading the cluster…</div></Show>}>
          <Show
            when={detail() >= 0}
            fallback={
              <Index each={BLOCKS}>
                {(bl, i) => (
                  <Show when={!hidden()[i]}>
                    <Card n={i + 1} title={bl().title} data={all()![i]!} area={layout().area[bl().id]} mark={props.cluster} active={card() === i} onOpen={() => openDetail(i)}>
                      <CardBody i={i} data={all()![i]!} report={report()!} reasons={reasons()} failing={failingCount()} open={openDetail} />
                    </Card>
                  </Show>
                )}
              </Index>
            }
          >
            <Block
              n={detail() + 1}
              title={BLOCKS[detail()]!.title}
              mark={props.cluster}
              data={all()![detail()]!}
              rows={shown(detail())}
              filter={[only() ? onlyLabel(only()) : "", filters()[detail()] ?? ""].filter(Boolean).join(" ")}
              selected={current(detail())?.key}
              top={
                detail() === 0 ? (
                  <ReasonChips items={reasons()} active={only()} failing={failingCount()} onPick={(r) => openDetail(0, { only: r })} />
                ) : detail() === 3 && report() ? (
                  <Timeline report={report()!} />
                ) : undefined
              }
              onPick={pickRow}
              onOpen={(key) => {
                pickRow(key);
                act1(false);
              }}
            />
          </Show>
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
              <span class="ov-note"> · {detail() < 0 ? "Enter, a click or 1-4 open a card in full" : "Esc: back to the summary"}</span>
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

/** A card of the summary: a click opens its detail. */
function Card(props: { n: number; title: string; data: BlockData; area?: string; mark?: Pick<ClusterInfo, "label" | "color">; active: boolean; onOpen: () => void; children: JSX.Element }): JSX.Element {
  const count = () => (props.data.id === "cluster" ? "" : `[${props.data.rows.filter((r) => !r.heading && r.target).length}]`);
  return (
    <section
      class={`ov-block ov-card ov-${props.data.id}`}
      classList={{ "ov-active": props.active }}
      style={props.area ? { "--ov-area": props.area } : undefined}
      data-block={props.data.id}
      aria-label={`${props.title} (${props.n} or Enter opens it in full)`}
      onMouseDown={(e) => e.preventDefault()}
      onClick={props.onOpen}
    >
      <div class="ov-title">
        <span class="ov-num">&lt;{props.n}&gt;</span> <span class="t-name">{props.title}</span>
        <Show when={props.data.id === "cluster"}>
          {" "}
          <ClusterMark cluster={props.mark} />
        </Show>
        <span class="t-count">{count()}</span>
      </div>
      <div class="ov-body">{props.children}</div>
    </section>
  );
}

/** What a summary card holds: block 1 the counts by reason and as many rows as fit, 2 as many namespaces as fit, 3 the cluster, 4 the last hour. */
function CardBody(props: { i: number; data: BlockData; report: OverviewReport; reasons: ReturnType<typeof reasonCounts>; failing: number; open: (i: number, opts?: { only?: string; key?: string }) => void }): JSX.Element {
  switch (props.data.id) {
    case "attention":
      return (
        <>
          <ReasonChips items={props.reasons} active="" failing={props.failing} onPick={(r) => props.open(0, { only: r })} always />
          <Rows data={props.data} rows={props.data.rows} fallback={TOP_ATTENTION} open={(key) => props.open(0, { key })} />
        </>
      );
    case "namespaces":
      return <Rows data={props.data} rows={props.data.rows} fallback={TOP_NAMESPACES} open={(key) => props.open(1, { key })} />;
    case "cluster":
      return <Rows data={props.data} rows={props.data.rows} open={(key) => props.open(2, { key })} />;
    case "events": {
      const warnings = () => props.report.events.reduce((n, g) => n + g.count, 0);
      return (
        <>
          <Timeline report={props.report} grow />
          <div class="ov-more ov-totals">
            <b>{warnings()}</b> Warning {warnings() === 1 ? "event" : "events"} in <b>{props.report.events.length}</b> {props.report.events.length === 1 ? "reason" : "reasons"}, <b>{props.report.changes.length}</b> changed {props.report.changes.length === 1 ? "workload" : "workloads"} in the last hour
          </div>
          <Rows data={props.data} rows={props.data.rows} fallback={0} open={(key) => props.open(3, { key })} />
        </>
      );
    }
  }
}

/** How many lines of rows fit in el, measured as it resizes; null until measured (or without ResizeObserver). */
function useLines(): [() => number | null, (el: HTMLElement) => void] {
  const [lines, setLines] = createSignal<number | null>(null);
  const ref = (el: HTMLElement) => {
    if (typeof ResizeObserver === "undefined" || typeof getComputedStyle !== "function") return;
    const set = () => {
      const row = parseFloat(getComputedStyle(el).getPropertyValue("--row-h")) || 18;
      setLines(Math.max(0, Math.floor(el.clientHeight / row)));
    };
    const ro = new ResizeObserver(set);
    ro.observe(el);
    onCleanup(() => ro.disconnect());
  };
  return [lines, ref];
}

/**
 * The rows of a card, without a cursor: as many as fit its height, and "+N more" only when some
 * are cut. A click opens the detail on the row. The cluster card shows all its rows.
 */
function Rows(props: { data: BlockData; rows: OvRow[]; fallback?: number; open: (key: string) => void }): JSX.Element {
  const kv = () => props.data.id === "cluster";
  const [lines, measure] = useLines();
  // The note takes a line of its own; "+N more" counts only the real rows cut, not sub-headings.
  const fit = () => {
    if (kv()) return { shown: props.rows.length, more: 0 };
    const l = lines();
    const f = fitRows(props.rows.length, l === null || !props.data.note ? l : l - 1, props.fallback ?? props.rows.length);
    return { shown: f.shown, more: props.rows.slice(f.shown).filter((r) => !r.heading).length };
  };
  return (
    <div class="ov-rows" classList={{ "ov-rows-fill": !kv() }} ref={measure} style={props.data.cardCols ? { "--ov-cols": props.data.cardCols } : undefined}>
      <Show when={!kv() && props.rows.length > 0 && props.data.header.some((h) => h) && fit().shown > 0}>
        <div class="ov-tr ov-th" aria-hidden="true">
          <For each={props.data.header.slice(0, props.data.cardCells ?? props.data.header.length)}>
            {(h, i) => (
              <span class="ov-td" classList={{ num: props.data.num?.includes(i()) }}>
                {h}
              </span>
            )}
          </For>
        </div>
      </Show>
      <For each={props.rows.slice(0, fit().shown)}>
        {(row) => (
          <RowView
            row={row}
            data={props.data}
            cells={props.data.cardCells}
            onClick={(e) => {
              e.stopPropagation();
              props.open(row.key);
            }}
          />
        )}
      </For>
      <Show when={props.rows.length === 0 && !kv()}>
        <div class="ov-empty">{props.data.empty}</div>
      </Show>
      <Show when={fit().more > 0}>
        <div class="ov-more">+{fit().more} more</div>
      </Show>
      <Show when={props.data.note}>
        <div class="ov-more ov-note-line">{props.data.note}</div>
      </Show>
    </div>
  );
}

function RowView(props: { row: OvRow; data: BlockData; cells?: number; selected?: boolean; onClick?: (e: MouseEvent) => void; onDblClick?: () => void }): JSX.Element {
  const kv = () => props.data.id === "cluster";
  const row = () => props.row;
  return (
    <div
      class={`ov-tr lv-${row().level}`}
      classList={{ sel: !!props.selected, "ov-head": !!row().heading, "ov-kv": kv(), "ov-link": !!row().target, "ov-faded": !!row().faded, "ov-viz": !!row().viz }}
      role={row().heading ? "presentation" : "row"}
      aria-selected={row().heading ? undefined : !!props.selected}
      data-key={row().key}
      onMouseDown={(e) => e.preventDefault()}
      onClick={(e) => props.onClick?.(e)}
      onDblClick={() => props.onDblClick?.()}
    >
      <For each={props.cells === undefined ? row().cells : row().cells.slice(0, props.cells)}>
        {(c, i) => (
          <span class="ov-td" classList={{ num: !kv() && props.data.num?.includes(i()), "ov-barcell": row().bars?.[i()] !== undefined }}>
            <Show when={!(row().viz && i() === 1)} fallback={<Viz row={row()} />}>
              <Show when={row().bars?.[i()] !== undefined}>
                <MiniBar share={row().bars![i()]!} />
              </Show>
              {visible(c)}
            </Show>
          </span>
        )}
      </For>
    </div>
  );
}

/** The detail of a block: its full list, with the cursor. */
function Block(props: { n: number; title: string; data: BlockData; mark?: Pick<ClusterInfo, "label" | "color">; rows: OvRow[]; filter: string; selected?: string; top?: JSX.Element; onPick: (key: string) => void; onOpen: (key: string) => void }): JSX.Element {
  const count = () => (props.data.id === "cluster" ? "" : `[${props.rows.filter((r) => !r.heading).length}]`);
  const kv = () => props.data.id === "cluster";
  return (
    <section class={`ov-block ov-detail-block ov-active ov-${props.data.id}`} style={props.data.cols ? { "--ov-cols": props.data.cols } : undefined} data-block={props.data.id} aria-label={props.title}>
      <div class="ov-title">
        <span class="ov-num">&lt;{props.n}&gt;</span> <span class="t-name">{props.title}</span>
        <Show when={props.data.id === "cluster"}>
          {" "}
          <ClusterMark cluster={props.mark} />
        </Show>
        <span class="t-count">{count()}</span>
        <Show when={props.filter}>
          <span class="t-filter"> &lt;/{props.filter}&gt;</span>
        </Show>
      </div>
      {props.top}
      <div class="ov-body">
        <Show when={props.data.hidden}>
          <div class="ov-empty">You may not read the nodes of this cluster.</div>
        </Show>
        <Show when={!kv() && props.data.header.some((h) => h)}>
          <div class="ov-tr ov-th" aria-hidden="true">
            <For each={props.data.header}>{(h, i) => <span class="ov-td" classList={{ num: props.data.num?.includes(i()) }}>{h}</span>}</For>
          </div>
        </Show>
        <For each={props.rows} fallback={<div class="ov-empty">{props.filter ? "No row matches the filter." : props.data.empty}</div>}>
          {(row) => (
            <RowView
              row={row}
              data={props.data}
              selected={row.key === props.selected && !row.heading}
              onClick={() => !row.heading && row.target && props.onPick(row.key)}
              onDblClick={() => !row.heading && row.target && props.onOpen(row.key)}
            />
          )}
        </For>
        <Show when={props.data.note}>
          <div class="ov-more ov-note-line">{props.data.note}</div>
        </Show>
      </div>
    </section>
  );
}

/** The chart of a row of the cluster block, in place of its text. */
function Viz(props: { row: OvRow }): JSX.Element {
  const v = props.row.viz!;
  switch (v.kind) {
    case "gauge":
      return <Gauge label={v.label} used={v.used} alloc={v.alloc} req={v.req} text={v.text} level={props.row.level} />;
    case "stack":
      return <StackBar label={v.label} parts={v.parts} />;
    case "badges":
      return <Badges items={v.items} />;
  }
}

/** Block 4's chart: the Warning events and the changes per 5 minutes of the last hour. */
function Timeline(props: { report: OverviewReport; grow?: boolean }): JSX.Element {
  const warnings = () => warningTimeline(props.report);
  return (
    <div class="ov-timeline" classList={{ "ov-timeline-grow": !!props.grow }}>
      <Show when={warnings()}>{(w) => <Columns label="Warnings" values={w()} color="var(--pending)" unit="events" />}</Show>
      <Columns label="Changes" values={changeTimeline(props.report)} color="var(--std)" unit="changes" />
      <div class="ov-cols-axis" aria-hidden="true">
        <span>60m ago</span>
        <span>now</span>
      </div>
    </div>
  );
}
