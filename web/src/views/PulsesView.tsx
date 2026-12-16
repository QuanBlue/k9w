// :pulses, a dashboard of the state of the cluster: a tile per kind of object with its
// counts (healthy / unhealthy) and a history of both, plus CPU and memory. Live counts
// come from the same table subscriptions the lists use (one per kind, dropped when you
// leave); past history comes from GET /api/pulses/history (RBAC-filtered per caller) and
// falls back to in-browser session samples for any kind without server history.

import { createEffect, createSignal, For, onCleanup, onMount, Show, type Accessor, type JSX } from "solid-js";
import { withRetryCtx, type Binding } from "../keys";
import { restrictedNamespaces } from "../access";
import { getNamespaces, getPulsesHistory, type PulsesHistory } from "../api";
import { classifyWsError } from "../apiProblem";
import { Frame } from "../components/Frame";
import { NsPicker } from "../components/NsPicker";
import { cursorPt, cursorTipStyle, type CursorPt } from "../components/cursorTip";
import { sampleAge } from "../components/pulse";
import { favourites, namespaceLimit } from "../favs";
import { ALL_NS, CLUSTER_NS, formatRoute, type Route } from "../router";
import { isPageHidden, onVisibilityChange, useSlowWait } from "../viewLoad";
import {
  addSample,
  bars,
  countSummary,
  currentPulseRange,
  gridColumns,
  HISTORY_REFRESH_MS,
  historyKey,
  historyOf,
  mergeServerCounts,
  moveTile,
  nextPulseRange,
  PULSE_RANGES,
  PULSES_RES,
  SAMPLE_MS,
  SAMPLES,
  setCurrentPulseRange,
  stepTile,
  Tally,
  TILES,
  usageBars,
  usageSlots,
  usageSummary,
  type Bar,
  type PulseRange,
  type Tile,
  type TallyStatus,
  type UsageBar,
} from "../pulses";
import { focusGrid } from "./TableView";
import { scopeOf, useEnv, wireNs } from "./env";
import { visible } from "../text/visible";

interface Snap {
  ok: number;
  bad: number;
  status: TallyStatus | "na";
  message?: string;
  stale?: boolean;
}

const NOTES: Record<Exclude<TallyStatus, "ok">, string> = { loading: "loading…", noaccess: "no access", error: "error" };

export function PulsesView(props: { route: Route }): JSX.Element {
  const env = useEnv();
  const ns = props.route.ns;
  const cluster = env.router.cluster();
  const path = formatRoute(props.route);
  const [sel, setSel] = createSignal(Math.min(Math.max(Number(env.recallCursor(path)?.name) || 0, 0), TILES.length - 1));
  const [range, setRange] = createSignal<PulseRange>(currentPulseRange());
  const [serverHist, setServerHist] = createSignal<PulsesHistory | null>(null);
  /** Bumped when a fallback history gets a sample. */
  const [version, setVersion] = createSignal(0);
  const [width, setWidth] = createSignal(1200);
  let grid!: HTMLDivElement;
  let histSeq = 0;
  let histCtrl: AbortController | undefined;
  let nsCtrl: AbortController | undefined;
  onCleanup(() => {
    histCtrl?.abort();
    nsCtrl?.abort();
  });

  // The namespace picker: the names are read when it opens (undefined: reading; null: not allowed).
  const [picking, setPicking] = createSignal(false);
  const [names, setNames] = createSignal<string[] | null | undefined>(undefined);
  const nsValue = ns === ALL_NS ? "" : ns;
  function openPicker() {
    setNames(undefined);
    setPicking(true);
    const lim = restrictedNamespaces(env.me?.access);
    if (lim) {
      setNames(lim);
      return;
    }
    nsCtrl?.abort();
    const c = new AbortController();
    nsCtrl = c;
    getNamespaces({ signal: c.signal }).then(
      (n) => !c.signal.aborted && setNames(n),
      () => !c.signal.aborted && setNames(null),
    );
  }
  function closePicker() {
    nsCtrl?.abort();
    setPicking(false);
    focusGrid();
  }
  function pickNs(v: string) {
    setPicking(false);
    if (v === nsValue) return focusGrid();
    env.router.navigate({ ns: v === "" ? ALL_NS : v, resource: PULSES_RES });
  }

  function loadHistory(r: PulseRange, background = false) {
    const mine = ++histSeq;
    histCtrl?.abort();
    const c = new AbortController();
    histCtrl = c;
    const reqNs = ns === CLUSTER_NS ? ALL_NS : ns;
    void getPulsesHistory(reqNs, r, background ? { background: true, signal: c.signal } : { signal: c.signal }).then(
      (data) => {
        if (mine === histSeq && !c.signal.aborted) setServerHist(data);
      },
      () => {
        // Keep fallback live WS / usage history when server history is unavailable.
      },
    );
  }

  function pickRange(r: PulseRange) {
    if (r === range()) return;
    setRange(r);
    setCurrentPulseRange(r);
    setServerHist(null);
    loadHistory(r);
  }

  // One live subscription per kind, namespaced ones in the namespace of the route.
  const snaps = new Map<string, Accessor<Snap>>();
  const tallies: { tile: Tile; tally: Tally; key: string }[] = [];
  const sample = (t: { tally: Tally; key: string }) => {
    addSample(t.key, { ok: t.tally.ok, bad: t.tally.bad });
    setVersion((v) => v + 1);
  };
  for (const tile of TILES) {
    const s = tile.src;
    if ("usage" in s) continue;
    const res = env.reg.byGroupResource(s.group, s.resource);
    if (!res) {
      snaps.set(tile.id, () => ({ ok: 0, bad: 0, status: "na" }));
      continue;
    }
    const tally = new Tally(s.judge);
    const key = historyKey(cluster, s.namespaced ? ns : "", tile.id);
    const [snap, setSnap] = createSignal<Snap>({ ok: 0, bad: 0, status: "loading" }, { equals: false });
    snaps.set(tile.id, snap);
    const entry = { tile, tally, key };
    tallies.push(entry);
    let sampled = false;
    const unsub = env.ws.subscribe(res.gvr, s.namespaced ? wireNs(ns) : "", (f) => {
      tally.apply(f);
      const errMsg = tally.error ? classifyWsError(tally.error).title : undefined;
      setSnap({ ok: tally.ok, bad: tally.bad, status: tally.status, message: errMsg, stale: !!tally.stale });
      // The first answer is the first fallback sample, so a tile without server history does not wait 15 s.
      if (!sampled && tally.status === "ok") {
        sampled = true;
        if (historyOf(key).length === 0) sample(entry);
      }
    });
    onCleanup(unsub);
  }
  const anyWaiting = () => tallies.some((t) => snaps.get(t.tile.id)?.().status === "loading");
  const anyError = () => tallies.some((t) => {
    const st = snaps.get(t.tile.id)?.();
    return st?.status === "error" || !!st?.stale;
  });
  const wait = useSlowWait(anyWaiting);
  const timer = setInterval(() => {
    for (const t of tallies) if (t.tally.status === "ok" && !t.tally.stale) sample(t);
  }, SAMPLE_MS);
  onCleanup(() => clearInterval(timer));

  loadHistory(range());
  const histTimer = setInterval(() => {
    if (!isPageHidden()) loadHistory(range(), true);
  }, HISTORY_REFRESH_MS);
  const offVis = onVisibilityChange(() => {
    if (isPageHidden()) histCtrl?.abort();
    else loadHistory(range(), true);
  });
  onCleanup(() => {
    clearInterval(histTimer);
    offVis();
  });

  onMount(() => {
    const ro = new ResizeObserver(() => setWidth(grid.clientWidth));
    ro.observe(grid);
    onCleanup(() => ro.disconnect());
    focusGrid();
  });
  const cols = () => gridColumns(width());

  function open(n: number) {
    const tile = TILES[n];
    if (!tile) return;
    setSel(n);
    const [group, resource] = "usage" in tile.src ? ["", "nodes"] : [tile.src.group, tile.src.resource];
    const res = env.reg.byGroupResource(group, resource);
    if (!res) return env.flash(`${resource} are not served by this cluster`, "warn");
    env.rememberCursor(path, "", String(n));
    env.router.navigate({ ns: res.namespaced ? (ns === CLUSTER_NS ? ALL_NS : ns) : CLUSTER_NS, resource: res.urlName }, { child: true });
  }

  function act(b: Binding, e: KeyboardEvent) {
    switch (b.action) {
      case "nsFav": {
        const favs = favourites();
        const i = Number(e.key);
        const target = favs[i];
        if (target === undefined) {
          env.flash(`no namespace on <${i}>`, "warn");
          return;
        }
        env.router.navigate({ ns: target === "" ? ALL_NS : target, resource: PULSES_RES });
        return;
      }
      case "pulseRange":
        return pickRange(nextPulseRange(range()));
      case "select":
        return open(sel());
      case "pulseNs":
        return openPicker();
      case "pulseNext":
        return setSel(stepTile(sel(), e.shiftKey ? -1 : 1));
      case "left":
        return setSel(moveTile(sel(), -1, 0, cols()));
      case "right":
        return setSel(moveTile(sel(), 1, 0, cols()));
      case "up":
        return setSel(moveTile(sel(), 0, -1, cols()));
      case "down":
        return setSel(moveTile(sel(), 0, 1, cols()));
      case "top":
        return setSel(0);
      case "bottom":
        return setSel(TILES.length - 1);
      case "retry":
        loadHistory(range());
        env.ws?.retryNow?.();
        return;
      case "escape":
        return env.back();
    }
  }

  createEffect(() => {
    env.setView({
      ctxs: withRetryCtx(["global", "nav", "nsKeys", "pulses"], anyError()),
      labels: { select: "Open" },
      helpTitle: "Pulses",
      act,
    });
  });

  const countSeries = (tile: Tile): { bars: Bar[]; stepSec: number } => {
    const snap = snaps.get(tile.id)?.();
    const sh = serverHist();
    const merged = mergeServerCounts(sh?.counts?.[tile.id], snap?.status === "ok" ? { ok: snap.ok, bad: snap.bad } : null);
    if (merged && sh) return { bars: bars(merged, sh.slots), stepSec: sh.stepSec };
    version();
    const namespaced = !("usage" in tile.src) && tile.src.namespaced;
    return { bars: bars(historyOf(historyKey(cluster, namespaced ? ns : "", tile.id)), SAMPLES), stepSec: SAMPLE_MS / 1000 };
  };

  const usageSeries = (tile: Tile): { bars: UsageBar[]; stepSec: number; now: number | null } => {
    const key = "usage" in tile.src ? tile.src.usage : "cpu";
    const live = env.usageHistory().map((u) => u[key]);
    const liveNow = live.at(-1) ?? null;
    const sh = serverHist();
    const srvRaw = tile.id === "cpu" ? sh?.usage?.cpu : sh?.usage?.memory;
    if (srvRaw && srvRaw.length > 0 && sh) {
      const merged = srvRaw.slice();
      if (liveNow !== null && Number.isFinite(liveNow)) merged[merged.length - 1] = liveNow;
      const list = usageSlots(merged, sh.slots);
      const lastKnown = [...list].reverse().find((b) => !b.missing);
      return { bars: list, stepSec: sh.stepSec, now: liveNow ?? (lastKnown ? lastKnown.pct : null) };
    }
    const list = usageBars(live, SAMPLES);
    return { bars: list, stepSec: SAMPLE_MS / 1000, now: liveNow ?? (list.length > 0 ? list.at(-1)!.pct : null) };
  };

  return (
    <Frame title={{ name: "Pulses", scope: scopeOf(ns), namespaced: true, count: range() }}>
      <div class="pulses-bar">
        <div class="pulses-ranges" role="group" aria-label="Time range">
          <span class="pulses-range-lbl">range (t):</span>
          <For each={PULSE_RANGES}>
            {(r) => (
              <button
                type="button"
                class="pulses-range"
                classList={{ active: range() === r }}
                aria-pressed={range() === r}
                data-range={r}
                tabindex="-1"
                title={`Show the last ${r} (t cycles)`}
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => pickRange(r)}
              >
                {r}
              </button>
            )}
          </For>
        </div>
        <button type="button" class="pulses-ns" id="pulses-ns" aria-haspopup="dialog" title="Choose the namespace (n)" onClick={openPicker}>
          ns: <b>{scopeOf(ns) ?? "all"}</b> ▾
        </button>
      </div>
      <div
        ref={grid}
        id="main-grid"
        class="pulses-grid"
        tabindex="0"
        role="group"
        aria-label="Cluster pulses"
        style={{ "grid-template-columns": `repeat(${cols()}, minmax(0, 1fr))` }}
      >
        <For each={TILES}>
          {(tile) => (
            <TileBox
              tile={tile}
              selected={sel() === tile.n}
              snap={snaps.get(tile.id)}
              slowWait={wait.slow() ? wait.elapsed() : 0}
              counts={() => countSeries(tile)}
              usage={() => usageSeries(tile)}
              onSelect={() => setSel(tile.n)}
              onOpen={() => open(tile.n)}
            />
          )}
        </For>
      </div>
      <Show when={picking()}>
        <NsPicker names={names()} favs={favourites()} all={namespaceLimit() === null && restrictedNamespaces(env.me?.access) === null} current={nsValue} onPick={pickNs} onClose={closePicker} />
      </Show>
    </Frame>
  );
}

function TileBox(props: {
  tile: Tile;
  selected: boolean;
  snap?: Accessor<Snap>;
  slowWait?: number;
  counts: () => { bars: Bar[]; stepSec: number };
  usage: () => { bars: UsageBar[]; stepSec: number; now: number | null };
  onSelect: () => void;
  onOpen: () => void;
}): JSX.Element {
  const [hi, setHi] = createSignal<number | null>(null);
  const [pt, setPt] = createSignal<CursorPt | null>(null);
  const isUsage = "usage" in props.tile.src;
  const countData = () => (isUsage ? { bars: [] as Bar[], stepSec: SAMPLE_MS / 1000 } : props.counts());
  const usageData = () => (isUsage ? props.usage() : { bars: [] as UsageBar[], stepSec: SAMPLE_MS / 1000, now: null as number | null });
  const status = (): Snap["status"] => (isUsage ? (usageData().bars.length > 0 ? "ok" : "na") : (props.snap?.().status ?? "na"));
  const spanText = () => {
    if (status() !== "ok") return "";
    if (isUsage) return usageSummary(usageData().bars, usageData().stepSec);
    return countSummary(countData().bars, countData().stepSec, props.tile.words);
  };
  const tip = () => {
    const i = hi();
    if (i === null || status() !== "ok") return "";
    if (isUsage) {
      const { bars: list, stepSec } = usageData();
      const b = list[i];
      return b && !b.missing ? `${props.tile.title} ${Math.round(b.pct)}% · ${sampleAge(i, list.length, stepSec)}` : "";
    }
    const { bars: list, stepSec } = countData();
    const b = list[i];
    if (!b || b.missing) return "";
    const [wOk, wBad] = props.tile.words ? props.tile.words.split(" / ") : ["ok", "bad"];
    return `${b.ok} ${wOk} / ${b.bad} ${wBad} · ${sampleAge(i, list.length, stepSec)}`;
  };
  const head = (): JSX.Element => {
    const s = props.snap?.();
    if (isUsage) {
      const now = usageData().now;
      return <>{now !== null ? <span class="pt-ok">{`${Math.round(now)}%`}</span> : "n/a"}</>;
    }
    if (!s || status() !== "ok") return <>{status() === "na" ? "n/a" : NOTES[status() as Exclude<TallyStatus, "ok">]}</>;
    return (
      <>
        <span class="pt-ok">{s.ok}</span>/<span class="pt-bad" classList={{ "pt-zero": s.bad === 0 }}>{s.bad}</span>
        <Show when={s.stale}>
          {" "}
          <span class="pt-stale">stale · retrying</span>
        </Show>
      </>
    );
  };
  const label = () => {
    const s = props.snap?.();
    if (isUsage) {
      const now = usageData().now;
      return `${props.tile.title}: ${now !== null ? `${Math.round(now)}%` : "n/a"}`;
    }
    return status() === "ok" && s ? `${props.tile.title}: ${s.ok} ${props.tile.words ? "normal" : "ok"}, ${s.bad} ${props.tile.words ? "warning" : "bad"}` : `${props.tile.title}: ${status()}`;
  };
  return (
    <div
      class="pt"
      classList={{ "pt-sel": props.selected }}
      role="button"
      aria-pressed={props.selected}
      aria-label={label()}
      data-tile={props.tile.id}
      tabindex="-1"
      onMouseDown={(e) => e.preventDefault()}
      onClick={props.onSelect}
      onDblClick={props.onOpen}
    >
      <div class="pt-head" title={props.tile.words ? `${props.tile.words}; click selects, double click opens` : "click selects, double click opens"}>
        <span class="pt-title">
          {props.tile.title} - <span class="pt-counts">{head()}</span>
        </span>
        <Show when={spanText()}>
          <span class="pt-span">{spanText()}</span>
        </Show>
      </div>
      <div
        class="pt-chart"
        aria-hidden="true"
        onMouseMove={(e) => setPt(cursorPt(e))}
        onMouseLeave={() => {
          setHi(null);
          setPt(null);
        }}
      >
        <Show
          when={status() === "ok"}
          fallback={
            <span class="pt-note" classList={{ "pt-note-err": status() === "error" }}>
              {isUsage
                ? "n/a: needs metrics-server and RBAC to read node metrics"
                : status() === "na"
                  ? "not served by this cluster"
                  : status() === "error"
                    ? visible(props.snap?.().message || "error")
                    : status() === "loading" && (props.slowWait ?? 0) > 0
                      ? `Waiting for the API server… (${props.slowWait}s)`
                      : NOTES[status() as Exclude<TallyStatus, "ok">]}
            </span>
          }
        >
          <Show
            when={isUsage}
            fallback={
              <For each={countData().bars}>
                {(b, i) => (
                  <span
                    class="pt-bar"
                    classList={{ "pt-bar-zero": !b.missing && b.total === 0, "pt-bar-gap": !!b.missing }}
                    style={{ height: b.missing ? "0%" : `${b.total * 100}%` }}
                    data-hot={!b.missing && hi() === i() ? "" : undefined}
                    onMouseEnter={(e) => {
                      if (b.missing) return;
                      setHi(i());
                      setPt(cursorPt(e));
                    }}
                  >
                    <Show when={!b.missing && b.ok > 0}>
                      <i class="b-ok" style={{ flex: `${b.ok} 1 0` }} />
                    </Show>
                    <Show when={!b.missing && b.bad > 0}>
                      <i class="b-bad" style={{ flex: `${b.bad} 1 0` }} />
                    </Show>
                  </span>
                )}
              </For>
            }
          >
            <For each={usageData().bars}>
              {(b, i) => (
                <span
                  class="pt-bar"
                  classList={{ "pt-bar-gap": !!b.missing }}
                  style={{ height: b.missing ? "0%" : `${b.pct}%` }}
                  data-hot={!b.missing && hi() === i() ? "" : undefined}
                  onMouseEnter={(e) => {
                    if (b.missing) return;
                    setHi(i());
                    setPt(cursorPt(e));
                  }}
                >
                  <Show when={!b.missing}>
                    <i class={`b-${b.level}`} style={{ flex: "1" }} />
                  </Show>
                </span>
              )}
            </For>
          </Show>
          <Show when={tip()}>
            <div class="pt-tip" role="status" style={pt() ? cursorTipStyle(pt()!, 200, 32) : undefined}>
              {tip()}
            </div>
          </Show>
        </Show>
      </div>
    </div>
  );
}
