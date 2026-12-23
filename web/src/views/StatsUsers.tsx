// Statistics > Users: one row per user for the range. Every column sorts, "/" filters, j/k and the
// arrows move, Enter or a click opens the user. On a phone the rows are cards.

import { createEffect, createMemo, createSignal, For, on, onCleanup, onMount, Show, type JSX } from "solid-js";
import { errorText } from "../api";
import { Banner } from "../components/Frame";
import { Select } from "../components/Select";
import type { Binding } from "../keys";
import { fmtCost, fmtCount, fmtDuration, fmtPct, fmtWhen } from "../stats/chart";
import { flagLabel, OLD_CHART, type StatsShell } from "../stats/parts";
import { getUsers, type UserRow, type UsersView } from "../stats/usersApi";
import { useEnv } from "./env";

const REFRESH_MS = 30_000;

export interface Column {
  id: string;
  title: string;
  value: (u: UserRow) => number | string;
  text: (u: UserRow, now: number) => string;
  right?: boolean;
}

/** "now", "5m ago", "3h ago", "2d ago"; "-" for never. Both times in unix seconds. */
export function ago(t: number, now: number): string {
  if (t <= 0) return "-";
  const s = Math.max(0, now - t);
  if (s < 60) return "now";
  if (s < 3600) return `${Math.floor(s / 60)}m ago`;
  if (s < 86400) return `${Math.floor(s / 3600)}h ago`;
  return `${Math.floor(s / 86400)}d ago`;
}

export const COLUMNS: Column[] = [
  { id: "name", title: "User", value: (u) => u.name.toLowerCase(), text: (u) => u.name },
  { id: "lastSeen", title: "Last seen", value: (u) => u.lastSeen, text: (u, now) => ago(u.lastSeen, now) },
  { id: "use", title: "Use", value: (u) => u.useSeconds, text: (u) => fmtDuration(u.useSeconds), right: true },
  { id: "questions", title: "Questions", value: (u) => u.questions, text: (u) => fmtCount(u.questions), right: true },
  { id: "tokens", title: "Tokens", value: (u) => u.tokensIn + u.tokensOut, text: (u) => fmtCount(u.tokensIn + u.tokensOut), right: true },
  { id: "cost", title: "Cost", value: (u) => u.cost, text: (u) => (u.cost > 0 ? fmtCost(u.cost) : "-"), right: true },
  { id: "errors", title: "Errors", value: (u) => u.errorRate, text: (u) => (u.turns > 0 ? fmtPct(u.errorRate) : "-"), right: true },
  { id: "actions", title: "Actions", value: (u) => u.actions, text: (u) => fmtCount(u.actions), right: true },
  { id: "refused", title: "Refused", value: (u) => u.refused, text: (u) => fmtCount(u.refused), right: true },
  { id: "flags", title: "Flags", value: (u) => u.flags.length, text: (u) => u.flags.map(flagLabel).join(", ") },
];

export interface Sort {
  id: string;
  desc: boolean;
}

export function sortUsers(rows: readonly UserRow[], sort: Sort): UserRow[] {
  const col = COLUMNS.find((c) => c.id === sort.id) ?? COLUMNS[0]!;
  return [...rows].sort((a, b) => {
    const x = col.value(a);
    const y = col.value(b);
    const d = x < y ? -1 : x > y ? 1 : 0;
    return (sort.desc ? -d : d) || a.name.localeCompare(b.name);
  });
}

export function filterUsers(rows: readonly UserRow[], filter: string): UserRow[] {
  const f = filter.trim().toLowerCase();
  return f ? rows.filter((u) => [u.name, u.kind, ...u.flags.map(flagLabel)].some((v) => v.toLowerCase().includes(f))) : [...rows];
}

/** Names first A to Z, numbers first from the largest. */
const firstOrder = (id: string): Sort => ({ id, desc: id !== "name" });

// Kept while the page is elsewhere, so that Back from a user lands on the same row in the same order.
let keptSort: Sort = firstOrder("lastSeen");
let keptFilter = "";
let keptCursor = "";

export function StatsUsers(props: { shell: StatsShell }): JSX.Element {
  const env = useEnv();
  const shell = props.shell;
  const [data, setData] = createSignal<UsersView | null>(null);
  const [err, setErr] = createSignal("");
  const [sort, setSortSignal] = createSignal(keptSort);
  const [filter, setFilterSignal] = createSignal(keptFilter);
  const [cursor, setCursorSignal] = createSignal(keptCursor);
  const setSort = (s: Sort) => setSortSignal((keptSort = s));
  const setFilter = (f: string) => setFilterSignal((keptFilter = f));
  const setCursor = (n: string) => setCursorSignal((keptCursor = n));
  let seq = 0;

  async function load(background = false) {
    const mine = ++seq;
    if (!background) shell.setBusy(true);
    try {
      const v = await getUsers(shell.range(), { background });
      if (mine !== seq) return;
      setData(v);
      setErr("");
    } catch (e) {
      if (mine === seq) setErr(errorText(e));
    } finally {
      if (mine === seq) shell.setBusy(false);
    }
  }

  onMount(() => {
    void load();
    const t = setInterval(() => void load(true), REFRESH_MS);
    onCleanup(() => {
      clearInterval(t);
      seq++;
      shell.setBusy(false);
    });
  });
  createEffect(
    on(
      [shell.range, shell.zone],
      () => {
        setData(null);
        void load();
      },
      { defer: true },
    ),
  );
  createEffect(on(shell.tick, () => void load(), { defer: true }));

  const rows = createMemo(() => sortUsers(filterUsers(data()?.users ?? [], filter()), sort()));
  const at = () => Math.max(0, rows().findIndex((u) => u.name === cursor()));
  const open = (u: UserRow | undefined) => {
    if (!u) return;
    setCursor(u.name);
    shell.go({ tab: "users", user: u.name }, "open");
  };
  function move(to: number) {
    const u = rows()[Math.min(Math.max(to, 0), rows().length - 1)];
    if (!u) return;
    setCursor(u.name);
    queueMicrotask(() => shell.root()?.querySelector?.("[data-cursor]")?.scrollIntoView({ block: "nearest" }));
  }
  function sortBy(id: string) {
    setSort(sort().id === id ? { id, desc: !sort().desc } : firstOrder(id));
  }

  function act(b: Binding, e: KeyboardEvent): boolean {
    switch (b.action) {
      case "down":
        move(at() + 1);
        return true;
      case "up":
        move(at() - 1);
        return true;
      case "pageDown":
        move(at() + 10);
        return true;
      case "pageUp":
        move(at() - 10);
        return true;
      case "top":
        move(0);
        return true;
      case "bottom":
        move(rows().length - 1);
        return true;
      case "select":
        // Enter on a focused button or link is that control's.
        if ((e.target as HTMLElement | null)?.closest?.("button, a")) return false;
        open(rows()[at()]);
        return true;
      case "statsSort":
        if (e.key === "S") setSort({ ...sort(), desc: !sort().desc });
        else setSort(firstOrder(COLUMNS[(COLUMNS.findIndex((c) => c.id === sort().id) + 1) % COLUMNS.length]!.id));
        env.flash(`sorted by ${COLUMNS.find((c) => c.id === sort().id)!.title.toLowerCase()}, ${sort().desc ? "descending" : "ascending"}`);
        return true;
      case "escape":
        if (!filter()) return false;
        setFilter("");
        return true;
    }
    return false;
  }
  shell.use({ ctxs: ["statsList", "statsUsers"], act, filter: { value: filter, set: setFilter, label: "Filter" } });

  return (
    <>
      <Show when={err()}>
        <Banner level="err">{err()}</Banner>
      </Show>
      <Show when={!data() && !err()}>
        <Banner level="info">Loading the users…</Banner>
      </Show>
      <Show when={data()}>
        {(d) => (
          <>
            <UsersNotes data={d()} />
            <div class="st-listbar">
              <span class="st-count" id="stats-users-count">
                {rows().length === d().users.length ? `${d().users.length} ${d().users.length === 1 ? "user" : "users"}` : `${rows().length} of ${d().users.length} users`}
              </span>
              <Show when={filter()}>
                <button type="button" class="tool" title="Clear the filter (Esc)" onClick={() => setFilter("")}>
                  filter: {filter()} ✕
                </button>
              </Show>
              <span class="st-sortpick">
                sort by{" "}
                <Select value={sort().id} aria-label="Sort by" options={COLUMNS.map((c) => ({ value: c.id, label: c.title }))} onChange={(v) => setSort(firstOrder(v))} />
                <button type="button" class="tool" aria-label="Reverse the order" onClick={() => setSort({ ...sort(), desc: !sort().desc })}>
                  {sort().desc ? "▼" : "▲"}
                </button>
              </span>
            </div>
            <Show
              when={rows().length > 0}
              fallback={<p class="st-empty" id="stats-users-empty">{d().users.length > 0 ? "No user matches the filter." : "No user in this range yet."}</p>}
            >
              <table class="st-table st-users" aria-label="Users">
                <thead>
                  <tr>
                    <For each={COLUMNS}>
                      {(c) => (
                        <th classList={{ "st-num": c.right }} aria-sort={sort().id === c.id ? (sort().desc ? "descending" : "ascending") : "none"}>
                          <button type="button" class="st-th" onMouseDown={(e) => e.preventDefault()} onClick={() => sortBy(c.id)}>
                            {c.title}
                            {sort().id === c.id ? (sort().desc ? " ▼" : " ▲") : ""}
                          </button>
                        </th>
                      )}
                    </For>
                  </tr>
                </thead>
                <tbody>
                  <For each={rows()}>
                    {(u, i) => (
                      <tr classList={{ "st-cursor": i() === at(), "st-flagged": u.flags.length > 0 }} data-cursor={i() === at() ? "" : undefined} aria-current={i() === at() ? "true" : undefined} onClick={() => open(u)}>
                        <For each={COLUMNS}>
                          {(c) => (
                            <td classList={{ "st-num": c.right, "st-name": c.id === "name", "st-flags": c.id === "flags" }} data-label={c.title}>
                              {c.text(u, d().now)}
                              <Show when={c.id === "name" && u.kind !== "account"}>
                                <span class="st-tag">{u.kind === "deleted" ? "deleted account" : u.kind === "chat" ? "chat" : "other"}</span>
                              </Show>
                            </td>
                          )}
                        </For>
                      </tr>
                    )}
                  </For>
                </tbody>
              </table>
            </Show>
          </>
        )}
      </Show>
    </>
  );
}

/** What the numbers per user cover: an old chart, a cluster admin's part, stale totals, the first day counted. */
export function UsersNotes(props: { data: { available: boolean; scoped: boolean; stale: boolean; since: number; from: number } }): JSX.Element {
  return (
    <>
      <Show when={!props.data.available}>
        <p class="st-note" role="note" id="stats-oldchart">
          {OLD_CHART}
        </p>
      </Show>
      <Show when={props.data.scoped}>
        <p class="st-note" role="note">
          Counted for the clusters you administer only.
        </p>
      </Show>
      <Show when={props.data.stale}>
        <p class="st-note" role="note">
          The stored totals cannot be read just now, so these may be out of date.
        </p>
      </Show>
      <Show when={props.data.available && props.data.since > props.data.from && props.data.from > 0}>
        <p class="st-note" role="note">
          Counting per user started {fmtWhen(props.data.since, "hour")}: older days have tokens and time of use only.
        </p>
      </Show>
    </>
  );
}
