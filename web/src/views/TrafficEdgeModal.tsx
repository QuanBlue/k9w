// Edge detail of :traffic: both ends with their actions, the figures, and the trend with the exact
// values under the pointer (Left and Right with the keyboard).
// Uses Modal so it follows the dimmed-backdrop, Esc, and outside-click overlay rule.

import { createEffect, createMemo, createSignal, For, onCleanup, Show, type JSX } from "solid-js";
import { errorText } from "../api";
import { isAbortError } from "../apiProblem";
import { Modal } from "../components/Dialogs";
import { Hints } from "../components/MenuBox";
import { formatHM, formatHMS, formatMDHMS, formatYMD } from "../timezone";
import {
  edgeKindLabel,
  failSeverity,
  formatBytesPerSec,
  formatFailed,
  formatLatency,
  formatRps,
  getTrafficEdge,
  hasNumber,
  isDescribableNode,
  isUntraced,
  nodeBaseLabel,
  type TrafficEdge,
  type TrafficEdgeDetail,
  type TrafficNode,
  type TrafficWindow,
} from "../traffic";
import { buildTrend, nearestPoint, TREND_H, TREND_W, type Trend } from "../trafficTrend";

export interface TrafficEdgeModalProps {
  edge: TrafficEdge;
  fromNode?: TrafficNode;
  toNode?: TrafficNode;
  window: TrafficWindow;
  onFocus: (node: TrafficNode) => void;
  onDescribe: (node: TrafficNode) => void;
  onClose: () => void;
}

function End(props: { role: string; node?: TrafficNode; id: string; to?: boolean; onFocus: (n: TrafficNode) => void; onDescribe: (n: TrafficNode) => void }): JSX.Element {
  const real = () => (isDescribableNode(props.node) ? props.node : undefined);
  const name = () => nodeBaseLabel(props.node, props.id);
  const pods = () => (hasNumber(props.node?.ready) && hasNumber(props.node?.desired) ? `${props.node!.ready}/${props.node!.desired} ready` : "");
  return (
    <div class="tm-end" classList={{ "tm-end-to": props.to }}>
      <span class="sr-only">{props.role} </span>
      <div class="tm-end-name">{name()}</div>
      <Show when={real()} fallback={<div class="tm-end-sub">outside the known workloads</div>}>
        {(n) => (
          <>
            <div class="tm-end-sub">{[n().namespace, n().kind, pods(), isUntraced(n()) && "not traced"].filter(Boolean).join(" · ")}</div>
            <div class="tm-end-acts">
              <button type="button" class="adm-ra adm-tb" aria-label={`Focus ${name()}`} title="The map around it" onClick={() => props.onFocus(n())}>
                Focus
              </button>
              <button type="button" class="adm-ra adm-tb" aria-label={`Describe ${name()}`} onClick={() => props.onDescribe(n())}>
                Describe
              </button>
            </div>
          </>
        )}
      </Show>
    </div>
  );
}

function Stat(props: { k: string; v: string; sub?: string; class?: string }): JSX.Element {
  return (
    <div class={`tm-stat ${props.class ?? ""}`.trimEnd()}>
      <span class="tm-stat-k">{props.k}</span>
      <span class="tm-stat-v">{props.v}</span>
      <Show when={props.sub}>
        <span class="tm-stat-k">{props.sub}</span>
      </Show>
    </div>
  );
}

function TrendChart(props: { trend: Trend; window: TrafficWindow }): JSX.Element {
  const [at, setAt] = createSignal<number | null>(null);
  const t = () => props.trend;
  const n = () => t().points.length;
  const when = (ms: number) => (props.window === "24h" || props.window === "7d" ? formatMDHMS(ms) : formatHMS(ms));
  /** Under the chart: the day only where the window spans days. */
  const tickTime = (ms: number) => (props.window === "7d" ? formatYMD(ms).slice(5) : formatHM(ms));
  const times = () => [0, 1 / 3, 2 / 3, 1].map((k) => t().points[0]!.ms + k * (t().points[n() - 1]!.ms - t().points[0]!.ms));
  const axis = (v: number) => (t().metric === "bytes" ? (v ? formatBytesPerSec(v).replace("/s", "") : "0") : String(v));
  const fmt = (v: number | undefined) => (!hasNumber(v) ? "no data" : t().metric === "rps" ? `${formatRps(v)} rps` : formatBytesPerSec(v));
  const cur = () => (at() === null ? undefined : t().points[at()!]);
  const move = (e: MouseEvent & { currentTarget: HTMLElement }) => {
    const r = e.currentTarget.getBoundingClientRect();
    if (r.width > 0) setAt(nearestPoint(t(), (e.clientX - r.left) / r.width));
  };
  const key = (e: KeyboardEvent) => {
    if (e.key !== "ArrowLeft" && e.key !== "ArrowRight") return;
    e.preventDefault();
    e.stopPropagation();
    const d = e.key === "ArrowRight" ? 1 : -1;
    setAt((i) => (i === null ? (d > 0 ? 0 : n() - 1) : Math.min(Math.max(i + d, 0), n() - 1)));
  };
  return (
    <div class="tm-chart-body">
      <div class="tm-chart-y" aria-hidden="true">
        <For each={t().ticks}>{(v) => <span style={{ top: `${(t().y(v) / TREND_H) * 100}%` }}>{axis(v)}</span>}</For>
      </div>
      <div
        class="tm-chart-plot"
        tabindex="0"
        role="img"
        aria-label={`Trend over ${props.window}, peak ${fmt(t().peak)}. Left and Right read the values.`}
        onMouseMove={move}
        onMouseLeave={() => setAt(null)}
        onBlur={() => setAt(null)}
        onKeyDown={key}
      >
        <svg viewBox={`0 0 ${TREND_W} ${TREND_H}`} preserveAspectRatio="none" aria-hidden="true">
          <For each={t().ticks}>{(v) => <line class="tm-chart-grid" classList={{ "tm-chart-base": v === 0 }} x1="0" x2={TREND_W} y1={t().y(v)} y2={t().y(v)} />}</For>
          <path class="tm-chart-area" d={t().area} />
          <path class="tm-chart-line" d={t().line} />
          <Show when={t().failLine}>
            <path class="tm-chart-fail-area" d={t().failArea} />
            <path class="tm-chart-fail" d={t().failLine} />
          </Show>
          <Show when={cur()}>
            {(p) => (
              <>
                <line class="tm-chart-cross" x1={p().x} x2={p().x} y1="0" y2={TREND_H} />
                <Show when={hasNumber(p().value)}>
                  <line class="tm-chart-dot" x1={p().x} x2={p().x} y1={t().y(p().value!)} y2={t().y(p().value!)} />
                </Show>
                <Show when={(p().bad ?? 0) > 0}>
                  <line class="tm-chart-dot tm-chart-dot-fail" x1={p().x} x2={p().x} y1={t().y(p().bad!)} y2={t().y(p().bad!)} />
                </Show>
              </>
            )}
          </Show>
        </svg>
      </div>
      <Show when={cur()}>
        {(p) => (
          <div class="tm-tip" role="status" data-traffic-tip="" style={p().x > TREND_W / 2 ? { right: `calc(${(1 - p().x / TREND_W) * 100}% + 12px)` } : { left: `calc(var(--tm-axis) + (100% - var(--tm-axis)) * ${p().x / TREND_W} + 12px)` }}>
            <b>{when(p().ms)}</b>
            <div>
              <span class="tm-tip-k">{t().metric === "rps" ? "Requests" : "Bytes"}</span>
              <span>{fmt(p().value)}</span>
            </div>
            <Show when={hasNumber(p().failed)}>
              <div>
                <span class="tm-tip-k">Failed</span>
                <span>
                  {fmt(p().bad)} ({formatFailed(p().failed, false)})
                </span>
              </div>
            </Show>
          </div>
        )}
      </Show>
      <div class="tm-chart-foot" aria-hidden="true">
        <For each={times()}>{(ms) => <span>{tickTime(ms)}</span>}</For>
      </div>
    </div>
  );
}

export function TrafficEdgeModal(props: TrafficEdgeModalProps): JSX.Element {
  const [detail, setDetail] = createSignal<TrafficEdgeDetail | null>(null);
  const [loading, setLoading] = createSignal(true);
  const [err, setErr] = createSignal<string | null>(null);

  createEffect(() => {
    const { from, to } = props.edge;
    const win = props.window;
    const ctrl = new AbortController();
    let alive = true;
    setLoading(true);
    setErr(null);
    setDetail(null);
    void getTrafficEdge(from, to, win, { signal: ctrl.signal })
      .then((d) => {
        if (!alive || ctrl.signal.aborted) return;
        setDetail(d);
        setLoading(false);
      })
      .catch((e) => {
        if (!alive || ctrl.signal.aborted || isAbortError(e)) return;
        setErr(errorText(e));
        setLoading(false);
      });
    onCleanup(() => {
      alive = false;
      ctrl.abort();
    });
  });

  const sev = () => failSeverity(props.edge.failedRatio);
  const trend = createMemo(() => buildTrend(detail()?.points ?? []));
  const isCall = () => hasNumber(props.edge.rps);
  /** The failures in words: a share alone does not tell whether it is one call an hour or a hundred a second. */
  const verdict = () => {
    const { rps = 0, failedRatio = 0 } = props.edge;
    if (failedRatio <= 0) return `No failed calls in the last ${props.window}.`;
    const bad = rps * failedRatio;
    const often = bad >= 1 ? `about ${formatRps(bad)} a second` : bad * 60 >= 1 ? `about ${Math.round(bad * 60)} a minute` : bad * 3600 >= 1 ? `about ${Math.round(bad * 3600)} an hour` : "less than one an hour";
    return `${formatFailed(failedRatio, false)} of the calls fail: ${often}.`;
  };
  const latency = (v: number | undefined) => (loading() ? "…" : formatLatency(v));
  const why = () => {
    if (loading()) return "Loading the trend…";
    if (err()) return `Could not load the trend: ${err()}`;
    return detail()?.supported ? "No points in this window." : "No trend is available for this arrow.";
  };

  return (
    <Modal
      title="Traffic detail"
      class="tm-dlg"
      onCancel={props.onClose}
      foot={<Hints items={[["tab", "next"], ["← →", "read the chart"], ["esc", "close"]]} />}
    >
      <div class="tm-detail">
        <div class="tm-route">
          <End role={props.edge.directed ? "From" : "Between"} node={props.fromNode} id={props.edge.from} onFocus={props.onFocus} onDescribe={props.onDescribe} />
          <div class="tm-mid" classList={{ "tm-mid-warn": sev() === "warn", "tm-mid-err": sev() === "err", "tm-mid-both": !props.edge.directed }} role="img" aria-label={props.edge.directed ? "calls" : "exchanges traffic with"}>
            {edgeKindLabel(props.edge.kind)}
            <span class="tm-mid-line" />
          </div>
          <End to role={props.edge.directed ? "To" : "And"} node={props.toNode} id={props.edge.to} onFocus={props.onFocus} onDescribe={props.onDescribe} />
        </div>

        <Show when={isCall() && hasNumber(props.edge.failedRatio)}>
          <p class={`tm-verdict tm-verdict-${sev()}`}>
            <span aria-hidden="true">{sev() === "ok" ? "✓" : "▲"}</span> {verdict()}
          </p>
        </Show>

        <div class="tm-detail-stats">
          <Show when={isCall()}>
            <Stat k="Requests" v={`${formatRps(props.edge.rps)}/s`} />
            <Stat k="Failed" v={formatFailed(props.edge.failedRatio, false)} class={sev() === "ok" ? "" : `tm-stat-${sev()}`} />
            <Stat k="Latency, half under" v={latency(detail()?.p50)} sub="p50" />
            <Stat k="Latency, 95% under" v={latency(detail()?.p95)} sub="p95" />
          </Show>
          <Show when={hasNumber(props.edge.bytesPerSec)}>
            <Stat k="Network traffic" v={formatBytesPerSec(props.edge.bytesPerSec)} />
          </Show>
        </div>

        <div class="tm-chart">
          <div class="tm-chart-head">
            <span>
              {(trend()?.metric ?? (isCall() ? "rps" : "bytes")) === "bytes" ? "Bytes per second" : "Requests per second"}, last {props.window}
            </span>
            <Show when={trend()?.failLine}>
              <span class="tm-chart-keys">
                <span class="tm-swatch" /> all <span class="tm-swatch tm-swatch-fail" /> failed
              </span>
            </Show>
          </div>
          <Show when={trend()} fallback={<div class="tm-chart-plot dim" role={err() ? "alert" : "status"}>{why()}</div>}>
            {(t) => <TrendChart trend={t()} window={props.window} />}
          </Show>
        </div>

        <div class="tm-detail-end">
          <span>Measured by {props.edge.source === "obi" ? "OBI (network)" : "traces"}</span>
          <button ref={(b) => queueMicrotask(() => b.isConnected && b.focus({ preventScroll: true }))} type="button" class="adm-ra adm-tb" onClick={props.onClose}>
            Close
          </button>
        </div>
      </div>
    </Modal>
  );
}
