// :traffic (:tm) and Shift-V focus map.
// Table first, v switches to the lazy-loaded dagre SVG graph, t cycles window (15m, 1h, 24h, 7d),
// e toggles failing only, Enter opens edge detail (p50, p95, sparkline) or focuses a graph node,
// f focuses an object from a table row, d describes, h cycles hops in focus mode, r reads again.

import "./traffic.css";
import { batch, createEffect, createMemo, createSignal, ErrorBoundary, For, lazy, onCleanup, onMount, Show, Suspense, untrack, type JSX } from "solid-js";
import { adminRoute } from "../admin";
import { isSuperAdmin } from "../api";
import { classifyApiError, isAbortError, type ViewProblemInfo } from "../apiProblem";
import { currentCluster } from "../cluster";
import { presetClusterEdit } from "../clusters";
import { ToolbarActions, type BarItem } from "../components/AdminBar";
import { Banner, Frame } from "../components/Frame";
import { ViewWaiting } from "../components/ViewStatus";
import { favourites } from "../favs";
import type { Action, Binding, KeyCtx } from "../keys";
import { TRAFFIC_RES } from "../names";
import type { ResourceInfo } from "../resources";
import { ALL_NS, type Route } from "../router";
import { createTableModel } from "../table/model";
import { setNumericCols } from "../table/sort";
import {
  buildTrafficTable,
  canShowGraph,
  DEFAULT_WINDOW,
  edgeCellClass,
  edgeRowState,
  emptyStateFor,
  filterEdges,
  getTrafficFocus,
  getTrafficMap,
  graphLimitHint,
  isDescribableNode,
  nextWindow,
  nodeBaseLabel,
  nodeResource,
  staleAgeText,
  TRAFFIC_DISCLAIMER,
  TRAFFIC_NUMERIC_COLS,
  type TrafficEdge,
  type TrafficMap,
  type TrafficNode,
  type TrafficWindow,
} from "../traffic";
import { isPageHidden, onVisibilityChange } from "../viewLoad";
import { scopeOf, useEnv, wireNs } from "./env";
import { focusGrid, TableFrame, tableKeys } from "./TableView";
import { TrafficEdgeModal } from "./TrafficEdgeModal";

const REFRESH_MS = 60_000;

// Separate lazy chunk so @dagrejs/dagre only downloads when the user opens the graph view.
const TrafficGraph = lazy(() => import("./TrafficGraph"));

export interface TrafficViewProps {
  route: Route;
  /** Set when opened via Shift-V (or Enter/Focus on an object): /ns/<ns>/<res>/<name>/traffic. */
  focusRes?: ResourceInfo;
}

export default function TrafficView(props: TrafficViewProps): JSX.Element {
  const env = useEnv();
  const m = createTableModel();
  const [mode, setMode] = createSignal<"table" | "graph">("table");
  const [windowVal, setWindowVal] = createSignal<TrafficWindow>(DEFAULT_WINDOW);
  const [onlyFailing, setOnlyFailing] = createSignal(false);
  const [hops, setHops] = createSignal<1 | 2>(1);
  const [map, setMap] = createSignal<TrafficMap | null>(null);
  const [lastGood, setLastGood] = createSignal<TrafficMap | null>(null);
  const [lastGoodAt, setLastGoodAt] = createSignal<number>(0);
  const [problem, setProblem] = createSignal<ViewProblemInfo | null>(null);
  const [loading, setLoading] = createSignal(true);
  const [selectedGraphNode, setSelectedGraphNode] = createSignal<string | null>(null);
  const [detailEdge, setDetailEdge] = createSignal<TrafficEdge | null>(null);
  const [nowMs, setNowMs] = createSignal(Date.now());

  let timer: ReturnType<typeof setTimeout> | undefined;
  let loadCtrl: AbortController | undefined;
  let alive = true;
  let epoch = 0;
  let latest = 0;
  let shape = "";

  const isFocus = () => !!props.focusRes && !!props.route.name;
  const ns = () => wireNs(props.route.ns);
  const showNs = () => props.route.ns === ALL_NS;
  const routeNs = () => (props.route.ns === ALL_NS || props.route.ns === "_" ? undefined : props.route.ns);
  const scopeKey = () =>
    isFocus()
      ? `focus:${props.focusRes!.kind}/${ns()}/${props.route.name}:${hops()}`
      : `ns:${props.route.ns}`;

  /** Active map shown on screen: current response when supported, else last good map when unreachable/stale. */
  const displayMap = createMemo<TrafficMap | null>(() => {
    const cur = map();
    if (cur && cur.supported) return cur;
    if ((problem() || cur?.code === "unreachable") && lastGood()) return lastGood();
    return cur;
  });

  const isStale = createMemo(() => {
    const cur = map();
    const shown = displayMap();
    if (!shown || !shown.supported) return false;
    return !!shown.stale || !!problem() || cur?.code === "unreachable";
  });

  const staleAge = createMemo(() => {
    const shown = displayMap();
    if (!shown) return "";
    return staleAgeText(shown.asOf, nowMs()) || (lastGoodAt() ? staleAgeText(new Date(lastGoodAt()).toISOString(), nowMs()) : "");
  });

  const visibleEdges = createMemo(() => {
    const dm = displayMap();
    if (!dm || !dm.supported) return [];
    return filterEdges(dm.edges ?? [], onlyFailing());
  });

  const visibleNodes = createMemo(() => {
    const dm = displayMap();
    if (!dm || !dm.supported) return [];
    const edges = visibleEdges();
    if (!onlyFailing()) return dm.nodes ?? [];
    const ids = new Set<string>();
    for (const e of edges) {
      ids.add(e.from);
      ids.add(e.to);
    }
    if (dm.focus) ids.add(dm.focus);
    return (dm.nodes ?? []).filter((n) => ids.has(n.id));
  });

  const graphAllowed = createMemo(() => canShowGraph(visibleNodes(), visibleEdges()));

  const tableSpec = createMemo(() =>
    buildTrafficTable(visibleNodes(), visibleEdges(), { showNs: showNs(), routeNs: routeNs() }),
  );

  // Sync table model whenever table data changes.
  createEffect(() => {
    const spec = tableSpec();
    const dm = displayMap();
    const colKey = spec.cols.map((c) => c.name).join("|");
    if (colKey !== shape) {
      shape = colKey;
      m.clear(false);
    }
    if (!dm && loading()) return;
    batch(() => {
      m.apply({ id: "", t: "cols", cols: spec.cols });
      m.apply({ id: "", t: "rows", rows: spec.rows });
    });
  });

  // Fall back to table automatically if graph exceeds 150 nodes or 400 edges.
  createEffect(() => {
    if (mode() === "graph" && !graphAllowed()) setMode("table");
  });

  // Tick age label while stale.
  createEffect(() => {
    if (!isStale()) return;
    setNowMs(Date.now());
    const t = setInterval(() => setNowMs(Date.now()), 15_000);
    onCleanup(() => clearInterval(t));
  });

  async function load(background: boolean) {
    clearTimeout(timer);
    loadCtrl?.abort();
    const ctrl = new AbortController();
    loadCtrl = ctrl;
    const mine = ++latest;
    const ep = epoch;
    if (!background && !displayMap()) setLoading(true);
    try {
      const res = isFocus()
        ? await getTrafficFocus({ kind: props.focusRes!.kind, namespace: ns(), name: props.route.name! }, hops(), windowVal(), {
            background,
            signal: ctrl.signal,
          })
        : await getTrafficMap(ns(), windowVal(), { background, signal: ctrl.signal });
      if (!alive || ep !== epoch || ctrl.signal.aborted) return;
      setMap(res);
      setProblem(null);
      setLoading(false);
      if (res.supported) {
        setLastGood(res);
        setLastGoodAt(Date.now());
      }
    } catch (e) {
      if (!alive || ep !== epoch || ctrl.signal.aborted || isAbortError(e)) return;
      setProblem(classifyApiError(e, { prefix: "cannot read traffic map: ", retrying: true }));
      setLoading(false);
      if (m.loading()) m.apply({ id: "", t: "rows", rows: [] });
    } finally {
      if (loadCtrl === ctrl) loadCtrl = undefined;
    }
    if (mine === latest && alive && !isPageHidden()) {
      timer = setTimeout(() => void load(true), REFRESH_MS);
    }
  }

  function reset(keepLastGood = false) {
    epoch++;
    setProblem(null);
    if (!keepLastGood) {
      setMap(null);
      setLastGood(null);
      setLastGoodAt(0);
      setDetailEdge(null);
      shape = "";
    }
    setLoading(!keepLastGood);
    void load(false);
  }

  createEffect(() => {
    scopeKey();
    untrack(() => reset(false));
  });

  onMount(() => {
    setNumericCols(TRAFFIC_NUMERIC_COLS);
    focusGrid();
  });

  const offVis = onVisibilityChange(() => {
    if (isPageHidden()) {
      clearTimeout(timer);
      loadCtrl?.abort();
    } else {
      void load(true);
    }
  });

  onCleanup(() => {
    alive = false;
    loadCtrl?.abort();
    clearTimeout(timer);
    offVis();
    setNumericCols([]);
    m.dispose();
  });

  const selectedEdge = (): TrafficEdge | undefined => {
    const row = m.selectedRow();
    return row ? tableSpec().edgeById.get(row.uid) : undefined;
  };

  /** Picks the Kubernetes object to focus or describe from a table edge row. */
  function edgeObject(edge: TrafficEdge): TrafficNode | undefined {
    const nodes = tableSpec().nodeById;
    const from = nodes.get(edge.from);
    const to = nodes.get(edge.to);
    const focusId = displayMap()?.focus;
    if (focusId) {
      if (edge.from === focusId && isDescribableNode(to)) return to;
      if (edge.to === focusId && isDescribableNode(from)) return from;
    }
    if (isDescribableNode(to)) return to;
    if (isDescribableNode(from)) return from;
    return undefined;
  }

  function openFocus(node: TrafficNode) {
    if (!isDescribableNode(node)) {
      env.flash(`${nodeBaseLabel(node, node.id)} is not a Kubernetes workload or Service`, "warn");
      return;
    }
    const spec = nodeResource(node.kind);
    const res = spec ? env.reg.byGroupResource(spec.group, spec.resource) : undefined;
    if (!res) return;
    setDetailEdge(null);
    env.router.navigate({ ns: node.namespace!, resource: res.urlName, name: node.name!, view: "traffic" }, { child: true });
  }

  function openDescribe(node: TrafficNode) {
    if (!isDescribableNode(node)) {
      env.flash(`${nodeBaseLabel(node, node.id)} has no Kubernetes object to describe`, "warn");
      return;
    }
    const spec = nodeResource(node.kind);
    const res = spec ? env.reg.byGroupResource(spec.group, spec.resource) : undefined;
    if (!res) return;
    setDetailEdge(null);
    env.router.navigate({ ns: node.namespace!, resource: res.urlName, name: node.name!, view: "describe" }, { child: true });
  }

  function toggleView() {
    if (mode() === "table") {
      if (!graphAllowed()) {
        env.flash(graphLimitHint(visibleNodes().length, visibleEdges().length), "warn");
        return;
      }
      if (!displayMap()?.supported || visibleNodes().length === 0) {
        env.flash("no traffic graph to show", "info");
        return;
      }
      setMode("graph");
      queueMicrotask(() => focusGrid());
    } else {
      setMode("table");
      focusGrid();
    }
  }

  function cycleWindow() {
    const next = nextWindow(windowVal(), displayMap()?.windows);
    if (next === windowVal()) return;
    setWindowVal(next);
    env.flash(`window: ${next}`);
    reset(true);
  }

  function toggleFailing() {
    const next = !onlyFailing();
    setOnlyFailing(next);
    env.flash(next ? "showing failing edges only" : "showing all edges");
  }

  function toggleHops() {
    if (!isFocus()) return;
    const next: 1 | 2 = hops() === 1 ? 2 : 1;
    setHops(next);
    env.flash(`hops: ${next}`);
  }

  function act(b: Binding, e: KeyboardEvent) {
    if (detailEdge()) return;
    if (mode() === "table" && tableKeys(env, m, b)) return;
    if (mode() === "graph" && b.action === "escape") return env.back();
    switch (b.action) {
      case "tmView":
        return toggleView();
      case "tmWindow":
        return cycleWindow();
      case "tmFailing":
        return toggleFailing();
      case "tmHops":
        return toggleHops();
      case "tmRefresh":
        return void load(false);
      case "nsFav": {
        if (isFocus()) return;
        const favs = favourites();
        const i = Number(e.key);
        const target = favs[i];
        if (target === undefined) return void env.flash(`no namespace on <${i}>`, "warn");
        env.router.navigate({ ns: target === "" ? ALL_NS : target, resource: TRAFFIC_RES });
        return;
      }
      case "select": {
        if (mode() === "graph") {
          const id = selectedGraphNode();
          const n = id ? tableSpec().nodeById.get(id) : undefined;
          if (n) openFocus(n);
          return;
        }
        const edge = selectedEdge();
        if (edge) setDetailEdge(edge);
        return;
      }
      case "tmFocus": {
        if (mode() === "graph") {
          const id = selectedGraphNode();
          const n = id ? tableSpec().nodeById.get(id) : undefined;
          if (n) openFocus(n);
          return;
        }
        const edge = selectedEdge();
        if (!edge) return;
        const obj = edgeObject(edge);
        if (obj) openFocus(obj);
        else env.flash("no Kubernetes object on this row to focus", "warn");
        return;
      }
      case "describe": {
        if (mode() === "graph") {
          const id = selectedGraphNode();
          const n = id ? tableSpec().nodeById.get(id) : undefined;
          if (n) openDescribe(n);
          return;
        }
        const edge = selectedEdge();
        if (!edge) return;
        const obj = edgeObject(edge);
        if (obj) openDescribe(obj);
        else env.flash("no Kubernetes object on this row to describe", "warn");
        return;
      }
    }
  }

  createEffect(() => {
    const hidden: Action[] = [];
    if (!isFocus()) hidden.push("tmHops");
    if (!graphAllowed()) hidden.push("tmView");
    const ctxs: KeyCtx[] = isFocus()
      ? ["global", "nav", "table", "trafficview"]
      : ["global", "nav", "table", "nsKeys", "trafficview"];
    env.setView({
      ctxs,
      labels: {
        select: mode() === "graph" ? "Focus" : "Detail",
        tmView: mode() === "graph" ? "Table" : "Graph",
      },
      helpTitle: "Traffic map",
      act,
      filter: mode() === "table" ? { value: m.filter, set: m.setFilter, label: "Filter" } : undefined,
      hidden,
      selection: () => {
        if (mode() === "graph") {
          const id = selectedGraphNode();
          const n = id ? tableSpec().nodeById.get(id) : undefined;
          return n && isDescribableNode(n) ? { ns: n.namespace!, name: n.name! } : undefined;
        }
        const edge = selectedEdge();
        const obj = edge ? edgeObject(edge) : undefined;
        return obj ? { ns: obj.namespace!, name: obj.name! } : undefined;
      },
    });
  });

  // ---- Empty state & notices ----

  const emptyInfo = createMemo(() => {
    const cur = map();
    const shown = displayMap();
    if (loading() && !shown) return null;
    if (problem() && !shown) return emptyStateFor("unreachable", problem()!.title, windowVal());
    if (cur && !cur.supported && !shown?.supported) return emptyStateFor(cur.code, cur.message, windowVal());
    if (shown && shown.supported && (shown.edges?.length ?? 0) === 0) {
      return emptyStateFor(shown.code ?? "no_traffic", shown.message, windowVal());
    }
    return null;
  });

  const barItems = (): BarItem[] => [
    {
      key: "v",
      label: mode() === "graph" ? "table" : "graph",
      title: graphAllowed()
        ? mode() === "graph"
          ? "Switch to table view (v)"
          : "Switch to graph view (v)"
        : graphLimitHint(visibleNodes().length, visibleEdges().length),
      disabled: !graphAllowed() || !displayMap()?.supported || visibleNodes().length === 0,
      onClick: toggleView,
    },
    {
      key: "t",
      label: windowVal(),
      title: "Cycle time window: 15m, 1h, 24h, 7d (t)",
      onClick: cycleWindow,
    },
    {
      key: "e",
      label: onlyFailing() ? "failing: on" : "failing",
      title: "Toggle failing edges only (e)",
      onClick: toggleFailing,
    },
    ...(isFocus()
      ? [
          {
            key: "h",
            label: `${hops()} hop${hops() === 1 ? "" : "s"}`,
            title: "Toggle 1 or 2 hops around focused object (h)",
            onClick: toggleHops,
          },
        ]
      : []),
    {
      key: "r",
      label: "refresh",
      title: "Read again (r)",
      onClick: () => void load(false),
    },
  ];

  const metaItems = () => {
    const dm = displayMap();
    const items: { label: string; value: string }[] = [{ label: "window", value: windowVal() }];
    if (dm?.source) items.push({ label: "source", value: dm.source });
    if (dm?.supported) {
      items.push({ label: "edges", value: String(visibleEdges().length) });
      items.push({ label: "nodes", value: String(visibleNodes().length) });
    }
    if (onlyFailing()) items.push({ label: "filter", value: "failing only" });
    return items;
  };

  const titleScope = () => {
    if (isFocus()) return `${ns()}/${props.route.name}`;
    return scopeOf(props.route.ns);
  };

  const staleNoticeEl = () => (
    <Show when={isStale()}>
      <div class="tm-stale-bar" role="status" data-traffic-stale="">
        <span>
          Stale map{staleAge() ? ` (${staleAge()} old)` : ""}:{" "}
          {problem()?.title ?? map()?.message ?? "metrics source did not answer the latest refresh."}
        </span>
        <button type="button" class="btn banner-jump" tabindex="-1" onClick={() => void load(false)}>
          &lt;Retry&gt; (r)
        </button>
      </div>
    </Show>
  );

  const headerBar = () => (
    <div class="tm-bar">
      {staleNoticeEl()}
      <div class="tm-bar-top">
        <div class="tm-bar-lead">
          <ToolbarActions label="Traffic map actions" items={barItems()} />
          <div class="rs-meta">
            <For each={metaItems()}>
              {(it, i) => (
                <>
                  <Show when={i() > 0}>
                    <span class="rs-meta-sep" aria-hidden="true">
                      {" · "}
                    </span>
                  </Show>
                  <span class="rs-meta-item">
                    <span class="rs-meta-k">{it.label}</span> <span class="rs-meta-v">{it.value}</span>
                  </span>
                </>
              )}
            </For>
          </div>
        </div>
        <p class="tm-disclaimer" data-traffic-disclaimer="">
          {TRAFFIC_DISCLAIMER}
        </p>
      </div>
      <Show when={!graphAllowed() && displayMap()?.supported}>
        <div class="tm-notes tm-note-warn" role="status">
          {graphLimitHint(visibleNodes().length, visibleEdges().length)}
        </div>
      </Show>
      <Show when={displayMap()?.truncated || (displayMap()?.notes?.length ?? 0) > 0}>
        <div class="tm-notes">
          <Show when={displayMap()?.truncated}>
            <span class="tm-note-warn">Result cut short at the server edge limit — choose a namespace or focus a workload.</span>
          </Show>
          <For each={displayMap()?.notes ?? []}>{(n) => <span>{n}</span>}</For>
        </div>
      </Show>
    </div>
  );

  const emptyStateEl = () => (
    <Show when={emptyInfo()}>
      {(info) => (
        <div class="tm-empty" role="status" data-traffic-empty={map()?.code ?? "empty"}>
          <p class="tm-empty-title">{info().title}</p>
          <p class="tm-empty-next">{info().nextStep}</p>
          <div class="tm-empty-acts">
            <Show when={info().action === "metrics" && isSuperAdmin(env.me)}>
              <button
                type="button"
                class="btn"
                onClick={() => {
                  presetClusterEdit({ clusterId: currentCluster(), tab: "metrics" });
                  env.router.navigate(adminRoute("clusters"));
                }}
              >
                Configure Metrics source →
              </button>
            </Show>
            <Show when={info().action === "window"}>
              <button type="button" class="btn" onClick={cycleWindow}>
                Try wider window (t)
              </button>
            </Show>
            <Show when={info().action === "retry"}>
              <button type="button" class="btn" onClick={() => void load(false)}>
                Retry (r)
              </button>
            </Show>
          </div>
        </div>
      )}
    </Show>
  );

  const quietList = () => displayMap()?.quiet ?? [];

  return (
    <>
      <Show
        when={mode() === "graph" && displayMap()?.supported && visibleNodes().length > 0}
        fallback={
          <Show
            when={!emptyInfo()}
            fallback={
              <Frame title={{ name: "Traffic", scope: titleScope(), namespaced: !isFocus(), count: "0", extra: windowVal() }}>
                {headerBar()}
                {emptyStateEl()}
                <Show when={quietList().length > 0}>
                  <div class="tm-quiet" aria-label="Quiet workloads">
                    <div class="tm-quiet-head">Quiet workloads ({quietList().length} without an arrow in this window)</div>
                    <div class="tm-quiet-list">
                      <For each={quietList()}>
                        {(n) => {
                          const base = () => nodeBaseLabel(n, n.id, { showNs: showNs(), routeNs: routeNs() });
                          const untraced = () => isDescribableNode(n) && !n.traced;
                          return (
                            <button
                              type="button"
                              class="tm-quiet-chip"
                              classList={{ "tm-quiet-untraced": untraced() }}
                              onClick={() => openFocus(n)}
                            >
                              {base()}
                              <Show when={untraced()}> (not traced)</Show>
                            </button>
                          );
                        }}
                      </For>
                    </div>
                  </div>
                </Show>
              </Frame>
            }
          >
            <TableFrame
              m={m}
              title="Traffic"
              scope={titleScope()}
              namespaced={!isFocus()}
              extra={[windowVal(), displayMap()?.source, isStale() ? `[stale${staleAge() ? ` ${staleAge()}` : ""}]` : undefined]
                .filter(Boolean)
                .join(" · ")}
              label={`Traffic map in ${titleScope()}`}
              onRetry={() => void load(false)}
              retryKey
              onActivate={() => {
                const edge = selectedEdge();
                if (edge) setDetailEdge(edge);
              }}
              rowState={(uid) => edgeRowState(tableSpec().edgeById.get(uid), tableSpec().nodeById)}
              cellClass={(col, _text, uid) => edgeCellClass(col, tableSpec().edgeById.get(uid), tableSpec().nodeById)}
              empty={
                onlyFailing()
                  ? { text: "No failing edges in this window.", hint: "Press e to show all edges." }
                  : { text: "No traffic edges to show.", hint: TRAFFIC_DISCLAIMER }
              }
              bar={headerBar()}
              foot={
                <Show when={quietList().length > 0}>
                  <div class="tm-quiet" aria-label="Quiet workloads">
                    <div class="tm-quiet-head">Quiet workloads ({quietList().length} without an arrow in this window)</div>
                    <div class="tm-quiet-list">
                      <For each={quietList()}>
                        {(n) => {
                          const base = () => nodeBaseLabel(n, n.id, { showNs: showNs(), routeNs: routeNs() });
                          const untraced = () => isDescribableNode(n) && !n.traced;
                          return (
                            <button
                              type="button"
                              class="tm-quiet-chip"
                              classList={{ "tm-quiet-untraced": untraced() }}
                              onClick={() => openFocus(n)}
                            >
                              {base()}
                              <Show when={untraced()}> (not traced)</Show>
                            </button>
                          );
                        }}
                      </For>
                    </div>
                  </div>
                </Show>
              }
            />
          </Show>
        }
      >
        <Frame
          title={{
            name: "Traffic",
            scope: titleScope(),
            namespaced: !isFocus(),
            count: String(visibleEdges().length),
            extra: [windowVal(), displayMap()?.source, "graph", isStale() ? `[stale${staleAge() ? ` ${staleAge()}` : ""}]` : undefined]
              .filter(Boolean)
              .join(" · "),
          }}
        >
          {headerBar()}
          <ErrorBoundary
            fallback={(e) => (
              <Banner level="err">
                Could not load the graph view ({String(e)}). Press v to return to the table.
              </Banner>
            )}
          >
            <Suspense fallback={<ViewWaiting class="view-wait-full" slow={false} elapsed={0} />}>
              <TrafficGraph
                scopeKey={scopeKey()}
                nodes={visibleNodes()}
                edges={visibleEdges()}
                quiet={quietList()}
                focusId={displayMap()?.focus}
                showNs={showNs()}
                routeNs={routeNs()}
                selectedNodeId={selectedGraphNode()}
                onSelectNode={setSelectedGraphNode}
                onFocusNode={openFocus}
                onDescribeNode={openDescribe}
                onOpenEdge={setDetailEdge}
              />
            </Suspense>
          </ErrorBoundary>
        </Frame>
      </Show>

      <Show when={detailEdge()} keyed>
        {(edge) => (
          <TrafficEdgeModal
            edge={edge}
            fromNode={tableSpec().nodeById.get(edge.from)}
            toNode={tableSpec().nodeById.get(edge.to)}
            window={windowVal()}
            showNs={showNs()}
            routeNs={routeNs()}
            onFocus={openFocus}
            onDescribe={openDescribe}
            onClose={() => {
              setDetailEdge(null);
              focusGrid();
            }}
          />
        )}
      </Show>
    </>
  );
}
