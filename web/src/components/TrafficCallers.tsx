// Non-blocking callers notice for Delete and Scale-to-0 dialogs.
// Loaded lazily only when features.trafficmap === true so it adds nothing to the initial bundle.

import { createEffect, createSignal, onCleanup, Show, type JSX } from "solid-js";
import { formatCallersNotice, getTrafficCallers, type CallersNotice } from "../traffic";

export interface TrafficCallersProps {
  kind: string;
  namespace: string;
  name: string;
}

export default function TrafficCallers(props: TrafficCallersProps): JSX.Element {
  const [notice, setNotice] = createSignal<CallersNotice | null>(null);

  createEffect(() => {
    const { kind, namespace, name } = props;
    if (!kind || !namespace || !name) {
      setNotice(null);
      return;
    }
    const ctrl = new AbortController();
    let alive = true;
    setNotice(null);
    void getTrafficCallers({ kind, namespace, name }, { background: true, signal: ctrl.signal })
      .then((res) => {
        if (!alive || ctrl.signal.aborted) return;
        setNotice(formatCallersNotice(res, namespace));
      })
      .catch(() => {
        // Silent on error: never block or show anything disturbing in Delete / Scale dialogs.
      });
    onCleanup(() => {
      alive = false;
      ctrl.abort();
    });
  });

  return (
    <Show when={notice()}>
      {(n) => (
        <p class={n().hasCallers ? "confirm-warn" : "cl-hint"} role="status" data-traffic-callers="">
          {n().text}
        </p>
      )}
    </Show>
  );
}
