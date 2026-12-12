// Profile > Statistics panel (:profile stats): the signed-in user's own activity counts
// over 24 hours, 7 days or 30 days from GET /api/auth/stats, reusing the tiles, charts and
// bar lists of Admin > Statistics. Loaded lazily as its own chunk.

import { createEffect, createMemo, createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { ApiError, errorText } from "../api";
import { Banner } from "../components/Frame";
import { RANGES, type Range } from "../stats/api";
import { fmtCount } from "../stats/chart";
import { BarChart, BarList } from "../stats/charts";
import { getUserStats, isUserStatsEmpty, userStatsNote, type UserStatPoint, type UserStatsView } from "../stats/userApi";
import { currentTimezone, isUtcOverride, timezoneBadgeLabel, timezoneOffsetLabel, toggleUtcOverride } from "../timezone";
import "../stats/stats.css";

const REFRESH_MS = 30_000;

const RANGE_META: Record<Range, { key: string; title: string }> = {
  "24h": { key: "d", title: "Last 24 hours (d)" },
  "7d": { key: "w", title: "Last 7 days (w)" },
  "30d": { key: "m", title: "Last 30 days (m)" },
};

function Tile(props: { label: string; value: string; sub?: string; tone?: "ok" | "warn" | "err"; id?: string }): JSX.Element {
  return (
    <div class="st-tile" classList={{ [`st-${props.tone}`]: !!props.tone }} id={props.id}>
      <div class="st-tile-label">{props.label}</div>
      <div class="st-tile-value">{props.value}</div>
      <Show when={props.sub}>
        <div class="st-tile-sub">{props.sub}</div>
      </Show>
    </div>
  );
}

function Panel(props: { title: string; sub?: string; children: JSX.Element }): JSX.Element {
  return (
    <section class="st-panel" aria-label={props.title}>
      <h3 class="st-panel-title">
        {props.title}
        <Show when={props.sub}>
          <span class="st-panel-sub"> {props.sub}</span>
        </Show>
      </h3>
      {props.children}
    </section>
  );
}

export interface ProfileStatsPanelProps {
  range: () => Range;
  onRange: (r: Range) => void;
  onOpenPreferences?: () => void;
  refreshRef?: (fn: () => void) => void;
  rootRef?: (fn: () => HTMLElement | undefined) => void;
}

export default function ProfileStatsPanel(props: ProfileStatsPanelProps): JSX.Element {
  const [view, setView] = createSignal<UserStatsView | null>(null);
  const [err, setErr] = createSignal("");
  const [unavailable, setUnavailable] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  let root: HTMLDivElement | undefined;
  let seq = 0;
  let alive = true;
  onCleanup(() => (alive = false));

  async function load(r: Range, background = false) {
    const mine = ++seq;
    if (!background) {
      setBusy(true);
      setUnavailable(false);
    }
    try {
      const v = await getUserStats(r, { background });
      if (!alive || mine !== seq) return;
      setView(v);
      setErr("");
      setUnavailable(false);
    } catch (e) {
      if (!alive || mine !== seq) return;
      if (e instanceof ApiError && (e.status === 501 || e.code === "audit_unavailable")) {
        setUnavailable(true);
        setView(null);
        setErr("");
        return;
      }
      setErr(errorText(e));
    } finally {
      if (alive && mine === seq) setBusy(false);
    }
  }

  onMount(() => {
    props.refreshRef?.(() => void load(props.range()));
    props.rootRef?.(() => root);
    const t = setInterval(() => {
      if (!unavailable()) void load(props.range(), true);
    }, REFRESH_MS);
    onCleanup(() => clearInterval(t));
  });

  createEffect(() => {
    const r = props.range();
    setView(null);
    void load(r);
  });

  const v = () => view();
  const times = () => v()?.points.map((p) => p.t) ?? [];
  const step = () => v()?.step ?? "day";
  const series = (f: (p: UserStatPoint) => number) => v()?.points.map(f) ?? [];
  const t = () => v()!.totals;

  // Read timezone signals so labels and source note update immediately when timezone changes.
  const tzTick = createMemo(() => `${currentTimezone()}|${isUtcOverride()}`);
  const sourceNote = createMemo(() => {
    tzTick();
    const cur = v();
    return cur ? userStatsNote(cur) : "";
  });
  const tzNote = () =>
    isUtcOverride()
      ? "times are UTC (override)"
      : currentTimezone()
        ? `times are ${currentTimezone()} (${timezoneOffsetLabel(currentTimezone())})`
        : step() === "day"
          ? "times are UTC (daily buckets)"
          : "times are UTC";

  return (
    <>
      <Show when={!unavailable()}>
        <div class="st-bar" role="group" aria-label="Range">
          <For each={RANGES}>
            {(r) => (
              <button
                type="button"
                class="tool st-range"
                classList={{ active: props.range() === r }}
                aria-pressed={props.range() === r}
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => props.onRange(r)}
                title={RANGE_META[r].title}
              >
                {r} ({RANGE_META[r].key})
              </button>
            )}
          </For>
          <button
            type="button"
            class="tool st-refresh"
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => void load(props.range())}
            disabled={busy()}
            title="Read the numbers again (r)"
          >
            refresh (r)
          </button>
          <button
            type="button"
            class="tool st-tz-toggle"
            classList={{ active: isUtcOverride() }}
            aria-pressed={isUtcOverride()}
            title={isUtcOverride() ? "Temporary UTC override active — click to restore configured timezone" : "Click to toggle temporary UTC comparison"}
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => toggleUtcOverride()}
          >
            tz: {timezoneBadgeLabel()}
          </button>
          <Show when={props.onOpenPreferences}>
            <button
              type="button"
              class="linklike st-utc"
              title="Change display timezone in Profile → Preferences"
              onMouseDown={(e) => e.preventDefault()}
              onClick={() => props.onOpenPreferences?.()}
            >
              {tzNote()}
            </button>
          </Show>
        </div>
      </Show>

      <div
        id="profile-content"
        ref={(el) => {
          root = el;
          queueMicrotask(() => !document.querySelector("[data-modal]") && !document.activeElement?.closest?.(".admin-side") && el.focus?.({ preventScroll: true }));
        }}
        class="st"
        tabindex="0"
        role="region"
        aria-label="Statistics"
        aria-busy={busy()}
      >
        <Show when={unavailable()}>
          <div class="auth-notice" role="status">
            Activity statistics are not kept on this server.
          </div>
        </Show>
        <Show when={err()}>
          <Banner level="err">{err()}</Banner>
        </Show>
        <Show when={!unavailable() && !v() && !err()}>
          <Banner level="info">Loading your statistics…</Banner>
        </Show>
        <Show when={v()}>
          <p class="st-note" role="note" id="prof-stats-note">
            <span aria-hidden="true">ⓘ </span>
            {sourceNote()}
          </p>
          <Show when={isUserStatsEmpty(v()!)}>
            <p class="st-empty" id="prof-stats-empty">
              no activity recorded in this period.
            </p>
          </Show>

          <div class="st-tiles" id="prof-stats-tiles" role="group" aria-label="Your activity summary">
            <Tile
              id="pst-logins"
              label="Sign-ins"
              value={`${fmtCount(t().loginsOk)} ok`}
              sub={`${fmtCount(t().loginsFailed)} failed`}
              tone={t().loginsFailed > t().loginsOk && t().loginsFailed > 0 ? "warn" : undefined}
            />
            <Tile
              id="pst-writes"
              label="Writes"
              value={fmtCount(t().writes)}
              sub={v()!.writes.length > 0 ? `${v()!.writes.length} ${v()!.writes.length === 1 ? "kind" : "kinds"}` : "changes"}
            />
            <Tile id="pst-secrets" label="Secret reveals" value={fmtCount(t().secretReveals)} />
            <Tile id="pst-execs" label="Shells / exec" value={fmtCount(t().execs)} />
            <Tile id="pst-pf" label="Port forwards" value={fmtCount(t().portForwards)} />
            <Tile id="pst-ai" label="AI questions" value={fmtCount(t().aiQuestions)} />
            <Show when={t().refused > 0}>
              <Tile id="pst-refused" label="Refused" value={fmtCount(t().refused)} sub="denied actions" tone="warn" />
            </Show>
          </div>

          <h2 class="st-h">Activity over time</h2>
          <div class="st-grid">
            <Panel title="Activity" sub={step() === "hour" ? "per hour" : "per day"}>
              <BarChart
                label="Activity over time"
                times={times()}
                step={step()}
                fmt={fmtCount}
                series={[
                  { key: "writes", label: "writes", color: "var(--pending)", values: series((p) => p.writes) },
                  { key: "secrets", label: "secret reveals", color: "var(--kill)", values: series((p) => p.secretReveals) },
                  { key: "execs", label: "shells / exec", color: "var(--title)", values: series((p) => p.execs) },
                  { key: "pf", label: "port forwards", color: "var(--menu-num)", values: series((p) => p.portForwards) },
                  { key: "ai", label: "AI questions", color: "var(--on)", values: series((p) => p.aiQuestions) },
                ]}
              />
            </Panel>
          </div>

          <h2 class="st-h">Breakdown</h2>
          <div class="st-grid">
            <Panel title="Sign-ins" sub="ok and failed">
              <BarChart
                label="Sign-ins"
                times={times()}
                step={step()}
                fmt={fmtCount}
                series={[
                  { key: "ok", label: "ok", color: "var(--on)", values: series((p) => p.loginsOk) },
                  { key: "failed", label: "failed", color: "var(--error)", values: series((p) => p.loginsFailed) },
                ]}
              />
            </Panel>
            <Panel title="Writes by kind" sub="apply, delete, scale, restart…">
              <BarList
                label="Writes by kind"
                color="var(--pending)"
                empty="no writes in this period"
                rows={v()!.writes.map((x) => ({ name: x.name, value: x.count, text: String(x.count) }))}
              />
            </Panel>
          </div>
        </Show>
      </div>
    </>
  );
}
