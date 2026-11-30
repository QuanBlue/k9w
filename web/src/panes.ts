// Tab moves between the panes of the page. A view with areas of its own (the admin console:
// sidebar and content) declares them as ViewHandle.panes; with the assistant panel open
// the assistant is one more pane after the last of them, and the order wraps:
//   sidebar -> content -> assistant -> sidebar ...   (Shift-Tab goes the other way)

export interface Panes {
  /** How many areas the view has, in Tab order. */
  count: number;
  /** The area that has the keyboard. */
  current(): number;
  /** Moves the keyboard to area i. */
  go(i: number): void;
}

/**
 * Where Tab (dir 1) or Shift-Tab (dir -1) goes from area `cur` of a view with `count` areas:
 * another area of the view (its index), or "assistant" when the step leaves the view.
 */
export function stepFromView(cur: number, count: number, dir: 1 | -1): number | "assistant" {
  const next = cur + dir;
  return next < 0 || next >= count ? "assistant" : next;
}

/** The area of the view that Tab (dir 1) or Shift-Tab (dir -1) reaches from the assistant: the first or the last. */
export function enterView(count: number, dir: 1 | -1): number {
  return dir > 0 ? 0 : Math.max(0, count - 1);
}
