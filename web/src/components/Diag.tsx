// The cluster diagnostic: the status line under the header's charts. A click (or the "!" key)
// opens the panel, DiagPanel.tsx, which is a chunk of its own. The reading and wording are in
// ../diag.ts.

import { createSignal, onCleanup, onMount, Show, type JSX } from "solid-js";
import { ago, summaryLine, type DiagReport } from "../diag";
import { pulseFits } from "./pulse";

/** A clock that ticks every few seconds, for "checked 12s ago". */
export function useNow(ms = 5000) {
  const [now, setNow] = createSignal(Date.now());
  const t = setInterval(() => setNow(Date.now()), ms);
  onCleanup(() => clearInterval(t));
  return now;
}

/**
 * One line under the CPU and memory charts: green "● Healthy", or orange / red "▲ ..." with what is
 * wrong. A click opens the panel. It goes away where the charts do (narrow windows).
 */
export function DiagLineView(props: { report: DiagReport | null; failed: boolean; onOpen: () => void }): JSX.Element {
  let box!: HTMLDivElement;
  const [wide, setWide] = createSignal(false);
  onMount(() => {
    // The row it sits in (under the charts, beside the no-metrics notice) decides, not its own width.
    const row = box.parentElement ?? box;
    const ro = new ResizeObserver(() => setWide(pulseFits(row.clientWidth)));
    ro.observe(row);
    onCleanup(() => ro.disconnect());
  });
  const now = useNow();
  const line = () => (props.report ? summaryLine(props.report) : null);
  const checked = () => (props.report ? ago(props.report.at, now()) : "");
  const level = () => (props.failed ? "na" : (line()?.level ?? "na"));
  return (
    <div ref={box} class="diag-box">
      <Show when={wide() && (props.report || props.failed)}>
        <button
          type="button"
          class={`diag-line diag-${level()}`}
          tabindex="-1"
          data-diag={level()}
          title={`${line()?.notes.length ? line()!.notes.join(", ") + ". " : ""}Cluster diagnostic, checked ${checked()} ago. Click or press ! for the details`}
          aria-label={`Cluster diagnostic: ${props.failed ? "not available" : line()?.text}`}
          onMouseDown={(e) => e.preventDefault()}
          onClick={() => props.onOpen()}
        >
          <Show when={!props.failed && line()} fallback={<span class="diag-text">○ Diagnostic n/a</span>}>
            {(l) => (
              <>
                <span class="diag-text">
                  {l().icon} {l().text}
                </span>
                <Show when={l().level === "ok"}>
                  <span class="diag-dim">
                    {" "}
                    checked {checked()} ago{l().notes.length ? ` · ${l().notes.join(", ")}` : ""}
                  </span>
                </Show>
              </>
            )}
          </Show>
        </button>
      </Show>
    </div>
  );
}
