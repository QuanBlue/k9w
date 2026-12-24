// One pane of the terminal area: the session's progress, the k9s shell bar and the terminal itself.
// The terminal (xterm in its host element) belongs to the session manager; the pane only shows it,
// so switching tabs or leaving the area keeps it running.

import { droppedFiles, type PickedFile } from "../term/uploads";
import { createSignal, Index, onCleanup, onMount, Show, type JSX } from "solid-js";
import { Banner } from "../components/Frame";
import { terminals, type TermSession } from "../term/sessions";
import { spinnerAt, SPINNER_MS } from "../viewLoad";

export interface TermPaneProps {
  session: TermSession;
  /** The pane has the keyboard (split view marks it). */
  focused: boolean;
  split: boolean;
  onFocus: () => void;
  /** Files dropped on the terminal: they upload, and the upload popover shows them. */
  onDropFiles: (f: PickedFile[]) => void;
}

export function TermPane(props: TermPaneProps): JSX.Element {
  const m = terminals();
  const s = props.session;
  let slot!: HTMLDivElement;
  let ro: ResizeObserver | undefined;
  let fitTimer: ReturnType<typeof setTimeout> | undefined;
  const [dragging, setDragging] = createSignal(false);
  const scheduleFit = (delay: number) => {
    clearTimeout(fitTimer);
    fitTimer = setTimeout(() => {
      if (typeof document !== "undefined" && document.body?.classList?.contains("splitting")) return;
      s.fit();
    }, delay);
  };
  const onWinResize = () => scheduleFit(80);
  onMount(() => {
    m.attach(s.id, slot);
    if (typeof window !== "undefined") window.addEventListener("resize", onWinResize);
    if (typeof ResizeObserver === "undefined") return;
    ro = new ResizeObserver(() => {
      // Skip live fitting while dragging a Splitter: each 1-column step sends SIGWINCH
      // and makes shells (ash/bash) reprint the prompt on every drag frame.
      // Splitter removes "splitting" and dispatches window "resize" on release.
      if (typeof document !== "undefined" && document.body?.classList?.contains("splitting")) return;
      scheduleFit(120);
    });
    ro.observe(slot);
  });
  onCleanup(() => {
    ro?.disconnect();
    if (typeof window !== "undefined") window.removeEventListener("resize", onWinResize);
    clearTimeout(fitTimer);
    m.detach(s.id, slot);
  });
  const state = s.state;
  // A shell has its bar from the start, the wait shown inside it: a bar that came or changed height
  // once the shell is live resized the terminal just as the user began to type, and ash (BusyBox)
  // drops the line being typed when the terminal is resized.
  const starting = () => state() === "loading" || state() === "starting";
  const showBanner = () => (s.debug ? s.ready() !== null && (state() === "live" || state() === "ended") : state() !== "stepup");
  const { ns = "", pod = "", container = "" } = s.target;
  const hasFiles = (e: DragEvent) => !!e.dataTransfer && [...(e.dataTransfer.types ?? [])].includes("Files");
  return (
    <div
      class="term-pane"
      classList={{ "term-pane-focus": props.focused && props.split, "term-pane-drop": dragging() }}
      data-term-pane={s.id}
      onMouseDown={() => props.onFocus()}
      onDragOver={(e) => {
        if (!hasFiles(e) || state() !== "live") return;
        e.preventDefault();
        setDragging(true);
      }}
      onDragLeave={() => setDragging(false)}
      onDrop={(e) => {
        setDragging(false);
        const f = droppedFiles(e.dataTransfer);
        if (!f.length) return;
        e.preventDefault();
        props.onDropFiles(f);
      }}
    >
      <Show when={s.debug && state() === "loading"}>
        <Banner level="info">
          <StartingLabel label="Starting debug session…" />
        </Banner>
      </Show>
      <Show when={s.debug && state() === "starting"}>
        <DebugStartStatus lines={s.statusLines()} />
      </Show>
      <Show when={state() === "stepup"}>
        <Banner level="warn">{s.debug ? "The debug session needs a recent two-factor verification." : "The shell needs a recent two-factor verification."}</Banner>
      </Show>
      {/* As k9s: one bar over the terminal naming the pod and the container. */}
      <Show when={showBanner()}>
        <div class="shell-banner" data-shell-banner>
          <Show when={s.debug && s.ready()} fallback={<>{"<<K9w-Shell>>"} Pod: {ns}/{pod} | Container: {container || "(default)"}</>}>
            {(r) => (
              <>
                {"<<K9w-Debug>>"} Pod: {r().ns ? `${r().ns}/` : ""}
                {r().pod} | Container: {r().container}
              </>
            )}
          </Show>
          <Show when={!s.debug && starting()}>
            <span role="status">
              {" | "}
              <StartingLabel label="Starting shell…" />
            </span>
          </Show>
        </div>
        {/* The debug image has its own tools only; the node's live under /host. */}
        <Show when={s.debug && s.ready() && s.target.mode === "node"}>
          <div class="shell-tip" data-shell-tip="node">
            <span class="shell-tip-line">
              Host root at <code>/host</code> · Run <code>chroot /host</code> (or <code>chroot /host bash --norc</code>) for node tools · <code>exit</code> leaves chroot.
            </span>
          </div>
        </Show>
      </Show>
      <div
        ref={slot}
        class="term-slot"
        classList={{ ended: state() === "ended" }}
        aria-label={s.debug ? s.label : `Shell in ${ns ? ns + "/" : ""}${pod}${container ? ":" + container : ""}`}
      />
      <div class="sr-only" role="status">
        {s.endText()} {s.cleanupText()}
      </div>
    </div>
  );
}

/** What a pane says while its shell (or the debug connection) starts: braille spinner + elapsed seconds. */
function StartingLabel(props: { label: string }): JSX.Element {
  const t0 = Date.now();
  const reduced = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
  const [frame, setFrame] = createSignal(reduced ? "…" : spinnerAt(0));
  const [elapsed, setElapsed] = createSignal(0);
  if (!reduced) {
    const spinId = setInterval(() => setFrame(spinnerAt(Date.now() - t0)), SPINNER_MS);
    onCleanup(() => clearInterval(spinId));
  }
  const secId = setInterval(() => setElapsed(Math.floor((Date.now() - t0) / 1000)), 1000);
  onCleanup(() => clearInterval(secId));
  return (
    <span class="term-start-row">
      <span class="debug-status-spin" data-term-spin="" aria-hidden="true">
        {reduced ? "…" : frame()}
      </span>
      <span>{props.label}</span>
      <span class="debug-status-elapsed" data-term-elapsed="">
        {elapsed()}s
      </span>
    </span>
  );
}

/** Progress panel while a debug session starts: completed steps get ✓, the active step gets the braille spinner + elapsed seconds. */
export function DebugStartStatus(props: { lines: readonly string[] }): JSX.Element {
  const t0 = Date.now();
  const reduced = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
  const [frame, setFrame] = createSignal(reduced ? "…" : spinnerAt(0));
  const [elapsed, setElapsed] = createSignal(0);
  if (!reduced) {
    const spinId = setInterval(() => setFrame(spinnerAt(Date.now() - t0)), SPINNER_MS);
    onCleanup(() => clearInterval(spinId));
  }
  const secId = setInterval(() => setElapsed(Math.floor((Date.now() - t0) / 1000)), 1000);
  onCleanup(() => clearInterval(secId));
  const displayLines = () => (props.lines.length > 0 ? props.lines : ["Starting debug session…"]);
  return (
    <div class="debug-status" role="status" data-debug-status="">
      <Index each={displayLines()}>
        {(line, idx) => {
          const isLast = () => idx === displayLines().length - 1;
          return (
            <div class="debug-status-line" classList={{ "debug-status-line-done": !isLast(), "debug-status-line-active": isLast() }}>
              <Show
                when={isLast()}
                fallback={
                  <span class="debug-status-done" aria-hidden="true">
                    ✓
                  </span>
                }
              >
                <span class="debug-status-spin" data-debug-spin="" aria-hidden="true">
                  {reduced ? "…" : frame()}
                </span>
              </Show>
              <span class="debug-status-text">{line()}</span>
              <Show when={isLast()}>
                <span class="debug-status-elapsed" data-debug-elapsed="">
                  {elapsed()}s
                </span>
              </Show>
            </div>
          );
        }}
      </Index>
      <div class="debug-status-hint" data-debug-hint="">
        This can take a minute the first time the image is pulled to the node (later sessions reuse it). Press Esc or Ctrl+C to cancel.
      </div>
    </div>
  );
}
