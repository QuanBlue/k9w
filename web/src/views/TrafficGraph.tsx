// Lazy-loaded SVG graph view for :traffic.
// Uses @dagrejs/dagre (via trafficLayout.ts) left-to-right (callers left), themed via CSS variables,
// keyboard-selectable nodes, pan/zoom via SVG viewBox (CSP-safe: zero inline style attributes),
// stable node positions across refreshes, and quiet workloads listed underneath.

import { createEffect, createMemo, createSignal, For, on, Show, type JSX } from "solid-js";
import {
  failSeverity,
  isDescribableNode,
  nodeBaseLabel,
  nodeKindShort,
  type TrafficEdge,
  type TrafficNode,
} from "../traffic";
import { edgePathD, layoutTrafficGraph, type LayoutEdge, type LayoutNode, type TrafficLayout } from "../trafficLayout";

export interface TrafficGraphProps {
  /** Changes when the user switches namespace or focus target: resets saved layout positions. */
  scopeKey: string;
  nodes: readonly TrafficNode[];
  edges: readonly TrafficEdge[];
  quiet: readonly TrafficNode[];
  focusId?: string;
  showNs?: boolean;
  routeNs?: string;
  selectedNodeId: string | null;
  onSelectNode: (id: string | null) => void;
  onFocusNode: (node: TrafficNode) => void;
  onDescribeNode: (node: TrafficNode) => void;
  onOpenEdge: (edge: TrafficEdge) => void;
}

const MIN_ZOOM = 0.25;
const MAX_ZOOM = 3;
/** Pixels per graph unit under which node names are not readable. */
const MIN_SCALE = 0.7;

function truncateLabel(text: string, max = 24): string {
  return text.length > max ? `${text.slice(0, max - 1)}…` : text;
}

function edgeMarker(e: TrafficEdge, toNode: TrafficNode | undefined): string | undefined {
  if (!e.directed) return undefined;
  const sev = failSeverity(e.failedRatio);
  if (sev === "err") return "url(#tm-arrow-err)";
  if (sev === "warn") return "url(#tm-arrow-warn)";
  if (toNode && isDescribableNode(toNode) && !toNode.traced) return "url(#tm-arrow-dim)";
  return "url(#tm-arrow-ok)";
}

export default function TrafficGraph(props: TrafficGraphProps): JSX.Element {
  let prevLayout: TrafficLayout | undefined;
  let prevScope = "";

  const graphLayout = createMemo<TrafficLayout>(() => {
    if (props.scopeKey !== prevScope) {
      prevScope = props.scopeKey;
      prevLayout = undefined;
    }
    const next = layoutTrafficGraph(props.nodes, props.edges, {
      previous: prevLayout,
      showNs: props.showNs,
      routeNs: props.routeNs,
    });
    prevLayout = next;
    return next;
  });

  const nodeById = createMemo(() => new Map(props.nodes.map((n) => [n.id, n])));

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

  // Pan & zoom state expressed directly in SVG viewBox coordinates (no inline CSS style).
  const [zoom, setZoom] = createSignal(1);
  const [pan, setPan] = createSignal({ x: 0, y: 0 });
  const [dragging, setDragging] = createSignal(false);
  let dragStart = { px: 0, py: 0, ox: 0, oy: 0 };
  let svgEl: SVGSVGElement | undefined;

  function fitView() {
    setZoom(1);
    setPan({ x: 0, y: 0 });
  }

  function initialZoomForStage() {
    const box = svgEl?.getBoundingClientRect?.();
    const l = graphLayout();
    fitView();
    if (!box || box.width <= 0 || box.height <= 0 || !l.nodes.length) return;
    // Pixels per graph unit of the whole graph. Below MIN_SCALE the names are too small to read:
    // start closer, at the focused or the busiest node. Fit shows the whole graph.
    const scale = Math.min(box.width / l.width, box.height / l.height);
    if (scale >= MIN_SCALE) return;
    const degree = new Map<string, number>();
    for (const e of props.edges) for (const id of [e.from, e.to]) degree.set(id, (degree.get(id) ?? 0) + 1);
    const at =
      l.nodes.find((n) => n.id === props.focusId) ??
      l.nodes.reduce((a, b) => ((degree.get(b.id) ?? 0) > (degree.get(a.id) ?? 0) ? b : a));
    setZoom(Math.min(MAX_ZOOM, Number((MIN_SCALE / scale).toFixed(3))));
    setPan({ x: l.width / 2 - at.x, y: l.height / 2 - at.y });
  }

  // Reset pan/zoom only when changing scope (not on periodic refresh).
  createEffect(
    on(
      () => props.scopeKey,
      () => queueMicrotask(initialZoomForStage),
    ),
  );

  function stepZoom(factor: number) {
    setZoom((z) => Math.max(MIN_ZOOM, Math.min(MAX_ZOOM, Number((z * factor).toFixed(3)))));
  }

  const viewBox = createMemo(() => {
    const l = graphLayout();
    const z = zoom();
    const vw = l.width / z;
    const vh = l.height / z;
    const vx = (l.width - vw) / 2 - pan().x;
    const vy = (l.height - vh) / 2 - pan().y;
    return `${vx.toFixed(1)} ${vy.toFixed(1)} ${vw.toFixed(1)} ${vh.toFixed(1)}`;
  });

  function onPointerDown(e: PointerEvent) {
    const target = e.target as Element | null;
    if (target?.closest?.(".tm-node, .tm-edge, .tm-edge-pill, .tm-graph-controls")) return;
    setDragging(true);
    dragStart = { px: e.clientX, py: e.clientY, ox: pan().x, oy: pan().y };
    svgEl?.setPointerCapture?.(e.pointerId);
  }

  function onPointerMove(e: PointerEvent) {
    if (!dragging() || !svgEl) return;
    const rect = svgEl.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return;
    const l = graphLayout();
    const scaleX = l.width / zoom() / rect.width;
    const scaleY = l.height / zoom() / rect.height;
    setPan({
      x: dragStart.ox + (e.clientX - dragStart.px) * scaleX,
      y: dragStart.oy + (e.clientY - dragStart.py) * scaleY,
    });
  }

  function onPointerUp(e: PointerEvent) {
    if (!dragging()) return;
    setDragging(false);
    svgEl?.releasePointerCapture?.(e.pointerId);
  }

  function onWheel(e: WheelEvent) {
    e.preventDefault();
    stepZoom(e.deltaY < 0 ? 1.15 : 1 / 1.15);
  }

  function stepSelection(delta: number) {
    const list = graphLayout().nodes;
    if (!list.length) return;
    const idx = Math.max(0, list.findIndex((n) => n.id === props.selectedNodeId));
    const next = list[(idx + delta + list.length) % list.length]!;
    props.onSelectNode(next.id);
  }

  function onGraphKeyDown(e: KeyboardEvent) {
    if (e.ctrlKey || e.metaKey || e.altKey) return;
    if (e.key === "ArrowRight" || e.key === "ArrowDown" || e.key === "j") {
      e.preventDefault();
      e.stopPropagation();
      stepSelection(1);
    } else if (e.key === "ArrowLeft" || e.key === "ArrowUp" || e.key === "k") {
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
            <marker id="tm-arrow-ok" viewBox="0 0 10 8" refX="9" refY="4" markerWidth="8" markerHeight="6" orient="auto">
              <path d="M0,0 L10,4 L0,8 z" class="tm-arrow-ok" />
            </marker>
            <marker id="tm-arrow-warn" viewBox="0 0 10 8" refX="9" refY="4" markerWidth="8" markerHeight="6" orient="auto">
              <path d="M0,0 L10,4 L0,8 z" class="tm-arrow-warn" />
            </marker>
            <marker id="tm-arrow-err" viewBox="0 0 10 8" refX="9" refY="4" markerWidth="8" markerHeight="6" orient="auto">
              <path d="M0,0 L10,4 L0,8 z" class="tm-arrow-err" />
            </marker>
            <marker id="tm-arrow-dim" viewBox="0 0 10 8" refX="9" refY="4" markerWidth="8" markerHeight="6" orient="auto">
              <path d="M0,0 L10,4 L0,8 z" class="tm-arrow-dim" />
            </marker>
          </defs>

          <g class="tm-edges">
            <For each={graphLayout().edges}>
              {(le: LayoutEdge) => {
                const sev = () => failSeverity(le.edge.failedRatio);
                const toNode = () => nodeById().get(le.edge.to);
                const untracedTarget = () => {
                  const t = toNode();
                  return !!t && isDescribableNode(t) && !t.traced;
                };
                const d = () => edgePathD(le.points);
                return (
                  <g
                    class="tm-edge"
                    classList={{
                      "tm-edge-warn": sev() === "warn",
                      "tm-edge-err": sev() === "err",
                      "tm-edge-dim": sev() === "ok" && (untracedTarget() || !le.edge.directed),
                      "tm-edge-dashed": !le.edge.directed || le.edge.source === "obi" || untracedTarget(),
                    }}
                    onClick={(e) => {
                      e.stopPropagation();
                      props.onOpenEdge(le.edge);
                    }}
                  >
                    <path class="tm-edge-hit" d={d()} />
                    <path class="tm-edge-line" d={d()} marker-end={edgeMarker(le.edge, toNode())} />
                  </g>
                );
              }}
            </For>
          </g>

          <g class="tm-nodes">
            <For each={graphLayout().nodes}>
              {(ln: LayoutNode) => {
                const full = () => nodeBaseLabel(ln.node, ln.id, labelOpts());
                const describable = () => isDescribableNode(ln.node);
                const untraced = () => describable() && !ln.node.traced;
                const sub = () => (untraced() ? `${nodeKindShort(ln.node.kind)} · not traced` : nodeKindShort(ln.node.kind));
                const left = () => ln.x - ln.width / 2;
                const top = () => ln.y - ln.height / 2;
                return (
                  <g
                    class="tm-node"
                    classList={{
                      "tm-node-untraced": untraced(),
                      "tm-node-synthetic": !describable(),
                      "tm-node-focus": props.focusId === ln.id,
                      "tm-node-selected": props.selectedNodeId === ln.id,
                    }}
                    role="button"
                    tabindex="0"
                    aria-label={`${full()}, ${sub()}`}
                    aria-pressed={props.selectedNodeId === ln.id}
                    onFocus={() => props.onSelectNode(ln.id)}
                    onClick={(e) => {
                      e.stopPropagation();
                      props.onSelectNode(ln.id);
                    }}
                    onDblClick={(e) => {
                      e.stopPropagation();
                      props.onFocusNode(ln.node);
                    }}
                  >
                    <title>{untraced() ? `${full()} (not traced)` : full()}</title>
                    <rect class="tm-node-box" x={left().toFixed(1)} y={top().toFixed(1)} width={ln.width} height={ln.height} />
                    <text class="tm-node-title" x={ln.x.toFixed(1)} y={(ln.y - 7).toFixed(1)}>
                      {truncateLabel(full())}
                    </text>
                    <text class="tm-node-sub" x={ln.x.toFixed(1)} y={(ln.y + 11).toFixed(1)}>
                      {sub()}
                    </text>
                  </g>
                );
              }}
            </For>
          </g>

          <g class="tm-edge-labels">
            <For each={graphLayout().edges}>
              {(le: LayoutEdge) => {
                const sev = () => failSeverity(le.edge.failedRatio);
                const labelWidth = () => Math.max(52, le.label.length * 7.6 + 14);
                return (
                  <Show when={le.label}>
                    <g
                      class="tm-edge-pill"
                      classList={{
                        "tm-edge-warn": sev() === "warn",
                        "tm-edge-err": sev() === "err",
                      }}
                      onClick={(e) => {
                        e.stopPropagation();
                        props.onOpenEdge(le.edge);
                      }}
                    >
                      <rect
                        class="tm-edge-label-bg"
                        x={(le.labelX - labelWidth() / 2).toFixed(1)}
                        y={(le.labelY - 9).toFixed(1)}
                        width={labelWidth().toFixed(1)}
                        height="18"
                      />
                      <text class="tm-edge-label" x={le.labelX.toFixed(1)} y={le.labelY.toFixed(1)}>
                        {le.label}
                      </text>
                    </g>
                  </Show>
                );
              }}
            </For>
          </g>
        </svg>
      </div>

      <Show when={props.quiet.length > 0}>
        <div class="tm-quiet" aria-label="Quiet workloads">
          <div class="tm-quiet-head">Quiet workloads ({props.quiet.length} without an arrow in this window)</div>
          <div class="tm-quiet-list">
            <For each={props.quiet}>
              {(n) => {
                const base = () => nodeBaseLabel(n, n.id, labelOpts());
                const untraced = () => isDescribableNode(n) && !n.traced;
                return (
                  <button
                    type="button"
                    class="tm-quiet-chip"
                    classList={{ "tm-quiet-untraced": untraced() }}
                    title={untraced() ? `${base()} (not traced) — click to focus` : `${base()} — click to focus`}
                    onClick={() => props.onFocusNode(n)}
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
    </div>
  );
}
