// An export with AI analysis runs apart from the view that started it: it can go on in the
// background, shown as a chip in the bottom bar. Stopping it always asks first.
import { createSignal, onCleanup, Show, type JSX } from "solid-js";
import { Modal } from "./components/Dialogs";
import { downloadBytes } from "./download";
import type { SecurityReport } from "./security";
import type { SecurityExportKind } from "./securityExport";
import type { ReportMeta } from "./securityReport";
import type { FlashLevel } from "./views/env";

type Flash = (text: string, level?: FlashLevel) => void;

const [progress, setProgress] = createSignal<{ done: number; total: number }>();
const [view, setView] = createSignal<"progress" | "confirm" | "background">("progress");
const [elapsed, setElapsed] = createSignal(0);
let current: { request: AbortController; tick: ReturnType<typeof setInterval>; flash: Flash } | undefined;

/** A dialog of the export is open: the view under it takes no keys. */
export const exportDialogOpen = () => !!progress() && view() !== "background";

/** Brings the running export back to the front; false when none runs. */
export function showExport(): boolean {
  if (!progress()) return false;
  setView("progress");
  return true;
}

function finish() {
  if (current) clearInterval(current.tick);
  current = undefined;
  setProgress(undefined);
}

function stop() {
  const job = current;
  job?.request.abort();
  finish();
  job?.flash("Security report export canceled", "info");
}

export async function startAnalysisExport(kind: SecurityExportKind, report: SecurityReport, meta: ReportMeta, flash: Flash): Promise<void> {
  if (current) return void showExport();
  const request = new AbortController();
  const started = Date.now();
  current = { request, flash, tick: setInterval(() => setElapsed(Math.floor((Date.now() - started) / 1000)), 1000) };
  setElapsed(0);
  setView("progress");
  setProgress({ done: 0, total: 0 });
  try {
    const { analyzeSecurityReport } = await import("./securityReportAnalysis");
    request.signal.throwIfAborted();
    const analysis = await analyzeSecurityReport(report, request.signal, (done, total) => {
      if (!request.signal.aborted) setProgress({ done, total });
    });
    const { buildSecurityExport } = await import("./securityExport");
    if (request.signal.aborted) return;
    const file = buildSecurityExport(kind, report, { ...meta, now: new Date(), analysis });
    downloadBytes(file.name, file.mime, file.bytes);
    flash(`Exported ${file.name}`, "ok");
  } catch {
    if (!request.signal.aborted) flash("Could not export the security report", "err");
  } finally {
    if (current?.request === request) finish();
  }
}

const clock = (s: number) => (s < 60 ? `${s}s` : `${Math.floor(s / 60)}m ${String(s % 60).padStart(2, "0")}s`);

const focusNow = (button: HTMLButtonElement) => queueMicrotask(() => button.isConnected && button.focus());

/** The chip and the dialog of the running export. Leaving the app (sign-out) stops it. */
export function ExportJobHost(): JSX.Element {
  onCleanup(() => {
    current?.request.abort();
    finish();
  });
  const counted = () => {
    const p = progress()!;
    return p.total ? `${p.done} of ${p.total} problems processed` : "Preparing analysis…";
  };
  return (
    <Show when={progress()}>
      <Show when={view() === "background"}>
        <button type="button" class="export-chip" title="AI report in the background: show progress" onClick={() => setView("progress")}>
          <span class="export-chip-spin" aria-hidden="true" />
          AI report {progress()!.total ? `${progress()!.done}/${progress()!.total}` : "…"} · {clock(elapsed())}
        </button>
      </Show>
      <Show when={view() === "progress"}>
        <Modal title="Analyzing the security report" onCancel={() => setView("confirm")} noFoot>
          <div class="sec-export-progress">
            <progress aria-label="Security report analysis" max={progress()!.total || 1} value={progress()!.done} />
            <p aria-live="polite">
              {counted()}
              {progress()!.total > 0 && progress()!.done === progress()!.total ? " · Preparing action plan" : ""}
            </p>
            <p class="sec-meta">{clock(elapsed())} elapsed</p>
            <div class="sec-export-actions">
              <button type="button" class="btn" ref={focusNow} onClick={() => setView("background")}>Run in background</button>
              <button type="button" class="btn btn-dim" onClick={() => setView("confirm")}>Cancel</button>
            </div>
          </div>
        </Modal>
      </Show>
      <Show when={view() === "confirm"}>
        <Modal title="Stop the analysis?" onCancel={() => setView("progress")} noFoot danger>
          <div class="sec-export-progress">
            <p>{counted()}. Stopping discards the analysis and no file is downloaded.</p>
            <div class="sec-export-actions">
              <button type="button" class="btn" ref={focusNow} onClick={() => setView("progress")}>Keep waiting</button>
              <button type="button" class="btn" onClick={() => setView("background")}>Run in background</button>
              <button type="button" class="btn btn-danger" onClick={stop}>Stop analysis</button>
            </div>
          </div>
        </Modal>
      </Show>
    </Show>
  );
}
