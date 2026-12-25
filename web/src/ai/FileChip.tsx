// The files held for the next question, and those a sent message carried. Logic is in files.ts.

import { For, Show, type JSX } from "solid-js";
import { filesToSend, sizeLabel, textBytes, type HeldFile } from "./files";
import { visible } from "./safe";
import type { FileInfo } from "./wire";

/** One chip per file above the input; a click drops it. */
export function FileChips(props: { files: () => readonly HeldFile[]; provider: string; onDrop: (i: number) => void }): JSX.Element {
  const cut = () => filesToSend(props.files())?.map((f) => f.cut) ?? [];
  return (
    <Show when={props.files().length > 0}>
      <div class="ai-cites ai-files" role="group" aria-label="Files, sent with your next question">
        <For each={props.files()}>
          {(f, i) => (
            <button type="button" class="ai-chip ai-file-chip" tabindex="-1" title={"Sent with your next question. Click to drop it"} onMouseDown={(e) => e.preventDefault()} onClick={() => props.onDrop(i())}>
              file: {visible(f.name)} <span class="ai-dim">{sizeLabel(textBytes(f.text))}{cut()[i()] ? ", start and end only" : ""}</span> <span aria-hidden="true">×</span>
            </button>
          )}
        </For>
        <span class="ai-dim ai-files-note">Goes to {props.provider}. Values that look secret are hidden first (best effort).</span>
      </div>
    </Show>
  );
}

/** The files of a sent message: names and sizes, never the content. */
export function SentFiles(props: { files?: FileInfo[] }): JSX.Element {
  return (
    <For each={props.files}>
      {(f) => (
        <div class="ai-dim ai-file-sent">
          file: {visible(f.name)} ({sizeLabel(f.bytes)}
          {f.hidden ? `, ${f.hidden} hidden` : ""})
        </div>
      )}
    </For>
  );
}
