// Edge detail of :traffic: both ends with their actions, the figures, and the trend with the exact
// values under the pointer (Left and Right with the keyboard).
// Uses Modal so it follows the dimmed-backdrop, Esc, and outside-click overlay rule.

import { createEffect, createMemo, createSignal, onCleanup, Show, type JSX } from "solid-js";
import { errorText } from "../api";
import { isAbortError } from "../apiProblem";
import { Modal } from "../components/Dialogs";
import { Hints } from "../components/MenuBox";
import { formatHMS, formatMDHMS } from "../timezone";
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

function End(props: { role: string; node?: TrafficNode; id: string; onFocus: (n: TrafficNode) => void; onDescribe: (n: TrafficNode) => void }): JSX.Element {
  const real = () => (isDescribableNode(props.node) ? props.node : undefined);
  const name = () => nodeBaseLabel(props.node, props.id);
  return (
    <div class="tm-end">
      <div class="tm-end-sub">{props.role}</div>
      <div class="tm-end-name">{name()}</div>
      <Show when={real()}>
        {(n) => (
          <>
            <div class="tm-end-sub">
              {n().kind} in {n().namespace}
              {isUntraced(n()) ? " · not traced" : ""}
            </div>
            <div class="tm-end-acts">
              <button type="button" class="btn" aria-label={`Focus ${name()}`} title="The map around it" onClick={() => props.onFocus(n())}>
                Focus
              </button>
              <button type="button" class="btn btn-dim" aria-label={`Describe ${name()}`} onClick={() => props.onDescribe(n())}>
                Describe
              </button>
            </div>
          </>
        )}
      </Show>
    </div>
  );
}

function Stat(props: { k: string; v: string; class?: string }): JSX.Element {
  return (
    <div>
      <span class="tm-stat-k">{props.k}</span>
      <span class={`tm-stat-v ${props.class ?? ""}`.trimEnd()}>{props.v}</span>
    </div>
  );
}

function TrendChart(props: { trend: Trend; window: TrafficWindow }): JSX.Element {
  const [at, setAt] = createSignal<number | null>(null);
  const t = () => props.trend;
  const n = () => t().points.length;
  const when = (ms: number) => (props.window === "24h" || props.window === "7d" ? formatMDHMS(ms) : formatHMS(ms));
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
    <>
      <div
        class="tm-chart-plot"
        tabindex="0"
        role="img"
        aria-label={`Trend over ${props.window}, peak ${fmt(t().max)}. Left and Right read the values.`}
        onMouseMove={move}
        onMouseLeave={() => setAt(null)}
        onBlur={() => setAt(null)}
        onKeyDown={key}
      >
        <svg viewBox={`0 0 ${TREND_W} ${TREND_H}`} preserveAspectRatio="none" aria-hidden="true">
          <line class="tm-chart-grid" x1="0" x2={TREND_W} y1={t().y(t().max)} y2={t().y(t().max)} />
          <line class="tm-chart-grid" x1="0" x2={TREND_W} y1={t().y(t().max / 2)} y2={t().y(t().max / 2)} />
          <line class="tm-chart-grid" x1="0" x2={TREND_W} y1={t().y(0)} y2={t().y(0)} />
          <path class="tm-chart-area" d={t().area} />
          <path class="tm-chart-line" d={t().line} />
          <Show when={t().failLine}>
            <path class="tm-chart-fail" d={t().failLine} />
          </Show>
          <Show when={cur()}>
            {(p) => (
              <>
                <line class="tm-chart-cross" x1={p().x} x2={p().x} y1="0" y2={TREND_H} />
                <Show when={hasNumber(p().value)}>
                  <line class="tm-chart-dot" x1={p().x} x2={p().x} y1={t().y(p().value!)} y2={t().y(p().value!)} />
                </Show>
              </>
            )}
          </Show>
        </svg>
      </div>
      <Show when={cur()}>
        {(p) => (
          <div class="tm-tip" role="status" data-traffic-tip="" style={p().x > TREND_W / 2 ? { right: `${(1 - p().x / TREND_W) * 90 + 6}%` } : { left: `${(p().x / TREND_W) * 90 + 6}%` }}>
            <b>{when(p().ms)}</b>
            <div>
              <span class="tm-tip-k">{t().metric === "rps" ? "Requests" : "Bytes"}</span>
              <span>{fmt(p().value)}</span>
            </div>
            <Show when={hasNumber(p().failed)}>
              <div>
                <span class="tm-tip-k">Failed</span>
                <span classList={{ "tm-key-fail": p().failed! > 0 }}>{formatFailed(p().failed, false)}</span>
              </div>
            </Show>
          </div>
        )}
      </Show>
      <div class="tm-chart-foot">
        <span>{when(t().points[0]!.ms)}</span>
        <span>{when(t().points[n() - 1]!.ms)}</span>
      </div>
    </>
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
          <div class="tm-mid" role="img" aria-label={props.edge.directed ? "calls" : "exchanges traffic with"}>
            <span class="tm-mid-arrow">{props.edge.directed ? "→" : "↔"}</span>
            {edgeKindLabel(props.edge.kind)}
          </div>
          <End role={props.edge.directed ? "To" : "And"} node={props.toNode} id={props.edge.to} onFocus={props.onFocus} onDescribe={props.onDescribe} />
        </div>

        <div class="tm-detail-stats">
          <Show when={isCall()}>
            <Stat k="Requests/s" v={formatRps(props.edge.rps)} />
            <Stat k="Failed" v={formatFailed(props.edge.failedRatio, false)} class={sev() === "ok" ? "" : sev() === "err" ? "tm-cell-err" : "tm-cell-warn"} />
            <Stat k="Latency p50" v={latency(detail()?.p50)} />
            <Stat k="Latency p95" v={latency(detail()?.p95)} />
          </Show>
          <Show when={hasNumber(props.edge.bytesPerSec)}>
            <Stat k="Bytes/s" v={formatBytesPerSec(props.edge.bytesPerSec)} />
          </Show>
        </div>

        <div class="tm-chart">
          <div class="tm-chart-head">
            <span>
              {(trend()?.metric ?? (isCall() ? "rps" : "bytes")) === "bytes" ? "Bytes/s" : "Requests/s"}
              <Show when={trend()?.failLine}>
                <span class="tm-key-fail"> — failed share, 0 to 100%</span>
              </Show>
            </span>
            <Show when={trend()}>{(t) => <span>peak {t().metric === "rps" ? formatRps(t().max) : formatBytesPerSec(t().max)}</span>}</Show>
          </div>
          <Show when={trend()} fallback={<div class="tm-chart-plot dim" role={err() ? "alert" : "status"}>{why()}</div>}>
            {(t) => <TrendChart trend={t()} window={props.window} />}
          </Show>
        </div>

        <div class="tm-detail-end">
          <span>
            Last {props.window} · measured by {props.edge.source === "obi" ? "OBI (network)" : "traces"}
          </span>
          <button type="button" class="btn btn-dim" onClick={props.onClose}>
            &lt;Close&gt;
          </button>
        </div>
      </div>
    </Modal>
  );
}
