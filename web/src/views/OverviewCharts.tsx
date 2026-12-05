// The small charts of the overview (OverviewView.tsx): the tiles of the strip, a usage gauge,
// the pod phase bar, health badges, the reason chips of block 1 and the columns of the last
// hour of block 4. Hand-written SVG and CSS coloured by theme variables; every chart has a label
// for screen readers and its numbers in text beside it, so none reads by colour alone. The
// geometry comes from the Statistics charts (stats/chart.ts).

import { For, Show, type JSX } from "solid-js";
import type { Kpi, Level, Part, ReasonCount } from "../overview";
import { ONLY_FAILING, SLOT_MS, SLOTS } from "../overview";
import { fmtCount, niceTicks, shares, stackColumns, type Box } from "../stats/chart";

const pct = (v: number) => `${Math.round(Math.min(Math.max(v, 0), 1) * 1000) / 10}%`;

/** A thin horizontal bar of a share (0..1); the text is beside it, in the caller. */
export function MiniBar(props: { share: number; level?: Level; class?: string }): JSX.Element {
  return (
    <span class={`ov-minibar ${props.class ?? ""}`} classList={{ [`lv-${props.level}`]: !!props.level }} aria-hidden="true">
      <i style={{ width: pct(props.share) }} />
    </span>
  );
}

/** The strip of tiles above the blocks. A click on a tile opens the detail that says more, with its preset. */
export function KpiStrip(props: { items: Kpi[]; onPick: (k: Kpi) => void }): JSX.Element {
  return (
    <ul class="ov-kpis" aria-label="Cluster at a glance">
      <For each={props.items}>
        {(k) => (
          <li
            class={`ov-kpi lv-${k.level}`}
            data-kpi={k.key}
            title={k.title}
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => props.onPick(k)}
          >
            <span class="ov-kpi-label">{k.label}</span>
            <span class="ov-kpi-value">{k.value}</span>
            <Show when={k.gauge !== undefined}>
              <MiniBar share={k.gauge!} level={k.level} class="ov-kpi-bar" />
            </Show>
            <span class="sr-only">{k.title}</span>
          </li>
        )}
      </For>
    </ul>
  );
}

/** Used against allocatable, with a tick at the requests when known. */
export function Gauge(props: { label: string; used: number; alloc: number; req?: number; text: string; level: Level }): JSX.Element {
  const share = () => (props.alloc > 0 ? props.used / props.alloc : 0);
  const req = () => (props.req !== undefined && props.alloc > 0 ? Math.min(props.req / props.alloc, 1) : undefined);
  return (
    <span class="ov-gauge" role="img" aria-label={`${props.label}: ${props.text}`}>
      <span class={`ov-gauge-bar lv-${props.level}`} aria-hidden="true">
        <i style={{ width: pct(share()) }} />
        <Show when={req() !== undefined}>
          <b class="ov-gauge-req" style={{ left: pct(req()!) }} title={`requests ${Math.round(req()! * 100)}%`} />
        </Show>
      </span>
      <span class="ov-gauge-text" aria-hidden="true">
        {props.text}
      </span>
    </span>
  );
}

/** One bar split into parts (the pods by phase), each part's number in the legend. */
export function StackBar(props: { label: string; parts: Part[] }): JSX.Element {
  const total = () => props.parts.reduce((a, p) => a + p.value, 0);
  const xs = () => {
    let acc = 0;
    return shares(props.parts.map((p) => p.value)).map((v) => {
      const r = { x: acc * 100, w: v * 100 };
      acc += v;
      return r;
    });
  };
  return (
    <span class="ov-stack" role="img" aria-label={`${props.label}: ${props.parts.map((p) => `${p.label} ${p.value}`).join(", ")}`}>
      <svg class="ov-stack-bar" viewBox="0 0 100 6" preserveAspectRatio="none" aria-hidden="true">
        <For each={props.parts}>
          {(p, i) => (
            <Show when={p.value > 0}>
              <rect x={xs()[i()]!.x} y="0" width={xs()[i()]!.w} height="6" fill={p.color}>
                <title>{`${p.label}: ${p.value} of ${total()}`}</title>
              </rect>
            </Show>
          )}
        </For>
      </svg>
      <span class="ov-legend" aria-hidden="true">
        <For each={props.parts}>
          {(p) => (
            <span classList={{ "ov-zero": p.value === 0 }}>
              <i class="ov-swatch" style={{ background: p.color }} />
              {p.label} <b>{p.value}</b>
            </span>
          )}
        </For>
      </span>
    </span>
  );
}

export function Badges(props: { items: { label: string; level: Level }[] }): JSX.Element {
  return (
    <span class="ov-badges" role="list">
      <For each={props.items}>
        {(b) => (
          <span class={`ov-badge lv-${b.level}`} role="listitem">
            {b.label}
          </span>
        )}
      </For>
    </span>
  );
}

/** The counts by reason of block 1: a chip each, a bar of its share; a click (or c) shows that reason only. */
export function ReasonChips(props: { items: ReasonCount[]; active: string; onPick: (reason: string) => void; always?: boolean; failing?: number }): JSX.Element {
  const max = () => Math.max(1, ...props.items.map((r) => r.count));
  const pick = (e: MouseEvent, reason: string) => {
    e.stopPropagation(); // not the click of the card around
    props.onPick(reason);
  };
  return (
    <Show when={props.items.length > 1 || props.active || (props.always && props.items.length > 0)}>
      <div class="ov-chips" role="toolbar" aria-label="Filter by reason (c)">
        <button type="button" class="ov-chip" classList={{ on: !props.active }} aria-pressed={!props.active} tabindex="-1" onMouseDown={(e) => e.preventDefault()} onClick={(e) => pick(e, "")}>
          All <b>{props.items.reduce((n, r) => n + r.count, 0)}</b>
        </button>
        <Show when={props.failing}>
          <button
            type="button"
            class="ov-chip lv-crit"
            classList={{ on: props.active === ONLY_FAILING }}
            aria-pressed={props.active === ONLY_FAILING}
            tabindex="-1"
            data-reason={ONLY_FAILING}
            onMouseDown={(e) => e.preventDefault()}
            onClick={(e) => pick(e, props.active === ONLY_FAILING ? "" : ONLY_FAILING)}
          >
            Failing pods <b>{props.failing}</b>
          </button>
        </Show>
        <For each={props.items}>
          {(r) => (
            <button
              type="button"
              class={`ov-chip lv-${r.level}`}
              classList={{ on: props.active === r.reason }}
              aria-pressed={props.active === r.reason}
              tabindex="-1"
              data-reason={r.reason}
              onMouseDown={(e) => e.preventDefault()}
              onClick={(e) => pick(e, props.active === r.reason ? "" : r.reason)}
            >
              {r.reason} <b>{r.count}</b>
              <MiniBar share={r.count / max()} level={r.level} />
            </button>
          )}
        </For>
      </div>
    </Show>
  );
}

const BOX: Box = { w: 120, h: 22, l: 0, r: 0, t: 1, b: 1 };

/** Columns of the last hour, 5 minutes each, the newest on the right; the total beside. */
export function Columns(props: { label: string; values: number[]; color: string; unit: string }): JSX.Element {
  const total = () => props.values.reduce((a, b) => a + b, 0);
  const cols = () => stackColumns([props.values], props.values.length, niceTicks(Math.max(...props.values, 0), 2).max, BOX);
  const ago = (i: number) => (SLOTS - i) * (SLOT_MS / 60_000);
  return (
    <div class="ov-cols-chart">
      <span class="ov-cols-label">{props.label}</span>
      <svg class="ov-cols-svg" viewBox={`0 0 ${BOX.w} ${BOX.h}`} preserveAspectRatio="none" role="img" aria-label={`${props.label} per 5 minutes over the last hour, the oldest first: ${props.values.join(", ")}; ${total()} in all`}>
        <line class="ov-cols-base" x1="0" x2={BOX.w} y1={BOX.h - BOX.b} y2={BOX.h - BOX.b} />
        <For each={cols()}>
          {(c, i) => (
            <g>
              <For each={c.segs}>{(s) => <rect x={c.x} y={s.y} width={c.w} height={s.h} fill={props.color} />}</For>
              <rect class="ov-cols-hit" x={c.x} y="0" width={c.w} height={BOX.h}>
                <title>{`${props.values[i()]} ${props.unit}, ${ago(i())}–${ago(i()) - 5} min ago`}</title>
              </rect>
            </g>
          )}
        </For>
      </svg>
      <span class="ov-cols-total">
        <b>{fmtCount(total())}</b> {props.unit}
      </span>
    </div>
  );
}
