// The view that is loading: views report it (trackViewLoading) and the shell keeps a still copy of the
// screen it replaced under the new one, with a small spinner at the bottom, until the data is there.

import { createRenderEffect, createSignal, onCleanup } from "solid-js";

/** The braille dots of a terminal spinner. */
export const SPINNER = ["⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"] as const;
export const SPINNER_MS = 80;
/** A load shorter than this shows no indicator and no dimming of the kept screen: it would only flicker. */
export const INDICATOR_DELAY_MS = 300;
/** The kept screen goes after this long whatever happens (a view that never reports its load as done). */
export const RETAIN_MAX_MS = 10000;

/** The spinner frame for a time in milliseconds. */
export function spinnerAt(ms: number): string {
  return SPINNER[Math.floor(Math.max(0, ms) / SPINNER_MS) % SPINNER.length]!;
}

/** Views that cannot be kept as a still copy (a terminal and live text are drawn on canvas or move by themselves). */
const NOT_RETAINED = new Set(["shell", "logs", "multilogs", "loading", "error"]);

/** Views that may show a Secret's values (decoded, revealed for editing, Helm values): their screen is
 * never copied, so that leaving them drops the values from the page at once. */
const SECRET_VIEWS = new Set(["decode", "edit", "values"]);

/** Whether the screen of a view of this kind (and route view) is kept while the next one loads. */
export function retainable(kind: string | undefined, view?: string): boolean {
  return !!kind && !NOT_RETAINED.has(kind) && !SECRET_VIEWS.has(view ?? "");
}

/** Counts the views that report a load in progress, by owner (a view reports once however often it changes). */
export class LoadCounter {
  private readonly on = new Set<symbol>();
  set(id: symbol, loading: boolean): boolean {
    const had = this.on.has(id);
    if (loading && !had) this.on.add(id);
    else if (!loading && had) this.on.delete(id);
    return had !== loading;
  }
  get count(): number {
    return this.on.size;
  }
}

const counter = new LoadCounter();
const [viewsLoading, setViewsLoading] = createSignal(0);
export { viewsLoading };

/** Called by a view: while `loading()` is true the shell shows the spinner and keeps the previous screen. */
export function trackViewLoading(loading: () => boolean): void {
  const id = Symbol("view");
  createRenderEffect(() => {
    if (counter.set(id, loading())) setViewsLoading(counter.count);
  });
  onCleanup(() => {
    if (counter.set(id, false)) setViewsLoading(counter.count);
  });
}

/** A still, inert copy of the screen in `host` (its children except those of `skip`), and how far each part was scrolled. */
export function snapshotScreen(host: Element, skip: (el: Element) => boolean): { nodes: Node[]; scrolls: [number, number, number][] } | null {
  const nodes: Node[] = [];
  const scrolls: [number, number, number][] = [];
  let n = 0;
  for (const child of Array.from(host.children)) {
    if (skip(child)) continue;
    const copy = child.cloneNode(true) as Element;
    // The copy is a picture: no ids (the live view owns them), nothing to focus or click.
    copy.removeAttribute("id");
    for (const e of Array.from(copy.querySelectorAll("[id]"))) e.removeAttribute("id");
    for (const e of Array.from(copy.querySelectorAll("[tabindex], a, button, input, textarea, select"))) {
      e.setAttribute("tabindex", "-1");
      e.removeAttribute("autofocus");
    }
    // Scroll offsets are not cloned: remember them by position in the tree.
    const src = [child, ...Array.from(child.querySelectorAll("*"))];
    const dst = [copy, ...Array.from(copy.querySelectorAll("*"))];
    src.forEach((s, i) => {
      if (s.scrollTop || s.scrollLeft) scrolls.push([n + i, s.scrollTop, s.scrollLeft]);
    });
    n += dst.length;
    nodes.push(copy);
  }
  return nodes.length ? { nodes, scrolls } : null;
}

/** Applies the scroll offsets of snapshotScreen to the copies once they are in the page. */
export function restoreScrolls(nodes: Node[], scrolls: [number, number, number][]): void {
  const all: Element[] = [];
  for (const nd of nodes) all.push(nd as Element, ...Array.from((nd as Element).querySelectorAll("*")));
  for (const [i, top, left] of scrolls) {
    const e = all[i];
    if (e) {
      e.scrollTop = top;
      e.scrollLeft = left;
    }
  }
}
