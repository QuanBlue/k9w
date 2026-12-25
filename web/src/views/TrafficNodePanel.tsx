// The side panel of the traffic graph: one workload, what calls it and what it calls, the ways on
// from it, and questions about it for the assistant.

import { createMemo, createSignal, For, Show, type JSX } from "solid-js";
import { assistantOn } from "../ai/visibility";
import { failSeverity, formatFailed, formatRps, hasNumber, isDescribableNode, isUntraced, nodeBaseLabel, type TrafficEdge, type TrafficNode, type TrafficWindow } from "../traffic";
import { askAboutNode, nodeQuestions, nodeTraffic, notReady, otherEnd, rateText } from "../trafficNode";
import { useEnv } from "./env";

export interface TrafficNodePanelProps {
  node: TrafficNode;
  /** Every arrow of the map, also those the user hides. */
  edges: readonly TrafficEdge[];
  nodeById: ReadonlyMap<string, TrafficNode>;
  window: TrafficWindow;
  /** Why the lists may be short here (a map of one namespace, or around one object). */
  partial?: string;
  onOpenEdge: (e: TrafficEdge) => void;
  onFocus?: (n: TrafficNode) => void;
  onGo: (n: TrafficNode, view: "describe" | "pods" | "logs") => void;
  onClose: () => void;
}

/** What a card without a Kubernetes object stands for. */
const WHAT: Partial<Record<TrafficNode["kind"], string>> = {
  External: "outside the cluster",
  UntracedCaller: "callers that send no traces",
  OtherNamespaces: "namespaces you cannot list",
  Unresolved: "no workload or Service found for this name",
};

export function TrafficNodePanel(props: TrafficNodePanelProps): JSX.Element {
  const env = useEnv();
  const [question, setQuestion] = createSignal("");
  const n = () => props.node;
  const t = createMemo(() => nodeTraffic(n().id, props.edges));
  const nameOf = (id: string) => nodeBaseLabel(props.nodeById.get(id), id, { routeNs: n().namespace, showNs: !n().namespace });
  const real = () => isDescribableNode(n());
  const sev = () => failSeverity(t().in.failed);
  const canAsk = () => !!env.askAi && assistantOn(env.me);

  const verdict = () => {
    const f = t().in.failed;
    if (!t().callers.length) return "No call to it seen in this window.";
    if (!hasNumber(t().in.rps)) return "Traffic reaches it; only its bytes are measured, not calls or failures.";
    if (!hasNumber(f)) return "Calls reach it; the source does not tell whether they fail.";
    return f > 0 ? `${formatFailed(f, false)} of the calls to it fail.` : "No call to it failed.";
  };

  function ask(q: string) {
    if (!q.trim()) return;
    env.askAi?.(askAboutNode(q, n(), t(), nameOf, props.window));
    setQuestion("");
  }

  const list = (title: string, edges: () => TrafficEdge[], none?: string) => (
    <Show when={edges().length || none}>
      <section class="tm-side-sec">
        <h3 class="tm-side-h">
          {title}
          <Show when={edges().length}>
            [<span>{edges().length}</span>]
          </Show>
        </h3>
        <Show when={edges().length} fallback={<p class="tm-side-note">{none}</p>}>
          <ul class="tm-side-list">
            <For each={edges()}>
              {(e) => (
                <li>
                  <button type="button" class="tm-side-row" title="Open the detail of this arrow" onClick={() => props.onOpenEdge(e)}>
                    <span class="tm-side-peer">{nameOf(otherEnd(e, n().id))}</span>
                    <Show when={failSeverity(e.failedRatio) !== "ok"}>
                      <span class={`tm-side-${failSeverity(e.failedRatio)}`}>{formatFailed(e.failedRatio, false)} fail</span>
                    </Show>
                    <span class="tm-side-rate">{rateText(e)}</span>
                  </button>
                </li>
              )}
            </For>
          </ul>
        </Show>
      </section>
    </Show>
  );

  const fact = (k: string, v: () => string | undefined) => (
    <Show when={v()}>
      <dt>{k}</dt>
      <dd>{v()}</dd>
    </Show>
  );

  return (
    <aside
      class="tm-side"
      aria-label={`Details of ${nodeBaseLabel(n(), n().id)}`}
      data-traffic-side={n().id}
      // Native, so that it runs before the app's own key handling: what is typed here, and Enter
      // on a button, are not keys of the map.
      on:keydown={(e: KeyboardEvent) => {
        if (e.defaultPrevented || document.querySelector("[data-modal]")) return; // a dialog over it takes the keys
        if (e.key === "Escape") {
          e.preventDefault();
          e.stopPropagation();
          props.onClose();
        } else if (e.key === "Enter" || e.key === " " || e.target instanceof HTMLInputElement) e.stopPropagation();
      }}
    >
      <h2 class="side-title">
        <span class="t-name">Details</span>(<span class="t-ns">{n().name || nodeBaseLabel(n(), n().id)}</span>)
      </h2>
      <div class="tm-side-body">
      <div class="tm-side-bar">
        <Show when={real()}>
          <Show when={props.onFocus}>
            <button type="button" class="adm-ra adm-tb" title="The map around this workload (f)" onClick={() => props.onFocus!(n())}>
              Focus
            </button>
          </Show>
          <button type="button" class="adm-ra adm-tb" title="Describe (d)" onClick={() => props.onGo(n(), "describe")}>
            Describe
          </button>
          <button type="button" class="adm-ra adm-tb" onClick={() => props.onGo(n(), "pods")}>
            Pods
          </button>
          <button type="button" class="adm-ra adm-tb" onClick={() => props.onGo(n(), "logs")}>
            Logs
          </button>
        </Show>
        <button type="button" class="adm-ra adm-tb tm-side-x" aria-label="Close details" title="Close (Esc)" onClick={() => props.onClose()}>
          ×
        </button>
      </div>

      <dl class="tm-side-facts">
        {fact("Name", () => n().name || nodeBaseLabel(n(), n().id))}
        {fact("Namespace", () => n().namespace)}
        {fact("Kind", () => (real() ? n().kind : WHAT[n().kind]))}
        <Show when={hasNumber(n().ready) && hasNumber(n().desired)}>
          <dt>Pods</dt>
          <dd classList={{ "tm-side-err": notReady(n()) }}>
            {n().ready}/{n().desired} ready
          </dd>
        </Show>
        {fact("Traces", () => (isUntraced(n()) ? "none" : undefined))}
        {fact("Calls in", () => (hasNumber(t().in.rps) ? `${formatRps(t().in.rps)}/s` : "-"))}
        {fact("Calls out", () => (hasNumber(t().out.rps) ? `${formatRps(t().out.rps)}/s` : "-"))}
      </dl>
      <p class={`tm-verdict tm-verdict-${sev()}`} classList={{ "tm-verdict-none": !hasNumber(t().in.failed) }}>
        {verdict()}
      </p>

      {list("Called by", () => t().callers, "No caller seen.")}
      {list("Calls", () => t().callees, "No call from it seen.")}
      {list("Network links", () => t().peers)}
      <Show when={props.partial}>
        <p class="tm-side-note">{props.partial}</p>
      </Show>

      <Show when={canAsk()}>
        <section class="tm-side-sec tm-side-ask" data-traffic-ask="">
          <h3 class="tm-side-h">Ask the assistant</h3>
          <For each={nodeQuestions(n(), t(), nameOf)}>
            {(q) => (
              <button type="button" class="tm-side-q" onClick={() => ask(q)}>
                {q}
              </button>
            )}
          </For>
          <form
            class="tm-side-form"
            onSubmit={(e) => {
              e.preventDefault();
              ask(question());
            }}
          >
            <input
              type="text"
              aria-label="Your question about this workload"
              placeholder="Your own question"
              autocomplete="off"
              maxlength="500"
              value={question()}
              onInput={(e) => setQuestion(e.currentTarget.value)}
            />
            <button type="submit" class="adm-ra adm-tb" disabled={!question().trim()}>
              Ask
            </button>
          </form>
          <p class="tm-side-note">Opens the assistant with your question and these figures. Enter there sends it.</p>
        </section>
      </Show>
      </div>
    </aside>
  );
}
