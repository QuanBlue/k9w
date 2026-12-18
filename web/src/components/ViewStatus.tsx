// Per-view inline loading, slow-API wait, problem panel, and stale-data badge.
// Never full-screen, never modal: the header, command palette, menus, AI panel,
// and keyboard navigation stay responsive while one view waits or fails.

import { createSignal, onCleanup, Show, useContext, type JSX } from "solid-js";
import { accessNamespacesSnippet, canAdministerCluster } from "../access";
import type { Me } from "../api";
import type { ViewProblemInfo } from "../apiProblem";
import { EnvCtx, type FlashLevel } from "../views/env";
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
          <span class="skel-row" style={{ width: "86%", "animation-delay": "0ms" }} />
          <span class="skel-row" style={{ width: "96%", "animation-delay": "120ms" }} />
          <span class="skel-row" style={{ width: "74%", "animation-delay": "240ms" }} />
          <span class="skel-row" style={{ width: "90%", "animation-delay": "360ms" }} />
          <span class="skel-row" style={{ width: "64%", "animation-delay": "480ms" }} />
          <span class="skel-row" style={{ width: "78%", "animation-delay": "600ms" }} />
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
  /** Optional override for the signed-in user (defaults to EnvCtx when mounted inside the app). */
  me?: Me;
  /** Optional flash callback (defaults to EnvCtx?.flash). */
  onFlash?: (text: string, level?: FlashLevel) => void;
}): JSX.Element {
  const env = useContext(EnvCtx);
  const me = () => props.me ?? env?.me;
  const flash = (text: string, level?: FlashLevel) => (props.onFlash ?? env?.flash)?.(text, level);
  const [copied, setCopied] = createSignal(false);
  const isWarn = () => props.problem.kind === "timeout" || !!props.problem.retrying;

  const imp = () => props.problem.impersonation;
  const clusterId = () => me()?.clusterId ?? "default";
  const isRemote = () => clusterId() !== "default";
  const canAdmin = () => canAdministerCluster(me(), clusterId());
  const snippet = () => {
    const im = imp();
    if (!im) return "";
    const cur = me()?.accessNamespaces ?? [];
    const wanted = [im.namespace, ...(me()?.access?.namespaces ?? [])];
    return accessNamespacesSnippet(cur, wanted);
  };

  function copySnippet() {
    const text = snippet();
    if (!text) return;
    const p = typeof navigator !== "undefined" ? navigator.clipboard?.writeText(text) : undefined;
    if (p) {
      void p.then(
        () => {
          setCopied(true);
          flash("Copied Helm values snippet.", "ok");
        },
        () => flash("Could not copy to clipboard; select the snippet and press Ctrl-C.", "warn"),
      );
    }
  }

  return (
    <div
      class={`view-problem ${isWarn() ? "vp-warn" : "vp-err"} ${props.class ?? ""}`}
      role="alert"
      data-view-problem={props.problem.impersonation ? "impersonation_not_allowed" : props.problem.kind}
    >
      <div class="vp-title">{props.problem.title}</div>
      <Show when={props.problem.detail}>
        <div class="vp-detail">{props.problem.detail}</div>
      </Show>
      <Show when={imp()}>
        {(im) => (
          <div class="vp-fix" data-vp-impersonation="">
            <Show
              when={canAdmin()}
              fallback={
                <div class="vp-detail">
                  <Show
                    when={!isRemote()}
                    fallback={
                      <>
                        Ask a k9w admin to update this cluster&apos;s RBAC manifest to allow namespace <code>{im().namespace}</code>.
                      </>
                    }
                  >
                    Ask a k9w admin to allow namespace <code>{im().namespace}</code> (Helm value <code>rbac.accessNamespaces</code>).
                  </Show>
                </div>
              }
            >
              <Show
                when={!isRemote()}
                fallback={
                  <div class="vp-detail">
                    Apply the updated RBAC manifest from <strong>Admin › Clusters</strong> (<code>y</code> on the row) so k9w can impersonate <code>{im().group}</code>.
                  </div>
                }
              >
                <div class="vp-detail">
                  Add the namespace to <code>rbac.accessNamespaces</code> in the Helm values and run <code>helm upgrade</code>:
                </div>
                <div class="vp-snippet-wrap">
                  <pre class="vp-snippet" data-vp-snippet="">
                    <code>{snippet()}</code>
                  </pre>
                  <button
                    type="button"
                    class="btn vp-copy"
                    tabindex="-1"
                    data-vp-copy=""
                    title="Copy Helm values snippet"
                    onMouseDown={(e) => e.preventDefault()}
                    onClick={copySnippet}
                  >
                    &lt;{copied() ? "Copied" : "Copy"}&gt;
                  </button>
                </div>
                <div class="vp-detail">
                  then apply the RoleBindings from <strong>Admin › Clusters</strong> (<code>y</code> on the row).
                </div>
              </Show>
            </Show>
          </div>
        )}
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
