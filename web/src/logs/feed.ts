// What a logs view reads when it is not one container's stream: the aggregated logs of a
// workload's pods (aggregate.ts, its own chunk). The view keeps the buffer and draws it; the feed
// opens the streams and writes into it.

import type { Preset } from "./actions";
import type { LogBuffer } from "./buffer";

export interface FeedSink {
  buf: LogBuffer;
  /** Something changed (lines, or what info() says): draw on the next frame. */
  draw(): void;
  /** Nothing more will be read (a "head" range that is full). */
  cut(): void;
  /** A problem worth a message in the status line. */
  error(message: string): void;
}

export interface FeedInfo {
  /** After the frame title: how many pods and streams. */
  extra: string;
  /** Something to know (the cap, no pods yet). */
  notice: string | null;
  /** Something that failed. */
  problem: string | null;
}

export interface LogFeed {
  /** Title: "<namespace>/<name>" and the kind after it. */
  scope: string;
  kind: string;
  /** The start of a saved file's name. */
  fileName: string;
  info(): FeedInfo;
  /** (Re)opens the streams for a range; the buffer has just been cleared. */
  start(preset: Preset, sink: FeedSink): void;
  dispose(): void;
}
