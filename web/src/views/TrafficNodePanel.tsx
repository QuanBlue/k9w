// The side panel of the traffic graph: one workload, what calls it and what it calls, the ways on
// from it, and questions about it for the assistant.

import { createMemo, createSignal, For, Show, type JSX } from "solid-js";
import { assistantOn } from "../ai/visibility";
import { failSeverity, formatFailed, formatRps, hasNumber, isDescribableNode, isUntraced, nodeBaseLabel, splitLabel, type TrafficEdge, type TrafficNode, type TrafficWindow } from "../traffic";
import { askAboutNode, nodeQuestions, nodeTraffic, notReady, otherEnd, rateText } from "../trafficNode";
import { useEnv } from "./env";

/** The views of the workload that open in the panel. */
export type PaneTab = "describe" | "pods" | "logs";
const TABS: readonly [PaneTab | null, string, string][] = [
  [null, "Details", "Its state, callers and callees"],
  ["describe", "Describe", "Describe, here (d)"],
  ["pods", "Pods", "Its pods, here"],
  ["logs", "Logs", "The logs of its pods, here"],
];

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
  /** The view open in place of the details, and what it draws. */
  tab: PaneTab | null;
  view?: JSX.Element;
  /** The view covers the map (full screen logs). */
  max?: boolean;
  onTab: (n: TrafficNode, tab: PaneTab | null) => void;
  /** Opens that view as a page. */
  onPage: () => void;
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
  let head!: HTMLElement;
  const [question, setQuestion] = createSignal("");
  const n = () => props.node;
  const t = createMemo(() => nodeTraffic(n().id, props.edges));
  const nameOf = (id: string) => nodeBaseLabel(props.nodeById.get(id), id, { routeNs: n().namespace, showNs: !n().namespace });
  const real = () => isDescribableNode(n());
  const sev = () => failSeverity(t().in.failed);
  const canAsk = () => !!env.askAi && assistantOn(env.me);

  const verdict = () => {
    const f = t().in.failed;
    if (!hasNumber(t().in.rps)) return "Traffic reaches it; only its bytes are measured, not calls or failures.";
    if (!hasNumber(f)) return "Calls reach it; the source does not tell whether they fail.";
    return f > 0 ? `${formatFailed(f, false)} of the calls to it fail.` : "No call to it failed.";
  };

  function ask(q: string) {
    if (!q.trim()) return;
    env.askAi?.(askAboutNode(q, n(), t(), nameOf, props.window));
    setQuestion("");
  }

  /** A peer in two parts: its own name, and where it is when that is not here. */
  const peer = (id: string): [name: string, where: string] => {
    const p = props.nodeById.get(id);
    if (p?.kind === "Unresolved" && p.name) {
      const cut = p.name.lastIndexOf("/");
      return [p.name.slice(cut + 1), [p.name.slice(0, Math.max(0, cut)), "unresolved"].filter(Boolean).join(" · ")];
    }
    const [ns, name] = splitLabel(p, id, { routeNs: n().namespace, showNs: !n().namespace });
    return [name, ns.slice(0, -1)];
  };

  /** A block with its title in a bar; without content the bar alone says so. */
  const section = (title: string, count: number, none: string | undefined, body: () => JSX.Element) => (
    <Show when={count || none}>
      <section class="tm-side-sec">
        <h3 class="tm-side-h">
          <span>
            {title}
            <Show when={count}>
              [<span class="tm-side-n">{count}</span>]
            </Show>
          </span>
          <Show when={!count}>
            <span class="tm-side-none">{none}</span>
          </Show>
        </h3>
        <Show when={count}>{body()}</Show>
      </section>
    </Show>
  );

  const list = (title: string, edges: () => TrafficEdge[], none?: string) => (
    <>
      {section(title, edges().length, none, () => (
        <ul class="tm-side-list">
          <For each={edges()}>
            {(e) => {
              const id = otherEnd(e, n().id);
              return (
                <li>
                  <button type="button" class="tm-side-row" title={`${nameOf(id)}: open the detail of this arrow`} onClick={() => props.onOpenEdge(e)}>
                    <span class="tm-side-peer">
                      {peer(id)[0]}
                      <Show when={peer(id)[1]}>
                        {" "}
                        <span class="tm-side-where">{peer(id)[1]}</span>
                      </Show>
                    </span>
                    <Show when={failSeverity(e.failedRatio) !== "ok"}>
                      <span class={`tm-side-${failSeverity(e.failedRatio)}`}>{formatFailed(e.failedRatio, false)} fail</span>
                    </Show>
                    <span class="tm-side-rate">{rateText(e)}</span>
                  </button>
                </li>
              );
            }}
          </For>
        </ul>
      ))}
    </>
  );

  const figure = (k: string, v: () => string, cls?: () => string | undefined) => (
    <div class="tm-side-fig">
      <dt>{k}</dt>
      <dd class={v() === "-" ? "tm-side-off" : cls?.()}>{v()}</dd>
    </div>
  );
  const callsText = (rps: number | undefined) => (hasNumber(rps) ? `${formatRps(rps)}/s` : "-");
  const podsKnown = () => hasNumber(n().ready) && hasNumber(n().desired);

  return (
    <aside
      class="tm-side"
      classList={{ "tm-side-max": !!props.max }}
      aria-label={`Details of ${nodeBaseLabel(n(), n().id)}`}
      data-traffic-side={n().id}
      // Native, so that it runs before the app's own key handling: what is typed here, and Enter
      // on a button, are not keys of the map.
      on:keydown={(e: KeyboardEvent) => {
        if (e.defaultPrevented || document.querySelector("[data-modal]")) return; // a dialog over it takes the keys
        if (props.tab && !head.contains(e.target as Element)) return; // the view in it has its own
        if (e.key === "Escape") {
          e.preventDefault();
          e.stopPropagation();
          if (props.tab) props.onTab(n(), null);
          else props.onClose();
        } else if (e.key === "Enter" || e.key === " " || e.target instanceof HTMLInputElement) e.stopPropagation();
      }}
    >
      <header class="tm-side-head" ref={head}>
        <div class="tm-side-id">
          <h2>{n().name || nodeBaseLabel(n(), n().id)}</h2>
          <Show when={props.tab}>
            <button type="button" class="adm-ra adm-tb tm-side-x tm-side-full" aria-label="Full page" title="Full page: open this view as a page; Esc there comes back here" onClick={() => props.onPage()}>
              <svg viewBox="0 0 16 16" aria-hidden="true">
                <path d="M10 2h4v4M14 2 9.5 6.5M6 14H2v-4M2 14l4.5-4.5" />
              </svg>
            </button>
          </Show>
          <button type="button" class="adm-ra adm-tb tm-side-x" aria-label="Close details" title="Close (Esc)" onClick={() => props.onClose()}>
            ×
          </button>
        </div>
        <p class="tm-side-sub">
          <Show when={n().namespace}>
            <span class="tm-side-ns">{n().namespace}</span> ·{" "}
          </Show>
          {real() ? n().kind : WHAT[n().kind]}
          <Show when={isUntraced(n())}> · not traced</Show>
        </p>
        <Show when={real()}>
          <div class="tm-side-bar">
            <div class="tm-side-tabs" role="group" aria-label="Views of this workload">
              <For each={TABS}>
                {([tab, label, title]) => (
                  <button type="button" class="adm-ra adm-tb" title={title} aria-pressed={props.tab === tab} onClick={() => props.onTab(n(), tab)}>
                    {label}
                  </button>
                )}
              </For>
            </div>
            <Show when={!props.tab && props.onFocus}>
              <button type="button" class="adm-ra adm-tb" title="The map around this workload (f)" onClick={() => props.onFocus!(n())}>
                Focus
              </button>
            </Show>
          </div>
        </Show>
      </header>
      <Show when={!props.tab} fallback={<div class="tm-side-view">{props.view}</div>}>
      <div class="tm-side-body">
      <section class="tm-side-sec">
        <h3 class="tm-side-h">Status</h3>
        <dl class="tm-side-figs">
          <Show when={podsKnown()}>{figure("Pods", () => `${n().ready}/${n().desired} ready`, () => (notReady(n()) ? "tm-side-err" : undefined))}</Show>
          {figure("Calls in", () => callsText(t().in.rps))}
          {figure("Calls out", () => callsText(t().out.rps))}
        </dl>
        {/* Without a caller, "Called by" says so. */}
        <Show when={t().callers.length}>
          <p class={`tm-verdict tm-verdict-${sev()}`} classList={{ "tm-verdict-none": !hasNumber(t().in.failed) }}>
            {verdict()}
          </p>
        </Show>
      </section>

      {list("Called by", () => t().callers, "none seen")}
      {list("Calls", () => t().callees, "none seen")}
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
          <p class="tm-side-note">Opens the assistant with these figures; Enter there sends it.</p>
        </section>
      </Show>
      </div>
      </Show>
    </aside>
  );
}
