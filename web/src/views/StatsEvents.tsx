// The records of Statistics > Refused and of a user's timeline: reading them page by page, the list
// (cards on a phone) with the question under its row, and the dialog with the whole record.
// Question text is untrusted: it is only ever a text node.

import { createMemo, createSignal, For, onCleanup, onMount, Show, type Accessor, type JSX } from "solid-js";
import { Modal } from "../components/Dialogs";
import type { Binding } from "../keys";
import { formatYMDHMS } from "../timezone";
import { fmtCount, fmtMs } from "../stats/chart";
import { eventsErrorText, getEvents, typeLabel, type EventPage, type EventQuery, type StatEvent } from "../stats/eventsApi";
import type { StatsShell } from "../stats/parts";

export const HIDDEN_QUESTION = "Only a super admin can read the question";
/** Pages read for one click when most records of a page are not shown. */
const MAX_PAGES = 5;
const ENOUGH = 10;

export const eventTime = (ms: number) => formatYMDHMS(new Date(ms).toISOString(), undefined, "-");

export function eventTarget(e: StatEvent): string {
  const where = [e.cluster, e.namespace].filter(Boolean).join("/");
  const what = e.resource && e.name ? `${e.resource}/${e.name}` : e.resource || e.name;
  return [where, e.verb, what].filter(Boolean).join(" ") || "-";
}

export const eventFrom = (e: StatEvent) => [e.channel, e.ip].filter(Boolean).join(" ") || "-";

export interface EventLog {
  page: Accessor<EventPage | null>;
  events: Accessor<StatEvent[]>;
  more: Accessor<boolean>;
  loading: Accessor<boolean>;
  err: Accessor<string>;
  /** Reads the first page again. */
  reload(): void;
  older(): void;
}

/** The records of a query; `keep` leaves some of them out (Refused shows no ordinary question). */
export function createEventLog(query: () => EventQuery, keep: (e: StatEvent) => boolean, shell: StatsShell): EventLog {
  const [page, setPage] = createSignal<EventPage | null>(null);
  const [events, setEvents] = createSignal<StatEvent[]>([]);
  const [more, setMore] = createSignal(false);
  const [loading, setLoading] = createSignal(false);
  const [err, setErr] = createSignal("");
  let seq = 0;
  /** The time of the oldest record read, shown or not: the next page is strictly older. */
  let cursor = 0;
  let current: EventQuery = {};

  async function read(reset: boolean) {
    const mine = reset ? ++seq : seq;
    if (reset) {
      current = query();
      cursor = 0;
    }
    setLoading(true);
    shell.setBusy(true);
    let shown: StatEvent[] = [];
    try {
      for (let i = 0; i < MAX_PAGES; i++) {
        const p = await getEvents({ ...current, before: cursor || undefined });
        if (mine !== seq) return;
        shown = shown.concat(p.events.filter(keep));
        cursor = p.events[p.events.length - 1]?.t ?? cursor;
        setPage(p);
        setMore(p.more && p.events.length > 0);
        if (!p.more || p.events.length === 0 || shown.length >= ENOUGH) break;
      }
      setEvents((old) => (reset ? shown : old.concat(shown)));
      setErr("");
    } catch (e) {
      if (mine !== seq) return;
      setErr(eventsErrorText(e));
      if (reset) {
        setEvents([]);
        setMore(false);
      }
    } finally {
      if (mine === seq) {
        setLoading(false);
        shell.setBusy(false);
      }
    }
  }
  onCleanup(() => {
    seq++;
    shell.setBusy(false);
  });

  return {
    page,
    events,
    more,
    loading,
    err,
    reload: () => void read(true),
    older: () => void (more() && !loading() && read(false)),
  };
}

/** The cursor and the record open in the dialog: j/k move, Enter opens. */
export function createEventCursor(log: EventLog, shell: StatsShell) {
  const [at, setAt] = createSignal(0);
  const [open, setOpen] = createSignal<StatEvent | null>(null);
  const index = createMemo(() => Math.min(at(), Math.max(log.events().length - 1, 0)));
  function move(to: number) {
    if (to >= log.events().length) log.older();
    setAt(Math.min(Math.max(to, 0), Math.max(log.events().length - 1, 0)));
    queueMicrotask(() => shell.root()?.querySelector?.("[data-cursor]")?.scrollIntoView({ block: "nearest" }));
  }
  function show(i: number) {
    setAt(i);
    setOpen(log.events()[i] ?? null);
  }
  function close() {
    setOpen(null);
    queueMicrotask(() => shell.root()?.focus?.({ preventScroll: true }));
  }
  function act(b: Binding, e: KeyboardEvent): boolean {
    switch (b.action) {
      case "down":
        move(index() + 1);
        return true;
      case "up":
        move(index() - 1);
        return true;
      case "pageDown":
        move(index() + 10);
        return true;
      case "pageUp":
        move(index() - 10);
        return true;
      case "top":
        move(0);
        return true;
      case "bottom":
        move(log.events().length - 1);
        return true;
      case "select":
        if ((e.target as HTMLElement | null)?.closest?.("button, a")) return false;
        show(index());
        return true;
      case "statsOlder":
        log.older();
        return true;
    }
    return false;
  }
  return { index, open, show, close, act };
}

function Question(props: { e: StatEvent }): JSX.Element {
  return (
    <Show when={props.e.questionHidden} fallback={<Show when={props.e.question}>{<div class="st-question">{props.e.question}</div>}</Show>}>
      <div class="st-question st-hidden">{HIDDEN_QUESTION}</div>
    </Show>
  );
}

export function EventList(props: { label: string; events: StatEvent[]; cursor: number; showUser: boolean; onOpen: (i: number) => void }): JSX.Element {
  const cols = () => 5 + (props.showUser ? 1 : 0);
  return (
    <table class="st-table st-events" aria-label={props.label}>
      <thead>
        <tr>
          <th>Time</th>
          <Show when={props.showUser}>
            <th>User</th>
          </Show>
          <th>From</th>
          <th>Type</th>
          <th>Target</th>
          <th>Reason</th>
        </tr>
      </thead>
      <For each={props.events}>
        {(e, i) => (
          <tbody classList={{ "st-cursor": i() === props.cursor }} data-cursor={i() === props.cursor ? "" : undefined} aria-current={i() === props.cursor ? "true" : undefined} onClick={() => props.onOpen(i())}>
            <tr>
              <td class="st-time" data-label="Time">
                {eventTime(e.t)}
              </td>
              <Show when={props.showUser}>
                <td class="st-name" data-label="User">
                  {e.user}
                  <Show when={e.earlier}>
                    <span class="st-tag">deleted account</span>
                  </Show>
                </td>
              </Show>
              <td data-label="From">{eventFrom(e)}</td>
              <td data-label="Type">
                {typeLabel(e.type)}
                <Show when={e.count > 1}>
                  <span class="st-times"> x{e.count}</span>
                </Show>
                <Show when={e.earlier && !props.showUser}>
                  <span class="st-tag">deleted account</span>
                </Show>
              </td>
              <td data-label="Target">{eventTarget(e)}</td>
              <td data-label="Reason">{e.reason || "-"}</td>
            </tr>
            <Show when={e.question || e.questionHidden}>
              <tr class="st-qrow">
                <td colSpan={cols()}>
                  <Question e={e} />
                </td>
              </tr>
            </Show>
          </tbody>
        )}
      </For>
    </table>
  );
}

export function EventDialog(props: { e: StatEvent; onClose: () => void }): JSX.Element {
  let ok!: HTMLButtonElement;
  onMount(() => ok.focus());
  const rows = (): [string, string][] => {
    const e = props.e;
    const all: [string, string][] = [
      ["time", eventTime(e.t)],
      ["user", e.earlier ? `${e.user} (a deleted account of this name)` : e.user],
      ["channel", e.channel],
      ["chat sender", e.sender],
      ["source ip", e.ip],
      ["type", typeLabel(e.type)],
      ["reason", e.reason],
      ["cluster", e.cluster],
      ["namespace", e.namespace],
      ["resource", e.resource],
      ["name", e.name],
      ["verb", e.verb],
      ["count", e.count > 1 ? String(e.count) : ""],
      ["model", e.model],
      ["tokens in / out", e.tokensIn || e.tokensOut ? `${fmtCount(e.tokensIn)} / ${fmtCount(e.tokensOut)}` : ""],
      ["duration", e.ms ? fmtMs(e.ms) : ""],
      ["outcome", e.outcome],
      ["hash", e.hash],
    ];
    return all.filter(([, v]) => v !== "");
  };
  return (
    <Modal title="Record" class="st-record" onCancel={props.onClose}>
      <dl class="audit-detail">
        <For each={rows()}>
          {([k, v]) => (
            <>
              <dt>{k}</dt>
              <dd>{v}</dd>
            </>
          )}
        </For>
      </dl>
      <Question e={props.e} />
      <div class="row">
        <button ref={ok} type="button" class="btn" onClick={() => props.onClose()}>
          &lt;Close&gt;
        </button>
      </div>
    </Modal>
  );
}
