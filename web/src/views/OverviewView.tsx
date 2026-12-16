// :overview, the page k9w opens on (and after :ctx). A summary first: a strip of tiles (nodes,
// pods, failing pods, warnings, CPU and memory) and up to four cards that fill the frame (a grid
// that reflows when one is hidden), each list showing the rows that fit: 1 what needs attention
// (counts by reason, the worst rows), 2 the namespaces, 3 the cluster (gauges, the pods by phase,
// the health as badges), 4 the Warning events and the changes of the last hour (columns per 5
// minutes, the totals, the newest rows). A click only focuses: the card, and the row under the
// pointer gets the cursor; a tile, a reason chip or a column of the chart filters its card in
// place. The address never changes on a click. Opening a card (Enter on the focused card, its key
// 1-4, or a double click) shows its detail, the full list, at its own address
// /ns/_/overview/<block>, so Esc, Back and Forward work as for any child view, with the card's
// filter as a preset (?only=failing, ?only=<reason>). The borders between the cards are
// splitters: drag them (or focus one and use the arrows), double-click one for its default; the
// sizes are kept per layout in localStorage (overviewSplit.ts).
//
// Summary keys: 1-4 open a detail, Tab / Shift-Tab and j k move between the cards, Enter opens
// the focused one, c shows Needs attention's next reason in place, Esc clears the focused card's
// filter. Detail keys: j k (and the other
// nav keys) move, Enter opens what the row names, d describes it, / filters, c cycles the reason
// (Needs attention), 1-4 and Tab switch to another detail, Esc clears the filter, else goes back
// to the summary with the card still focused. The report (GET /api/overview) is read every 10 s
// while the page is visible, not while the tab is hidden; summary and detail share it. Rendering
// helpers are in overview.ts, the charts in OverviewCharts.tsx.

import { createEffect, createMemo, createSignal, For, onCleanup, onMount, Show, untrack, type JSX } from "solid-js";
import type { ClusterInfo } from "../api";
import { classifyApiError, isAbortError, type ViewProblemInfo } from "../apiProblem";
import { ClusterMark } from "../components/ClusterMark";
import { Frame } from "../components/Frame";
import { StaleBanner, ViewProblem, ViewWaiting } from "../components/ViewStatus";
import type { Binding } from "../keys";
import { isPageHidden, onVisibilityChange, trackViewLoading, useSlowWait } from "../viewLoad";
import { OVERVIEW_RES } from "../names";
import {
  BLOCKS,
  blockIndex,
  blocksOf,
  byReason,
  bySlot,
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
  slotChanged,
  slotTop,
  slotWindow,
  stepBlock,
  stepKey,
  fitRows,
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
import { createWheelStepper } from "../table/wheel";
import { useEnv } from "./env";
import { clampShare, flexPair, loadSizes, saveSizes, summaryColumns, type Sizes } from "../overviewSplit";
import { onPrefsApplied } from "../prefsBus";
import { Badges, Gauge, KpiStrip, MiniBar, ReasonChips, StackBar, Timeline, type SlotInfo } from "./OverviewCharts";
import "./overview.css";

/** How many rows the summary cards of blocks 1 and 2 show. */
const TOP_ATTENTION = 3;
const TOP_NAMESPACES = 5;

/** cluster: the cluster shown, for its mark on the cluster block (the label and colour an administrator gave it). */
export default function OverviewView(props: { route: Route; cluster?: Pick<ClusterInfo, "label" | "color"> }): JSX.Element {
  const env = useEnv();
  const [report, setReport] = createSignal<OverviewReport | null>(null);
  const [problem, setProblem] = createSignal<ViewProblemInfo | null>(null);
  const [now, setNow] = createSignal(Date.now());
  const isWaiting = () => !report() && !problem();
  trackViewLoading(isWaiting);
  const wait = useSlowWait(isWaiting);

  // ---- where we are: the summary (-1) or the detail of a block, and its preset ----
  const detail = () => blockIndex(props.route.name);
  const only = () => (detail() === 0 ? (props.route.only ?? "") : "");
  const base = (): Route => ({ ...(props.route.cluster ? { cluster: props.route.cluster } : {}), ns: CLUSTER_NS, resource: OVERVIEW_RES });
  const summaryPath = () => formatRoute(base());
  const detailPath = (i: number) => formatRoute({ ...base(), name: BLOCKS[i]!.id });

  // The focused card of the summary, the selected row's key in each detail, each detail's filter.
  // The summary remembers its focused card and the row clicked in it (its cursor), so the card
  // and row are still there when Esc comes back from a detail or another view.
  const savedSummary = env.recallCursor(summaryPath());
  const [card, setCard] = createSignal(Math.min(Math.max(Number(savedSummary?.ns) || 0, 0), BLOCKS.length - 1));
  const [sel, setSel] = createSignal<string[]>(BLOCKS.map((_, i) => (i === card() && savedSummary?.name) || ""));
  const [filters, setFilters] = createSignal<string[]>(["", "", "", ""]);
  // The in-place filters of the summary: Needs attention's reason (a chip, a tile, c) and the
  // slot of the timeline a column click picked (-1: all), which the detail of block 4 shares.
  const [sumOnly, setSumOnly] = createSignal("");
  const [slot, setSlot] = createSignal(-1);
  if (detail() >= 0) {
    const saved = env.recallCursor(detailPath(detail()));
    if (saved?.name) setSel((s) => s.map((v, i) => (i === detail() ? saved.name : v)));
  }
  let root!: HTMLDivElement;

  // ---- reading the report ----
  let alive = true;
  let busy = false;
  let ctrl: AbortController | undefined;
  async function refresh() {
    if (busy) return;
    busy = true;
    const c = new AbortController();
    ctrl = c;
    try {
      const r = await getOverview({ signal: c.signal });
      if (!alive || c.signal.aborted) return;
      setReport(r);
      setProblem(null);
    } catch (e) {
      if (!alive || c.signal.aborted || isAbortError(e)) return;
      setProblem(classifyApiError(e, { prefix: "cannot read the overview: ", retrying: true }));
    } finally {
      if (ctrl === c) {
        ctrl = undefined;
        busy = false;
      }
      if (alive) setNow(Date.now());
    }
  }
  void refresh();
  let timer: ReturnType<typeof setInterval> | undefined;
  const start = () => {
    clearInterval(timer);
    timer = setInterval(() => void refresh(), REFRESH_MS);
  };
  const onVisibility = () => {
    if (isPageHidden()) {
      clearInterval(timer);
      ctrl?.abort();
      return;
    }
    void refresh();
    start();
  };
  if (!isPageHidden()) start();
  const offVis = onVisibilityChange(onVisibility);
  // The ages move on between reads.
  const tick = setInterval(() => setNow(Date.now()), 5_000);
  onCleanup(() => {
    alive = false;
    ctrl?.abort();
    clearInterval(timer);
    clearInterval(tick);
    offVis();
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
  // The columns of the summary for the cards shown: no empty slot when one is hidden. The
  // namespaces card asks for its lines: its rows, the header, the note, the title and padding.
  // Kept while the shape is the same, so a refresh does not build the cards again.
  const layout = createMemo(
    () => {
      const ns = all()?.[1];
      const need = ns && !ns.hidden ? { namespaces: ns.rows.length + 1 + (ns.note ? 1 : 0) + 3 } : {};
      return summaryColumns(
        BLOCKS.filter((_, i) => !hidden()[i]).map((bl) => bl.id),
        need,
      );
    },
    undefined,
    { equals: (a, b) => a.shape === b.shape && a.topBasis.join() === b.topBasis.join() },
  );
  const shape = createMemo(() => layout().shape);
  const columns = createMemo(() => {
    shape();
    return untrack(() => layout().cols);
  });
  // The sizes the borders were dragged to, for this shape (another shape starts from its defaults).
  const [sizes, setSizes] = createSignal<Sizes>({});
  createEffect(() => setSizes(loadSizes(shape(), layout().splitters)));
  // The account's sizes arrived after sign-in.
  onCleanup(onPrefsApplied(() => setSizes(loadSizes(untrack(shape), untrack(layout).splitters))));
  const setSize = (id: string, f: number | null, save: boolean) => {
    const next = { ...sizes() };
    if (f === null) delete next[id];
    else next[id] = f;
    setSizes(next);
    if (save) saveSizes(shape(), next);
  };
  const colFlex = (ci: number) => {
    const f = sizes().col;
    return flexPair(f ?? layout().colDefault)[ci === 0 ? 0 : 1];
  };
  const cardFlex = (ci: number, ri: number) => {
    const f = sizes()[`row${ci}`];
    if (f !== undefined) return flexPair(f)[ri === 0 ? 0 : 1];
    const basis = layout().topBasis[ci];
    if (basis && (layout().cols[ci]?.length ?? 0) > 1) return ri === 0 ? `0 0 ${basis}` : "1 1 0px";
    return "1 1 0px";
  };
  const failingCount = () => byReason(all()?.[0]?.rows ?? [], ONLY_FAILING).length;
  const shown = (i: number): OvRow[] => {
    const b = all()?.[i];
    if (!b) return [];
    const rows = i === 0 ? byReason(b.rows, only()) : i === 3 ? bySlot(b.rows, report()!, slot()) : b.rows;
    return filterRows(rows, filters()[i] ?? "");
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
    env.rememberCursor(summaryPath(), String(i), sel()[i] ?? "");
    // The row clicked on the summary is the detail's cursor too (also if the view is built again).
    if (detail() < 0 && sel()[i]) env.rememberCursor(detailPath(i), String(i), sel()[i]!);
    const to: Route = { ...base(), name: BLOCKS[i]!.id, ...(i === 0 && opts.only ? { only: opts.only } : {}) };
    env.router.navigate(to, detail() >= 0 ? { replace: true } : { child: true });
    queueMicrotask(() => {
      root?.focus?.({ preventScroll: true });
      scrollToCursor();
    });
  }
  /** A click in the summary: focus card i (and put the cursor on the row `key`), never navigate. */
  function focusCard(i: number, key?: string) {
    if (hidden()[i]) return;
    if (key !== undefined) setSel((s) => s.map((v, j) => (j === i ? key : v)));
    setCard(i);
    env.rememberCursor(summaryPath(), String(i), sel()[i] ?? "");
    root?.focus?.({ preventScroll: true });
  }
  /** The summary's Enter, 1-4 and double click: the detail, with the card's in-place filter as its preset. */
  const openCard = (i: number, key?: string) => openDetail(i, { ...(i === 0 && sumOnly() ? { only: sumOnly() } : {}), ...(key !== undefined ? { key } : {}) });
  /** A column of the timeline: its rows only, or all again. */
  function pickSlot(i: number) {
    setSlot(slot() === i ? -1 : i);
    if (detail() < 0) focusCard(3);
  }
  /** What the tooltip of slot i says. */
  function slotInfo(i: number): SlotInfo {
    const r = report()!;
    const w = warningTimeline(r);
    const top = slotTop(r, i);
    const ch = changeTimeline(r)[i] ?? 0;
    const changed = slotChanged(r, i);
    // A count per line, then what it holds one per line with its count at the right: no list of
    // names wrapped in the middle of one.
    const lines: SlotInfo["lines"] = [];
    const items = (list: { name: string; count: number }[] | undefined, level?: SlotInfo["lines"][number]["level"]) => {
      for (const x of list ?? []) lines.push({ text: x.name, count: `×${x.count}`, sub: true, level });
    };
    if (w) {
      const n = w[i] ?? 0;
      lines.push({ text: `${n} ${n === 1 ? "warning" : "warnings"}`, level: n ? "warn" : "dim", head: true });
      items(top?.reasons, "warn");
      if (top?.objects?.length) {
        lines.push({ text: "on", dim: true, sub: true });
        items(top.objects);
      }
    }
    lines.push({ text: `${ch} ${ch === 1 ? "change" : "changes"}`, level: ch ? "ok" : "dim", head: true });
    items(changed);
    lines.push({ text: slot() === i ? "click: every row again" : "click: the rows of these 5 minutes", dim: true, hint: true });
    return { window: slotWindow(i, Date.parse(r.at)), lines };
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
  function open(t: Target, describe: boolean) {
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
    open(row.target!, describe);
  };
  const setFilter = (v: string) => setFilters((f) => f.map((x, j) => (j === detail() ? v : x)));

  function act(b: Binding, e: KeyboardEvent) {
    const d = detail();
    switch (b.action) {
      case "ovBlock":
        return d < 0 ? openCard(Number(e.key) - 1) : openDetail(Number(e.key) - 1);
      case "ovNext":
        if (d < 0) return setCard(stepBlock(card(), e.shiftKey ? -1 : 1, hidden()));
        return openDetail(stepBlock(d, e.shiftKey ? -1 : 1, hidden()));
      case "ovReason": {
        const to = nextReason(
          reasons().map((r) => r.reason),
          d < 0 ? sumOnly() : only(),
        );
        env.flash(to ? `needs attention: ${to} only (c: the next reason)` : "needs attention: every reason");
        if (d < 0) {
          // The summary: in place, on its card.
          setSumOnly(to);
          return focusCard(0);
        }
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
        return d < 0 ? openCard(card()) : act1(false);
      case "describe":
        if (d < 0) return env.flash("d describes a row: open a card first (Enter)", "warn");
        return act1(true);
      case "filter":
        if (d < 0) return env.flash("open a card first (Enter or 1-4) to filter it", "warn");
        return;
      case "escape":
        if (d >= 0 && filters()[d]) return setFilter("");
        // The summary: Esc first clears the focused card's in-place filter.
        if (d < 0 && card() === 0 && sumOnly()) return setSumOnly("");
        if (d < 0 && card() === 3 && slot() >= 0) return setSlot(-1);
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

  // The mouse wheel moves a row cursor, as in the resource tables (same thresholds): over a
  // card of the summary that card's cursor (the card is focused in place, as a click does),
  // over a detail its cursor, which scrolls the list to keep the row in view.
  const wheelStep = createWheelStepper();
  function onWheel(e: WheelEvent) {
    if (e.shiftKey || e.ctrlKey || e.metaKey || e.deltaY === 0) return;
    // Narrow screens stack cards into a vertically scrolling page; let wheel scroll the page naturally.
    if (detail() < 0 && typeof window !== "undefined" && (window.innerWidth || 1024) <= 900) return;
    const el = e.target as Element | null;
    e.preventDefault();
    const n = wheelStep(e.deltaY, e.deltaMode, e.timeStamp);
    if (n === 0) return;
    if (detail() >= 0) return move(n);
    const sec = el?.closest?.("[data-block]");
    const i = sec ? blockIndex(sec.getAttribute("data-block") ?? "") : -1;
    if (i < 0 || hidden()[i] || !sec) return;
    const keys: string[] = [];
    sec.querySelectorAll(".ov-rows .ov-tr.ov-link:not(.ov-fact)").forEach((r) => {
      const k = r.getAttribute("data-key");
      if (k) keys.push(k);
    });
    const to = stepKey(keys, sel()[i] || undefined, n);
    focusCard(i, to);
  }
  onMount(() => {
    root.focus({ preventScroll: true });
    // Not passive, so preventDefault stops the native scroll.
    root.addEventListener?.("wheel", onWheel, { passive: false });
    onCleanup(() => root.removeEventListener?.("wheel", onWheel));
  });

  const scope = () => env.me.cluster || env.router.cluster();
  // A tile: on the summary it focuses its card and applies its preset there (a double click opens
  // the detail); in a detail it switches to that detail, as 1-4 do.
  const kpiPick = (k: Kpi) => {
    if (detail() >= 0) return openDetail(k.block, { only: k.only });
    if (k.block === 0) setSumOnly(k.only ?? "");
    focusCard(k.block);
  };
  const kpiOpen = (k: Kpi) => openDetail(k.block, { only: k.only });
  return (
    <Frame title={{ name: "Overview", scope: scope(), extra: [report()?.limited ? "your namespaces" : undefined, report() && problem() ? "[stale · retrying]" : undefined].filter(Boolean).join(" ") || undefined }}>
      <Show when={report() && problem()}>
        {(p) => (
          <StaleBanner
            retrying
            message={p().detail ? `${p().title} (${p().detail})` : p().title}
            onRetry={() => void refresh()}
            retryKey
          />
        )}
      </Show>
      <Show when={report()}>{(r) => <KpiStrip items={kpis(r())} onPick={kpiPick} onOpen={kpiOpen} />}</Show>
      <div
        ref={root}
        id="main-grid"
        class="ov-grid"
        classList={{ "ov-summary": detail() < 0, "ov-detail": detail() >= 0 }}
        tabindex="0"
        role="group"
        aria-label={detail() < 0 ? "Cluster overview" : `Cluster overview: ${BLOCKS[detail()]!.title}`}
      >
        <Show
          when={all()}
          fallback={
            <Show
              when={problem()}
              fallback={<ViewWaiting slow={wait.slow()} elapsed={wait.elapsed()} label="Reading the cluster…" skeleton />}
            >
              {(p) => <ViewProblem problem={p()} onRetry={() => void refresh()} retryKey />}
            </Show>
          }
        >
          <Show
            when={detail() >= 0}
            fallback={
              <For each={columns()}>
                {(col, ci) => (
                  <>
                    <Show when={ci() > 0}>
                      <Split dir="col" share={sizes().col} label="Resize the columns" onSet={(f, save) => setSize("col", f, save)} />
                    </Show>
                    <div class="ov-col" style={{ "--ov-flex": colFlex(ci()) }} data-col={ci()}>
                      <For each={col}>
                        {(id, ri) => {
                          const i = blockIndex(id);
                          return (
                            <>
                              <Show when={ri() > 0}>
                                <Split dir="row" share={sizes()[`row${ci()}`]} label="Resize the cards above and below" onSet={(f, save) => setSize(`row${ci()}`, f, save)} />
                              </Show>
                              <Card
                                n={i + 1}
                                title={BLOCKS[i]!.title}
                                data={all()![i]!}
                                flex={cardFlex(ci(), ri())}
                                mark={props.cluster}
                                active={card() === i}
                                filter={i === 0 && sumOnly() ? onlyLabel(sumOnly()) : i === 3 && slot() >= 0 && report() ? slotWindow(slot(), Date.parse(report()!.at)) : ""}
                                onFocus={() => focusCard(i)}
                                onOpen={() => openCard(i)}
                              >
                                <CardBody
                                  i={i}
                                  data={all()![i]!}
                                  report={report()!}
                                  reasons={reasons()}
                                  failing={failingCount()}
                                  selected={sel()[i] ?? ""}
                                  only={sumOnly()}
                                  slot={slot()}
                                  onOnly={(r) => {
                                    setSumOnly(r);
                                    focusCard(0);
                                  }}
                                  slotInfo={slotInfo}
                                  onSlot={pickSlot}
                                  pick={(key) => focusCard(i, key)}
                                  open={(key) => openCard(i, key)}
                                />
                              </Card>
                            </>
                          );
                        }}
                      </For>
                    </div>
                  </>
                )}
              </For>
            }
          >
            <Block
              n={detail() + 1}
              title={BLOCKS[detail()]!.title}
              mark={props.cluster}
              data={all()![detail()]!}
              rows={shown(detail())}
              filter={[only() ? onlyLabel(only()) : "", detail() === 3 && slot() >= 0 && report() ? slotWindow(slot(), Date.parse(report()!.at)) : "", filters()[detail()] ?? ""].filter(Boolean).join(" ")}
              selected={current(detail())?.key}
              top={
                detail() === 0 ? (
                  <ReasonChips items={reasons()} active={only()} failing={failingCount()} onPick={(r) => openDetail(0, { only: r })} />
                ) : detail() === 3 && report() ? (
                  <Timeline warnings={warningTimeline(report()!)} changes={changeTimeline(report()!)} pinned={slot()} info={slotInfo} onPick={pickSlot} />
                ) : undefined
              }
              onPick={pickRow}
              onOpen={(key) => {
                // A fact of the cluster block opens without taking the cursor.
                const row = shown(detail()).find((r) => r.key === key);
                if (row?.fact) return open(row.target!, false);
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
              <Show when={detail() < 0}>
                <span class="ov-note"> · drag a border to resize (double click: reset)</span>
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

/** A card of the summary: a click focuses it, a double click (or Enter) opens its detail. */
function Card(props: {
  n: number;
  title: string;
  data: BlockData;
  flex: string;
  mark?: Pick<ClusterInfo, "label" | "color">;
  active: boolean;
  filter: string;
  onFocus: () => void;
  onOpen: () => void;
  children: JSX.Element;
}): JSX.Element {
  const count = () => (props.data.id === "cluster" ? "" : `[${props.data.rows.filter((r) => !r.heading && r.target).length}]`);
  return (
    <section
      class={`ov-block ov-card ov-${props.data.id}`}
      classList={{ "ov-active": props.active }}
      style={{ "--ov-flex": props.flex }}
      data-block={props.data.id}
      aria-label={`${props.title} (${props.n}, Enter or a double click opens it in full)`}
      onMouseDown={(e) => e.preventDefault()}
      onClick={() => props.onFocus()}
      onDblClick={(e) => {
        // A row opens with its own cursor; the chips and the chart filter, quickly clicked or not.
        if ((e.target as Element).closest?.(".ov-chips, .ov-timeline, .ov-tr.ov-link")) return;
        props.onOpen();
      }}
    >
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
      <div class="ov-body">{props.children}</div>
    </section>
  );
}

/**
 * What a summary card holds: block 1 the counts by reason and as many rows as fit, 2 as many
 * namespaces as fit, 3 the cluster, 4 the last hour. A click on a row puts the cursor on it, on a
 * chip or a column filters the card in place.
 */
function CardBody(props: {
  i: number;
  data: BlockData;
  report: OverviewReport;
  reasons: ReturnType<typeof reasonCounts>;
  failing: number;
  selected: string;
  only: string;
  slot: number;
  onOnly: (reason: string) => void;
  slotInfo: (i: number) => SlotInfo;
  onSlot: (i: number) => void;
  pick: (key: string) => void;
  open: (key: string) => void;
}): JSX.Element {
  switch (props.data.id) {
    case "attention":
      return (
        <>
          <ReasonChips items={props.reasons} active={props.only} failing={props.failing} onPick={props.onOnly} always />
          <Rows data={props.data} rows={byReason(props.data.rows, props.only)} fallback={TOP_ATTENTION} selected={props.selected} pick={props.pick} open={props.open} />
        </>
      );
    case "namespaces":
      return <Rows data={props.data} rows={props.data.rows} fallback={TOP_NAMESPACES} selected={props.selected} pick={props.pick} open={props.open} />;
    case "cluster": {
      // The gauges and facts in full, then the nodes in the room left: as many as fit.
      const nodeHead = () => props.data.rows.find((r) => r.heading && r.cols && r.key === "h-nodelist");
      const nodes = () => props.data.rows.filter((r) => r.cols && !r.heading);
      return (
        <>
          <Rows data={props.data} rows={props.data.rows.filter((r) => !r.cols)} selected={props.selected} pick={props.pick} open={props.open} />
          <Show when={nodes().length > 0}>
            <Rows data={props.data} rows={nodes()} head={nodeHead()} kv={false} fallback={5} selected={props.selected} pick={props.pick} open={props.open} />
          </Show>
        </>
      );
    }
    case "events": {
      const warnings = () => props.report.events.reduce((n, g) => n + g.count, 0);
      return (
        <>
          <Timeline warnings={warningTimeline(props.report)} changes={changeTimeline(props.report)} grow pinned={props.slot} info={props.slotInfo} onPick={props.onSlot} />
          <div class="ov-more ov-totals">
            <b>{warnings()}</b> Warning {warnings() === 1 ? "event" : "events"} in <b>{props.report.events.length}</b> {props.report.events.length === 1 ? "reason" : "reasons"}, <b>{props.report.changes.length}</b> changed {props.report.changes.length === 1 ? "workload" : "workloads"} in the last hour
          </div>
          <Rows data={props.data} rows={bySlot(props.data.rows, props.report, props.slot)} fallback={0} selected={props.selected} pick={props.pick} open={props.open} />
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
 * The rows of a card: as many as fit its height (measured again as a border is dragged), and
 * "+N more" only when some are cut. A click puts the cursor on a row, a double click opens the
 * detail on it. The cluster card shows all its rows.
 */
function Rows(props: { data: BlockData; rows: OvRow[]; head?: OvRow; kv?: boolean; fallback?: number; selected: string; pick: (key: string) => void; open: (key: string) => void }): JSX.Element {
  const kv = () => props.kv ?? props.data.id === "cluster";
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
      <Show when={props.head && props.rows.length > 0 && fit().shown > 0}>
        <RowView row={props.head!} data={props.data} cells={props.head!.cardCells} card />
      </Show>
      <Show when={!props.head && !kv() && props.rows.length > 0 && props.data.header.some((h) => h) && fit().shown > 0}>
        <div class="ov-tr ov-th" aria-hidden="true">
          <For each={props.data.header.slice(0, props.data.cardCells ?? props.data.header.length)}>
            {(h, i) => (
              <span class="ov-td" classList={{ num: props.data.num?.includes(i()), "ov-barhead": barCols(props.rows).has(i()) }}>
                <BarHead on={barCols(props.rows).has(i())} text={h} />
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
            cells={row.cardCells ?? props.data.cardCells}
            card
            selected={!row.heading && !!row.target && !row.fact && row.key === props.selected}
            onClick={(e) => {
              e.stopPropagation();
              if (!row.heading && row.target && !row.fact) props.pick(row.key);
              else props.pick(props.selected); // a heading or a fact: the card only
            }}
            onDblClick={(e) => {
              if (row.heading || !row.target) return;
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

/** The columns of the rows that hold a bar. */
function barCols(rows: readonly OvRow[]): Set<number> {
  const out = new Set<number>();
  for (const r of rows) for (const k of Object.keys(r.bars ?? {})) out.add(Number(k));
  return out;
}

/** A header over a bar cell: the label in the value's width, so it stands over the numbers. */
function BarHead(props: { on: boolean; text: string }): JSX.Element {
  return (
    <Show when={props.on} fallback={props.text}>
      <span class="ov-barhead-t">{props.text}</span>
    </Show>
  );
}

function RowView(props: { row: OvRow; data: BlockData; cells?: number; card?: boolean; selected?: boolean; onClick?: (e: MouseEvent) => void; onDblClick?: (e: MouseEvent) => void }): JSX.Element {
  const row = () => props.row;
  const kv = () => props.data.id === "cluster" && !row().cols;
  const num = () => row().num ?? props.data.num;
  const cols = () => (props.card ? row().cardCols : row().cols);
  return (
    <div
      class={`ov-tr lv-${row().level}`}
      style={cols() ? { "--ov-cols": cols() } : undefined}
      classList={{ sel: !!props.selected, "ov-head": !!row().heading, "ov-hgrid": !!row().heading && !!row().cols && row().cells.length > 1, "ov-kv": kv(), "ov-link": !!row().target, "ov-fact": !!row().fact, "ov-faded": !!row().faded, "ov-viz": !!row().viz }}
      role={row().heading ? "presentation" : "row"}
      aria-selected={row().heading ? undefined : !!props.selected}
      data-key={row().key}
      onMouseDown={(e) => e.preventDefault()}
      onClick={(e) => props.onClick?.(e)}
      onDblClick={(e) => props.onDblClick?.(e)}
    >
      <For each={props.cells === undefined ? row().cells : row().cells.slice(0, props.cells)}>
        {(c, i) => (
          <span class="ov-td" classList={{ num: !kv() && num()?.includes(i()), "ov-barcell": row().bars?.[i()] !== undefined, "ov-barhead": !!row().barCols?.includes(i()) }}>
            <Show when={!(row().viz && i() === 1)} fallback={<Viz row={row()} />}>
              <Show when={row().bars?.[i()] !== undefined} fallback={<BarHead on={!!row().barCols?.includes(i())} text={visible(c)} />}>
                {/* The value first, then its bar: the numbers line up at one x, read before the bar. */}
                <span class="ov-bartext">{visible(c)}</span>
                <MiniBar share={row().bars![i()]!} level={row().barLevels?.[i()]} />
              </Show>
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
            <For each={props.data.header}>
              {(h, i) => (
                <span class="ov-td" classList={{ num: props.data.num?.includes(i()), "ov-barhead": barCols(props.rows).has(i()) }}>
                  <BarHead on={barCols(props.rows).has(i())} text={h} />
                </span>
              )}
            </For>
          </div>
        </Show>
        <For each={props.rows} fallback={<div class="ov-empty">{props.filter ? "No row matches the filter." : props.data.empty}</div>}>
          {(row) => (
            <RowView
              row={row}
              data={props.data}
              selected={row.key === props.selected && !row.heading && !row.fact}
              onClick={() => !row.heading && row.target && !row.fact && props.onPick(row.key)}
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

/**
 * A border between two cards (dir "row": the one above and the one below) or between the two
 * columns ("col"), k9s-like: drag it, or focus it and use the arrows; a double click puts it back.
 * It sizes its two neighbours (the elements before and after it) as shares of both, each kept
 * at its minimum: a card its title and about 3 rows, a column 30 columns of text.
 */
function Split(props: { dir: "col" | "row"; share: number | undefined; label: string; onSet: (f: number | null, save: boolean) => void }): JSX.Element {
  let el!: HTMLDivElement;
  const horiz = () => props.dir === "col";
  const size = (e: Element | null) => {
    const r = e?.getBoundingClientRect();
    return r ? (horiz() ? r.width : r.height) : 0;
  };
  const sides = () => [size(el.previousElementSibling), size(el.nextElementSibling)] as const;
  const unit = () => {
    const css = getComputedStyle(el);
    const row = parseFloat(css.getPropertyValue("--row-h")) || 18;
    const probe = document.createElement("span");
    probe.style.cssText = "position:absolute;visibility:hidden;width:10ch;height:0";
    el.appendChild(probe);
    const ch = probe.getBoundingClientRect().width / 10 || 8;
    probe.remove();
    return { row, ch };
  };
  const mins = () => {
    const u = unit();
    return horiz() ? { min: 30 * u.ch, step: 2 * u.ch } : { min: 6 * u.row, step: u.row };
  };
  const [now, setNow] = createSignal(50);
  const aria = () => {
    const [a, b] = sides();
    if (a + b > 0) setNow(Math.round((a / (a + b)) * 100));
  };
  createEffect(() => {
    void props.share; // a new share: measure again on the next frame
    if (typeof requestAnimationFrame === "function") requestAnimationFrame(aria);
  });
  let drag: { pos: number; a: number; total: number; min: number; f?: number } | null = null;
  const onDown = (e: PointerEvent) => {
    if (e.button !== 0) return;
    e.preventDefault();
    e.stopPropagation();
    el.setPointerCapture?.(e.pointerId);
    const [a, b] = sides();
    drag = { pos: horiz() ? e.clientX : e.clientY, a, total: a + b, min: mins().min };
    document.body.classList.add("splitting", horiz() ? "splitting-col" : "splitting-row");
    el.classList.add("dragging");
  };
  const onMove = (e: PointerEvent) => {
    if (!drag) return;
    const d = (horiz() ? e.clientX : e.clientY) - drag.pos;
    drag.f = clampShare(drag.a + d, drag.total, drag.min, drag.min);
    props.onSet(drag.f, false);
  };
  const onUp = (e: PointerEvent) => {
    if (!drag) return;
    const f = drag.f;
    drag = null;
    if (el.hasPointerCapture?.(e.pointerId)) el.releasePointerCapture(e.pointerId);
    document.body.classList.remove("splitting", "splitting-col", "splitting-row");
    el.classList.remove("dragging");
    if (f !== undefined) props.onSet(f, true);
  };
  const onKey = (e: KeyboardEvent) => {
    const back = horiz() ? "ArrowLeft" : "ArrowUp";
    const fwd = horiz() ? "ArrowRight" : "ArrowDown";
    if (e.key !== back && e.key !== fwd && e.key !== "Home") return;
    e.preventDefault();
    e.stopPropagation(); // the border's own keys, not the app's
    if (e.key === "Home") return props.onSet(null, true);
    const [a, b] = sides();
    const m = mins();
    props.onSet(clampShare(a + (e.key === fwd ? m.step : -m.step), a + b, m.min, m.min), true);
  };
  onCleanup(() => document.body?.classList.remove("splitting", "splitting-col", "splitting-row"));
  return (
    <div
      ref={el}
      class={`ov-split ov-split-${props.dir}`}
      role="separator"
      tabindex="0"
      aria-orientation={horiz() ? "vertical" : "horizontal"}
      aria-label={`${props.label} (drag, or the arrows; double click: back to the default)`}
      aria-valuemin="0"
      aria-valuemax="100"
      aria-valuenow={now()}
      title="Drag to resize · double click: the default size"
      onMouseDown={(e) => e.preventDefault()} // a click takes no focus: the keys stay with the cards
      onClick={(e) => e.stopPropagation()}
      onPointerDown={onDown}
      onPointerMove={onMove}
      onPointerUp={onUp}
      onPointerCancel={onUp}
      onDblClick={(e) => {
        e.stopPropagation();
        props.onSet(null, true);
      }}
      on:keydown={onKey}
    />
  );
}
