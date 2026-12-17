// Admin > Statistics: what the assistant, the logins, the audited actions and the security events did over the last
// 24 hours, 7 or 30 days, as tiles and charts. The numbers come from GET /api/admin/stats (counts
// and durations only, kept by the server in hourly buckets). Keys: d 24h, w 7d, m 30d, r read again.

import { createEffect, createMemo, createSignal, For, on, onCleanup, onMount, Show, type JSX } from "solid-js";
import { errorText, isSuperAdmin } from "../api";
import { Banner, Frame } from "../components/Frame";
import type { Binding } from "../keys";
import { adminRoute } from "../admin";
import { auditWindow, presetAuditFilter, type AuditPreset } from "../adminAudit";
import { presetSettingFocus } from "../adminSettings";
import { profileRoute } from "../profile";
import { chartZone, fmtCost, fmtCount, fmtDuration, fmtMs, fmtPct, fmtWhen } from "../stats/chart";
import { DEFAULT_RANGE, getStats, isEmpty, RANGES, type Range, type StatsView, storeNote } from "../stats/api";
import { BarChart, BarList, LineChart, ShareBar } from "../stats/charts";
import { currentTimezone, isUtcOverride, timezoneBadgeLabel, timezoneOffsetLabel, toggleUtcOverride } from "../timezone";
import { useEnv } from "./env";
import "../stats/stats.css";

const REFRESH_MS = 30_000;

const RANGE_META: Record<Range, { key: string; title: string }> = {
  "24h": { key: "d", title: "Last 24 hours (d)" },
  "7d": { key: "w", title: "Last 7 days (w)" },
  "30d": { key: "m", title: "Last 30 days (m)" },
};

/** The colours of the outcomes of a turn, in the order of the bar. */
const OUTCOMES: { key: string; label: string; color: string }[] = [
  { key: "done", label: "done", color: "var(--on)" },
  { key: "stopped", label: "stopped", color: "var(--dim)" },
  { key: "limit", label: "cut off at the limit", color: "var(--pending)" },
  { key: "blocked", label: "blocked by the guard", color: "var(--kill)" },
  { key: "policy", label: "refused by policy", color: "var(--filter)" },
  { key: "failed", label: "failed", color: "var(--error)" },
];

const PROPOSALS: { key: string; label: string; color: string }[] = [
  { key: "done", label: "confirmed", color: "var(--on)" },
  { key: "rejected", label: "rejected", color: "var(--dim)" },
  { key: "expired", label: "expired", color: "var(--pending)" },
  { key: "failed", label: "failed", color: "var(--error)" },
];

const REFUSED: Record<string, string> = { forbidden: "forbidden", protected: "protected namespace", rate_limited: "rate limited", feature_disabled: "feature off" };

/** The kinds of security events, in the order of the groups of the chart. */
const SEC_GROUPS: { key: string; label: string; color: string; kinds: Record<string, string> }[] = [
  { key: "guess", label: "credential guessing", color: "var(--error)", kinds: { failed_login: "failed login", failed_2fa: "failed 2FA", lockout: "lockout or limit" } },
  { key: "reach", label: "overreach", color: "var(--pending)", kinds: { protected: "protected namespace", forbidden: "forbidden", feature_denied: "feature off" } },
  { key: "odd", label: "abnormal requests", color: "var(--filter)", kinds: { csrf: "bad CSRF token", bad_origin: "foreign origin", bad_session: "dead session", ws_refused: "WebSocket refused", bad_body: "malformed body" } },
  { key: "harm", label: "sabotage and AI", color: "var(--kill)", kinds: { mass_destructive: "mass destructive", ai_misuse: "AI misuse" } },
];

/**
 * Where the page was when a row opened the audit log: back (Esc or the browser) comes to the
 * same range, numbers, scroll position and row instead of the top of a page that loads again.
 */
interface StatsReturn {
  range: Range;
  zone: string;
  view: StatsView | null;
  scroll: number;
  /** The row clicked: "<list label>\u0000<name>". */
  picked: string;
  at: number;
}

let saved: StatsReturn | null = null;
/** A return older than this opens the page fresh. */
const RETURN_MS = 30 * 60_000;

/** The place kept when a row opened the audit log, once; null when there is none or it is stale. */
export function takeStatsReturn(now = Date.now()): StatsReturn | null {
  const s = saved;
  saved = null;
  return s && now - s.at < RETURN_MS && s.zone === chartZone() ? s : null;
}

export const pickedKey = (list: string, name: string) => `${list}\u0000${name}`;

const secLabel = (kind: string) => SEC_GROUPS.map((g) => g.kinds[kind]).find(Boolean) ?? kind;

function Tile(props: { label: string; value: string; sub?: string; tone?: "ok" | "warn" | "err"; note?: string; id?: string }): JSX.Element {
  return (
    <div class="st-tile" classList={{ [`st-${props.tone}`]: !!props.tone }} id={props.id}>
      <div class="st-tile-label">{props.label}</div>
      <div class="st-tile-value">{props.value}</div>
      <Show when={props.sub}>
        <div class="st-tile-sub">{props.sub}</div>
      </Show>
      <Show when={props.note}>
        <div class="st-tile-note">{props.note}</div>
      </Show>
    </div>
  );
}

function Panel(props: { title: string; sub?: string; wide?: boolean; children: JSX.Element }): JSX.Element {
  return (
    <section class="st-panel" classList={{ "st-wide": props.wide }} aria-label={props.title}>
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

export function StatsSection(): JSX.Element {
  const env = useEnv();
  const back = takeStatsReturn();
  const [range, setRange] = createSignal<Range>(back?.range ?? DEFAULT_RANGE);
  const [view, setView] = createSignal<StatsView | null>(back?.view ?? null);
  /** The row that opened the audit log, marked when the page comes back. */
  const [picked, setPicked] = createSignal(back?.picked ?? "");
  const [err, setErr] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  let root!: HTMLDivElement;
  let seq = 0;

  async function load(r: Range, background = false) {
    const mine = ++seq;
    if (!background) setBusy(true);
    try {
      const v = await getStats(r, { background });
      if (mine !== seq) return;
      setView(v);
      setErr("");
    } catch (e) {
      if (mine === seq) setErr(errorText(e));
    } finally {
      if (mine === seq) setBusy(false);
    }
  }

  function pick(r: Range) {
    if (r === range() && view()) return;
    setRange(r);
    setView(null);
    void load(r);
  }

  onMount(() => {
    // Coming back from the audit log: the numbers shown before stay while they are read again.
    void load(range(), !!back?.view);
    const t = setInterval(() => void load(range(), true), REFRESH_MS);
    onCleanup(() => clearInterval(t));
    if (back) restoreScroll(back);
  });

  /** Scrolls to where the page was and puts the focus on the row clicked. */
  function restoreScroll(b: StatsReturn) {
    const go = () => {
      if (!root) return;
      root.scrollTop = b.scroll;
      const row = typeof root.querySelector === "function" ? root.querySelector<HTMLElement>("[data-picked]") : null;
      row?.focus?.({ preventScroll: true });
    };
    if (typeof requestAnimationFrame === "function") requestAnimationFrame(go);
    else queueMicrotask(go);
  }

  // A day of the series is a day of the timezone picked in k9w: another one reads again.
  const zone = createMemo(chartZone);
  createEffect(
    on(
      zone,
      () => {
        setView(null);
        void load(range());
      },
      { defer: true },
    ),
  );

  function act(b: Binding) {
    switch (b.action) {
      case "statsDay":
        return pick("24h");
      case "statsWeek":
        return pick("7d");
      case "statsMonth":
        return pick("30d");
      case "statsRefresh":
        return void load(range());
      case "escape":
        return env.back();
      case "down":
        return void root?.scrollBy({ top: 48 });
      case "up":
        return void root?.scrollBy({ top: -48 });
      case "pageDown":
        return void root?.scrollBy({ top: root.clientHeight * 0.9 });
      case "pageUp":
        return void root?.scrollBy({ top: -root.clientHeight * 0.9 });
      case "top":
        return void root?.scrollTo({ top: 0 });
      case "bottom":
        return void root?.scrollTo({ top: root.scrollHeight });
    }
  }

  createEffect(() => env.setView({ ctxs: ["global", "nav", "stats"], labels: {}, helpTitle: "Statistics", act }));

  const v = () => view();
  const times = () => v()?.points.map((p) => p.t) ?? [];
  const step = () => v()?.step ?? "day";
  const series = (f: (p: StatsView["points"][number]) => number) => v()?.points.map(f) ?? [];
  const o = (k: string) => v()?.totals.outcomes[k] ?? 0;
  const sec = () => v()!.security;
  const flagged = () => sec().ips.filter((r) => r.flagged).length + sec().users.filter((r) => r.flagged).length;
  const secRows = (rows: StatsView["security"]["ips"]) => rows.map((r) => ({ name: r.name, value: r.count, text: String(r.count), flagged: r.flagged, sub: r.flagged ? "flagged" : undefined }));
  /** Opens the audit log on the events a card counted: the same name and the same window. */
  function openAudit(list: string, filter: AuditPreset) {
    const x = v();
    const key = pickedKey(list, filter.ip ?? filter.user ?? "");
    setPicked(key);
    saved = { range: range(), zone: chartZone(), view: x, scroll: root?.scrollTop ?? 0, picked: key, at: Date.now() };
    presetAuditFilter({ ...filter, ...(x ? auditWindow(x.from, x.to) : {}) });
    env.router.navigate(adminRoute("audit"));
  }
  const pickedName = (list: string) => {
    const [l, name] = picked().split("\u0000");
    return l === list ? name : undefined;
  };
  const t = () => v()!.totals;
  const tzNote = () =>
    isUtcOverride()
      ? "times are UTC (override)"
      : currentTimezone()
        ? `times are ${currentTimezone()} (${timezoneOffsetLabel(currentTimezone())})`
        : step() === "day"
          ? "times are UTC (daily buckets)"
          : "times are UTC";
  const costNote = () => {
    const x = v()!;
    if (!x.priced) return "no price set";
    return x.unpricedTokens > 0 ? `${fmtCount(x.unpricedTokens)} tokens without a price left out` : "estimate";
  };

  return (
    <Frame title={{ name: "Statistics", scope: range() }} class="st-frame">
      <div class="st-bar" role="group" aria-label="Range">
        <For each={RANGES}>
          {(r) => (
            <button type="button" class="tool st-range" classList={{ active: range() === r }} aria-pressed={range() === r} onMouseDown={(e) => e.preventDefault()} onClick={() => pick(r)} title={RANGE_META[r].title}>
              {r} ({RANGE_META[r].key})
            </button>
          )}
        </For>
        <button type="button" class="tool st-refresh" onMouseDown={(e) => e.preventDefault()} onClick={() => void load(range())} disabled={busy()} title="Read the numbers again (r)">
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
        <button
          type="button"
          class="linklike st-utc"
          title="Change display timezone in Profile → Preferences"
          onMouseDown={(e) => e.preventDefault()}
          onClick={() => env.router.navigate(profileRoute("preferences"))}
        >
          {tzNote()}
        </button>
      </div>
      <div
        id="stats-root"
        ref={(el) => {
          root = el;
          // The section takes the focus when it opens, unless a dialog or the sidebar has it.
          queueMicrotask(() => !document.querySelector("[data-modal]") && !document.activeElement?.closest(".admin-side") && el.focus({ preventScroll: true }));
        }}
        class="st" tabindex="0" role="region" aria-label="Statistics" aria-busy={busy()}>
        <Show when={err()}>
          <Banner level="err">{err()}</Banner>
        </Show>
        <Show when={!v() && !err()}>
          <Banner level="info">Loading the statistics…</Banner>
        </Show>
        <Show when={v()}>
          <p class="st-note" role="note" id="stats-note">
            <span aria-hidden="true">ⓘ </span>
            {storeNote(v()!, fmtWhen(v()!.since, "hour"))}
          </p>
          <Show when={isEmpty(v()!)}>
            <p class="st-empty" id="stats-empty">
              No data yet: the numbers appear as people use k9w.
            </p>
          </Show>

          <div class="st-tiles" id="stats-tiles" role="group" aria-label="Key numbers">
            <Tile id="st-questions" label="Questions" value={fmtCount(t().questions)} sub={`${fmtCount(t().turns)} turns`} />
            <Tile id="st-tokens" label="Tokens in / out" value={`${fmtCount(t().tokensIn)} / ${fmtCount(t().tokensOut)}`} />
            <Tile id="st-cost" label="Est. cost" value={v()!.priced ? fmtCost(t().cost) : "-"} sub="estimate, USD" note={costNote()} />
            <Tile id="st-p95" label="Turn time p95" value={fmtMs(t().p95)} sub={`p50 ${fmtMs(t().p50)}`} />
            <Tile id="st-errors" label="Error rate" value={fmtPct(t().errorRate)} sub="failed turns" tone={t().errorRate >= 0.1 ? "err" : t().errorRate > 0 ? "warn" : undefined} />
            <Tile id="st-logins" label="Logins" value={`${fmtCount(t().loginsOk)} ok`} sub={`${fmtCount(t().loginsFailed)} failed`} tone={t().loginsFailed > t().loginsOk && t().loginsFailed > 0 ? "warn" : undefined} />
            <Tile id="st-sessions" label="Active sessions" value={String(t().activeSessions)} sub="now" />
            <Show when={!v()!.clusters}>
              <Tile id="st-use" label="Avg use / user" value={fmtDuration(v()!.use.avgPerUser)} sub={v()!.use.activeUsers > 0 ? `per active day ${fmtDuration(v()!.use.avgPerDay)}` : "no use yet"} />
              <Tile id="st-security" label="Security events" value={fmtCount(sec().total)} sub={sec().flagged ? `${flagged()} flagged` : "nothing flagged"} tone={sec().flagged ? "err" : undefined} />
            </Show>
          </div>

          <Show when={v()!.clusters}>
            {(cs) => (
              <p class="st-note" role="note" id="stats-scope">
                Counted from the audit events of {cs().join(", ")} (the clusters you administer). Sign-ins, sessions and the assistant name no cluster: they are for members of k9w:super-admin.
              </p>
            )}
          </Show>
          <Show when={!v()!.ai && !v()!.clusters}>
            <p class="st-note">
              The assistant is off on this server: the AI numbers stay empty.
              <Show when={env.me?.inCluster}>
                {" "}
                Enable <code>ai.enabled=true</code> in Helm values if not yet initialized.
              </Show>
              <Show when={!!env.me && isSuperAdmin(env.me)}>
                {" "}
                <button
                  type="button"
                  class="btn banner-jump"
                  onClick={() => {
                    presetSettingFocus("feature-ai");
                    env.router.navigate(adminRoute("server"));
                  }}
                >
                  {env.me.inCluster ? "Inspect Server > feature-ai" : "Open Server > feature-ai"}
                </button>
              </Show>
            </p>
          </Show>

          <h2 class="st-h">AI usage</h2>
          <div class="st-grid">
            <Panel title="Tokens" sub="input and output">
              <BarChart
                label="Tokens"
                times={times()}
                step={step()}
                fmt={fmtCount}
                series={[
                  { key: "in", label: "input", color: "var(--title)", values: series((p) => p.tokensIn) },
                  { key: "out", label: "output", color: "var(--menu-num)", values: series((p) => p.tokensOut) },
                ]}
              />
            </Panel>
            <Panel title="Questions">
              <BarChart label="Questions" times={times()} step={step()} fmt={fmtCount} series={[{ key: "q", label: "questions", color: "var(--on)", values: series((p) => p.questions) }]} />
            </Panel>
            <Panel title="Top users" sub="by tokens">
              <BarList
                label="Top users"
                color="var(--title)"
                rows={v()!.top.users.map((u) => ({ name: u.name, value: u.tokensIn + u.tokensOut, text: fmtCount(u.tokensIn + u.tokensOut), sub: `${u.questions} q${v()!.priced ? ` · ${fmtCost(u.cost)}` : ""}` }))}
              />
            </Panel>
            <Panel title="Models" sub="by tokens">
              <BarList
                label="Models"
                color="var(--menu-num)"
                rows={v()!.top.models.map((u) => ({ name: u.name, value: u.tokensIn + u.tokensOut, text: fmtCount(u.tokensIn + u.tokensOut), sub: `${u.questions} q${v()!.priced ? ` · ${fmtCost(u.cost)}` : ""}` }))}
              />
            </Panel>
            <Panel title="Estimated cost" sub="estimate from the prices set per model (AI section)" wide>
              <Show
                when={v()!.priced}
                fallback={
                  <p class="sc-empty">
                    No price set: enter USD per 1M input and output tokens for a model in Admin &gt; AI &gt; Models.
                    <Show when={!!env.me && isSuperAdmin(env.me) && env.router?.navigate}>
                      {" "}
                      <button
                        type="button"
                        class="btn banner-jump"
                        onClick={() => env.router.navigate(adminRoute("ai"))}
                      >
                        Open AI →
                      </button>
                    </Show>
                  </p>
                }
              >
                <BarChart label="Estimated cost" times={times()} step={step()} fmt={fmtCost} series={[{ key: "cost", label: "estimated cost (USD)", color: "var(--pending)", values: series((p) => p.cost) }]} />
              </Show>
            </Panel>
          </div>

          <h2 class="st-h">AI quality and speed</h2>
          <div class="st-grid">
            <Panel title="Turn time" sub="p50 and p95">
              <LineChart
                label="Turn time"
                times={times()}
                step={step()}
                fmt={fmtMs}
                lines={[
                  { key: "p50", label: "p50", color: "var(--title)", values: v()!.points.map((p) => (p.turns > 0 ? p.p50 : null)) },
                  { key: "p95", label: "p95", color: "var(--menu-num)", values: v()!.points.map((p) => (p.turns > 0 ? p.p95 : null)) },
                ]}
              />
            </Panel>
            <Panel title="Outcomes of the turns">
              <ShareBar label="Outcomes" parts={OUTCOMES.map((x) => ({ ...x, value: o(x.key) }))} />
            </Panel>
            <Panel title="Tool calls" sub="by tool">
              <BarList label="Tool calls" color="var(--std)" rows={v()!.top.tools.map((x) => ({ name: x.name, value: x.count, text: String(x.count) }))} />
            </Panel>
            <Panel title="Proposals" sub="decisions on what the assistant proposed">
              <ShareBar
                label="Proposals"
                empty="no proposal decided yet"
                parts={PROPOSALS.map((x) => ({ ...x, value: v()!.top.proposals.find((c) => c.name === x.key)?.count ?? 0 }))}
              />
            </Panel>
          </div>

          <h2 class="st-h">System activity</h2>
          <div class="st-grid">
            <Panel title="Logins">
              <BarChart
                label="Logins"
                times={times()}
                step={step()}
                fmt={fmtCount}
                series={[
                  { key: "ok", label: "ok", color: "var(--on)", values: series((p) => p.loginsOk) },
                  { key: "failed", label: "failed", color: "var(--error)", values: series((p) => p.loginsFailed) },
                ]}
              />
            </Panel>
            <Panel title="Active sessions" sub="most seen in each step">
              <BarChart label="Active sessions" times={times()} step={step()} fmt={fmtCount} series={[{ key: "s", label: "sessions", color: "var(--title-hl)", values: series((p) => p.sessions) }]} />
            </Panel>
            <Show when={!v()!.clusters}>
              <Panel title="Time of use by user" sub="average per active day; total and sessions">
                <BarList
                  label="Time of use by user"
                  color="var(--on)"
                  empty="no use yet"
                  rows={v()!.use.users.map((u) => ({ name: u.name, value: u.seconds, text: fmtDuration(u.perDay), sub: `${fmtDuration(u.seconds)} · ${u.sessions} ${u.sessions === 1 ? "session" : "sessions"}` }))}
                />
              </Panel>
            </Show>
            <Panel title="Audited actions" sub="by kind">
              <BarList label="Audited actions" color="var(--pending)" rows={v()!.top.actions.map((x) => ({ name: x.name, value: x.count, text: String(x.count) }))} />
            </Panel>
            <Panel title="Refused requests">
              <BarList label="Refused requests" color="var(--error)" rows={v()!.top.refused.map((x) => ({ name: REFUSED[x.name] ?? x.name, value: x.count, text: String(x.count) }))} empty="nothing was refused" />
            </Panel>
          </div>

          <Show when={!v()!.clusters}>
            <h2 class="st-h">Security events</h2>
            <div class="st-grid">
              <Panel title="Security events over time" sub="likely attacks and sabotage" wide>
                <BarChart
                  label="Security events"
                  times={sec().points.map((p) => p.t)}
                  step={step()}
                  fmt={fmtCount}
                  series={SEC_GROUPS.map((g) => ({ key: g.key, label: g.label, color: g.color, values: sec().points.map((p) => Object.keys(g.kinds).reduce((a, k) => a + (p.kinds[k] ?? 0), 0)) }))}
                />
              </Panel>
              <Panel title="Security events by kind">
                <BarList label="Security events by kind" color="var(--pending)" empty="no security event" rows={sec().kinds.map((x) => ({ name: secLabel(x.name), value: x.count, text: String(x.count) }))} />
              </Panel>
              <Panel title="Top suspicious IPs" sub="click for the audit log">
                <BarList
                  label="Top suspicious IPs"
                  color="var(--pending)"
                  empty="no address to show"
                  rows={secRows(sec().ips)}
                  picked={pickedName("Top suspicious IPs")}
                  onPick={(ip) => openAudit("Top suspicious IPs", { ip })}
                />
              </Panel>
              <Panel title="Top suspicious users" sub="click for the audit log">
                <BarList
                  label="Top suspicious users"
                  color="var(--pending)"
                  empty="no user to show"
                  rows={secRows(sec().users)}
                  picked={pickedName("Top suspicious users")}
                  onPick={(user) => openAudit("Top suspicious users", { user })}
                />
              </Panel>
            </div>
          </Show>
        </Show>
      </div>
    </Frame>
  );
}
