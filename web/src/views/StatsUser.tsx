// The page of one user: who they are, what they did in the range (tiles and charts) and a timeline of
// the records about them, newest first. Esc goes back; a super-admin can delete the records.

import { createEffect, createSignal, on, onCleanup, onMount, Show, type JSX } from "solid-js";
import { adminRoute } from "../admin";
import { auditWindow, presetAuditFilter } from "../adminAudit";
import { ApiError, errorText, isSuperAdmin } from "../api";
import { withStepUp } from "../auth/stepup";
import { ConfirmDialog } from "../components/Dialogs";
import { Banner } from "../components/Frame";
import type { Binding } from "../keys";
import { fmtCost, fmtCount, fmtDuration, fmtMs, fmtPct } from "../stats/chart";
import { BarChart, BarList, ShareBar } from "../stats/charts";
import { deleteEvents, rangeStart, typeLabel } from "../stats/eventsApi";
import { flagLabel, OUTCOMES, Panel, PROPOSALS, REFUSED, secLabel, Tile, type StatsShell } from "../stats/parts";
import { getUserPage, type UserPage } from "../stats/usersApi";
import { useEnv } from "./env";
import { createEventCursor, createEventLog, EventDialog, EventList } from "./StatsEvents";
import { ago, UsersNotes } from "./StatsUsers";

const REFRESH_MS = 30_000;
const fmtMinutes = (m: number) => (m > 0 ? fmtDuration(m * 60) : "0");

export function StatsUser(props: { shell: StatsShell; user: string }): JSX.Element {
  const env = useEnv();
  const shell = props.shell;
  // The section keys this page by the user, so the name does not change under it.
  const user = props.user;
  const superAdmin = () => !!env.me && isSuperAdmin(env.me);
  const [data, setData] = createSignal<UserPage | null>(null);
  const [err, setErr] = createSignal("");
  const [unknown, setUnknown] = createSignal(false);
  const [confirming, setConfirming] = createSignal(false);
  let seq = 0;
  const log = createEventLog(() => ({ user, after: rangeStart(shell.range()) }), () => true, shell);
  const cur = createEventCursor(log, shell);

  async function load(background = false) {
    const mine = ++seq;
    if (!background) shell.setBusy(true);
    try {
      const v = await getUserPage(user, shell.range(), { background });
      if (mine !== seq) return;
      setData(v);
      setUnknown(false);
      setErr("");
    } catch (e) {
      if (mine !== seq) return;
      if (e instanceof ApiError && e.status === 404) {
        setData(null);
        setUnknown(true);
        setErr("");
      } else setErr(errorText(e));
    } finally {
      if (mine === seq) shell.setBusy(false);
    }
  }
  const reload = () => {
    void load();
    log.reload();
  };

  onMount(() => {
    reload();
    // The numbers only: reading the records is audited, and a search costs the server.
    const t = setInterval(() => void load(true), REFRESH_MS);
    onCleanup(() => {
      clearInterval(t);
      seq++;
    });
  });
  createEffect(
    on(
      [shell.range, shell.zone],
      () => {
        setData(null);
        reload();
      },
      { defer: true },
    ),
  );
  createEffect(on(shell.tick, reload, { defer: true }));

  /** Up one level: to where the user was opened from, else the list. */
  function back() {
    const stack = env.router.loc?.().stack ?? [];
    if (stack[stack.length - 1]?.includes("/ns/_/admin/stats")) env.back();
    else shell.go({ tab: "users" }, "filter");
  }

  function openAudit() {
    const d = data();
    presetAuditFilter({ user, ...(d ? auditWindow(d.from, d.to) : {}) });
    env.router.navigate(adminRoute("audit"));
  }

  async function remove() {
    setConfirming(false);
    try {
      await withStepUp(() => deleteEvents(user), "Delete records");
      env.flash(`deleted the records of ${user}`, "ok");
      reload();
    } catch (e) {
      env.flash(`cannot delete the records: ${errorText(e)}`, "err");
    }
    queueMicrotask(() => shell.root()?.focus?.({ preventScroll: true }));
  }

  shell.use({
    ctxs: superAdmin() ? ["statsEvents", "statsUser"] : ["statsEvents"],
    act(b: Binding, e: KeyboardEvent): boolean {
      if (b.action === "escape") {
        back();
        return true;
      }
      if (b.action === "statsDelete") {
        setConfirming(true);
        return true;
      }
      return cur.act(b, e);
    },
  });

  const u = () => data()!.user;
  const d = () => data()!;
  const times = () => d().points.map((p) => p.t);
  const series = (f: (p: UserPage["points"][number]) => number) => d().points.map(f);
  const counts = (rows: { name: string; count: number }[], label: (n: string) => string = (n) => n) => rows.map((x) => ({ name: label(x.name), value: x.count, text: String(x.count) }));
  const tokens = () => u().tokensIn + u().tokensOut;
  const signIns = () => d().signIns.failed + d().signIns.failed_2fa + d().signIns.lockout;

  return (
    <>
      <div class="st-userhead">
        <button type="button" class="tool st-back" title="Back (Esc)" onClick={back}>
          ← Users
        </button>
        <h2 class="st-username" id="stats-username">
          {user}
        </h2>
        <Show when={data() && u().kind !== "account"}>
          <span class="st-tag">{u().kind === "deleted" ? "deleted account" : u().kind === "chat" ? "chat" : "other"}</span>
        </Show>
        <button type="button" class="tool" onClick={openAudit}>
          Audit log
        </button>
        <Show when={superAdmin()}>
          <button type="button" class="tool st-delete" title="Delete the records of this user (Ctrl-d)" onClick={() => setConfirming(true)}>
            Delete records…
          </button>
        </Show>
      </div>
      <Show when={err()}>
        <Banner level="err">{err()}</Banner>
      </Show>
      <Show when={!data() && !err() && !unknown()}>
        <Banner level="info">Loading the user…</Banner>
      </Show>
      <Show when={unknown()}>
        <p class="st-empty" id="stats-unknown">
          There is no statistic for this user in this range.
        </p>
      </Show>
      <Show when={data()}>
        <UsersNotes data={d()} />
        <dl class="st-facts" id="stats-facts">
          <dt>Role</dt>
          <dd>{u().role || "-"}</dd>
          <dt>Groups</dt>
          <dd>{u().groups.join(", ") || "-"}</dd>
          <dt>State</dt>
          <dd>{u().kind === "deleted" ? "deleted" : u().disabled ? "disabled" : u().kind === "account" ? "enabled" : "-"}</dd>
          <dt>Last seen</dt>
          <dd>{ago(u().lastSeen, d().now)}</dd>
          <dt>Last IP</dt>
          <dd>{u().lastIp || "-"}</dd>
          <dt>Flags</dt>
          <dd classList={{ "st-flagtext": u().flags.length > 0 }}>{u().flags.map(flagLabel).join(", ") || "none"}</dd>
        </dl>
        <div class="st-tiles" role="group" aria-label="Key numbers">
          <Tile label="Questions" value={fmtCount(u().questions)} sub={`${fmtCount(u().turns)} turns`} />
          <Tile label="Tokens in / out" value={`${fmtCount(u().tokensIn)} / ${fmtCount(u().tokensOut)}`} sub={`${fmtCount(tokens())} in all`} />
          <Tile label="Est. cost" value={u().cost > 0 ? fmtCost(u().cost) : "-"} sub="estimate, USD" />
          <Tile label="Turn time p95" value={fmtMs(d().p95)} sub={`p50 ${fmtMs(d().p50)}`} />
          <Tile label="Error rate" value={u().turns > 0 ? fmtPct(u().errorRate) : "-"} sub="failed turns" tone={u().errorRate >= 0.1 ? "err" : u().errorRate > 0 ? "warn" : undefined} />
          <Tile label="Use" value={fmtDuration(u().useSeconds)} sub="in this range" />
          <Tile label="Sign-ins" value={`${fmtCount(d().signIns.ok)} ok`} sub={`${fmtCount(d().signIns.failed)} failed password, ${fmtCount(d().signIns.failed_2fa)} 2FA, ${fmtCount(d().signIns.lockout)} lockouts`} tone={signIns() > d().signIns.ok ? "warn" : undefined} />
          <Tile label="Actions" value={fmtCount(u().actions)} />
          <Tile label="Refused" value={fmtCount(u().refused)} sub={`${fmtCount(u().security)} security events`} tone={u().refused > 0 ? "warn" : undefined} />
        </div>
        <div class="st-grid">
          <Panel title="Tokens" sub="input and output">
            <BarChart
              label="Tokens"
              times={times()}
              step={d().step}
              fmt={fmtCount}
              series={[
                { key: "in", label: "input", color: "var(--title)", values: series((p) => p.tokensIn) },
                { key: "out", label: "output", color: "var(--menu-num)", values: series((p) => p.tokensOut) },
              ]}
            />
          </Panel>
          <Panel title="Questions">
            <BarChart label="Questions" times={times()} step={d().step} fmt={fmtCount} series={[{ key: "q", label: "questions", color: "var(--on)", values: series((p) => p.questions) }]} />
          </Panel>
          <Panel title="Use">
            {/* In minutes, so that the axis gets round steps. */}
            <BarChart label="Use" times={times()} step={d().step} fmt={fmtMinutes} series={[{ key: "use", label: "time of use", color: "var(--title-hl)", values: series((p) => p.useSeconds / 60) }]} />
          </Panel>
          <Panel title="Outcomes of the turns">
            <ShareBar label="Outcomes" parts={OUTCOMES.map((x) => ({ ...x, value: d().outcomes[x.key] ?? 0 }))} />
          </Panel>
          <Panel title="Models" sub="by tokens">
            <BarList label="Models" color="var(--menu-num)" rows={d().models.map((m) => ({ name: m.name, value: m.tokensIn + m.tokensOut, text: fmtCount(m.tokensIn + m.tokensOut), sub: `${m.questions} q${m.cost > 0 ? ` · ${fmtCost(m.cost)}` : ""}` }))} />
          </Panel>
          <Panel title="Tool calls" sub="by tool">
            <BarList label="Tool calls" color="var(--std)" rows={counts(d().tools)} />
          </Panel>
          <Panel title="Proposals" sub="decisions on what the assistant proposed">
            <ShareBar label="Proposals" empty="no proposal decided yet" parts={PROPOSALS.map((x) => ({ ...x, value: d().proposals[x.key] ?? 0 }))} />
          </Panel>
          <Panel title="Actions" sub="by kind">
            <BarList label="Actions" color="var(--pending)" rows={counts(d().actions)} />
          </Panel>
          <Panel title="Refusals" sub="by kind">
            <BarList label="Refusals" color="var(--error)" empty="nothing was refused" rows={counts(d().refused, (n) => REFUSED[n] ?? typeLabel(n))} />
          </Panel>
          <Panel title="Security events" sub="by kind">
            <BarList label="Security events" color="var(--pending)" empty="no security event" rows={counts(d().security, secLabel)} />
          </Panel>
        </div>
      </Show>
      <h2 class="st-h">Timeline</h2>
      <Show when={log.page()?.available === false && data()?.available !== false}>
        <p class="st-note" role="note">
          The records need a newer k9w chart: update it to 0.19 or later.
        </p>
      </Show>
      <Show when={log.err()}>
        <Banner level="err">{log.err()}</Banner>
      </Show>
      <Show when={log.loading() && log.events().length === 0}>
        <Banner level="info">Loading the records…</Banner>
      </Show>
      <Show
        when={log.events().length > 0}
        fallback={
          <Show when={!log.loading() && !log.err()}>
            <p class="st-empty" id="stats-timeline-empty">
              No record about this user in this range.
            </p>
          </Show>
        }
      >
        <EventList label="Timeline" events={log.events()} cursor={cur.index()} showUser={false} onOpen={cur.show} />
      </Show>
      <Show when={log.more()}>
        <button type="button" class="tool st-more" disabled={log.loading()} onClick={log.older}>
          {log.loading() ? "Loading…" : "Load more (o)"}
        </button>
      </Show>
      <Show when={cur.open()} keyed>
        {(e) => <EventDialog e={e} onClose={cur.close} />}
      </Show>
      <Show when={confirming()}>
        <ConfirmDialog
          title="Delete records"
          danger
          message={`Delete every stored record of refusals and questions about ${user}? The counters stay. This cannot be undone and is written to the audit log.`}
          confirmLabel="Delete"
          typeName={user}
          onConfirm={() => void remove()}
          onCancel={() => setConfirming(false)}
        />
      </Show>
    </>
  );
}
