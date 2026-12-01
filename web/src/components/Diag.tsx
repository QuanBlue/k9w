// The cluster diagnostic: the status line under the header's charts, and the panel it opens
// (the "!" key or a click). The reading and wording are in ../diag.ts.

import { createEffect, createMemo, createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { ago, askText, columnWidths, findingRows, listRoute, objectRoute, summaryLine, summaryRows, type DiagReport, type FindingRow } from "../diag";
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

const SUM_HEAD = ["STATUS", "CHECK", "RESULT", ""];
const FIND_HEAD = ["SEV", "CHECK", "REASON", "NAMESPACE", "NAME", "COUNT", "MESSAGE"];
const FIND_CAPS = [3, 8, 24, 24, 40, 6, 0];
const chs = (w: number[]) => w.map((n) => `${n}ch`).join(" ");

/** The detail panel: a summary table (a row per check) over a table of all the findings. */
export function DiagPanel(props: DiagPanelProps): JSX.Element {
  let el!: HTMLDivElement;
  let body: HTMLDivElement | undefined;
  const now = useNow(1000);
  onMount(() => {
    el.focus();
    const raf = requestAnimationFrame(() => el.isConnected && el.focus());
    onCleanup(() => cancelAnimationFrame(raf));
  });
  const line = () => (props.report ? summaryLine(props.report) : null);
  const scope = () => (props.report ? props.report.namespace : "");
  const ask = () => props.report && props.aiOn && props.onAsk(askText(props.report));
  const sums = createMemo(() => (props.report ? summaryRows(props.report) : []));
  const finds = createMemo(() => (props.report ? findingRows(props.report) : []));
  // The cursor: which table has it, and the row (the finding by its key, so a refresh keeps it).
  const [zone, setZone] = createSignal<"sum" | "find">("find");
  const [sumAt, setSumAt] = createSignal(0);
  const [findKey, setFindKey] = createSignal("");
  const inFind = () => zone() === "find" && finds().length > 0;
  const findAt = () => Math.max(0, finds().findIndex((f) => f.key === findKey()));
  const picked = (): FindingRow | undefined => finds()[findAt()];
  const findCols = createMemo(() => {
    const w = columnWidths(FIND_HEAD, finds().map((f) => [f.icon, f.checkLabel, f.reason, f.namespace, f.name, f.count, ""]), FIND_CAPS);
    return `${chs(w.slice(0, -1))} minmax(10ch, 1fr)`;
  });
  const sumCols = createMemo(() => {
    const w = columnWidths(SUM_HEAD, sums().map((s) => [s.icon, s.label, "", s.canOpen ? "open" : ""]), [8, 24, 0, 6]);
    return `${chs(w.slice(0, 2))} minmax(10ch, 1fr) ${w[3]}ch`;
  });
  const route = (f: FindingRow | undefined) => (f?.object ? objectRoute(f.object, props.reg) : null);
  const openList = (i: number) => {
    const s = sums()[i];
    const to = s?.canOpen ? listRoute(s.check, scope(), props.reg) : null;
    if (to) props.onOpenRoute(to);
  };
  const openFinding = (f: FindingRow | undefined) => {
    const to = route(f);
    if (to) props.onOpenRoute(to);
  };
  /** Moves the cursor of the table that has it by d rows, or to its first (abs, d < 0) or last row. */
  const move = (d: number, abs = false) => {
    const n = inFind() ? finds().length : sums().length;
    if (!n) return;
    const at = inFind() ? findAt() : sumAt();
    const i = abs ? (d < 0 ? 0 : n - 1) : Math.min(n - 1, Math.max(0, at + d));
    if (inFind()) setFindKey(finds()[i]!.key);
    else setSumAt(i);
  };
  createEffect(() => {
    findKey();
    zone();
    queueMicrotask(() => body?.querySelector(".dg-tr.sel")?.scrollIntoView({ block: "nearest" }));
  });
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
          <Hint k="enter">open</Hint>
          <Hint k="tab">switch table</Hint>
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
          const stop = () => (e.preventDefault(), e.stopPropagation());
          if (e.key === "a" && props.aiOn) {
            stop();
            ask();
          } else if (e.key === "r") {
            stop();
            props.onRefresh();
          } else if (e.key === "q" || e.key === "!") {
            stop();
            props.onClose();
          } else if (e.key === "j" || e.key === "ArrowDown") {
            stop();
            move(1);
          } else if (e.key === "k" || e.key === "ArrowUp") {
            stop();
            move(-1);
          } else if (e.key === "g" || e.key === "Home") {
            stop();
            move(-1, true);
          } else if (e.key === "G" || e.key === "End") {
            stop();
            move(1, true);
          } else if (e.key === "Tab") {
            stop();
            setZone(zone() === "sum" && finds().length ? "find" : "sum");
          } else if (e.key === "Enter") {
            stop();
            if (inFind()) openFinding(picked());
            else openList(sumAt());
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
              <div class="dg" data-diag-table="summary">
                <div class="dg-tr dg-th" style={{ "--cols": sumCols() }}>
                  <For each={SUM_HEAD}>{(h) => <div class="dg-td">{h}</div>}</For>
                </div>
                <For each={sums()}>
                  {(s, i) => (
                    <div
                      class={`dg-tr diag-${s.level}`}
                      classList={{ sel: !inFind() && sumAt() === i() }}
                      style={{ "--cols": sumCols() }}
                      data-cat={s.check}
                      onClick={() => (setZone("sum"), setSumAt(i()))}
                      onDblClick={() => openList(i())}
                    >
                      <div class="dg-td dg-icon">{s.icon}</div>
                      <div class="dg-td">{s.label}</div>
                      <div class="dg-td" title={s.result}>
                        {s.result}
                      </div>
                      <div class="dg-td">
                        <Show when={s.canOpen}>
                          <button type="button" class="dg-obj diag-open" tabindex="-1" onMouseDown={(e) => e.preventDefault()} onClick={(e) => (e.stopPropagation(), openList(i()))}>
                            open
                          </button>
                        </Show>
                      </div>
                    </div>
                  )}
                </For>
              </div>
              <Show when={finds().length > 0} fallback={<p class="diag-dim diag-none">nothing to report</p>}>
                <div class="dg dg-find" data-diag-table="findings">
                  <div class="dg-tr dg-th" style={{ "--cols": findCols() }}>
                    <For each={FIND_HEAD}>{(h) => <div class="dg-td">{h}</div>}</For>
                  </div>
                  <div class="dg-body" ref={body}>
                    <For each={finds()}>
                      {(f) => (
                        <div
                          class={`dg-tr diag-${f.severity}`}
                          classList={{ sel: inFind() && picked()?.key === f.key }}
                          style={{ "--cols": findCols() }}
                          data-sev={f.severity}
                          onClick={() => (setZone("find"), setFindKey(f.key))}
                          onDblClick={() => openFinding(f)}
                        >
                          <div class="dg-td dg-icon">{f.icon}</div>
                          <div class="dg-td">{f.checkLabel}</div>
                          <div class="dg-td" data-col="reason">
                            {f.reason}
                          </div>
                          <div class="dg-td" data-col="namespace">
                            {f.namespace}
                          </div>
                          <div class="dg-td" data-col="name">
                            <Show when={route(f)} fallback={f.name}>
                              <button
                                type="button"
                                class="dg-obj"
                                tabindex="-1"
                                title={`Open ${f.object!.kind} ${f.object!.name}`}
                                onMouseDown={(e) => e.preventDefault()}
                                onClick={(e) => (e.stopPropagation(), setZone("find"), setFindKey(f.key), openFinding(f))}
                              >
                                {f.name}
                              </button>
                            </Show>
                          </div>
                          <div class="dg-td">{f.count}</div>
                          <div class="dg-td" data-col="message" title={f.message}>
                            {f.message}
                          </div>
                        </div>
                      )}
                    </For>
                  </div>
                </div>
                <div class="dg-detail" data-diag-detail="">
                  <Show when={picked()}>
                    {(f) => (
                      <>
                        <b>{f().reason}</b>
                        {f().name ? ` ${f().namespace ? f().namespace + "/" : ""}${f().name}` : ""}: {f().message}
                      </>
                    )}
                  </Show>
                </div>
              </Show>
            </>
          )}
        </Show>
      </div>
    </Modal>
  );
}
