// Statistics > Refused: what was refused in the range, newest first, with filters kept in the address.
// Ordinary questions (ai_question) are not here: they are in a user's timeline.

import { createEffect, createSignal, on, onCleanup, onMount, Show, type JSX } from "solid-js";
import { adminRoute } from "../admin";
import { isSuperAdmin } from "../api";
import { Banner } from "../components/Frame";
import { Select } from "../components/Select";
import { MAX_SEARCH, type StatsAddr } from "../statsAddr";
import { EVENT_TYPES, rangeStart, type QuestionLog } from "../stats/eventsApi";
import { OLD_CHART, type StatsShell } from "../stats/parts";
import { useEnv } from "./env";
import { createEventCursor, createEventLog, EventDialog, EventList } from "./StatsEvents";

const SEARCH_DELAY_MS = 400;

export const QUESTION_LOG: Record<QuestionLog, string> = {
  off: "off (no question is stored)",
  refused: "refused only",
  all: "all questions",
};

type Field = "user" | "type" | "cluster" | "channel" | "q";

export function StatsRefused(props: { shell: StatsShell; addr: StatsAddr }): JSX.Element {
  const env = useEnv();
  const shell = props.shell;
  const get = (k: Field) => props.addr[k] ?? "";
  const log = createEventLog(
    () => ({ user: get("user"), type: get("type") || "refusals", cluster: get("cluster"), channel: get("channel"), q: get("q"), after: rangeStart(shell.range()) }),
    (e) => e.type !== "ai_question",
    shell,
  );
  const cur = createEventCursor(log, shell);

  onMount(log.reload);
  // The address, the range and "read again" each ask the server again.
  createEffect(on(() => [shell.range(), shell.tick(), get("user"), get("type"), get("cluster"), get("channel"), get("q")].join("\u0000"), log.reload, { defer: true }));

  function set(k: Field, v: string) {
    const next: StatsAddr = { ...props.addr };
    if (v) next[k] = v;
    else delete next[k];
    if ((next[k] ?? "") !== get(k)) shell.go(next, "filter");
  }
  const hasFilters = () => (["user", "type", "cluster", "channel", "q"] as const).some((k) => get(k));
  const clear = () => shell.go({ tab: "refused" }, "filter");

  // "/" searches the text, also inside the questions. The search runs once the typing stops.
  const [text, setText] = createSignal(get("q"));
  let timer: ReturnType<typeof setTimeout> | undefined;
  createEffect(on(() => get("q"), setText, { defer: true }));
  const search = (v: string) => {
    setText(v);
    clearTimeout(timer);
    timer = setTimeout(() => set("q", v.slice(0, MAX_SEARCH)), SEARCH_DELAY_MS);
  };
  onCleanup(() => clearTimeout(timer));

  shell.use({
    ctxs: ["statsList", "statsEvents"],
    act(b, e) {
      if (b.action === "escape" && get("q")) {
        set("q", "");
        return true;
      }
      return cur.act(b, e);
    },
    filter: { value: text, set: search, label: "Search" },
  });

  const level = () => log.page()?.questionLog;

  return (
    <>
      <div class="st-filters" role="group" aria-label="Filters">
        <TextFilter label="User" value={get("user")} onSet={(v) => set("user", v)} />
        <label class="st-filter">
          <span>Type</span>
          <Select
            value={get("type")}
            aria-label="Filter by type"
            options={[{ value: "", label: "all" }, ...Object.entries(EVENT_TYPES).filter(([k]) => k !== "ai_question").map(([value, label]) => ({ value, label }))]}
            onChange={(v) => set("type", v)}
          />
        </label>
        <TextFilter label="Cluster" value={get("cluster")} onSet={(v) => set("cluster", v)} />
        <label class="st-filter">
          <span>Channel</span>
          <Select
            value={get("channel")}
            aria-label="Filter by channel"
            options={[
              { value: "", label: "all" },
              { value: "web", label: "web" },
              { value: "telegram", label: "Telegram" },
              { value: "mattermost", label: "Mattermost-compatible" },
            ]}
            onChange={(v) => set("channel", v)}
          />
        </label>
        <TextFilter label="Text" value={get("q")} onSet={(v) => set("q", v.slice(0, MAX_SEARCH))} />
        <Show when={hasFilters()}>
          <button type="button" class="tool st-clear" onClick={clear}>
            clear filters
          </button>
        </Show>
      </div>
      <Show when={level()}>
        {(l) => (
          <p class="st-note" role="note" id="stats-questionlog">
            Question log: {QUESTION_LOG[l()]}. Records are kept for {log.page()!.retentionDays || 30} days.
            <Show when={!!env.me && isSuperAdmin(env.me)}>
              {" "}
              <button type="button" class="linklike" onClick={() => env.router.navigate(adminRoute("ai"))}>
                Change it in Admin &gt; AI
              </button>
            </Show>
          </p>
        )}
      </Show>
      <Show when={log.page()?.available === false}>
        <p class="st-note" role="note" id="stats-oldchart">
          {OLD_CHART}
        </p>
      </Show>
      <Show when={log.page()?.stale}>
        <Banner level="info">The server cannot write some records just now: the newest may be missing. See the server log.</Banner>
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
          <Show when={!log.loading() && !log.err() && log.page()?.available !== false}>
            <p class="st-empty" id="stats-refused-empty">
              {hasFilters() ? "No record matches the filters in this range." : "Nothing was refused in this range."}
            </p>
          </Show>
        }
      >
        <EventList label="Refused" events={log.events()} cursor={cur.index()} showUser onOpen={cur.show} />
      </Show>
      <Show when={log.more()}>
        <button type="button" class="tool st-more" disabled={log.loading()} onClick={log.older}>
          {log.loading() ? "Loading…" : "Load more (o)"}
        </button>
      </Show>
      <Show when={cur.open()} keyed>
        {(e) => <EventDialog e={e} onClose={cur.close} />}
      </Show>
    </>
  );
}

/** A filter typed in: it applies on Enter or when the field is left; Esc puts the old value back. */
function TextFilter(props: { label: string; value: string; onSet: (v: string) => void }): JSX.Element {
  return (
    <label class="st-filter">
      <span>{props.label}</span>
      <input
        type="text"
        class="st-input"
        aria-label={`Filter by ${props.label.toLowerCase()}`}
        value={props.value}
        autocomplete="off"
        spellcheck={false}
        autocapitalize="off"
        onChange={(e) => props.onSet(e.currentTarget.value.trim())}
        onKeyDown={(e) => {
          if (e.key === "Enter") props.onSet(e.currentTarget.value.trim());
          else if (e.key === "Escape") {
            e.currentTarget.value = props.value;
            e.currentTarget.blur();
          } else return;
          e.preventDefault();
          e.stopPropagation();
        }}
      />
    </label>
  );
}
