// Edge detail modal for :traffic: p50, p95, 60-point sparkline, and Focus/Describe actions.
// Uses Modal so it follows the dimmed-backdrop, Esc, and outside-click overlay rule.

import { createEffect, createMemo, createSignal, onCleanup, Show, type JSX } from "solid-js";
import { errorText } from "../api";
import { isAbortError } from "../apiProblem";
import { Modal } from "../components/Dialogs";
import { Hints } from "../components/MenuBox";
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
  nodeBaseLabel,
  nodeLabel,
  TRAFFIC_DISCLAIMER,
  type TrafficEdge,
  type TrafficEdgeDetail,
  type TrafficEdgePoint,
  type TrafficNode,
  type TrafficWindow,
} from "../traffic";

export interface TrafficEdgeModalProps {
  edge: TrafficEdge;
  fromNode?: TrafficNode;
  toNode?: TrafficNode;
  window: TrafficWindow;
  showNs?: boolean;
  routeNs?: string;
  onFocus: (node: TrafficNode) => void;
  onDescribe: (node: TrafficNode) => void;
  onClose: () => void;
}

const SPARK_W = 460;
const SPARK_H = 72;
const SPARK_PAD = 6;

function buildSparkline(points: readonly TrafficEdgePoint[]): {
  metric: "rps" | "bytes";
  line: string;
  failLine: string;
  maxLabel: string;
  hasFail: boolean;
} | null {
  if (points.length < 2) return null;
  const useRps = points.some((p) => hasNumber(p.rps));
  const useBytes = !useRps && points.some((p) => hasNumber(p.bytesPerSec));
  if (!useRps && !useBytes) return null;

  const vals = points.map((p) => (useRps ? (hasNumber(p.rps) ? p.rps : 0) : hasNumber(p.bytesPerSec) ? p.bytesPerSec : 0));
  const maxVal = Math.max(...vals, 0.0001);
  const w = SPARK_W - SPARK_PAD * 2;
  const h = SPARK_H - SPARK_PAD * 2;
  const stepX = w / Math.max(1, points.length - 1);

  const line = vals
    .map((v, i) => {
      const x = SPARK_PAD + i * stepX;
      const y = SPARK_PAD + h - (v / maxVal) * h;
      return `${i === 0 ? "M" : "L"}${x.toFixed(1)},${y.toFixed(1)}`;
    })
    .join(" ");

  const hasFail = points.some((p) => hasNumber(p.failedRatio) && p.failedRatio > 0);
  const failLine = hasFail
    ? points
        .map((p, i) => {
          const r = hasNumber(p.failedRatio) ? Math.min(1, Math.max(0, p.failedRatio)) : 0;
          const x = SPARK_PAD + i * stepX;
          const y = SPARK_PAD + h - r * h;
          return `${i === 0 ? "M" : "L"}${x.toFixed(1)},${y.toFixed(1)}`;
        })
        .join(" ")
    : "";

  return {
    metric: useRps ? "rps" : "bytes",
    line,
    failLine,
    maxLabel: useRps ? `${formatRps(maxVal)} rps peak` : `${formatBytesPerSec(maxVal)} peak`,
    hasFail,
  };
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

  const labelOpts = () => ({ showNs: props.showNs, routeNs: props.routeNs });
  const fromLabel = () => nodeLabel(props.fromNode, props.edge.from, labelOpts());
  const toLabel = () => nodeLabel(props.toNode, props.edge.to, labelOpts());
  const fromShort = () => nodeBaseLabel(props.fromNode, props.edge.from, labelOpts());
  const toShort = () => nodeBaseLabel(props.toNode, props.edge.to, labelOpts());
  const sev = () => failSeverity(props.edge.failedRatio);
  const spark = createMemo(() => buildSparkline(detail()?.points ?? []));

  return (
    <Modal
      title="Edge detail"
      onCancel={props.onClose}
      foot={<Hints items={[["tab", "next"], ["esc", "close"]]} />}
    >
      <div class="tm-detail">
        <div class="tm-detail-route">
          <span>{fromLabel()}</span>
          <span class="tm-detail-dir" aria-label={props.edge.directed ? "calls" : "bidirectional traffic with"}>
            {props.edge.directed ? "->" : "<->"}
          </span>
          <span>{toLabel()}</span>
        </div>

        <div class="tm-detail-stats">
          <div class="tm-stat">
            <span class="tm-stat-k">Kind</span>
            <span class="tm-stat-v">{edgeKindLabel(props.edge.kind)}</span>
          </div>
          <div class="tm-stat">
            <span class="tm-stat-k">Source</span>
            <span class="tm-stat-v">{props.edge.source}</span>
          </div>
          <div class="tm-stat">
            <span class="tm-stat-k">Window</span>
            <span class="tm-stat-v">{props.window}</span>
          </div>
          <div class="tm-stat">
            <span class="tm-stat-k">RPS</span>
            <span class="tm-stat-v">{formatRps(props.edge.rps)}</span>
          </div>
          <div class="tm-stat">
            <span class="tm-stat-k">Failed</span>
            <span class="tm-stat-v" classList={{ "tm-cell-warn": sev() === "warn", "tm-cell-err": sev() === "err" }}>
              {formatFailed(props.edge.failedRatio)}
            </span>
          </div>
          <Show when={hasNumber(props.edge.bytesPerSec)}>
            <div class="tm-stat">
              <span class="tm-stat-k">Bytes/s</span>
              <span class="tm-stat-v">{formatBytesPerSec(props.edge.bytesPerSec)}</span>
            </div>
          </Show>
          <div class="tm-stat">
            <span class="tm-stat-k">p50</span>
            <span class="tm-stat-v">{loading() ? "…" : formatLatency(detail()?.p50)}</span>
          </div>
          <div class="tm-stat">
            <span class="tm-stat-k">p95</span>
            <span class="tm-stat-v">{loading() ? "…" : formatLatency(detail()?.p95)}</span>
          </div>
        </div>

        <div class="tm-spark-box">
          <div class="tm-spark-head">
            <span>{spark()?.metric === "bytes" ? `Bytes/s (${props.window})` : `Requests/s (${props.window})`}</span>
            <span>{spark()?.maxLabel ?? (loading() ? "Loading series…" : "-")}</span>
          </div>
          <Show when={err()}>
            <p class="cl-err" role="alert">
              Could not load edge series: {err()}
            </p>
          </Show>
          <Show when={!loading() && !err() && detail() && !detail()!.supported}>
            <p class="cl-hint">Detailed latency and time-series data are not available for this edge.</p>
          </Show>
          <Show when={spark()}>
            {(s) => (
              <svg class="tm-spark-svg" viewBox={`0 0 ${SPARK_W} ${SPARK_H}`} role="img" aria-label={`Traffic trend over ${props.window}`}>
                <line class="tm-spark-axis" x1={SPARK_PAD} y1={SPARK_H - SPARK_PAD} x2={SPARK_W - SPARK_PAD} y2={SPARK_H - SPARK_PAD} />
                <path class="tm-spark-line" d={s().line} />
                <Show when={s().hasFail}>
                  <path class="tm-spark-fail" d={s().failLine} />
                </Show>
              </svg>
            )}
          </Show>
          <Show when={!loading() && !err() && detail()?.supported && !spark()}>
            <p class="cl-hint">No time-series points in this window.</p>
          </Show>
        </div>

        <div class="tm-detail-acts">
          <Show when={isDescribableNode(props.fromNode)}>
            <button type="button" class="btn" onClick={() => props.onFocus(props.fromNode!)}>
              Focus {fromShort()}
            </button>
            <button type="button" class="btn btn-dim" onClick={() => props.onDescribe(props.fromNode!)}>
              Describe {fromShort()}
            </button>
          </Show>
          <Show when={isDescribableNode(props.toNode) && props.toNode?.id !== props.fromNode?.id}>
            <button type="button" class="btn" onClick={() => props.onFocus(props.toNode!)}>
              Focus {toShort()}
            </button>
            <button type="button" class="btn btn-dim" onClick={() => props.onDescribe(props.toNode!)}>
              Describe {toShort()}
            </button>
          </Show>
          <button type="button" class="btn btn-dim" onClick={props.onClose}>
            &lt;Close&gt;
          </button>
        </div>

        <p class="tm-disclaimer">{TRAFFIC_DISCLAIMER}</p>
      </div>
    </Modal>
  );
}
