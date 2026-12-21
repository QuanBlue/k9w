// Log export: the download of a text file, and reading the whole log of a
// container over a second log stream that does not follow.

import { streamErrorText } from "../ws/errors";
import { splitTimestamp } from "./buffer";
import type { LogsMsg } from "../ws/protocol";
import type { StreamHandlers, StreamHandle } from "../ws/client";

/** More than this is not kept in the browser's memory; the file says so by being cut. */
export const EXPORT_MAX_BYTES = 100 * 1024 * 1024;

export function downloadText(name: string, parts: string[]): void {
  const url = URL.createObjectURL(new Blob(parts, { type: "text/plain" }));
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 10_000);
}

export interface ExportSink {
  progress(bytes: number): void;
  done(parts: string[], lines: number, cut: boolean): void;
  fail(message: string): void;
}

/** A window of time (epoch ms, both ends included). The read carries timestamps; they are
    taken off the file when `keepTs` is false. */
export interface ExportWindow {
  from: number;
  to: number;
  keepTs: boolean;
}

/** The lines of one frame that fall in the window; `past` once a line is after it. */
export function inWindow(lines: readonly string[], w: ExportWindow): { lines: string[]; past: boolean } {
  const out: string[] = [];
  for (const raw of lines) {
    const { ts, text } = splitTimestamp(raw);
    const at = ts ? Date.parse(ts) : NaN;
    if (at > w.to) return { lines: out, past: true };
    if (at >= w.from) out.push(w.keepTs ? raw : text);
  }
  return { lines: out, past: false };
}

/** The timestamp (epoch ms) of the first line the stream sends, null for an empty log. */
export function probeLogTime(
  ws: { openStream(m: Omit<LogsMsg, "id">, h: StreamHandlers): StreamHandle },
  msg: Omit<LogsMsg, "id">,
  done: (at: number | null) => void,
  fail: (message: string) => void,
): { cancel(): void } {
  let over = false;
  let handle: StreamHandle | undefined;
  const stop = () => {
    over = true;
    handle?.close();
  };
  handle = ws.openStream(msg, {
    onFrame(f) {
      if (over) return;
      if (f.t === "log") {
        if (!f.lines.length) return;
        const at = Date.parse(splitTimestamp(f.lines[0]!).ts);
        stop();
        done(Number.isNaN(at) ? null : at);
      } else if (f.t === "end") {
        stop();
        done(null);
      } else if (f.t === "err") {
        stop();
        fail(f.reason === "disconnected" ? "connection lost" : streamErrorText(f.code, f.message));
      }
    },
  });
  return { cancel: stop };
}

export function fetchWholeLog(
  ws: { openStream(m: Omit<LogsMsg, "id">, h: StreamHandlers): StreamHandle },
  msg: Omit<LogsMsg, "id">,
  sink: ExportSink,
  max = EXPORT_MAX_BYTES,
  window?: ExportWindow,
): { cancel(): void } {
  const parts: string[] = [];
  let bytes = 0;
  let lines = 0;
  let over = false;
  const handle = ws.openStream(msg, {
    onFrame(f) {
      if (over) return;
      if (f.t === "log") {
        const kept = window ? inWindow(f.lines, window) : { lines: f.lines, past: false };
        let n = 0;
        for (const line of kept.lines) {
          // Characters stand in for bytes: the limit guards memory, not the file size.
          if (bytes + line.length + 1 > max) {
            over = true;
            break;
          }
          bytes += line.length + 1;
          n++;
        }
        if (n) parts.push(kept.lines.slice(0, n).join("\n") + "\n");
        lines += n;
        if (over) {
          handle.close();
          sink.done(parts, lines, true);
        } else if (kept.past) {
          over = true;
          handle.close();
          sink.done(parts, lines, false);
        } else sink.progress(bytes);
      } else if (f.t === "end") {
        over = true;
        sink.done(parts, lines, false);
      } else if (f.t === "err") {
        over = true;
        sink.fail(f.reason === "disconnected" ? "connection lost" : streamErrorText(f.code, f.message));
      }
    },
  });
  return {
    cancel() {
      over = true;
      handle.close();
    },
  };
}
