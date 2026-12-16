// Per-view inline loading, slow-API wait, problem panel, and stale-data badge.
// Never full-screen, never modal: the header, command palette, menus, AI panel,
// and keyboard navigation stay responsive while one view waits or fails.

import { createSignal, onCleanup, Show, type JSX } from "solid-js";
import type { ViewProblemInfo } from "../apiProblem";
import { spinnerAt, SPINNER_MS } from "../viewLoad";

/** Live braille spinner character (static "…" when reduced motion is requested). */
function useSpinner(): () => string {
  const t0 = Date.now();
  const reduced = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
  const [frame, setFrame] = createSignal(reduced ? "…" : spinnerAt(0));
  if (!reduced) {
    const id = setInterval(() => setFrame(spinnerAt(Date.now() - t0)), SPINNER_MS);
    onCleanup(() => clearInterval(id));
  }
  return frame;
}

/**
 * Inline waiting state inside a resource view when no data has arrived yet.
 * Immediately shows a compact spinner/skeleton; after 3s upgrades to
 * "Waiting for the API server… (Ns)" with live elapsed seconds.
 */
export function ViewWaiting(props: {
  slow: boolean;
  elapsed: number;
  label?: string;
  skeleton?: boolean;
  class?: string;
}): JSX.Element {
  const frame = useSpinner();
  return (
    <div class={`view-wait ${props.class ?? ""}`} role="status" aria-live="polite" data-view-wait={props.slow ? "slow" : "loading"}>
      <div class="view-wait-line" classList={{ "view-wait-slow": props.slow }}>
        <span class="view-wait-spin" aria-hidden="true">
          {frame()}
        </span>{" "}
        <span>{props.slow ? `Waiting for the API server… (${props.elapsed}s)` : (props.label ?? "loading")}</span>
      </div>
      <Show when={props.skeleton}>
        <div class="view-skeleton" aria-hidden="true">
          <span class="skel-row" style={{ width: "68%" }} />
          <span class="skel-row" style={{ width: "84%" }} />
          <span class="skel-row" style={{ width: "54%" }} />
        </div>
      </Show>
    </div>
  );
}

/**
 * Inline problem panel inside a resource view when loading timed out or failed
 * and there is no previous data to keep on screen.
 */
export function ViewProblem(props: {
  problem: ViewProblemInfo;
  onRetry?: () => void;
  retryKey?: boolean;
  backHint?: boolean;
  class?: string;
}): JSX.Element {
  const isWarn = () => props.problem.kind === "timeout" || !!props.problem.retrying;
  return (
    <div
      class={`view-problem ${isWarn() ? "vp-warn" : "vp-err"} ${props.class ?? ""}`}
      role="alert"
      data-view-problem={props.problem.kind}
    >
      <div class="vp-title">{props.problem.title}</div>
      <Show when={props.problem.detail}>
        <div class="vp-detail">{props.problem.detail}</div>
      </Show>
      <Show when={props.problem.retrying}>
        <div class="vp-note">Retrying automatically…</div>
      </Show>
      <div class="vp-acts">
        <Show when={props.onRetry}>
          <button
            type="button"
            class="btn vp-retry"
            tabindex="-1"
            title={props.retryKey ? "Retry (r)" : "Retry"}
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => props.onRetry?.()}
          >
            &lt;Retry&gt;
            <Show when={props.retryKey}>
              {" "}
              <span class="vp-key">(r)</span>
            </Show>
          </button>
        </Show>
        <Show when={props.backHint}>
          <span class="vp-hint">&lt;esc&gt; or ← Back to go back</span>
        </Show>
      </div>
    </div>
  );
}

/**
 * Compact inline banner shown above kept data when a watch or refresh stalls/fails:
 * preserves the last rows/content with a "stale · retrying" badge and a Retry button.
 */
export function StaleBanner(props: {
  retrying?: boolean;
  ageSec?: number;
  message: string;
  onRetry?: () => void;
  retryKey?: boolean;
}): JSX.Element {
  const badge = () => (props.retrying !== false ? "stale · retrying" : "stale");
  return (
    <div class="banner warn stale-bar" role="status" data-stale-bar="">
      <span class="stale-badge" data-stale-badge="">
        {badge()}
        <Show when={props.ageSec !== undefined && props.ageSec > 0}>
          {" "}
          {props.ageSec}s
        </Show>
      </span>{" "}
      <span class="stale-msg">{props.message}</span>
      <Show when={props.onRetry}>
        {" "}
        <button
          type="button"
          class="btn banner-jump"
          tabindex="-1"
          title={props.retryKey ? "Retry (r)" : "Retry"}
          onMouseDown={(e) => e.preventDefault()}
          onClick={() => props.onRetry?.()}
        >
          &lt;Retry&gt;
        </button>
      </Show>
    </div>
  );
}
