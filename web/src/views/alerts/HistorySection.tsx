// HISTORY section: what happened to the alerts of the cluster in the last 7 days (fired, resolved,
// silenced, inhibited, sent, failed), from the history route; filter by alert name and event.

import { createMemo, createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { errorText } from "../../api";
import { InfoTip } from "../../components/InfoTip";
import { Select } from "../../components/Select";
import { getAmHistory, routeMissing, type HistoryRecord } from "./amApi";
import { when } from "./shared";
import type { AlertsPanelStore } from "./store";

const PAGE = 100;
const REFRESH_MS = 30_000;
export const HISTORY_EVENTS = ["fired", "resolved", "silenced", "inhibited", "sent", "failed"] as const;

/** Records matching an alert name fragment (case-insensitive) and an event ("" = any). */
export function filterHistory(records: readonly HistoryRecord[], name: string, event: string): HistoryRecord[] {
  const q = name.trim().toLowerCase();
  return records.filter((r) => (!event || r.event === event) && (!q || r.alertname.toLowerCase().includes(q)));
}

export function HistorySection(props: { cluster: string; store: AlertsPanelStore }): JSX.Element {
  const [records, setRecords] = createSignal<HistoryRecord[] | null>(null);
  const [more, setMore] = createSignal(false);
  const [nextBefore, setNextBefore] = createSignal<string>();
  const [problem, setProblem] = createSignal("");
  const [missing, setMissing] = createSignal(false);
  const [name, setName] = createSignal("");
  const [event, setEvent] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  let alive = true;

  async function load(background: boolean) {
    try {
      const page = await getAmHistory(props.cluster, { limit: PAGE, background });
      if (!alive) return;
      setRecords(page.records ?? []);
      setMore(!!page.more);
      setNextBefore(page.nextBefore);
      setProblem("");
      setMissing(false);
    } catch (e) {
      if (!alive) return;
      if (routeMissing(e)) setMissing(true);
      else setProblem(errorText(e));
    }
  }

  async function older() {
    const cur = records();
    const last = cur?.[cur.length - 1];
    if (!cur || !last || busy()) return;
    setBusy(true);
    try {
      const page = await getAmHistory(props.cluster, { limit: PAGE, before: nextBefore() ?? last.at });
      setRecords([...cur, ...(page.records ?? [])]);
      setMore(!!page.more);
      setNextBefore(page.nextBefore);
    } catch (e) {
      props.store.flash(errorText(e), "err");
    } finally {
      setBusy(false);
    }
  }

  onMount(() => {
    void load(false);
    const t = setInterval(() => (busy() ? undefined : void load(true)), REFRESH_MS);
    onCleanup(() => {
      alive = false;
      clearInterval(t);
    });
  });

  const shown = createMemo(() => filterHistory(records() ?? [], name(), event()));

  return (
    <section class="set-group" aria-label="History">
      <h3 class="set-group-title">
        HISTORY ({records()?.length ?? 0}
        {more() ? "+" : ""})
        <InfoTip id="am-help-history" label="Info for history" text="The last 7 days of alert events: an alert fired or resolved, was silenced or inhibited, and each message sent or failed." />
      </h3>
      <Show when={!missing()} fallback={<p class="set-note" role="note">The history is not available on this server.</p>}>
        <Show when={problem()}>
          <p class="set-problem" role="alert">{problem()}</p>
        </Show>
        <div class="al-mute-controls">
          <input
            class="set-input"
            type="text"
            aria-label="Filter by alert name"
            placeholder="alert name"
            value={name()}
            onInput={(e) => setName(e.currentTarget.value)}
            onKeyDown={(e) => e.key === "Escape" && (e.currentTarget as HTMLElement).blur()}
          />
          <Select
            class="set-input"
            aria-label="Filter by event"
            value={event()}
            options={[{ value: "", label: "any event" }, ...HISTORY_EVENTS.map((x) => ({ value: x, label: x }))]}
            onChange={setEvent}
          />
        </div>
        <Show when={records()} fallback={<p class="set-note">Loading the history…</p>}>
          <Show when={shown().length > 0} fallback={<p class="set-note">No events{name() || event() ? " match" : ""}.</p>}>
            <table class="al-table al-log" aria-label="Alert history">
              <thead>
                <tr>
                  <th scope="col">When</th>
                  <th scope="col">Event</th>
                  <th scope="col">Alert</th>
                  <th scope="col">Receiver</th>
                  <th scope="col">Detail</th>
                </tr>
              </thead>
              <tbody>
                <For each={shown()}>
                  {(r) => (
                    <tr data-event={r.event} classList={{ "al-bad": r.event === "failed" }}>
                      <td>{when(r.at)}</td>
                      <td>{r.event}</td>
                      <td>{r.alertname}</td>
                      <td>{[r.receiver, r.channel].filter(Boolean).join(" / ")}</td>
                      <td>{r.detail}</td>
                    </tr>
                  )}
                </For>
              </tbody>
            </table>
          </Show>
          <Show when={more()}>
            <button type="button" class="btn" disabled={busy()} onClick={() => void older()}>
              &lt;Older&gt;
            </button>
          </Show>
        </Show>
      </Show>
    </section>
  );
}
