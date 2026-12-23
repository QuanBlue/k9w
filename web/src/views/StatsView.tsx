// Admin > Statistics: what the assistant, the logins, the audited actions and the security events did over the last
// 24 hours, 7 or 30 days. Three tabs, each with its own address: Overview (tiles and charts for all of k9w, from
// GET /api/admin/stats: counts and durations only, kept by the server in hourly buckets), Users and Refused.
// The range and the timezone are shared. Keys: d 24h, w 7d, m 30d, r read again, [ ] the tabs.

import { createEffect, createMemo, createSignal, For, on, onCleanup, onMount, Show, type JSX } from "solid-js";
import { errorText, isSuperAdmin } from "../api";
import { Banner, Frame } from "../components/Frame";
import type { Binding } from "../keys";
import { adminRoute } from "../admin";
import { auditWindow, presetAuditFilter, type AuditPreset } from "../adminAudit";
import { presetSettingFocus } from "../adminSettings";
import { profileRoute } from "../profile";
import { parseStatsAddr, statsRoute, type StatsAddr, type StatsTab } from "../statsAddr";
import { chartZone, fmtCost, fmtCount, fmtDuration, fmtMs, fmtPct, fmtWhen } from "../stats/chart";
import { DEFAULT_RANGE, getStats, isEmpty, RANGES, type Range, type StatsView, storeNote } from "../stats/api";
import { BarChart, BarList, LineChart, ShareBar } from "../stats/charts";
import { OUTCOMES, Panel, PROPOSALS, REFUSED, SEC_GROUPS, secLabel, Tile, typeOfKind, type StatsReturn, type StatsShell, type TabKeys } from "../stats/parts";
import { currentTimezone, isUtcOverride, timezoneBadgeLabel, timezoneOffsetLabel, toggleUtcOverride } from "../timezone";
import { useEnv } from "./env";
import { StatsRefused } from "./StatsRefused";
import { StatsUser } from "./StatsUser";
import { StatsUsers } from "./StatsUsers";
import "../stats/stats.css";

const REFRESH_MS = 30_000;

const RANGE_META: Record<Range, { key: string; title: string }> = {
  "24h": { key: "d", title: "Last 24 hours (d)" },
  "7d": { key: "w", title: "Last 7 days (w)" },
  "30d": { key: "m", title: "Last 30 days (m)" },
};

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

const TABS: { id: StatsTab; title: string }[] = [
  { id: "overview", title: "Overview" },
  { id: "users", title: "Users" },
  { id: "refused", title: "Refused" },
];

export function StatsSection(): JSX.Element {
  const env = useEnv();
  let place = takeStatsReturn();
  const [range, setRange] = createSignal<Range>(place?.range ?? DEFAULT_RANGE);
  const [tick, setTick] = createSignal(0);
  const [busy, setBusy] = createSignal(false);
  const [keys, setKeys] = createSignal<TabKeys | null>(null);
  let root!: HTMLDivElement;
  // The address of the tab. A route that left the section keeps the last one: the page is about to go.
  const query = createMemo<string>((prev) => {
    const r = env.router?.route?.();
    return r?.resource === "admin" && r.name === "stats" ? (r.stats ?? "") : prev;
  }, "");
  const addr = createMemo<StatsAddr | undefined>(() => parseStatsAddr(query()));
  const tab = (): StatsTab => addr()?.tab ?? "overview";
  const userPage = () => (addr()?.tab === "users" ? addr()?.user : undefined);
  const zone = createMemo(chartZone);

  const shell: StatsShell = {
    range,
    tick,
    zone,
    root: () => root,
    setBusy,
    use(k) {
      setKeys(() => k);
      onCleanup(() => setKeys((cur) => (cur === k ? null : cur)));
    },
    go(to, how) {
      env.router.navigate(statsRoute(to), how === "tab" ? { keepStack: true } : how === "open" ? { child: true } : { replace: true });
    },
    keep: (p) => (place = p),
    take() {
      const p = place;
      place = null;
      return p;
    },
  };

  function pick(r: Range) {
    setRange(r);
  }
  const refresh = () => setTick((n) => n + 1);
  function openTab(t: StatsTab) {
    if (t === tab() && !userPage()) return;
    shell.go(t === "overview" ? undefined : { tab: t }, "tab");
  }
  createEffect(on(() => `${tab()} ${userPage() ?? ""}`, () => root && (root.scrollTop = 0), { defer: true }));

  function act(b: Binding, e: KeyboardEvent) {
    if (keys()?.act(b, e)) return;
    switch (b.action) {
      case "statsDay":
        return pick("24h");
      case "statsWeek":
        return pick("7d");
      case "statsMonth":
        return pick("30d");
      case "statsRefresh":
        return refresh();
      case "statsTab": {
        const i = TABS.findIndex((t) => t.id === tab()) + (e.key === "[" ? -1 : 1);
        return openTab(TABS[(i + TABS.length) % TABS.length]!.id);
      }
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

  createEffect(() =>
    env.setView({ ctxs: ["global", "nav", "stats", "statsTabs", ...(keys()?.ctxs ?? [])], labels: {}, helpTitle: "Statistics", act, filter: keys()?.filter }),
  );

  const tzNote = () =>
    isUtcOverride()
      ? "times are UTC (override)"
      : currentTimezone()
        ? `times are ${currentTimezone()} (${timezoneOffsetLabel(currentTimezone())})`
        : range() !== "24h"
          ? "times are UTC (daily buckets)"
          : "times are UTC";

  return (
    <Frame title={{ name: "Statistics", scope: range() }} class="st-frame">
      <div class="st-tabs" role="tablist" aria-label="Statistics tabs">
        <For each={TABS}>
          {(t) => (
            <button type="button" role="tab" class="tool st-tab" classList={{ active: tab() === t.id }} aria-selected={tab() === t.id} onMouseDown={(e) => e.preventDefault()} onClick={() => openTab(t.id)}>
              {t.title}
            </button>
          )}
        </For>
      </div>
      <div class="st-bar" role="group" aria-label="Range">
        <For each={RANGES}>
          {(r) => (
            <button type="button" class="tool st-range" classList={{ active: range() === r }} aria-pressed={range() === r} onMouseDown={(e) => e.preventDefault()} onClick={() => pick(r)} title={RANGE_META[r].title}>
              {r} ({RANGE_META[r].key})
            </button>
          )}
        </For>
        <button type="button" class="tool st-refresh" onMouseDown={(e) => e.preventDefault()} onClick={refresh} disabled={busy()} title="Read the numbers again (r)">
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
        <Show when={tab() === "overview"}>
          <StatsOverview shell={shell} />
        </Show>
        <Show when={tab() === "users" && !userPage()}>
          <StatsUsers shell={shell} />
        </Show>
        <Show when={userPage()} keyed>
          {(u) => <StatsUser shell={shell} user={u} />}
        </Show>
        <Show when={tab() === "refused"}>
          <StatsRefused shell={shell} addr={addr()!} />
        </Show>
      </div>
    </Frame>
  );
}

function StatsOverview(props: { shell: StatsShell }): JSX.Element {
  const env = useEnv();
  const shell = props.shell;
  const range = shell.range;
  const root = () => shell.root();
  const taken = shell.take();
  const back = taken && taken.range === range() ? taken : null;
  const [view, setView] = createSignal<StatsView | null>(back?.view ?? null);
  /** The row that left the page, marked when it comes back. */
  const [picked, setPicked] = createSignal(back?.picked ?? "");
  const [err, setErr] = createSignal("");
  let seq = 0;

  async function load(r: Range, background = false) {
    const mine = ++seq;
    if (!background) shell.setBusy(true);
    try {
      const v = await getStats(r, { background });
      if (mine !== seq) return;
      setView(v);
      setErr("");
    } catch (e) {
      if (mine === seq) setErr(errorText(e));
    } finally {
      if (mine === seq) shell.setBusy(false);
    }
  }

  onMount(() => {
    // Coming back: the numbers shown before stay while they are read again.
    void load(range(), !!back?.view);
    const t = setInterval(() => void load(range(), true), REFRESH_MS);
    onCleanup(() => {
      clearInterval(t);
      seq++;
      shell.setBusy(false);
    });
    if (back) restoreScroll(back);
  });

  /** Scrolls to where the page was and puts the focus on the row clicked. */
  function restoreScroll(b: StatsReturn) {
    const go = () => {
      const el = root();
      if (!el) return;
      el.scrollTop = b.scroll;
      const row = typeof el.querySelector === "function" ? el.querySelector<HTMLElement>("[data-picked]") : null;
      row?.focus?.({ preventScroll: true });
    };
    if (typeof requestAnimationFrame === "function") requestAnimationFrame(go);
    else queueMicrotask(go);
  }

  // Another range, or another timezone (a day of the series is a day of the one picked in k9w), reads again.
  createEffect(
    on(
      [range, shell.zone],
      () => {
        setView(null);
        void load(range());
      },
      { defer: true },
    ),
  );
  createEffect(on(shell.tick, () => void load(range()), { defer: true }));

  const v = () => view();
  const times = () => v()?.points.map((p) => p.t) ?? [];
  const step = () => v()?.step ?? "day";
  const series = (f: (p: StatsView["points"][number]) => number) => v()?.points.map(f) ?? [];
  const o = (k: string) => v()?.totals.outcomes[k] ?? 0;
  const sec = () => v()!.security;
  const flagged = () => sec().ips.filter((r) => r.flagged).length + sec().users.filter((r) => r.flagged).length;
  const secRows = (rows: StatsView["security"]["ips"]) => rows.map((r) => ({ name: r.name, value: r.count, text: String(r.count), flagged: r.flagged, sub: r.flagged ? "flagged" : undefined }));
  /** Marks the row followed and returns the place to come back to. */
  function leave(list: string, name: string): StatsReturn {
    const key = pickedKey(list, name);
    setPicked(key);
    return { range: range(), zone: chartZone(), view: v(), scroll: root()?.scrollTop ?? 0, picked: key, at: Date.now() };
  }
  /** Opens the audit log on the events a card counted: the same name and the same window. */
  function openAudit(list: string, filter: AuditPreset) {
    const x = v();
    saved = leave(list, filter.ip ?? filter.user ?? "");
    presetAuditFilter({ ...filter, ...(x ? auditWindow(x.from, x.to) : {}) });
    env.router.navigate(adminRoute("audit"));
  }
  function openUser(list: string, user: string) {
    shell.keep(leave(list, user));
    shell.go({ tab: "users", user }, "open");
  }
  /** Opens Refused on the kind behind a row, named as the list shows it. */
  function openRefused(list: string, label: string, kind: string) {
    shell.keep(leave(list, label));
    shell.go({ tab: "refused", type: typeOfKind(kind) }, "open");
  }
  const refusedRows = () => v()!.top.refused.map((x) => ({ name: REFUSED[x.name] ?? x.name, value: x.count, text: String(x.count) }));
  const secKindRows = () => sec().kinds.map((x) => ({ name: secLabel(x.name), value: x.count, text: String(x.count) }));
  const pickedName = (list: string) => {
    const [l, name] = picked().split("\u0000");
    return l === list ? name : undefined;
  };
  const t = () => v()!.totals;
  const costNote = () => {
    const x = v()!;
    if (!x.priced) return "no price set";
    return x.unpricedTokens > 0 ? `${fmtCount(x.unpricedTokens)} tokens without a price left out` : "estimate";
  };

  return (
    <>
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
                picked={pickedName("Top users")}
                onPick={(u) => openUser("Top users", u)}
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
                  picked={pickedName("Time of use by user")}
                  onPick={(u) => openUser("Time of use by user", u)}
                  rows={v()!.use.users.map((u) => ({ name: u.name, value: u.seconds, text: fmtDuration(u.perDay), sub: `${fmtDuration(u.seconds)} · ${u.sessions} ${u.sessions === 1 ? "session" : "sessions"}` }))}
                />
              </Panel>
            </Show>
            <Panel title="Audited actions" sub="by kind">
              <BarList label="Audited actions" color="var(--pending)" rows={v()!.top.actions.map((x) => ({ name: x.name, value: x.count, text: String(x.count) }))} />
            </Panel>
            <Panel title="Refused requests">
              <BarList
                label="Refused requests"
                color="var(--error)"
                rows={refusedRows()}
                empty="nothing was refused"
                picked={pickedName("Refused requests")}
                onPick={(label) => openRefused("Refused requests", label, v()!.top.refused.find((x) => (REFUSED[x.name] ?? x.name) === label)?.name ?? label)}
              />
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
                <BarList
                  label="Security events by kind"
                  color="var(--pending)"
                  empty="no security event"
                  rows={secKindRows()}
                  picked={pickedName("Security events by kind")}
                  onPick={(label) => openRefused("Security events by kind", label, sec().kinds.find((x) => secLabel(x.name) === label)?.name ?? label)}
                />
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
              <Panel title="Top suspicious users" sub="click for the user">
                <BarList
                  label="Top suspicious users"
                  color="var(--pending)"
                  empty="no user to show"
                  rows={secRows(sec().users)}
                  picked={pickedName("Top suspicious users")}
                  onPick={(user) => openUser("Top suspicious users", user)}
                />
              </Panel>
            </div>
          </Show>
        </Show>
    </>
  );
}
