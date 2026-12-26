// :traffic (:tm) and Shift-V focus map.
// The lazy-loaded SVG graph first, v switches to the table and back (remembered), t cycles window (15m, 1h, 24h, 7d),
// e toggles failing only, Enter opens edge detail (p50, p95, sparkline) or the panel of a graph node,
// n shows or hides namespaces, o adds the calls with other namespaces when one is open, b groups the graph by namespace or by role, i and c save or copy it.
// f focuses an object from a table row, d describes, h cycles hops in focus mode, r reads again.

import "./traffic.css";
import { batch, createEffect, createMemo, createSignal, ErrorBoundary, For, lazy, on, onCleanup, onMount, Show, Suspense, untrack, type JSX } from "solid-js";
import { adminRoute } from "../admin";
import { isSuperAdmin } from "../api";
import { classifyApiError, isAbortError, type ViewProblemInfo } from "../apiProblem";
import { copyImage, downloadBlob } from "../blob";
import { currentCluster } from "../cluster";
import { presetClusterEdit } from "../clusters";
import { ToolbarActions, type BarItem } from "../components/AdminBar";
import { Banner, Frame } from "../components/Frame";
import { Splitter } from "../components/Splitter";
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
  isUntraced,
  nextWindow,
  nodeBaseLabel,
  nodeResource,
  splitLabel,
  staleAgeText,
  TRAFFIC_DISCLAIMER,
  TRAFFIC_NUMERIC_COLS,
  type TrafficEdge,
  type TrafficMap,
  type TrafficNode,
  type TrafficWindow,
} from "../traffic";
import { isMoved, NOT_MOVED, type Moved } from "../trafficNsLayout";
import { loadTrafficPrefs, saveTrafficPrefs, trafficPrefsKey, withMoved, type TrafficPrefs } from "../trafficPrefs";
import { formatFileStamp, formatYMDHM, timezoneBadgeLabel } from "../timezone";
import { isPageHidden, onVisibilityChange } from "../viewLoad";
import { scopeOf, useEnv, wireNs, type ViewHandle } from "./env";
import { focusGrid, TableFrame, tableKeys } from "./TableView";
import { TrafficEdgeModal } from "./TrafficEdgeModal";
import type { GraphTool } from "./TrafficGraph";
import { TrafficNodePanel, type PaneTab } from "./TrafficNodePanel";
import { TrafficNsMenu } from "./TrafficNsMenu";
import { TrafficObjectPane } from "./TrafficObjectPane";

const REFRESH_MS = 60_000;
/** Hidden namespaces named above the map; the rest are in the list (n). */
const MAX_HIDDEN_CHIPS = 8;

// Separate lazy chunk so the graph code only downloads when the user opens the graph view.
const TrafficGraph = lazy(() => import("./TrafficGraph"));

/** The details left for a page (Focus, Full page, a shell), to open again on the way back. */
let returnTo: { key: string; id: string; pane: { tab: PaneTab; route: Route } | null } | undefined;

export interface TrafficViewProps {
  route: Route;
  /** Set when opened via Shift-V (or Enter/Focus on an object): /ns/<ns>/<res>/<name>/traffic. */
  focusRes?: ResourceInfo;
}

export default function TrafficView(props: TrafficViewProps): JSX.Element {
  const env = useEnv();
  const m = createTableModel();
  const [windowVal, setWindowVal] = createSignal<TrafficWindow>(DEFAULT_WINDOW);
  const [onlyFailing, setOnlyFailing] = createSignal(false);
  const [hops, setHops] = createSignal<1 | 2>(1);
  const [map, setMap] = createSignal<TrafficMap | null>(null);
  const [lastGood, setLastGood] = createSignal<TrafficMap | null>(null);
  const [lastGoodAt, setLastGoodAt] = createSignal<number>(0);
  const [problem, setProblem] = createSignal<ViewProblemInfo | null>(null);
  const [loading, setLoading] = createSignal(true);
  const [selectedGraphNode, setSelectedGraphNode] = createSignal<string | null>(null);
  /** The card chosen on the graph, and whether its details are open beside it. */
  const [picked, setPicked] = createSignal<string | null>(null);
  const [side, setSide] = createSignal(false);
  /** The view open in the details, and whether the keys go to it or to the graph. */
  const [pane, setPane] = createSignal<{ tab: PaneTab; route: Route } | null>(null);
  const [paneView, setPaneView] = createSignal<ViewHandle | null>(null);
  const [paneKeys, setPaneKeys] = createSignal(false);
  const [paneMax, setPaneMax] = createSignal(false);
  /** Where the user got to in it. */
  let paneRoute: Route | undefined;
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

  // The person's own arrangement of this cluster's map.
  const prefsKey = () => trafficPrefsKey(env.me.username, currentCluster());
  const [prefs, setPrefs] = createSignal<TrafficPrefs>(loadTrafficPrefs(prefsKey()));
  createEffect(on(prefsKey, (k) => setPrefs(loadTrafficPrefs(k)), { defer: true }));
  const changePrefs = (p: TrafficPrefs) => {
    setPrefs(p);
    saveTrafficPrefs(prefsKey(), p);
  };
  const [nsMenu, setNsMenu] = createSignal(false);
  /** One namespace is open and its calls with the others are left out (o adds them). */
  const alone = () => !isFocus() && !!routeNs() && !prefs().others;
  const isOther = (n: TrafficNode) => n.kind === "OtherNamespaces" || (isDescribableNode(n) && n.namespace !== routeNs());
  /** Not around one object, where a missing caller would mislead, and never the namespace asked for. */
  const hiddenNs = createMemo(() => (isFocus() || alone() ? [] : prefs().hidden.filter((n) => n !== routeNs())));
  const setHiddenNs = (hidden: string[]) => changePrefs({ ...prefs(), hidden: [...hidden, ...prefs().hidden.filter((n) => n === routeNs())] });
  const moved = () => prefs().moved[scopeKey()] ?? NOT_MOVED;
  const setMoved = (m: Moved) => changePrefs(withMoved(prefs(), scopeKey(), m));
  let makeImage: ((title: string, note: string) => Promise<Blob>) | undefined;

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

  /** The nodes left out: of hidden namespaces, or of every other one. */
  const goneNodes = createMemo(() => {
    const off = new Set(hiddenNs());
    if (!off.size && !alone()) return [];
    return (displayMap()?.nodes ?? []).filter((n) => (alone() ? isOther(n) : off.has(n.namespace ?? "")));
  });

  const visibleEdges = createMemo(() => {
    const dm = displayMap();
    if (!dm || !dm.supported) return [];
    const edges = filterEdges(dm.edges ?? [], onlyFailing());
    const gone = new Set(goneNodes().map((n) => n.id));
    if (!gone.size) return edges;
    return edges.filter((e) => !gone.has(e.from) && !gone.has(e.to));
  });

  /** Every namespace of the map with its workloads, and the hidden ones that are not on it now. */
  const nsRows = createMemo(() => {
    const count = new Map<string, number>(hiddenNs().map((n) => [n, 0]));
    const dm = displayMap();
    for (const n of [...(dm?.nodes ?? []), ...(dm?.quiet ?? [])]) {
      if (isDescribableNode(n) && n.namespace !== routeNs()) count.set(n.namespace!, (count.get(n.namespace!) ?? 0) + 1);
    }
    return [...count].map(([ns, c]) => ({ ns, count: c })).sort((a, b) => (a.ns < b.ns ? -1 : 1));
  });

  const visibleNodes = createMemo(() => {
    const dm = displayMap();
    if (!dm || !dm.supported) return [];
    const edges = visibleEdges();
    const gone = new Set(goneNodes());
    if (!onlyFailing() && !gone.size) return dm.nodes ?? [];
    const ids = new Set<string>();
    for (const e of edges) {
      ids.add(e.from);
      ids.add(e.to);
    }
    if (dm.focus) ids.add(dm.focus);
    // What lies outside goes with its last arrow; a workload stays, unless only failures are asked for.
    return (dm.nodes ?? []).filter((n) => ids.has(n.id) || (!onlyFailing() && isDescribableNode(n) && !gone.has(n)));
  });

  const graphAllowed = createMemo(() => canShowGraph(visibleNodes(), visibleEdges()));

  /** The table also stands in for a graph too large to draw. */
  const mode = () => (prefs().view === "graph" && graphAllowed() ? "graph" : "table");
  const graphShown = () => mode() === "graph" && !!displayMap()?.supported && visibleNodes().length > 0;
  /** The workload whose details are open; none once it left the map. */
  const sideNode = createMemo(() => (side() && graphShown() ? visibleNodes().find((n) => n.id === picked()) : undefined));
  const allNodes = createMemo(() => new Map((displayMap()?.nodes ?? []).map((n) => [n.id, n])));
  function pick(id: string | null, open = false) {
    batch(() => {
      if (id !== picked()) setPane(null);
      setPicked(id);
      setSide(!!id && (open || !!sideNode()));
    });
  }
  function closeSide() {
    pick(null);
    focusGrid();
  }
  /** Opens describe, pods or logs in the details, or (null) goes back to them. */
  function openTab(node: TrafficNode, tab: PaneTab | null) {
    if (!tab) {
      setPane(null);
      focusGrid();
      return;
    }
    const route = objectRoute(node, tab);
    if (!route) return;
    batch(() => {
      setDetailEdge(null);
      setSelectedGraphNode(node.id);
      pick(node.id, true);
      paneRoute = route;
      setPane({ tab, route });
      setPaneKeys(true);
    });
  }
  /** Leaves for a page; coming back finds the details as they were. */
  function leaveTo(r: Route) {
    const id = picked();
    if (id && side()) returnTo = { key: returnKey(), id, pane: pane() && paneRoute ? { tab: pane()!.tab, route: paneRoute } : null };
    env.router.navigate(r, { child: true });
  }
  const returnKey = () => `${prefsKey()}|${scopeKey()}`;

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
      pick(null);
      shape = "";
    }
    setLoading(!keepLastGood);
    void load(false);
  }

  createEffect(() => {
    scopeKey();
    untrack(() => reset(false));
  });
  // Back from a page the details led to.
  if (returnTo?.key === untrack(returnKey)) {
    const was = returnTo;
    returnTo = undefined;
    onMount(() =>
      batch(() => {
        setSelectedGraphNode(was.id);
        pick(was.id, true);
        paneRoute = was.pane?.route;
        setPane(was.pane);
        setPaneKeys(!!was.pane);
      }),
    );
  }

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
    leaveTo({ ns: node.namespace!, resource: res.urlName, name: node.name!, view: "traffic" });
  }

  /** Beside the graph, or as a page from the table. */
  function openDescribe(node: TrafficNode) {
    if (graphShown()) return openTab(node, "describe");
    const route = objectRoute(node, "describe");
    if (!route) return;
    setDetailEdge(null);
    env.router.navigate(route, { child: true });
  }
  function objectRoute(node: TrafficNode, view: PaneTab): Route | undefined {
    if (!isDescribableNode(node)) {
      env.flash(`${nodeBaseLabel(node, node.id)} has no Kubernetes object to describe`, "warn");
      return;
    }
    const spec = nodeResource(node.kind);
    const res = spec ? env.reg.byGroupResource(spec.group, spec.resource) : undefined;
    if (!res) return;
    const { cluster } = props.route;
    return { ...(cluster ? { cluster } : {}), ns: node.namespace!, resource: res.urlName, name: node.name!, view };
  }

  function toggleView() {
    if (!graphAllowed()) return void env.flash(graphLimitHint(visibleNodes().length, visibleEdges().length), "warn");
    if (!displayMap()?.supported || visibleNodes().length === 0) return void env.flash("no traffic graph to show", "info");
    setPane(null);
    changePrefs({ ...prefs(), view: mode() === "graph" ? "table" : "graph" });
    queueMicrotask(() => focusGrid());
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

  function openNsMenu() {
    if (isFocus()) return;
    if (alone()) return void env.flash(`only ${routeNs()} is shown: press o for its calls with other namespaces`, "info");
    if (!nsRows().length) return void env.flash("no other namespace on this map", "info");
    setNsMenu(true);
  }

  /** Shows one hidden namespace again, or all of them. */
  function unhide(ns?: string) {
    setHiddenNs(ns === undefined ? [] : hiddenNs().filter((n) => n !== ns));
    focusGrid();
  }

  function toggleOthers() {
    if (isFocus() || !routeNs()) return;
    const others = !prefs().others;
    changePrefs({ ...prefs(), others });
    env.flash(others ? "showing calls with other namespaces" : `showing ${routeNs()} only`);
  }

  function toggleGroup() {
    const by = prefs().by === "ns" ? "role" : "ns";
    changePrefs({ ...prefs(), by });
    env.flash(by === "ns" ? "graph by namespace" : "graph by role");
  }

  async function takeImage(copy: boolean) {
    if (!makeImage) return;
    const now = new Date();
    const cluster = currentCluster();
    const off = hiddenNs().length;
    const asOf = displayMap()?.asOf || now;
    const title = `Traffic map: ${titleScope()} (cluster ${cluster})`;
    const note = [
      `last ${windowVal()} to ${formatYMDHM(asOf)} ${timezoneBadgeLabel(now)}`,
      onlyFailing() && "failing calls only",
      alone() && goneNodes().length > 0 && "calls with other namespaces not shown",
      off > 0 && `${off} namespace${off === 1 ? "" : "s"} hidden`,
      TRAFFIC_DISCLAIMER,
    ];
    try {
      const png = makeImage(title, note.filter(Boolean).join(" · "));
      if (copy) await copyImage(png);
      else downloadBlob(`k9w-traffic-${cluster}-${(titleScope() ?? "all").replace(/[^\w.-]+/g, "-")}-${formatFileStamp(now)}.png`, await png);
      env.flash(copy ? "image copied" : "image saved");
    } catch (e) {
      env.flash(`cannot ${copy ? "copy" : "save"} the image: ${e instanceof Error ? e.message : String(e)}`, "err");
    }
  }

  function act(b: Binding, e: KeyboardEvent) {
    if (detailEdge() || nsMenu()) return;
    if (mode() === "table" && tableKeys(env, m, b)) return;
    if (mode() === "graph" && b.action === "escape") return picked() ? closeSide() : env.back();
    switch (b.action) {
      case "tmView":
        return toggleView();
      case "tmWindow":
        return cycleWindow();
      case "tmFailing":
        return toggleFailing();
      case "tmHops":
        return toggleHops();
      case "tmNs":
        return openNsMenu();
      case "tmOthers":
        return toggleOthers();
      case "tmGroup":
        return mode() === "graph" ? toggleGroup() : undefined;
      case "tmImage":
      case "tmCopy":
        return void takeImage(b.action === "tmCopy");
      case "tmReset":
        return mode() === "graph" ? setMoved(NOT_MOVED) : undefined;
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
        if (mode() === "graph") return pick(selectedGraphNode(), true);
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

  // The view in the details has the keys while it was the last one used, like the assistant.
  createEffect(() => {
    if (!pane()) setPaneMax(false);
  });
  createEffect(() => {
    const inner = pane() && paneKeys() ? paneView() : null;
    if (inner) return env.setView(inner);
    const hidden: Action[] = [];
    hidden.push(isFocus() ? "tmNs" : "tmHops");
    if (isFocus() || !routeNs()) hidden.push("tmOthers");
    if (mode() !== "graph") hidden.push("tmGroup", "tmImage", "tmCopy", "tmReset");
    if (!graphAllowed()) hidden.push("tmView");
    const ctxs: KeyCtx[] = isFocus()
      ? ["global", "nav", "table", "trafficview"]
      : ["global", "nav", "table", "nsKeys", "trafficview"];
    env.setView({
      ctxs,
      labels: {
        select: "Detail",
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

  const otherCount = () => {
    const n = goneNodes().filter(isDescribableNode).length;
    return n ? `, ${n} workload${n === 1 ? "" : "s"} not shown now` : "";
  };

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
      key: "o",
      label: alone() ? "other namespaces" : "other namespaces: on",
      title: alone() ? `Also show the calls between ${routeNs()} and other namespaces${otherCount()} (o)` : `Show ${routeNs()} only (o)`,
      active: !alone(),
      hidden: isFocus() || !routeNs(),
      onClick: toggleOthers,
    },
    {
      key: "n",
      label: hiddenNs().length ? `namespaces: ${hiddenNs().length} hidden` : "namespaces",
      title: "Show or hide namespaces (n)",
      active: hiddenNs().length > 0,
      // The graph has it in its corner, with what else only concerns the graph.
      hidden: isFocus() || alone() || graphShown(),
      onClick: openNsMenu,
    },
    {
      key: "r",
      label: "refresh",
      title: "Read again (r)",
      onClick: () => void load(false),
    },
  ];

  const graphTools = (): GraphTool[] => [
    {
      icon: "eye",
      title: hiddenNs().length ? `Show or hide namespaces, ${hiddenNs().length} hidden (n)` : "Show or hide namespaces (n)",
      badge: hiddenNs().length,
      hidden: isFocus() || alone(),
      onClick: openNsMenu,
    },
    { icon: "group", title: prefs().by === "ns" ? "Group by role (b)" : "Group by namespace (b)", onClick: toggleGroup },
    { icon: "undo", title: "Put moved panels and cards back (u)", hidden: prefs().by !== "ns" || !isMoved(moved()), onClick: () => setMoved(NOT_MOVED) },
    { icon: "save", title: "Save the whole graph as an image (i)", onClick: () => void takeImage(false) },
    // Browsers offer the clipboard on https and localhost only.
    { icon: "copy", title: "Copy the whole graph as an image (c)", hidden: !window.isSecureContext, onClick: () => void takeImage(true) },
  ];

  const hasUntraced = () => visibleNodes().some(isUntraced) || (displayMap()?.quiet ?? []).some(isUntraced);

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
        </div>
        <div class="tm-legend">
          <Show when={hasUntraced()}>
            <span title="It sends no traces itself: k9w knows it from its callers or from network metrics">
              <span class={mode() === "graph" ? "tm-key-card" : "tm-untraced"}>name</span> not traced
            </span>
          </Show>
          <Show when={mode() === "graph" && visibleEdges().some((e) => !e.directed)}>
            <span title="Network metrics saw bytes between the two, not which one called: the line has no arrowhead and stays still">
              <span class="tm-key-line" aria-hidden="true" /> direction unknown
            </span>
          </Show>
          <p class="tm-disclaimer" data-traffic-disclaimer="">
            {TRAFFIC_DISCLAIMER}
          </p>
        </div>
      </div>
      <Show when={hiddenNs().length > 0}>
        <div class="tm-hidden" role="group" aria-label="Hidden namespaces">
          <span>Hidden, click to show again:</span>
          <For each={hiddenNs().slice(0, MAX_HIDDEN_CHIPS)}>
            {(ns) => (
              <button type="button" class="tm-quiet-chip" tabindex="-1" title={`Show ${ns} again`} aria-label={`Show namespace ${ns}`} onClick={() => unhide(ns)}>
                {ns} <span aria-hidden="true">+</span>
              </button>
            )}
          </For>
          <Show when={hiddenNs().length > MAX_HIDDEN_CHIPS}>
            <button type="button" class="tm-quiet-chip" tabindex="-1" onClick={openNsMenu}>
              {hiddenNs().length - MAX_HIDDEN_CHIPS} more…
            </button>
          </Show>
          <Show when={hiddenNs().length > 1}>
            <button type="button" class="tm-quiet-chip" tabindex="-1" onClick={() => unhide()}>
              Show all
            </button>
          </Show>
        </div>
      </Show>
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

  const quietList = () => (displayMap()?.quiet ?? []).filter((n) => !hiddenNs().includes(n.namespace ?? "") && !(alone() && isOther(n)));

  /** The namespace of a workload is dimmed, so the name reads first. */
  const edgeCellView = (col: string, uid: string) => {
    const e = col === "FROM" || col === "TO" ? tableSpec().edgeById.get(uid) : undefined;
    if (!e) return undefined;
    const id = col === "FROM" ? e.from : e.to;
    const [pre, name] = splitLabel(tableSpec().nodeById.get(id), id, { showNs: showNs(), routeNs: routeNs() });
    return pre ? (
      <>
        <span class="tm-ns">{pre}</span>
        {name}
      </>
    ) : undefined;
  };

  // Folded under the table, where it would take the room of the rows; open when there are none.
  const [quietOpen, setQuietOpen] = createSignal(false);
  const quietEl = (open: boolean) => (
    <Show when={quietList().length > 0}>
      <details class="tm-quiet" aria-label="Quiet workloads" open={open || quietOpen()} onToggle={(e) => !open && setQuietOpen(e.currentTarget.open)}>
        <summary class="tm-quiet-head">Quiet workloads ({quietList().length} without an arrow in this window)</summary>
        <div class="tm-quiet-list">
          <For each={quietList()}>
            {(n) => {
              const [pre, name] = splitLabel(n, n.id, { showNs: showNs(), routeNs: routeNs() });
              return (
                <button type="button" class="tm-quiet-chip" classList={{ "tm-quiet-untraced": isUntraced(n) }} onClick={() => openFocus(n)}>
                  <span class="tm-ns">{pre}</span>
                  {name}
                </button>
              );
            }}
          </For>
        </div>
      </details>
    </Show>
  );

  return (
    <>
      <Show
        when={graphShown()}
        fallback={
          <Show
            when={!emptyInfo()}
            fallback={
              <Frame title={{ name: "Traffic", scope: titleScope(), namespaced: !isFocus(), count: "0", extra: windowVal() }}>
                {headerBar()}
                {emptyStateEl()}
                {quietEl(true)}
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
              rowState={(uid) => edgeRowState(tableSpec().edgeById.get(uid))}
              cellClass={(col, text, uid) => edgeCellClass(col, text, tableSpec().edgeById.get(uid), tableSpec().nodeById)}
              cellView={edgeCellView}
              empty={
                alone() && goneNodes().length && !onlyFailing()
                  ? { text: `No calls inside ${routeNs()} in this window.`, hint: "Press o to show its calls with other namespaces." }
                  : hiddenNs().length && displayMap()?.edges?.length
                  ? { text: "Nothing to show with the namespaces you hid.", hint: "Press n to show them." }
                  : onlyFailing()
                  ? { text: "No failing edges in this window.", hint: "Press e to show all edges." }
                  : { text: "No traffic edges to show.", hint: TRAFFIC_DISCLAIMER }
              }
              bar={headerBar()}
              foot={quietEl(false)}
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
              <div class="tm-graph-row">
              <div
                class="tm-graph-cols"
                onFocusIn={(e) => setPaneKeys(!!e.target.closest(".tm-side"))}
                onPointerDown={(e) => setPaneKeys(!!e.target.closest(".tm-side"))}
              >
              <TrafficGraph
                scopeKey={`${scopeKey()}|${prefs().by}|${alone() ? "alone" : hiddenNs().join()}`}
                groupBy={prefs().by}
                moved={moved()}
                onMoved={setMoved}
                onHideNs={(ns) => {
                  setHiddenNs([...hiddenNs(), ns]);
                  env.flash(`${ns} hidden; its button above the map shows it again`);
                }}
                onImage={(f) => (makeImage = f)}
                nodes={visibleNodes()}
                edges={visibleEdges()}
                focusId={displayMap()?.focus}
                showNs={showNs()}
                routeNs={routeNs()}
                selectedNodeId={selectedGraphNode()}
                onSelectNode={setSelectedGraphNode}
                picked={picked()}
                onPick={pick}
                sideOpen={!!sideNode()}
                paned={!!sideNode() && !!pane()}
                tools={graphTools()}
                onFocusNode={openFocus}
                onOpenEdge={setDetailEdge}
              />
              <Show when={sideNode()}>
                <Splitter storeKey="k9w.trafficSideWidth" edge="end" cssVar="--tm-side-w" minSized={38} minOther={30} label="Width of the details" />
              </Show>
              <Show when={sideNode()}>
                {(n) => (
                  <TrafficNodePanel
                    node={n()}
                    edges={displayMap()?.edges ?? []}
                    nodeById={allNodes()}
                    window={windowVal()}
                    partial={
                      isFocus()
                        ? n().id === displayMap()?.focus
                          ? undefined
                          : "Only the arrows of this map are listed; Focus shows all of its own."
                        : routeNs() && n().namespace !== routeNs()
                          ? `Only its traffic with ${routeNs()} is on this map.`
                          : undefined
                    }
                    onOpenEdge={setDetailEdge}
                    onFocus={n().id === displayMap()?.focus ? undefined : openFocus}
                    tab={pane()?.tab ?? null}
                    max={paneMax()}
                    onTab={openTab}
                    onPage={() => paneRoute && leaveTo(paneRoute)}
                    view={
                      <Show when={pane()} keyed>
                        {(p) => (
                          <TrafficObjectPane
                            route={p.route}
                            onView={setPaneView}
                            onRoute={(r) => (paneRoute = r)}
                            onBack={() => openTab(n(), null)}
                            onLeave={leaveTo}
                            onFullScreen={(on) => {
                              setPaneMax(on);
                              env.setFullScreen(on);
                            }}
                          />
                        )}
                      </Show>
                    }
                    onClose={closeSide}
                  />
                )}
              </Show>
              </div>
              </div>
            </Suspense>
          </ErrorBoundary>
          {quietEl(false)}
        </Frame>
      </Show>

      <Show when={nsMenu()}>
        <TrafficNsMenu
          rows={nsRows()}
          hidden={hiddenNs()}
          onChange={setHiddenNs}
          onClose={() => {
            setNsMenu(false);
            focusGrid();
          }}
        />
      </Show>

      <Show when={detailEdge()} keyed>
        {(edge) => (
          <TrafficEdgeModal
            edge={edge}
            fromNode={tableSpec().nodeById.get(edge.from)}
            toNode={tableSpec().nodeById.get(edge.to)}
            window={windowVal()}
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
