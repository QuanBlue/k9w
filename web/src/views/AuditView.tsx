// Admin console, Audit log: the events of audit.jsonl, newest first. Filters (user, action,
// outcome pickers; `/` is the server's substring search) are sent to the server, which reads
// its files. The first page is re-read every few seconds while the list is at the top;
// older events come in pages on `m` (or when the cursor reaches the last row).

import { createEffect, createMemo, createSignal, For, onCleanup, onMount, Show, untrack, type JSX } from "solid-js";
import { auditActions, errorText, listAudit, type AuditEvent, type AuditQuery } from "../api";
import { AUDIT_COLS, AUDIT_PAGE, auditRows, auditSourceNote, cycle, eventKey, mergeHead, outcomeClass, shortTime } from "../adminAudit";
import { AdminBar, type BarItem } from "../components/AdminBar";
import { Modal } from "../components/Dialogs";
import type { Binding } from "../keys";
import { pressKey } from "../pressKey";
import { createTableModel } from "../table/model";
import { useEnv } from "./env";
import { focusGrid, tableKeys, TableFrame } from "./TableView";

const REFRESH_MS = 5000;
const SEARCH_DELAY_MS = 300;
const DEFAULT_OUTCOMES = ["success", "failure", "denied", "unknown"];

export function AuditView(): JSX.Element {
  const env = useEnv();
  const m = createTableModel();
  onCleanup(() => m.dispose());
  const [events, setEvents] = createSignal<AuditEvent[]>([]);
  const [more, setMore] = createSignal(false);
  const [err, setErr] = createSignal<string | null>(null);
  const [q, setQ] = createSignal("");
  const [user, setUser] = createSignal("");
  const [action, setAction] = createSignal("");
  const [outcome, setOutcome] = createSignal("");
  const [actions, setActions] = createSignal<string[]>([]);
  const [outcomes, setOutcomes] = createSignal<string[]>(DEFAULT_OUTCOMES);
  const [users, setUsers] = createSignal<string[]>([]);
  const [detail, setDetail] = createSignal<AuditEvent | null>(null);
  /** In a cluster: what the list covers (the pod's memory since it started) and where the rest is. */
  const [sourceNote, setSourceNote] = createSignal<string | null>(null);
  let alive = true;
  /** Counts filter changes: an answer for an older filter is dropped. */
  let epoch = 0;
  let inflight = false;
  let loadingMore = false;
  let searchTimer: ReturnType<typeof setTimeout> | undefined;

  const query = (): AuditQuery => ({ user: user(), action: action(), outcome: outcome(), q: q() });
  const anyFilter = () => !!(user() || action() || outcome() || q());

  function show(evs: AuditEvent[]) {
    const sel = m.selectedRow();
    const selected = sel ? untrack(events)[Number(sel.name)] : undefined;
    setEvents(evs);
    setUsers((u) => [...new Set([...u, ...evs.map((e) => e.user)])].sort());
    m.apply({ id: "", t: "cols", cols: AUDIT_COLS });
    m.apply({ id: "", t: "rows", rows: auditRows(evs) });
    if (selected) {
      const k = eventKey(selected);
      const i = evs.findIndex((e) => eventKey(e) === k);
      if (i >= 0) m.selectKeyWhere((r) => r.name === String(i));
    }
  }

  /** The first page: with reset it replaces everything (a new filter), else it is merged over what is loaded. */
  async function loadFirst(reset: boolean, background: boolean) {
    if (inflight && !reset) return;
    const my = reset ? ++epoch : epoch;
    inflight = true;
    try {
      const r = await listAudit({ ...query(), limit: AUDIT_PAGE }, { background });
      if (!alive || my !== epoch) return;
      setSourceNote(auditSourceNote(r));
      const next = reset ? { events: r.events, more: r.more } : mergeHead(events(), more(), r.events, r.more);
      setErr(null);
      setMore(next.more);
      show(next.events);
    } catch (e) {
      if (!alive || my !== epoch) return;
      setErr(`cannot read the audit log: ${errorText(e)}`);
      if (reset) {
        setMore(false);
        show([]);
      }
    } finally {
      if (my === epoch) inflight = false;
    }
  }

  async function loadMore() {
    const last = events()[events().length - 1];
    if (!more() || loadingMore || !last) return;
    loadingMore = true;
    const my = epoch;
    try {
      const r = await listAudit({ ...query(), before: last.time, limit: AUDIT_PAGE });
      if (!alive || my !== epoch) return;
      setMore(r.more);
      show([...events(), ...r.events]);
    } catch (e) {
      if (alive) env.flash(`cannot read older events: ${errorText(e)}`, "err");
    } finally {
      loadingMore = false;
    }
  }

  /** A changed filter reads again from the top. */
  function refilter() {
    clearTimeout(searchTimer);
    void loadFirst(true, false);
  }

  function setSearch(v: string) {
    setQ(v);
    clearTimeout(searchTimer);
    searchTimer = setTimeout(refilter, SEARCH_DELAY_MS);
  }

  const atTop = () => (document.getElementById("main-grid")?.scrollTop ?? 0) < 1;

  m.clear(false);
  void loadFirst(true, false);
  auditActions().then(
    (r) => {
      if (!alive) return;
      setActions(r.actions);
      if (r.outcomes.length) setOutcomes(r.outcomes);
    },
    () => {},
  );
  const timer = setInterval(() => {
    if (atTop() && !detail()) void loadFirst(false, true);
  }, REFRESH_MS);
  onCleanup(() => {
    alive = false;
    clearInterval(timer);
    clearTimeout(searchTimer);
  });
  focusGrid();

  // The cursor at the last row asks for the page before it, with the keys, the wheel or a click.
  createEffect(() => {
    const i = m.selectedIndex();
    const n = m.keys().length;
    if (n > 0 && i === n - 1 && more()) untrack(() => void loadMore());
  });

  const actionOptions = createMemo(() => [...new Set([...actions(), ...events().map((e) => e.action)])].sort());

  function pick(what: "user" | "action" | "outcome", dir: 1 | -1) {
    const [opts, cur, set] =
      what === "user" ? ([users(), user(), setUser] as const) : what === "action" ? ([actionOptions(), action(), setAction] as const) : ([outcomes(), outcome(), setOutcome] as const);
    const next = cycle(opts, cur, dir);
    set(next);
    env.flash(`${what}: ${next || "all"}`);
    refilter();
  }

  function clearFilters() {
    setUser("");
    setAction("");
    setOutcome("");
    setQ("");
    refilter();
  }

  function act(b: Binding, e: KeyboardEvent) {
    switch (b.action) {
      case "escape":
        if (q()) {
          setQ("");
          refilter();
        } else env.back();
        return;
      case "auditUser":
      case "auditAction":
      case "auditOutcome":
        return pick(b.action === "auditUser" ? "user" : b.action === "auditAction" ? "action" : "outcome", e.shiftKey ? -1 : 1);
      case "auditClear":
        return clearFilters();
      case "auditMore":
        if (!more()) return env.flash("no older events", "warn");
        return void loadMore();
      case "select": {
        const row = m.selectedRow();
        const ev = row ? events()[Number(row.name)] : undefined;
        if (ev) setDetail(ev);
        return;
      }
    }
    tableKeys(env, m, b);
  }

  createEffect(() =>
    env.setView({
      ctxs: ["global", "nav", "table", "audit"],
      labels: { select: "Details" },
      helpTitle: "Audit log",
      act,
      filter: { value: q, set: setSearch, label: "Filter" },
    }),
  );

  function closeDetail() {
    setDetail(null);
    focusGrid();
  }

  const bar = (
    <div class="audit-bar" role="group" aria-label="Audit filters">
      <Picker label="user" key="u" value={user} options={users} onPick={(v) => (setUser(v), refilter())} />
      <Picker label="action" key="c" value={action} options={actionOptions} onPick={(v) => (setAction(v), refilter())} />
      <Picker label="outcome" key="o" value={outcome} options={outcomes} onPick={(v) => (setOutcome(v), refilter())} />
      <span class="audit-note">
        {events().length} loaded{more() ? ", older events available" : ""}
      </span>
    </div>
  );

  /** The toolbar: the same actions as the keys, through act. */
  const barItems = (): BarItem[] => [
    { key: "/", label: "Search", title: "Search the log (/)", active: !!q(), onClick: () => pressKey("/") },
    { key: "x", label: "Clear filters", disabled: !anyFilter(), onClick: () => act({ action: "auditClear" } as Binding, new KeyboardEvent("keydown")) },
    {
      key: "m",
      label: "Load older",
      disabled: !more(),
      title: more() ? "Load older events (m)" : "No older events",
      onClick: () => act({ action: "auditMore" } as Binding, new KeyboardEvent("keydown")),
    },
    { key: "Enter", label: "Details", disabled: !m.selectedRow(), title: "Open the selected event", onClick: () => act({ action: "select" } as Binding, new KeyboardEvent("keydown")) },
    { label: "Refresh", title: "Read the log again", onClick: () => void loadFirst(true, false) },
  ];

  return (
    <>
      <TableFrame
        m={m}
        title="Audit"
        extra={q() ? `</${q()}>` : undefined}
        label="Audit log"
        error={err()}
        bar={
          <>
            <AdminBar label="Audit actions" items={barItems()} />
            {bar}
            <Show when={sourceNote()}>
              <p class="audit-source" role="note">
                <span aria-hidden="true">ⓘ </span>
                {sourceNote()}
              </p>
            </Show>
          </>
        }
        cellClass={(col, text) => (col === "OUTCOME" ? outcomeClass(text) : undefined)}
        onActivate={() => act({ action: "select" } as Binding, new KeyboardEvent("keydown"))}
      />
      <Show when={detail()} keyed>
        {(d) => <DetailDialog e={d} onClose={closeDetail} />}
      </Show>
    </>
  );
}

function Picker(props: { label: string; key: string; value: () => string; options: () => string[]; onPick: (v: string) => void }): JSX.Element {
  return (
    <label class="audit-pick">
      <span class="audit-pick-name">
        {props.label} <kbd>{props.key}</kbd>
      </span>
      <select
        value={props.value()}
        aria-label={`Filter by ${props.label}`}
        onChange={(e) => {
          props.onPick(e.currentTarget.value);
          focusGrid();
        }}
        onKeyDown={(e) => {
          if (e.key === "Escape") {
            e.stopPropagation();
            focusGrid();
          }
        }}
      >
        <option value="" selected={props.value() === ""}>
          all
        </option>
        <For each={props.options()}>
          {(o) => (
            <option value={o} selected={props.value() === o}>
              {o}
            </option>
          )}
        </For>
      </select>
    </label>
  );
}

function DetailDialog(props: { e: AuditEvent; onClose: () => void }): JSX.Element {
  let ok!: HTMLButtonElement;
  onMount(() => ok.focus());
  const rows = (): [string, string][] => [
    ["time", `${shortTime(props.e.time)} (${props.e.time})`],
    ["user", props.e.user],
    ["source ip", props.e.sourceIP ?? ""],
    ["action", props.e.action],
    ["resource", props.e.resource],
    ["namespace", props.e.namespace ?? ""],
    ["name", props.e.name ?? ""],
    ["outcome", props.e.outcome],
  ];
  return (
    <Modal title="Audit event" onCancel={props.onClose}>
      <dl class="audit-detail">
        <For each={rows()}>
          {([k, v]) => (
            <>
              <dt>{k}</dt>
              <dd classList={{ [outcomeClass(v)]: k === "outcome" }}>{v || "-"}</dd>
            </>
          )}
        </For>
      </dl>
      <div class="row">
        <button ref={ok} type="button" class="btn" onClick={() => props.onClose()}>
          &lt;Close&gt;
        </button>
      </div>
    </Modal>
  );
}
