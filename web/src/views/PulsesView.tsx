// :pulses, a dashboard of the state of the cluster: a tile per kind of object with its
// counts (healthy / unhealthy) and a small history of both, and CPU and memory. The counts
// come from the same table subscriptions the lists use, one per kind, and end with the view.

import { createEffect, createSignal, For, onCleanup, onMount, Show, type Accessor, type JSX } from "solid-js";
import type { Binding } from "../keys";
import { getNamespaces } from "../api";
import { Frame } from "../components/Frame";
import { NsPicker } from "../components/NsPicker";
import { cursorPt, cursorTipStyle, type CursorPt } from "../components/cursorTip";
import { sampleAge } from "../components/pulse";
import { favourites, namespaceLimit } from "../favs";
import { ALL_NS, CLUSTER_NS, formatRoute, type Route } from "../router";
import {
  addSample,
  bars,
  gridColumns,
  historyKey,
  historyOf,
  moveTile,
  PULSES_RES,
  SAMPLE_MS,
  stepTile,
  Tally,
  TILES,
  usageBars,
  type Tile,
  type TallyStatus,
} from "../pulses";
import { focusGrid } from "./TableView";
import { scopeOf, useEnv, wireNs } from "./env";
import { visible } from "../text/visible";

interface Snap {
  ok: number;
  bad: number;
  status: TallyStatus | "na";
  message?: string;
}

const NOTES: Record<Exclude<TallyStatus, "ok">, string> = { loading: "loading…", noaccess: "no access", error: "error" };

export function PulsesView(props: { route: Route }): JSX.Element {
  const env = useEnv();
  const ns = props.route.ns;
  const cluster = env.router.cluster();
  const path = formatRoute(props.route);
  const [sel, setSel] = createSignal(Math.min(Math.max(Number(env.recallCursor(path)?.name) || 0, 0), TILES.length - 1));
  /** Bumped when a history gets a sample. */
  const [version, setVersion] = createSignal(0);
  const [width, setWidth] = createSignal(1200);
  let grid!: HTMLDivElement;
  // The namespace picker: the names are read when it opens (undefined: reading; null: not allowed).
  const [picking, setPicking] = createSignal(false);
  const [names, setNames] = createSignal<string[] | null | undefined>(undefined);
  const nsValue = ns === ALL_NS ? "" : ns;
  function openPicker() {
    setNames(undefined);
    setPicking(true);
    getNamespaces().then(setNames, () => setNames(null));
  }
  function closePicker() {
    setPicking(false);
    focusGrid();
  }
  function pickNs(v: string) {
    setPicking(false);
    if (v === nsValue) return focusGrid();
    env.router.navigate({ ns: v === "" ? ALL_NS : v, resource: PULSES_RES });
  }

  // One subscription per kind, namespaced ones in the namespace of the route.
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
      setSnap({ ok: tally.ok, bad: tally.bad, status: tally.status, message: tally.error?.message });
      // The first answer is the first sample, so a tile does not wait 15 s for its chart.
      if (!sampled && tally.status === "ok") {
        sampled = true;
        if (historyOf(key).length === 0) sample(entry);
      }
    });
    onCleanup(unsub);
  }
  const timer = setInterval(() => {
    for (const t of tallies) if (t.tally.status === "ok") sample(t);
  }, SAMPLE_MS);
  onCleanup(() => clearInterval(timer));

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
      case "pulseJump":
        return open(Number(e.key));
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
      case "escape":
        return env.back();
    }
  }

  createEffect(() => {
    env.setView({
      ctxs: ["global", "nav", "pulses"],
      labels: { select: "Open" },
      helpTitle: "Pulses",
      act,
      numHints: TILES.map((t) => ({ key: String(t.n), label: t.title, num: true, press: String(t.n), active: sel() === t.n })),
    });
  });

  return (
    <Frame title={{ name: "Pulses", scope: scopeOf(ns) }}>
      <div class="pulses-bar">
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
              history={() => {
                version();
                return historyOf(historyKey(cluster, "usage" in tile.src || !tile.src.namespaced ? "" : ns, tile.id));
              }}
              usage={() => ("usage" in tile.src ? env.usageHistory().map((u) => u[(tile.src as { usage: "cpu" | "mem" }).usage]) : [])}
              onSelect={() => setSel(tile.n)}
              onOpen={() => open(tile.n)}
            />
          )}
        </For>
      </div>
      <Show when={picking()}>
        <NsPicker names={names()} favs={favourites()} all={namespaceLimit() === null} current={nsValue} onPick={pickNs} onClose={closePicker} />
      </Show>
    </Frame>
  );
}

function TileBox(props: {
  tile: Tile;
  selected: boolean;
  snap?: Accessor<Snap>;
  history: () => ReturnType<typeof historyOf>;
  usage: () => (number | null)[];
  onSelect: () => void;
  onOpen: () => void;
}): JSX.Element {
  const [hi, setHi] = createSignal<number | null>(null);
  const [pt, setPt] = createSignal<CursorPt | null>(null);
  const isUsage = "usage" in props.tile.src;
  const barList = () => bars(props.history());
  const ub = () => usageBars(props.usage());
  const status = (): Snap["status"] => (isUsage ? (ub().length > 0 ? "ok" : "na") : (props.snap?.().status ?? "na"));
  const tip = () => {
    const i = hi();
    if (i === null || status() !== "ok") return "";
    if (isUsage) {
      const list = ub();
      const b = list[i];
      return b ? `${props.tile.title} ${Math.round(b.pct)}% · ${sampleAge(i, list.length, SAMPLE_MS / 1000)}` : "";
    }
    const list = barList();
    const b = list[i];
    if (!b) return "";
    const [wOk, wBad] = props.tile.words ? props.tile.words.split(" / ") : ["ok", "bad"];
    return `${b.ok} ${wOk} / ${b.bad} ${wBad} · ${sampleAge(i, list.length, SAMPLE_MS / 1000)}`;
  };
  const head = (): JSX.Element => {
    const s = props.snap?.();
    if (isUsage) return <>{ub().length > 0 ? <span class="pt-ok">{`${ub().at(-1)!.pct}%`}</span> : "n/a"}</>;
    if (!s || status() !== "ok") return <>{status() === "na" ? "n/a" : NOTES[status() as Exclude<TallyStatus, "ok">]}</>;
    return (
      <>
        <span class="pt-ok">{s.ok}</span>/<span class="pt-bad" classList={{ "pt-zero": s.bad === 0 }}>{s.bad}</span>
      </>
    );
  };
  const label = () => {
    const s = props.snap?.();
    if (isUsage) return `${props.tile.title}: ${ub().length > 0 ? `${ub().at(-1)!.pct}%` : "n/a"}`;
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
        <span class="pt-num">{props.tile.n}</span>
        <span class="pt-title">
          {props.tile.title} - <span class="pt-counts">{head()}</span>
        </span>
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
              {isUsage ? "n/a: needs metrics-server and RBAC to read node metrics" : status() === "na" ? "not served by this cluster" : status() === "error" ? visible(props.snap?.().message || "error") : NOTES[status() as Exclude<TallyStatus, "ok">]}
            </span>
          }
        >
          <Show
            when={isUsage}
            fallback={
              <For each={barList()}>
                {(b, i) => (
                  <span
                    class="pt-bar"
                    classList={{ "pt-bar-zero": b.total === 0 }}
                    style={{ height: `${b.total * 100}%` }}
                    data-hot={hi() === i() ? "" : undefined}
                    onMouseEnter={(e) => {
                      setHi(i());
                      setPt(cursorPt(e));
                    }}
                  >
                    <Show when={b.ok > 0}>
                      <i class="b-ok" style={{ flex: `${b.ok} 1 0` }} />
                    </Show>
                    <Show when={b.bad > 0}>
                      <i class="b-bad" style={{ flex: `${b.bad} 1 0` }} />
                    </Show>
                  </span>
                )}
              </For>
            }
          >
            <For each={ub()}>
              {(b, i) => (
                <span
                  class="pt-bar"
                  style={{ height: `${b.pct}%` }}
                  data-hot={hi() === i() ? "" : undefined}
                  onMouseEnter={(e) => {
                    setHi(i());
                    setPt(cursorPt(e));
                  }}
                >
                  <i class={`b-${b.level}`} style={{ flex: "1" }} />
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
