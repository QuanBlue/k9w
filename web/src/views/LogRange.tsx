// The log export popover: the kind of export and the time it covers, in the display zone. The
// full log is the default; once a time is changed, only that window is saved, checked against
// what the cluster still keeps of this log.

import { createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { probeLogTime } from "../logs/export";
import { formatYMDHMS, parseZonedInput, timezoneBadgeLabel } from "../timezone";
import type { LogsMsg } from "../ws/protocol";
import type { StreamHandlers, StreamHandle } from "../ws/client";

/** Why the window cannot be exported, or "" when it can. `min` and `max` are what the log has. */
export function rangeProblem(from: number, to: number, min: number, max: number): string {
  if (Number.isNaN(from) || Number.isNaN(to)) return "Enter both times.";
  if (from >= to) return "The start must be before the end.";
  const at = (t: number) => formatYMDHMS(t);
  // The inputs count in seconds: the bounds are widened to the whole second.
  const first = Math.floor(min / 1000) * 1000;
  const last = Math.ceil(max / 1000) * 1000;
  if (to < first || from > last) return `Nothing is logged then: the log runs from ${at(first)} to ${at(last)}.`;
  if (from < first) return `The start is before the first line kept (${at(first)}).`;
  if (to > last) return `The end is after the latest time (${at(last)}).`;
  return "";
}

const toInput = (t: number) => formatYMDHMS(t).replace(" ", "T");

export type ExportKind = "shown" | "all";

const KINDS: { value: ExportKind; label: string; note?: string }[] = [
  { value: "shown", label: "Shown lines", note: "ctrl-s" },
  { value: "all", label: "Full log", note: "S" },
];

export function LogExportForm(props: {
  ws: { openStream(m: Omit<LogsMsg, "id">, h: StreamHandlers): StreamHandle };
  /** The read of the whole log: no tail, no follow. */
  msg: Omit<LogsMsg, "id">;
  /** The times of the first and last line on the screen, null with none. */
  shown: () => { from: number; to: number } | null;
  /** The window is given only when a time of the full log was changed. */
  onExport: (kind: ExportKind, window?: { from: number; to: number }) => void;
  onClose: () => void;
}): JSX.Element {
  let pop!: HTMLDivElement;
  const [span, setSpan] = createSignal<{ min: number; max: number } | null>(null);
  const [note, setNote] = createSignal("Reading what the log holds…");
  // Null until the field is changed.
  const [from, setFrom] = createSignal<string | null>(null);
  const [to, setTo] = createSignal<string | null>(null);
  const [kind, setKind] = createSignal<ExportKind>("all");

  const ready = (min: number, max: number) => setSpan({ min, max });
  const fail = (m: string) => setNote(`Cannot read the log: ${m}`);
  const empty = () => setNote("This log has no lines.");

  let probe: { cancel(): void } | undefined;
  // A running container logs up to now; an ended one up to its last line.
  probe = probeLogTime(
    props.ws,
    { ...props.msg, timestamps: true },
    (first) => {
      if (first === null) return empty();
      if (!props.msg.previous) return ready(first, Date.now());
      probe = probeLogTime(props.ws, { ...props.msg, timestamps: true, tailLines: 1 }, (last) => (last === null ? empty() : ready(first, last)), fail);
    },
    fail,
  );

  const edited = () => from() !== null || to() !== null;
  /** The end of the log: a running one has grown since the form opened. */
  const latest = (max: number) => (props.msg.previous ? max : Math.max(max, Date.now()));
  /** The window the fields name; an unchanged side is that end of the log. */
  const picked = (s: { min: number; max: number }) => ({
    from: from() === null ? Math.floor(s.min / 1000) * 1000 : parseZonedInput(from()!),
    to: to() === null ? Math.ceil(latest(s.max) / 1000) * 1000 : parseZonedInput(to()!),
  });
  const problem = () => {
    if (kind() === "shown") return props.shown() ? "" : "No lines are shown.";
    const s = span();
    if (!s || !edited()) return "";
    const w = picked(s);
    return rangeProblem(w.from, w.to, s.min, latest(s.max));
  };

  /** What the two fields read: what was typed, else what the export covers. */
  const covers = (side: "from" | "to") => {
    const typed = side === "from" ? from() : to();
    if (kind() === "all" && typed !== null) return typed;
    const s = span();
    const w = kind() === "shown" ? props.shown() : s && { from: s.min, to: latest(s.max) };
    return w ? toInput(side === "from" ? w.from : Math.ceil(w.to / 1000) * 1000) : "";
  };
  function submit() {
    if (problem()) return;
    const s = span();
    props.onExport(kind(), kind() === "all" && s && edited() ? picked(s) : undefined);
  }

  function onOutside(e: MouseEvent) {
    const t = e.target as Element;
    if (!pop.contains(t) && !t.closest?.(".log-export")) props.onClose();
  }
  onMount(() => {
    // So that Escape works before a field has the focus.
    pop.focus();
    document.addEventListener("mousedown", onOutside);
  });
  onCleanup(() => {
    probe?.cancel();
    document.removeEventListener("mousedown", onOutside);
  });

  return (
    <div
      ref={pop}
      class="term-file-popover picker-pop log-range"
      role="dialog"
      aria-labelledby="log-range-title"
      tabindex="-1"
      data-menu=""
      onKeyDown={(e) => {
        e.stopPropagation();
        const t = e.target as HTMLElement;
        const n = Number(e.key);
        if (e.key === "Escape") {
          // Else the app reads the same Escape and leaves the logs.
          e.preventDefault();
          props.onClose();
        } else if (t.tagName !== "INPUT" && n >= 1 && n <= KINDS.length) {
          e.preventDefault();
          setKind(KINDS[n - 1]!.value);
        } else if (e.key === "Enter" && (t === pop || t.getAttribute("role") === "radio")) {
          e.preventDefault();
          submit();
        }
      }}
    >
      <div class="term-file-pop-head">
        <span class="term-file-pop-title" id="log-range-title">
          Export
        </span>
        <button type="button" class="term-file-pop-close" aria-label="Close" title="Close" onClick={() => props.onClose()}>
          ×
        </button>
      </div>
      <div class="term-file-pop-body">
        <form
          class="auth-form term-file-form"
          noValidate
          onSubmit={(e) => {
            e.preventDefault();
            submit();
          }}
        >
          <div class="log-kinds" role="radiogroup" aria-label="What to export">
            <For each={KINDS}>
              {(k, i) => (
                <button type="button" role="radio" class="picker-item" classList={{ sel: kind() === k.value }} aria-checked={kind() === k.value} onClick={() => setKind(k.value)}>
                  <span class="mk mk-num">&lt;{i() + 1}&gt;</span> {k.label}
                  {k.note ? <span class="picker-note"> {k.note}</span> : null}
                </button>
              )}
            </For>
          </div>
          <label for="log-from">From</label>
          <input id="log-from" type="datetime-local" step="1" value={covers("from")} disabled={kind() !== "all" || !span()} min={span() ? toInput(span()!.min) : undefined} onInput={(e) => setFrom(e.currentTarget.value)} />
          <label for="log-to">To</label>
          <input id="log-to" type="datetime-local" step="1" value={covers("to")} disabled={kind() !== "all" || !span()} min={span() ? toInput(span()!.min) : undefined} onInput={(e) => setTo(e.currentTarget.value)} />
          <div class="term-file-hint" role="status">
            <Show when={span()} fallback={note()}>
              {(s) => (
                <>
                  Log starts {formatYMDHMS(s().min)}
                  {props.msg.previous ? `, ends ${formatYMDHMS(s().max)}` : ""}
                </>
              )}
            </Show>{" "}
            · {timezoneBadgeLabel()}
            <Show when={kind() === "all" && span()}> · change From / To to save only that time</Show>
          </div>
          <Show when={problem()}>
            <div class="err" role="alert">
              {problem()}
            </div>
          </Show>
          <div class="row">
            <button type="submit" class="btn btn-save" disabled={!!problem()}>
              &lt;Export&gt;
            </button>
            <button type="button" class="btn btn-dim" onClick={() => props.onClose()}>
              &lt;Close&gt;
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
