// The load indicator of the view slot: a braille spinner in the accent colour at the bottom of the frame
// (static under prefers-reduced-motion). It shows after a short delay (styles.css), so a quick load flashes nothing.

import { createSignal, onCleanup, type JSX } from "solid-js";
import { spinnerAt, SPINNER_MS, trackViewLoading, useSlowWait } from "../viewLoad";
import { ViewWaiting } from "./ViewStatus";

export function LoadSpinner(): JSX.Element {
  const t0 = Date.now();
  const [frame, setFrame] = createSignal(spinnerAt(0));
  const reduced = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
  if (!reduced) {
    const id = setInterval(() => setFrame(spinnerAt(Date.now() - t0)), SPINNER_MS);
    onCleanup(() => clearInterval(id));
  }
  return (
    <div class="view-spin" role="status" aria-label="Loading">
      <span aria-hidden="true">{reduced ? "…" : frame()}</span> loading
    </div>
  );
}

/** A placeholder view that is loading until something replaces it. */
export function PendingView(props: { label?: string } = {}): JSX.Element {
  trackViewLoading(() => true);
  const wait = useSlowWait(() => true);
  return <ViewWaiting slow={wait.slow()} elapsed={wait.elapsed()} label={props.label} skeleton />;
}
