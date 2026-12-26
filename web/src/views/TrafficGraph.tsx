// Lazy-loaded SVG graph view for :traffic: cards in zones (see trafficLayout.ts), arrows between
// them, themed via CSS variables. Pan and zoom go through the viewBox (CSP-safe: no inline style),
// and nodes keep their place across refreshes.

import { batch, createEffect, createMemo, createSignal, For, on, onCleanup, onMount, Show, untrack, type JSX } from "solid-js";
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
import { edgePathD, layoutTrafficGraph, nodeBeside, type LayoutEdge, type LayoutNode, type LayoutZone, type TrafficLayout } from "../trafficLayout";
import { cardAt, cardToward, dragCard, dragGroup, dropCard, dropGroup, isMoved, layoutByNamespace, nudge, type Moved, type NsLayout } from "../trafficNsLayout";
import { trafficPng } from "../trafficImage";
import type { GroupBy } from "../trafficPrefs";

/** A small button in the corner of the graph, next to the zoom. */
export interface GraphTool {
  icon: "eye" | "group" | "undo" | "save" | "copy";
  /** Tooltip and accessible name. */
  title: string;
  onClick: () => void;
  hidden?: boolean;
  /** Shown on the button, such as how many are hidden. */
  badge?: number;
}

const ICONS: Record<GraphTool["icon"], string> = {
  eye: "M1.5 8S4 3.7 8 3.7 14.5 8 14.5 8 12 12.3 8 12.3 1.5 8 1.5 8z M10 8a2 2 0 1 1-4 0 2 2 0 0 1 4 0z",
  group: "M2.5 2.5H7V7H2.5z M9 2.5h4.5V7H9z M2.5 9H7v4.5H2.5z M9 9h4.5v4.5H9z",
  undo: "M3 2.8v4h4 M3.3 6.6A5.2 5.2 0 1 1 3 9.8",
  save: "M8 2v8 M4.5 7 8 10.5 11.5 7 M2.5 13.5h11",
  copy: "M5.5 5.5h8v8h-8z M10.5 5.5v-3h-8v8h3",
};

export interface TrafficGraphProps {
  /** Changes with the namespace, the focus target, the grouping and what is hidden: starts a new layout. */
  scopeKey: string;
  nodes: readonly TrafficNode[];
  edges: readonly TrafficEdge[];
  focusId?: string;
  showNs?: boolean;
  routeNs?: string;
  selectedNodeId: string | null;
  onSelectNode: (id: string | null) => void;
  /** The card the user chose, which the rest steps back for; not only the one the keys start from. */
  picked: string | null;
  /** open: also show its details. */
  onPick: (id: string | null, open?: boolean) => void;
  /** The details are open beside the graph and take a part of its width or height. */
  sideOpen: boolean;
  /** They show a view of their own (describe, pods, logs): wider, and the app gives its focus to that view. */
  paned?: boolean;
  tools: readonly GraphTool[];
  onFocusNode: (node: TrafficNode) => void;
  onOpenEdge: (edge: TrafficEdge) => void;
  groupBy: GroupBy;
  /** Where the user dragged panels and cards in this scope. */
  moved: Moved;
  onMoved: (m: Moved) => void;
  onHideNs: (ns: string) => void;
  /** Hands out the function that draws the whole map as a PNG; undefined when the graph goes. */
  onImage: (make: ((title: string, note: string) => Promise<Blob>) | undefined) => void;
}

const MIN_ZOOM = 0.25;
const MAX_ZOOM = 3;
/** Pixels per graph unit under which node names are not readable. */
const MIN_SCALE = 0.7;
const DOUBLE_CLICK_MS = 220;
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
  let prevMoved = false;

  /** The panel or card under the pointer while it is dragged, and where it would be dropped. */
  const [held, setHeld] = createSignal<{ id: string; card: boolean; x: number; y: number }>();
  const byNs = () => props.groupBy === "ns";
  /** The layout when the drag began: every step is drawn from it, not laid out anew. */
  let base: NsLayout | undefined;

  const graphLayout = createMemo<TrafficLayout>(() => {
    const at = held();
    if (at) return (at.card ? dragCard : dragGroup)(base!, at.id, at.x, at.y);
    if (props.scopeKey !== prevScope) {
      prevScope = props.scopeKey;
      prevLayout = undefined;
    }
    // Reset: back to the first arrangement.
    if (prevMoved && !isMoved(props.moved)) prevLayout = undefined;
    prevMoved = isMoved(props.moved);
    const next = byNs()
      ? layoutByNamespace(props.nodes, props.edges, { previous: prevLayout as NsLayout | undefined, moved: props.moved })
      : layoutTrafficGraph(props.nodes, props.edges, { previous: prevLayout });
    prevLayout = next;
    return next;
  });

  const nodeById = createMemo(() => new Map(props.nodes.map((n) => [n.id, n])));

  // The card under the pointer, else the selected one: its arrows stand out.
  const [pointed, setHovered] = createSignal<string | null>(null);
  // A card that is gone never tells that the pointer left it.
  const hovered = createMemo(() => (pointed() && nodeById().has(pointed()!) ? pointed() : null));
  const picked = () => props.picked;
  const spot = createMemo(() => hovered() ?? (picked() && picked() === props.selectedNodeId && nodeById().has(picked()!) ? picked() : null));
  const current = () => spot() ?? props.selectedNodeId;
  const touches = (e: TrafficEdge) => e.from === current() || e.to === current();
  const linked = createMemo(() => {
    const at = spot();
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
  let panned = false;
  let dragStart = { px: 0, py: 0, x: 0, y: 0 };
  let svgEl: SVGSVGElement | undefined;
  let stageEl: HTMLDivElement | undefined;
  // It loads after the view asked for the focus: take it, unless something else has it.
  onMount(() => {
    if (typeof document !== "undefined" && document.activeElement === document.body) stageEl?.focus({ preventScroll: true });
  });
  onMount(() => props.onImage((title, note) => (land(), trafficPng(svgEl!, { x: graphLayout().x0, y: graphLayout().y0, width: graphLayout().width, height: graphLayout().height }, title, note))));
  onCleanup(() => props.onImage(undefined));

  // While the user pans or turns the wheel, the picture already drawn is moved as a whole (a CSS
  // transform, which the graphics card does); the viewBox, which draws every arrow again, changes once at the end.
  type View = NonNullable<ReturnType<typeof view>>;
  let from: View | undefined;
  let to: View | undefined;
  let glideFrame = 0;
  let wheelEnd: ReturnType<typeof setTimeout> | undefined;
  /** The view the user sees now. */
  const live = () => to ?? shown();
  function glide(v: View) {
    if (!svgEl?.style) return void setView(v);
    if (!to) from = shown();
    to = v;
    glideFrame ||= requestAnimationFrame(() => {
      glideFrame = 0;
      svgEl!.classList.add("tm-gliding");
      svgEl!.style.transform = `translate(${(from!.x - to!.x) * to!.scale}px, ${(from!.y - to!.y) * to!.scale}px) scale(${to!.scale / from!.scale})`;
    });
  }
  /** Ends it: draws the map at the view it moved to. */
  function land() {
    clearTimeout(wheelEnd);
    if (!to) return;
    cancelAnimationFrame(glideFrame);
    glideFrame = 0;
    const v = to;
    to = undefined;
    svgEl!.classList.remove("tm-gliding");
    svgEl!.style.transform = "";
    setView(v);
  }
  onCleanup(() => {
    clearTimeout(wheelEnd);
    if (glideFrame) cancelAnimationFrame(glideFrame);
  });

  function measure() {
    land();
    const box = svgEl?.getBoundingClientRect?.();
    if (!box || (box.width === stage().w && box.height === stage().h)) return;
    const v = view();
    const was = stage();
    batch(() => {
      setStage({ w: box.width, h: box.height });
      // The top left corner stays where it is when something opens beside or under the graph.
      if (v && was.w) moveView({ ...v, x: v.x + (box.width - was.w) / 2 / v.scale, y: v.y + (box.height - was.h) / 2 / v.scale });
    });
  }

  // While the details are open the map does not shrink to what is left of the room; it fits again
  // afterwards, unless the user moved it.
  let fitted: ReturnType<typeof view>;
  /** Moves the view for the user, which leaves it "fitted" when it was. */
  function moveView(v: View) {
    if (fitted && fitted === view()) fitted = v;
    setView(v);
  }
  let settle: ReturnType<typeof setTimeout> | undefined;
  let opening: ReturnType<typeof setTimeout> | undefined;
  onCleanup(() => {
    clearTimeout(settle);
    clearTimeout(opening);
  });
  createEffect(
    on(
      () => [props.sideOpen, !!props.paned] as const,
      ([open]) => {
        clearTimeout(settle);
        if (open) {
          if (!view()) setView((fitted = shown()));
          // Once the panel has taken its room, the card may be under it.
          settle = setTimeout(() => {
            measure();
            if (picked()) reveal(picked()!);
          });
        } else {
          if (fitted && fitted === view()) setView(undefined);
          fitted = undefined;
        }
      },
      { defer: true },
    ),
  );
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
  const shown = () => view() ?? { scale: fitScale(), x: graphLayout().x0 + graphLayout().width / 2, y: graphLayout().y0 + graphLayout().height / 2 };
  const clampScale = (s: number) => Math.max(Math.min(MIN_ZOOM, fitScale()), Math.min(MAX_ZOOM, s));
  const fitView = () => (land(), setView(undefined));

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
    setView({ scale: MIN_SCALE, x: l.x0 + mid(l.width, stage().w / MIN_SCALE, at.x - l.x0), y: l.y0 + mid(l.height, stage().h / MIN_SCALE, at.y - l.y0) });
  }

  // A new scope starts at its own view, a periodic refresh does not.
  createEffect(
    on(
      () => props.scopeKey,
      () => queueMicrotask(initialView),
    ),
  );

  let seenMoved = untrack(() => props.moved);
  let wasHeld = false;
  // A zone that appears moves the ones beside it: the view goes along, so the cards stay under the eye.
  createEffect(
    on(graphLayout, (next, before: TrafficLayout | undefined) => {
      // What the user moves goes over the map, the map does not go along.
      const now = untrack(() => props.moved);
      const own = now !== seenMoved || wasHeld || !!untrack(held);
      seenMoved = now;
      wasHeld = !!untrack(held);
      if (!own) untrack(land);
      const v = untrack(view);
      if (before && v && !own) {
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
  function zoomed(factor: number, at?: { x: number; y: number }): View {
    const v = live();
    const scale = clampScale(v.scale * factor);
    const p = at ?? v;
    const k = v.scale / scale;
    return { scale, x: p.x + (v.x - p.x) * k, y: p.y + (v.y - p.y) * k };
  }
  function stepZoom(factor: number) {
    land();
    setView(zoomed(factor));
  }

  const viewBox = createMemo(() => {
    const v = shown();
    const w = stage().w ? stage().w / v.scale : graphLayout().width;
    const h = stage().h ? stage().h / v.scale : graphLayout().height;
    return `${(v.x - w / 2).toFixed(1)} ${(v.y - h / 2).toFixed(1)} ${w.toFixed(1)} ${h.toFixed(1)}`;
  });

  function onPointerDown(e: PointerEvent) {
    const target = e.target as Element | null;
    if (target?.closest?.(".tm-node, .tm-edge, .tm-edge-pill, .tm-graph-controls, .tm-zone-head, .tm-zone-btn")) return;
    land();
    setDragging(true);
    panned = false;
    dragStart = { px: e.clientX, py: e.clientY, x: shown().x, y: shown().y };
    svgEl?.setPointerCapture?.(e.pointerId);
  }

  // A press on a card or a panel title: it becomes a drag once the pointer moves a little.
  let grab: { id: string; card: boolean; px: number; py: number; x: number; y: number } | undefined;
  /** The press ended as a drag: the click that follows it opens nothing. */
  let dropped = false;
  let next: ReturnType<typeof held>;
  let frame = 0;
  onCleanup(() => frame && cancelAnimationFrame(frame));
  function onGrab(e: PointerEvent, id: string, card: boolean) {
    dropped = false;
    if (!byNs() || e.button !== 0) return;
    land();
    const l = graphLayout() as NsLayout;
    const z = l.zones.find((o) => o.id === id);
    const [x, y] = card ? cardAt(l, id) : [z!.x, z!.y];
    grab = { id, card, px: e.clientX, py: e.clientY, x, y };
  }

  function onPointerMove(e: PointerEvent) {
    // The button was let go outside the graph before the drag began.
    if (grab && !held() && e.buttons === 0) grab = undefined;
    if (grab) {
      const dx = e.clientX - grab.px;
      const dy = e.clientY - grab.py;
      if (!held()) {
        if (Math.hypot(dx, dy) < 5) return;
        base = graphLayout() as NsLayout;
        setView(shown()); // the map would shrink to fit what is dragged out of it
        setHovered(null);
        svgEl?.setPointerCapture?.(e.pointerId);
      }
      const { scale } = shown();
      next = { id: grab.id, card: grab.card, x: grab.x + dx / scale, y: grab.y + dy / scale };
      if (!held()) setHeld(next);
      // At most one new layout per frame, however fast the pointer reports.
      else frame ||= requestAnimationFrame(() => {
        frame = 0;
        if (held()) setHeld(next);
      });
      return;
    }
    if (!dragging()) return;
    if (Math.hypot(e.clientX - dragStart.px, e.clientY - dragStart.py) >= 5) panned = true;
    const { scale } = shown();
    glide({ scale, x: dragStart.x - (e.clientX - dragStart.px) / scale, y: dragStart.y - (e.clientY - dragStart.py) / scale });
  }

  function onPointerUp(e: PointerEvent) {
    grab = undefined;
    const at = held() && next;
    if (at) {
      dropped = true;
      const m = e.type === "pointercancel" ? props.moved : (at.card ? dropCard : dropGroup)(base!, props.moved, at.id, at.x, at.y);
      batch(() => {
        setHeld(undefined);
        props.onMoved(m);
      });
      svgEl?.releasePointerCapture?.(e.pointerId);
      return;
    }
    if (!dragging()) return;
    setDragging(false);
    land();
    if (!panned) props.onPick(null); // a click beside the cards
    svgEl?.releasePointerCapture?.(e.pointerId);
  }

  function onWheel(e: WheelEvent) {
    e.preventDefault();
    const box = (svgEl!.parentElement ?? svgEl!).getBoundingClientRect(); // the stage: the picture itself may be on the move
    const v = live();
    const at = { x: v.x + (e.clientX - box.left - box.width / 2) / v.scale, y: v.y + (e.clientY - box.top - box.height / 2) / v.scale };
    glide(zoomed(e.deltaY < 0 ? 1.15 : 1 / 1.15, at));
    clearTimeout(wheelEnd);
    wheelEnd = setTimeout(land, 160);
  }

  /** Selects from the keyboard, and moves the view when the card is outside it. */
  function selectAndShow(id: string) {
    props.onPick(id);
    props.onSelectNode(id);
    reveal(id);
  }

  function reveal(id: string) {
    const n = graphLayout().nodes.find((x) => x.id === id);
    if (!n || !stage().w) return;
    land();
    const v = shown();
    const into = (c: number, half: number, at: number, size: number) => (at - size < c - half ? at - size + half : at + size > c + half ? at + size - half : c);
    const x = into(v.x, stage().w / v.scale / 2, n.x, n.width / 2 + 16);
    const y = into(v.y, stage().h / v.scale / 2, n.y, n.height / 2 + 16);
    if (x !== v.x || y !== v.y) moveView({ scale: v.scale, x, y });
  }

  function stepSelection(delta: number) {
    const list = graphLayout().nodes;
    if (!list.length) return;
    const idx = Math.max(0, list.findIndex((n) => n.id === props.selectedNodeId));
    const next = list[(idx + delta + list.length) % list.length]!;
    selectAndShow(next.id);
  }

  const ARROWS: Record<string, [number, number]> = { ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1] };
  /** Moves a panel or card one step; false when the key is not for that. */
  function moveByKey(e: KeyboardEvent, id: string | null): boolean {
    const by = ARROWS[e.key];
    if (!by || !id || !byNs() || e.ctrlKey || e.metaKey || e.altKey) return false;
    e.preventDefault();
    e.stopPropagation();
    if (!view()) setView(shown());
    props.onMoved(nudge(graphLayout() as NsLayout, props.moved, id, by[0], by[1]));
    return true;
  }

  function onGraphKeyDown(e: KeyboardEvent) {
    if (e.ctrlKey || e.metaKey || e.altKey) return;
    if (e.shiftKey && moveByKey(e, props.selectedNodeId)) return;
    if (e.key === "Escape" && picked()) {
      e.preventDefault();
      e.stopPropagation();
      props.onPick(null);
      return;
    }
    if (e.key === "ArrowRight" || e.key === "ArrowLeft") {
      e.preventDefault();
      e.stopPropagation();
      const to = (byNs() ? cardToward : nodeBeside)(graphLayout(), props.selectedNodeId, e.key === "ArrowRight" ? 1 : -1);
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
        props.onSelectNode(sel.id);
        props.onPick(sel.id, true);
      }
    }
  }

  // Keyed by id: a refresh changes a card or an arrow in place, so it keeps the keyboard focus.
  const sameIds = { equals: (a: string[], b: string[]) => a.length === b.length && a.every((x, i) => x === b[i]) };
  const nodeIds = createMemo(() => graphLayout().nodes.map((n) => n.id), undefined, sameIds);
  const edgeIds = createMemo(() => graphLayout().edges.map((e) => e.id), undefined, sameIds);
  const zoneIds = createMemo(() => graphLayout().zones.map((z) => z.id), undefined, sameIds);
  const placedZones = createMemo(() => new Map(graphLayout().zones.map((z) => [z.id, z])));
  const placedNodes = createMemo(() => new Map(graphLayout().nodes.map((n) => [n.id, n])));
  const placedEdges = createMemo(() => new Map(graphLayout().edges.map((e) => [e.id, e])));
  /** The item with this id; the last one known while its row is being removed. */
  function itemOf<T extends object>(all: () => Map<string, T>, id: string): () => T {
    // A memo: a card or an arrow that did not change is not looked at again.
    return createMemo<T>((last) => all().get(id) ?? last, all().get(id)!);
  }

  const isDashed = (e: TrafficEdge) => !e.directed || e.source === "obi";
  function edgeClasses(e: TrafficEdge) {
    const sev = failSeverity(e.failedRatio);
    const hot = touches(e);
    return {
      "tm-edge-warn": sev === "warn",
      "tm-edge-err": sev === "err",
      "tm-edge-dim": sev === "ok" && isDashed(e),
      "tm-edge-dashed": isDashed(e),
      "tm-edge-hot": hot,
      // Its dashes run from the caller to the callee.
      "tm-edge-run": e.directed && hot,
      "tm-edge-away": !!spot() && !hot,
    };
  }
  function openEdge(e: MouseEvent, edge: TrafficEdge) {
    e.stopPropagation();
    props.onOpenEdge(edge);
  }
  /** The line and the wider area around it that takes the clicks: always together, so the line on top is the one clicked. */
  function edgeLine(le: () => LayoutEdge) {
    const head = () => {
      const sev = failSeverity(le().edge.failedRatio);
      return sev === "ok" && isDashed(le().edge) ? "dim" : sev;
    };
    const d = () => edgePathD(le().points);
    return (
      <>
        <path class="tm-edge-hit" d={d()} />
        <path class="tm-edge-line" d={d()} marker-end={le().edge.directed ? `url(#tm-arrow-${head()})` : undefined} />
      </>
    );
  }

  // The panel already tells the namespace.
  const labelOpts = () => ({ showNs: props.showNs && !byNs(), routeNs: props.routeNs });

  return (
    <div class="tm-graph-wrap">
      <div
        ref={stageEl}
        id={props.paned ? undefined : "main-grid"}
        class="tm-graph-stage"
        tabindex="0"
        role="region"
        aria-label="Traffic map graph"
        onKeyDown={onGraphKeyDown}
      >
        <div class="tm-graph-controls" role="toolbar" aria-label="Graph controls">
          <For each={props.tools.filter((t) => !t.hidden)}>
            {(t) => (
              <button type="button" class="tm-zoom tm-tool" tabindex="-1" title={t.title} aria-label={t.title} onClick={() => t.onClick()}>
                <svg viewBox="0 0 16 16" aria-hidden="true">
                  <path d={ICONS[t.icon]} />
                </svg>
                <Show when={t.badge}>
                  <span class="tm-tool-badge" aria-hidden="true">{t.badge}</span>
                </Show>
              </button>
            )}
          </For>
          <button type="button" class="tm-zoom tm-zoom-first" tabindex="-1" title="Zoom in (+)" onClick={() => stepZoom(1.25)}>
            +
          </button>
          <button type="button" class="tm-zoom" tabindex="-1" title="Zoom out (-)" onClick={() => stepZoom(1 / 1.25)}>
            −
          </button>
          <button type="button" class="tm-zoom" tabindex="-1" title="Reset view (z)" onClick={fitView}>
            Fit
          </button>
        </div>

        <svg
          ref={svgEl}
          class="tm-svg"
          classList={{ "tm-moving": !!held() }}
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
            <For each={zoneIds()}>
              {(id) => {
                const z: () => LayoutZone = itemOf(placedZones, id);
                const ns = z().ns;
                return (
                  <g class="tm-zone" classList={{ "tm-zone-platform": z().platform, "tm-zone-held": held()?.id === id }} data-zone={id}>
                    <rect class="tm-zone-box" x={z().x} y={z().y} width={z().width} height={z().height} />
                    <text class="tm-zone-title" classList={{ "tm-zone-ns": ns !== undefined }} x={z().x + 14} y={z().y + 20}>
                      {truncateLabel(z().title, Math.floor((z().width - 70) / 7.6))}
                      <tspan class="tm-zone-count" dx="8">
                        {z().count}
                      </tspan>
                    </text>
                    <Show when={!byNs()}>
                      <text class="tm-zone-hint" x={z().x + 14} y={z().y + 35}>
                        {z().hint}
                      </text>
                    </Show>
                  </g>
                );
              }}
            </For>
          </g>

          <g class="tm-edges">
            <For each={edgeIds()}>
              {(id) => {
                const le: () => LayoutEdge = itemOf(placedEdges, id);
                return (
                  <g class="tm-edge" classList={edgeClasses(le().edge)} onClick={(e) => openEdge(e, le().edge)}>
                    <Show when={!touches(le().edge)}>{edgeLine(le)}</Show>
                  </g>
                );
              }}
            </For>
          </g>

          {/* The lit arrows, in a layer of their own: a step of their dashes draws only them again, not the map. */}
          <g class="tm-edges-lit">
            <For each={edgeIds()}>
              {(id) => {
                const le: () => LayoutEdge = itemOf(placedEdges, id);
                return (
                  <Show when={touches(le().edge)}>
                    <g classList={edgeClasses(le().edge)} onClick={(e) => openEdge(e, le().edge)}>
                      {edgeLine(le)}
                    </g>
                  </Show>
                );
              }}
            </For>
          </g>

          {/* Over the arrows, whose wide click area would cover the title and the button. */}
          <g class="tm-zone-heads">
            <For each={zoneIds()}>
              {(id) => {
                const z: () => LayoutZone = itemOf(placedZones, id);
                const ns = z().ns;
                return (
                  <g data-zone-head={id} classList={{ "tm-zone-held": held()?.id === id }}>
                    <Show when={byNs()}>
                      <g
                        class="tm-zone-head"
                        role="button"
                        tabindex="0"
                        aria-label={`${ns === undefined ? z().title : `Namespace ${ns}`}, ${z().count} shown: drag or use the arrow keys to move`}
                        onPointerDown={(e) => onGrab(e, id, false)}
                        onKeyDown={(e) => {
                          if (!moveByKey(e, id) && e.key === "Enter") e.stopPropagation();
                        }}
                      >
                        <title>Drag to move</title>
                        <rect class="tm-zone-grip" x={z().x + 1} y={z().y + 1} width={z().width - 2} height="30" />
                      </g>
                    </Show>
                    <Show when={ns !== undefined && ns !== props.routeNs && !props.focusId}>
                      <g
                        class="tm-zone-btn"
                        role="button"
                        aria-label={`Hide namespace ${ns}`}
                        onClick={(e) => {
                          e.stopPropagation();
                          props.onHideNs(ns!);
                        }}
                      >
                        <title>Hide this namespace; a button above the map shows it again</title>
                        <rect x={z().x + z().width - 30} y={z().y + 5} width="22" height="22" />
                        <path d={`M ${z().x + z().width - 23} ${z().y + 12} l 8 8 m 0 -8 l -8 8`} />
                      </g>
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
                  [nodeBaseLabel(n(), id, { showNs: props.showNs, routeNs: props.routeNs }), nodeKindShort(n().kind), podsText(n()), untraced() && "not traced", fail() > 0 && `${formatFailed(fail(), false)} of calls fail`]
                    .filter(Boolean)
                    .join(", ");
                return (
                  <g
                    class="tm-node"
                    classList={{
                      "tm-node-untraced": untraced(),
                      "tm-node-synthetic": !isDescribableNode(n()),
                      "tm-node-movable": byNs(),
                      "tm-node-focus": props.focusId === id,
                      "tm-node-selected": props.selectedNodeId === id,
                      "tm-node-linked": !!linked()?.has(id) && spot() !== id,
                      "tm-node-away": !!linked() && !linked()!.has(id),
                    }}
                    role="button"
                    tabindex="0"
                    aria-label={says()}
                    aria-pressed={props.selectedNodeId === id}
                    onFocus={() => props.onSelectNode(id)}
                    onPointerDown={(e) => onGrab(e, id, true)}
                    onPointerEnter={(e) => e.pointerType === "mouse" && !held() && !to && setHovered(id)}
                    onPointerLeave={() => setHovered(null)}
                    onClick={(e) => {
                      e.stopPropagation();
                      props.onSelectNode(id);
                      props.onPick(id);
                      // Not at once: the panel could come under the second click of a double click.
                      clearTimeout(opening);
                      if (!props.sideOpen && !dropped) opening = setTimeout(() => props.picked === id && props.onPick(id, true), DOUBLE_CLICK_MS);
                    }}
                    onDblClick={(e) => {
                      e.stopPropagation();
                      clearTimeout(opening);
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
                const labelled = () => !!le().label && (touches(le().edge) || (!spot() && (sev() !== "ok" || edgeIds().length <= MAX_LABELS)));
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
