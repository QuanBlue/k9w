// Lazy-loaded SVG graph view for :traffic: cards in zones (see trafficLayout.ts), arrows between
// them, themed via CSS variables. Pan and zoom go through the viewBox (CSP-safe: no inline style),
// and nodes keep their place across refreshes.

import { createEffect, createMemo, createSignal, For, on, onCleanup, onMount, Show, untrack, type JSX } from "solid-js";
import {
  failSeverity,
  formatFailed,
  isDescribableNode,
  nodeBaseLabel,
  hasNumber,
  isUntraced,
  nodeKindShort,
  splitLabel,
  type TrafficEdge,
  type TrafficNode,
} from "../traffic";
import { edgePathD, layoutTrafficGraph, nodeBeside, type LayoutEdge, type LayoutNode, type TrafficLayout } from "../trafficLayout";

export interface TrafficGraphProps {
  /** Changes when the user switches namespace or focus target: resets saved layout positions. */
  scopeKey: string;
  nodes: readonly TrafficNode[];
  edges: readonly TrafficEdge[];
  focusId?: string;
  showNs?: boolean;
  routeNs?: string;
  selectedNodeId: string | null;
  onSelectNode: (id: string | null) => void;
  onFocusNode: (node: TrafficNode) => void;
  onOpenEdge: (edge: TrafficEdge) => void;
}

const MIN_ZOOM = 0.25;
const MAX_ZOOM = 3;
/** Pixels per graph unit under which node names are not readable. */
const MIN_SCALE = 0.7;
/** Above this many arrows only the failing ones and those of the current card show their figures. */
const MAX_LABELS = 14;

function truncateLabel(text: string, max: number): string {
  return text.length > max ? `${text.slice(0, max - 1)}…` : text;
}

/** Pods ready: what the dot of a card says. */
function health(n: TrafficNode): "ok" | "warn" | "err" | "none" {
  if (!hasNumber(n.ready) || !hasNumber(n.desired) || n.desired === 0) return "none";
  return n.ready >= n.desired ? "ok" : n.ready > 0 ? "warn" : "err";
}

function podsText(n: TrafficNode): string {
  if (!hasNumber(n.ready) || !hasNumber(n.desired)) return "";
  return n.desired === 0 ? "scaled to 0" : `${n.ready}/${n.desired} ready`;
}

export default function TrafficGraph(props: TrafficGraphProps): JSX.Element {
  let prevLayout: TrafficLayout | undefined;
  let prevScope = "";

  const graphLayout = createMemo<TrafficLayout>(() => {
    if (props.scopeKey !== prevScope) {
      prevScope = props.scopeKey;
      prevLayout = undefined;
    }
    const next = layoutTrafficGraph(props.nodes, props.edges, { previous: prevLayout });
    prevLayout = next;
    return next;
  });

  const nodeById = createMemo(() => new Map(props.nodes.map((n) => [n.id, n])));

  // The card under the pointer, else the selected one: its arrows stand out.
  const [pointed, setHovered] = createSignal<string | null>(null);
  // A card that is gone never tells that the pointer left it.
  const hovered = createMemo(() => (pointed() && nodeById().has(pointed()!) ? pointed() : null));
  const current = () => hovered() ?? props.selectedNodeId;
  const touches = (e: TrafficEdge) => e.from === current() || e.to === current();
  const linked = createMemo(() => {
    const at = hovered();
    if (!at) return undefined;
    const ids = new Set([at]);
    for (const e of props.edges) if (e.from === at || e.to === at) ids.add(e.from).add(e.to);
    return ids;
  });

  /** The worst share of failed calls into each node. */
  const failing = createMemo(() => {
    const worst = new Map<string, number>();
    for (const e of props.edges) if ((e.failedRatio ?? 0) > (worst.get(e.to) ?? 0)) worst.set(e.to, e.failedRatio!);
    return worst;
  });

  // Ensure a valid selected node when nodes change.
  createEffect(() => {
    const list = graphLayout().nodes;
    if (list.length === 0) {
      props.onSelectNode(null);
      return;
    }
    const cur = props.selectedNodeId;
    if (cur && list.some((n) => n.id === cur)) return;
    const initial = (props.focusId && list.find((n) => n.id === props.focusId)?.id) ?? list[0]!.id;
    props.onSelectNode(initial);
  });

  // The view: pixels per graph unit and the graph point in the middle; undefined fits the whole map.
  const [view, setView] = createSignal<{ scale: number; x: number; y: number }>();
  const [stage, setStage] = createSignal({ w: 0, h: 0 });
  const [dragging, setDragging] = createSignal(false);
  let dragStart = { px: 0, py: 0, x: 0, y: 0 };
  let svgEl: SVGSVGElement | undefined;

  function measure() {
    const box = svgEl?.getBoundingClientRect?.();
    if (box && (box.width !== stage().w || box.height !== stage().h)) setStage({ w: box.width, h: box.height });
  }
  onMount(() => {
    if (typeof ResizeObserver === "undefined" || !svgEl) return;
    const ro = new ResizeObserver(measure);
    ro.observe(svgEl);
    onCleanup(() => ro.disconnect());
  });

  const fitScale = () => {
    const l = graphLayout();
    return stage().w && stage().h && l.width ? Math.min(stage().w / l.width, stage().h / l.height) : 1;
  };
  const shown = () => view() ?? { scale: fitScale(), x: graphLayout().width / 2, y: graphLayout().height / 2 };
  const clampScale = (s: number) => Math.max(Math.min(MIN_ZOOM, fitScale()), Math.min(MAX_ZOOM, s));
  const fitView = () => setView(undefined);

  function initialView() {
    measure();
    fitView();
    const l = graphLayout();
    if (!stage().w || !l.nodes.length || fitScale() >= MIN_SCALE) return;
    // The names would be too small to read: start closer, at the focused or the busiest node.
    const degree = new Map<string, number>();
    for (const e of props.edges) for (const id of [e.from, e.to]) degree.set(id, (degree.get(id) ?? 0) + 1);
    const at =
      l.nodes.find((n) => n.id === props.focusId) ??
      l.nodes.reduce((a, b) => ((degree.get(b.id) ?? 0) > (degree.get(a.id) ?? 0) ? b : a));
    // Along an axis that fits, or near the border of the map, there is nothing to centre on.
    const mid = (size: number, room: number, c: number) => (size <= room ? size / 2 : Math.min(size - room / 2, Math.max(room / 2, c)));
    setView({ scale: MIN_SCALE, x: mid(l.width, stage().w / MIN_SCALE, at.x), y: mid(l.height, stage().h / MIN_SCALE, at.y) });
  }

  // A new scope starts at its own view, a periodic refresh does not.
  createEffect(
    on(
      () => props.scopeKey,
      () => queueMicrotask(initialView),
    ),
  );

  // A zone that appears moves the ones beside it: the view goes along, so the cards stay under the eye.
  createEffect(
    on(graphLayout, (next, before: TrafficLayout | undefined) => {
      const v = untrack(view);
      if (before && v) {
        const old = new Map(before.nodes.map((n) => [n.id, n]));
        const pick = (id: string | null) => next.nodes.find((n) => n.id === id && old.has(n.id));
        const anchor =
          pick(untrack(() => props.selectedNodeId)) ?? next.nodes.find((n) => old.has(n.id));
        if (anchor) setView({ ...v, x: v.x + anchor.x - old.get(anchor.id)!.x, y: v.y + anchor.y - old.get(anchor.id)!.y });
      }
      return next;
    }),
  );

  /** Zooms around a graph point (the middle by default), which stays where it is on screen. */
  function stepZoom(factor: number, at?: { x: number; y: number }) {
    const v = shown();
    const scale = clampScale(v.scale * factor);
    const p = at ?? v;
    const k = v.scale / scale;
    setView({ scale, x: p.x + (v.x - p.x) * k, y: p.y + (v.y - p.y) * k });
  }

  const viewBox = createMemo(() => {
    const v = shown();
    const w = stage().w ? stage().w / v.scale : graphLayout().width;
    const h = stage().h ? stage().h / v.scale : graphLayout().height;
    return `${(v.x - w / 2).toFixed(1)} ${(v.y - h / 2).toFixed(1)} ${w.toFixed(1)} ${h.toFixed(1)}`;
  });

  function onPointerDown(e: PointerEvent) {
    const target = e.target as Element | null;
    if (target?.closest?.(".tm-node, .tm-edge, .tm-edge-pill, .tm-graph-controls")) return;
    setDragging(true);
    dragStart = { px: e.clientX, py: e.clientY, x: shown().x, y: shown().y };
    svgEl?.setPointerCapture?.(e.pointerId);
  }

  function onPointerMove(e: PointerEvent) {
    if (!dragging()) return;
    const { scale } = shown();
    setView({ scale, x: dragStart.x - (e.clientX - dragStart.px) / scale, y: dragStart.y - (e.clientY - dragStart.py) / scale });
  }

  function onPointerUp(e: PointerEvent) {
    if (!dragging()) return;
    setDragging(false);
    svgEl?.releasePointerCapture?.(e.pointerId);
  }

  function onWheel(e: WheelEvent) {
    e.preventDefault();
    const box = svgEl!.getBoundingClientRect();
    const v = shown();
    const at = { x: v.x + (e.clientX - box.left - box.width / 2) / v.scale, y: v.y + (e.clientY - box.top - box.height / 2) / v.scale };
    stepZoom(e.deltaY < 0 ? 1.15 : 1 / 1.15, at);
  }

  /** Selects from the keyboard, and moves the view when the card is outside it. */
  function selectAndShow(id: string) {
    props.onSelectNode(id);
    const n = graphLayout().nodes.find((x) => x.id === id);
    if (!n || !stage().w) return;
    const v = shown();
    const into = (c: number, half: number, at: number, size: number) => (at - size < c - half ? at - size + half : at + size > c + half ? at + size - half : c);
    const x = into(v.x, stage().w / v.scale / 2, n.x, n.width / 2 + 16);
    const y = into(v.y, stage().h / v.scale / 2, n.y, n.height / 2 + 16);
    if (x !== v.x || y !== v.y) setView({ scale: v.scale, x, y });
  }

  function stepSelection(delta: number) {
    const list = graphLayout().nodes;
    if (!list.length) return;
    const idx = Math.max(0, list.findIndex((n) => n.id === props.selectedNodeId));
    const next = list[(idx + delta + list.length) % list.length]!;
    selectAndShow(next.id);
  }

  function onGraphKeyDown(e: KeyboardEvent) {
    if (e.ctrlKey || e.metaKey || e.altKey) return;
    if (e.key === "ArrowRight" || e.key === "ArrowLeft") {
      e.preventDefault();
      e.stopPropagation();
      const to = nodeBeside(graphLayout(), props.selectedNodeId, e.key === "ArrowRight" ? 1 : -1);
      if (to) selectAndShow(to);
    } else if (e.key === "ArrowDown" || e.key === "j") {
      e.preventDefault();
      e.stopPropagation();
      stepSelection(1);
    } else if (e.key === "ArrowUp" || e.key === "k") {
      e.preventDefault();
      e.stopPropagation();
      stepSelection(-1);
    } else if (e.key === "+" || e.key === "=") {
      e.preventDefault();
      e.stopPropagation();
      stepZoom(1.2);
    } else if (e.key === "-") {
      e.preventDefault();
      e.stopPropagation();
      stepZoom(1 / 1.2);
    } else if (e.key === "z") {
      e.preventDefault();
      e.stopPropagation();
      fitView();
    } else if (e.key === "Enter") {
      const sel = props.selectedNodeId ? nodeById().get(props.selectedNodeId) : undefined;
      if (sel) {
        e.preventDefault();
        e.stopPropagation();
        props.onFocusNode(sel);
      }
    }
  }

  // Keyed by id: a refresh changes a card or an arrow in place, so it keeps the keyboard focus.
  const sameIds = { equals: (a: string[], b: string[]) => a.length === b.length && a.every((x, i) => x === b[i]) };
  const nodeIds = createMemo(() => graphLayout().nodes.map((n) => n.id), undefined, sameIds);
  const edgeIds = createMemo(() => graphLayout().edges.map((e) => e.id), undefined, sameIds);
  const placedNodes = createMemo(() => new Map(graphLayout().nodes.map((n) => [n.id, n])));
  const placedEdges = createMemo(() => new Map(graphLayout().edges.map((e) => [e.id, e])));
  /** The item with this id; the last one known while its row is being removed. */
  function itemOf<T>(all: () => Map<string, T>, id: string): () => T {
    let last = all().get(id)!;
    return () => (last = all().get(id) ?? last);
  }

  const labelOpts = () => ({ showNs: props.showNs, routeNs: props.routeNs });

  return (
    <div class="tm-graph-wrap">
      <div
        id="main-grid"
        class="tm-graph-stage"
        tabindex="0"
        role="region"
        aria-label="Traffic map graph"
        onKeyDown={onGraphKeyDown}
      >
        <div class="tm-graph-controls" role="toolbar" aria-label="Graph zoom controls">
          <button type="button" class="btn btn-dim" tabindex="-1" title="Zoom in (+)" onClick={() => stepZoom(1.25)}>
            +
          </button>
          <button type="button" class="btn btn-dim" tabindex="-1" title="Zoom out (-)" onClick={() => stepZoom(1 / 1.25)}>
            -
          </button>
          <button type="button" class="btn btn-dim" tabindex="-1" title="Reset view (z)" onClick={fitView}>
            Fit
          </button>
        </div>

        <svg
          ref={svgEl}
          class="tm-svg"
          viewBox={viewBox()}
          preserveAspectRatio="xMidYMid meet"
          onPointerDown={onPointerDown}
          onPointerMove={onPointerMove}
          onPointerUp={onPointerUp}
          onPointerCancel={onPointerUp}
          onWheel={onWheel}
        >
          <defs>
            <For each={["ok", "warn", "err", "dim"]}>
              {(k) => (
                <marker id={`tm-arrow-${k}`} viewBox="0 0 10 8" refX="9" refY="4" markerWidth="9" markerHeight="7" markerUnits="userSpaceOnUse" orient="auto">
                  <path d="M0,0 L10,4 L0,8 z" class={`tm-arrow-${k}`} />
                </marker>
              )}
            </For>
          </defs>

          <g class="tm-zones">
            <For each={graphLayout().zones}>
              {(z) => (
                <g class="tm-zone" classList={{ "tm-zone-platform": z.id === "platform" }} data-zone={z.id}>
                  <rect class="tm-zone-box" x={z.x} y={z.y} width={z.width} height={z.height} />
                  <text class="tm-zone-title" x={z.x + 14} y={z.y + 20}>
                    {z.title.toUpperCase()}
                    <tspan class="tm-zone-count" dx="8">
                      {z.count}
                    </tspan>
                  </text>
                  <text class="tm-zone-hint" x={z.x + 14} y={z.y + 35}>
                    {z.hint}
                  </text>
                </g>
              )}
            </For>
          </g>

          <g class="tm-edges">
            <For each={edgeIds()}>
              {(id) => {
                const le: () => LayoutEdge = itemOf(placedEdges, id);
                const sev = () => failSeverity(le().edge.failedRatio);
                const d = () => edgePathD(le().points);
                const { directed, source } = le().edge;
                const dashed = !directed || source === "obi";
                return (
                  <g
                    class="tm-edge"
                    classList={{
                      "tm-edge-warn": sev() === "warn",
                      "tm-edge-err": sev() === "err",
                      "tm-edge-dim": sev() === "ok" && dashed,
                      "tm-edge-dashed": dashed,
                      "tm-edge-hot": touches(le().edge),
                      "tm-edge-away": !!hovered() && !touches(le().edge),
                    }}
                    onClick={(e) => {
                      e.stopPropagation();
                      props.onOpenEdge(le().edge);
                    }}
                  >
                    <path class="tm-edge-hit" d={d()} />
                    <path class="tm-edge-line" d={d()} marker-end={directed ? `url(#tm-arrow-${sev() === "ok" && dashed ? "dim" : sev()})` : undefined} />
                    {/* Dots that run from the caller to the callee. */}
                    <Show when={directed && touches(le().edge)}>
                      <path class="tm-edge-flow" d={d()} />
                    </Show>
                  </g>
                );
              }}
            </For>
          </g>

          <g class="tm-nodes">
            <For each={nodeIds()}>
              {(id) => {
                const ln: () => LayoutNode = itemOf(placedNodes, id);
                const n = () => ln().node;
                const untraced = () => isUntraced(n());
                // An outside peer goes by its own name; the line below says what it is.
                const cardTitle = () => (!isDescribableNode(n()) && n().name) || splitLabel(n(), id, labelOpts())[1];
                // The pods come first: a long namespace is what may be cut.
                const sub = () => [podsText(n()) || nodeKindShort(n().kind), splitLabel(n(), id, labelOpts())[0].slice(0, -1)].filter(Boolean).join(" · ");
                const fail = () => failing().get(id) ?? 0;
                const left = () => ln().x - ln().width / 2;
                const top = () => ln().y - ln().height / 2;
                const says = () =>
                  [nodeBaseLabel(n(), id, labelOpts()), nodeKindShort(n().kind), podsText(n()), untraced() && "not traced", fail() > 0 && `${formatFailed(fail(), false)} of calls fail`]
                    .filter(Boolean)
                    .join(", ");
                return (
                  <g
                    class="tm-node"
                    classList={{
                      "tm-node-untraced": untraced(),
                      "tm-node-synthetic": !isDescribableNode(n()),
                      "tm-node-focus": props.focusId === id,
                      "tm-node-selected": props.selectedNodeId === id,
                      "tm-node-away": !!linked() && !linked()!.has(id),
                    }}
                    role="button"
                    tabindex="0"
                    aria-label={says()}
                    aria-pressed={props.selectedNodeId === id}
                    onFocus={() => props.onSelectNode(id)}
                    onPointerEnter={(e) => e.pointerType === "mouse" && setHovered(id)}
                    onPointerLeave={() => setHovered(null)}
                    onClick={(e) => {
                      e.stopPropagation();
                      props.onSelectNode(id);
                    }}
                    onDblClick={(e) => {
                      e.stopPropagation();
                      props.onFocusNode(n());
                    }}
                  >
                    <title>{says()}</title>
                    <rect class="tm-node-box" x={left()} y={top()} width={ln().width} height={ln().height} />
                    <circle class={`tm-node-dot tm-dot-${health(n())}`} cx={left() + 16} cy={ln().y - 8} r="4" />
                    <text class="tm-node-title" x={left() + 28} y={ln().y - 7}>
                      {truncateLabel(cardTitle(), 19)}
                    </text>
                    <text class="tm-node-sub" x={left() + 28} y={ln().y + 11}>
                      {truncateLabel(sub(), 22)}
                    </text>
                    <Show when={failSeverity(fail()) !== "ok"}>
                      <path class={`tm-node-alert tm-arrow-${failSeverity(fail())}`} d={`M ${left() + ln().width - 6} ${top() - 7} l 7 7 l -7 7 l -7 -7 z`} />
                    </Show>
                  </g>
                );
              }}
            </For>
          </g>

          <g class="tm-edge-labels">
            <For each={edgeIds()}>
              {(id) => {
                const le: () => LayoutEdge = itemOf(placedEdges, id);
                const sev = () => failSeverity(le().edge.failedRatio);
                const labelled = () => !!le().label && (touches(le().edge) || (!hovered() && (sev() !== "ok" || edgeIds().length <= MAX_LABELS)));
                return (
                  <Show when={labelled()}>
                    <g
                      class="tm-edge-pill"
                      classList={{ "tm-edge-warn": sev() === "warn", "tm-edge-err": sev() === "err" }}
                      onClick={(e) => {
                        e.stopPropagation();
                        props.onOpenEdge(le().edge);
                      }}
                    >
                      <rect class="tm-edge-label-bg" x={le().labelX - le().labelWidth / 2} y={le().labelY - 9} width={le().labelWidth} height="18" />
                      <text class="tm-edge-label" x={le().labelX} y={le().labelY}>
                        {le().label}
                      </text>
                    </g>
                  </Show>
                );
              }}
            </For>
          </g>
        </svg>
      </div>
    </div>
  );
}
