// The cluster diagnostic: the status line under the header's charts, and the panel it opens
// (the "!" key or a click). The reading and wording are in ../diag.ts.

import { createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { ago, askText, CATEGORIES, CATEGORY_TITLE, listRoute, objectRoute, summaryLine, type Category, type DiagFinding, type DiagReport, type DiagSection } from "../diag";
import type { Registry } from "../resources";
import type { Route } from "../router";
import { Modal } from "./Dialogs";
import { Hint } from "./MenuBox";
import { pulseFits } from "./pulse";

/** A clock that ticks every few seconds, for "checked 12s ago". */
function useNow(ms = 5000) {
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
    const ro = new ResizeObserver(() => setWide(pulseFits(box.clientWidth)));
    ro.observe(box);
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

function sectionTitle(c: Category, s: DiagSection): string {
  const k = (name: string) => s.counts?.[name] ?? 0;
  switch (c) {
    case "nodes":
      return `${k("total")} total, ${k("notReady")} NotReady, ${k("pressure")} under pressure, ${k("cordoned")} cordoned`;
    case "pods":
      return `${k("total")} read, ${k("failing")} failing`;
    case "events":
      return `${k("total")} warning${k("total") === 1 ? "" : "s"}, ${k("reasons")} reason${k("reasons") === 1 ? "" : "s"}`;
    case "api":
      return s.counts && s.counts.checks ? `${s.counts.checks - (s.counts.failed ?? 0)}/${s.counts.checks} checks pass` : "";
  }
}

const SEV_ICON: Record<string, string> = { crit: "▲", warn: "▲", info: "·", ok: "●" };

export interface DiagPanelProps {
  report: DiagReport | null;
  failed: boolean;
  reg: Pick<Registry, "byGroupResource">;
  /** The assistant is on for this account: the Ask button shows. */
  aiOn: boolean;
  onClose: () => void;
  onOpenRoute: (r: Route) => void;
  onRefresh: () => void;
  onAsk: (text: string) => void;
}

/** The detail panel: each category with its findings; an object is a link to its view. */
export function DiagPanel(props: DiagPanelProps): JSX.Element {
  let el!: HTMLDivElement;
  const now = useNow(1000);
  onMount(() => {
    el.focus();
    const raf = requestAnimationFrame(() => el.isConnected && el.focus());
    onCleanup(() => cancelAnimationFrame(raf));
  });
  const line = () => (props.report ? summaryLine(props.report) : null);
  const scope = () => (props.report ? props.report.namespace : "");
  const ask = () => props.report && props.aiOn && props.onAsk(askText(props.report));
  const link = (f: DiagFinding) => (f.object ? objectRoute(f.object, props.reg) : null);
  return (
    <Modal
      title="Cluster diagnostic"
      onCancel={props.onClose}
      foot={
        <>
          <Show when={props.aiOn && props.report}>
            <button type="button" class="link diag-ask" tabindex="-1" onMouseDown={(e) => e.preventDefault()} onClick={ask}>
              <Hint k="a">Ask the assistant</Hint>
            </button>
          </Show>
          <button type="button" class="link" tabindex="-1" onMouseDown={(e) => e.preventDefault()} onClick={props.onRefresh}>
            <Hint k="r">refresh</Hint>
          </button>
          <button type="button" class="link" tabindex="-1" onMouseDown={(e) => e.preventDefault()} onClick={props.onClose}>
            <Hint k="esc">close</Hint>
          </button>
        </>
      }
    >
      <div
        class="diag"
        tabindex="-1"
        ref={el}
        onKeyDown={(e) => {
          if (e.ctrlKey || e.metaKey || e.altKey) return;
          if (e.key === "a" && props.aiOn) {
            e.preventDefault();
            ask();
          } else if (e.key === "r") {
            e.preventDefault();
            props.onRefresh();
          } else if (e.key === "q" || e.key === "!") {
            e.preventDefault();
            props.onClose();
          }
        }}
      >
        <Show when={props.report} fallback={<p class="diag-dim">{props.failed ? "The diagnostic is not available for this view." : "Reading the cluster…"}</p>}>
          {(r) => (
            <>
              <div class="diag-head">
                <span class={`diag-line-static diag-${line()?.level}`} data-diag-panel={line()?.level}>
                  {line()?.icon} {line()?.text}
                </span>
                <span class="diag-dim">
                  {scope() ? `namespace ${scope()}` : "all namespaces"} · checked {ago(r().at, now())} ago{props.failed ? " · the last read failed" : ""}
                </span>
              </div>
              <For each={CATEGORIES}>
                {(c) => {
                  const s = () => r()[c];
                  const list = listRoute(c, scope(), props.reg);
                  return (
                    <section class="diag-sec" data-cat={c}>
                      <h3 class="diag-sec-title">
                        <span class={`diag-sev diag-${s().status === "ok" ? s().severity : "na"}`}>{s().status === "ok" ? SEV_ICON[s().severity] : "○"}</span> {CATEGORY_TITLE[c]}
                        <span class="diag-dim"> {s().status === "ok" ? sectionTitle(c, s()) : s().status === "no_access" ? "no access" : s().status === "timeout" ? "timed out" : "not available"}</span>
                        <Show when={list && s().status === "ok" && c !== "api"}>
                          <button type="button" class="link diag-open" tabindex="-1" onMouseDown={(e) => e.preventDefault()} onClick={() => props.onOpenRoute(list!)}>
                            open the list
                          </button>
                        </Show>
                      </h3>
                      <Show when={s().status !== "ok" && s().message}>
                        <p class="diag-dim diag-msg">{s().message}</p>
                      </Show>
                      <Show when={s().status === "ok" && s().findings.length === 0}>
                        <p class="diag-dim diag-msg">nothing to report</p>
                      </Show>
                      <ul class="diag-list">
                        <For each={s().findings}>
                          {(f) => {
                            const to = link(f);
                            return (
                              <li class={`diag-item diag-${f.severity}`}>
                                <span class="diag-sev">{SEV_ICON[f.severity]}</span>
                                <span class="diag-kind">{f.kind}</span>
                                <Show when={f.count && f.count > 1}>
                                  <span class="diag-dim"> ×{f.count}</span>
                                </Show>
                                <span class="diag-what">
                                  <Show when={f.object && to} fallback={<span>{f.message}</span>}>
                                    <button type="button" class="link diag-obj" onClick={() => props.onOpenRoute(to!)} title={`Open ${f.object!.kind} ${f.object!.name}`}>
                                      {f.object!.namespace ? `${f.object!.namespace}/` : ""}
                                      {f.object!.name}
                                    </button>{" "}
                                    <span class="diag-dim">{c === "events" ? f.message.replace(/^[^:]*: /, "") : f.message}</span>
                                  </Show>
                                </span>
                              </li>
                            );
                          }}
                        </For>
                      </ul>
                      <Show when={s().truncated}>
                        <p class="diag-dim diag-msg">the list is long: only the first part was read</p>
                      </Show>
                    </section>
                  );
                }}
              </For>
            </>
          )}
        </Show>
      </div>
    </Modal>
  );
}
