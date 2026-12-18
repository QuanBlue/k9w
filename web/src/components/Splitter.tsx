// A draggable divider between two panes that sit side by side in a flex row (its parent). It
// sizes the pane next to it (before the handle: edge "start", after it: "end") by setting
// the CSS variable `cssVar` on the parent; the stylesheet reads it as that pane's width.
// Pointer events (mouse and touch) and a double click for the default. No keyboard: the
// handle never takes the focus, so keys keep going to the table or the assistant.

import { onCleanup, onMount, type JSX } from "solid-js";
import { clampSplit, loadFrac, saveFrac, splitRange } from "../splitter";
import { onPrefsApplied } from "../prefsBus";

export interface SplitterProps {
  /** Omit to keep the width only while this divider is mounted. */
  storeKey?: string;
  /** Which neighbour the handle sizes. */
  edge: "start" | "end";
  /** The CSS variable set on the parent. */
  cssVar: string;
  /** The narrowest each side may get, in columns. */
  minSized: number;
  minOther: number;
  label: string;
}

export function Splitter(props: SplitterProps): JSX.Element {
  let handle!: HTMLDivElement;
  const parent = () => handle.parentElement as HTMLElement;
  const sized = () => (props.edge === "end" ? handle.nextElementSibling : handle.previousElementSibling) as HTMLElement | null;
  const other = () => (props.edge === "end" ? handle.previousElementSibling : handle.nextElementSibling) as HTMLElement | null;

  /** One column in pixels, in the parent's font. */
  const chPx = () => {
    const probe = document.createElement("span");
    probe.style.cssText = "position:absolute;visibility:hidden;width:100ch;height:0";
    parent().appendChild(probe);
    const w = probe.getBoundingClientRect().width / 100;
    probe.remove();
    return w || 8;
  };
  const geometry = () => {
    const total = parent().getBoundingClientRect().width;
    const s = sized()?.getBoundingClientRect().width ?? 0;
    const o = other()?.getBoundingClientRect().width ?? 0;
    const ch = chPx();
    return { total, cur: s, overhead: Math.max(0, total - s - o), ch, minS: props.minSized * ch, minO: props.minOther * ch };
  };
  const apply = (px: number | null) => {
    if (px === null) parent().style.removeProperty(props.cssVar);
    else parent().style.setProperty(props.cssVar, `${px}px`);
  };
  const aria = () => {
    const g = geometry();
    const r = splitRange(g.total, g.overhead, g.minS, g.minO);
    handle.setAttribute("aria-valuemin", String(Math.round(r.min)));
    handle.setAttribute("aria-valuemax", String(Math.round(r.max)));
    handle.setAttribute("aria-valuenow", String(Math.round(g.cur)));
  };
  /** Tables and terminals measure themselves with observers; anything on the window event follows. */
  const refit = () => window.dispatchEvent(new Event("resize"));
  /** Set the width (clamped). */
  const set = (w: number) => {
    const g = geometry();
    const px = clampSplit(w, g.total, g.overhead, g.minS, g.minO);
    apply(px);
    aria();
  };
  let localFrac: number | null = null;
  const remember = (fraction: number | null) => {
    if (props.storeKey) saveFrac(props.storeKey, fraction);
    else localFrac = fraction;
  };
  const reset = () => {
    remember(null);
    apply(null);
    aria();
    refit();
  };

  /** The saved fraction again, for the container as it is now. */
  const restore = () => {
    const f = props.storeKey ? loadFrac(props.storeKey) : localFrac;
    const g = geometry();
    if (f === null || g.total <= 0) return;
    apply(clampSplit(f * g.total, g.total, g.overhead, g.minS, g.minO));
  };

  let drag: { x: number; w: number } | null = null;
  const onDown = (e: PointerEvent) => {
    if (e.button !== 0) return;
    e.preventDefault();
    handle.setPointerCapture(e.pointerId);
    drag = { x: e.clientX, w: geometry().cur };
    document.body.classList.add("splitting");
    handle.classList.add("dragging");
  };
  const onMove = (e: PointerEvent) => {
    if (!drag) return;
    const dx = e.clientX - drag.x;
    set(props.edge === "end" ? drag.w - dx : drag.w + dx);
  };
  const onUp = (e: PointerEvent) => {
    if (!drag) return;
    drag = null;
    if (handle.hasPointerCapture(e.pointerId)) handle.releasePointerCapture(e.pointerId);
    document.body.classList.remove("splitting");
    handle.classList.remove("dragging");
    const g = geometry();
    if (g.total > 0) remember(g.cur / g.total);
    refit();
  };
  onMount(() => {
    const container = parent();
    restore();
    aria();
    const ro = new ResizeObserver(() => {
      if (!drag) restore();
      aria();
    });
    ro.observe(parent());
    // The sized pane too, whichever element it is now: a lazy view puts a placeholder there
    // first, and replacing it, or loading its stylesheet, does not resize the parent.
    let pane: Element | null = null;
    const watch = () => {
      const s = sized();
      if (s === pane) return;
      if (pane) ro.unobserve(pane);
      pane = s;
      if (s) ro.observe(s);
    };
    watch();
    const mo = new MutationObserver(watch);
    mo.observe(parent(), { childList: true });
    // The account's widths arrived after sign-in.
    const offPrefs = onPrefsApplied(() => {
      if (!props.storeKey) return;
      if (loadFrac(props.storeKey) === null) apply(null);
      else restore();
      aria();
      refit();
    });
    onCleanup(() => {
      mo.disconnect();
      offPrefs();
      ro.disconnect();
      if (!props.storeKey) container.style.removeProperty(props.cssVar);
      document.body.classList.remove("splitting");
    });
  });

  return (
    <div
      ref={handle}
      class="splitter"
      role="separator"
      aria-orientation="vertical"
      aria-label={props.label}
      onMouseDown={(e) => e.preventDefault()} // no focus: the keys stay where they were
      onPointerDown={onDown}
      onPointerMove={onMove}
      onPointerUp={onUp}
      onPointerCancel={onUp}
      onDblClick={reset}
    />
  );
}
