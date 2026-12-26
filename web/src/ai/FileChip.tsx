// The files held for the next question, and those a sent message carried. Logic is in files.ts.

import { For, Show, type JSX } from "solid-js";
import { InfoTip } from "../components/InfoTip";
import { filesToSend, sizeLabel, textBytes, type HeldFile } from "./files";
import { visible } from "./safe";
import type { FileInfo } from "./wire";

/** A sheet with a folded corner. */
export function FileIcon(): JSX.Element {
  return (
    <svg class="ai-file-ico" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
      <path d="M9.5 1.5h-6v13h9v-10zM9.5 1.5v3h3M5.8 8h4.4M5.8 11h4.4" />
    </svg>
  );
}

/** One chip per file above the input; a click drops it. */
export function FileChips(props: { files: () => readonly HeldFile[]; provider: string; onDrop: (i: number) => void }): JSX.Element {
  const cut = () => filesToSend(props.files())?.map((f) => f.cut) ?? [];
  const note = () => `Goes to ${props.provider}. Values that look secret are hidden first (best effort).`;
  return (
    <Show when={props.files().length > 0}>
      <div class="ai-cites ai-files" role="group" aria-label={`Files, sent with your next question. ${note()}`}>
        <For each={props.files()}>
          {(f, i) => (
            <button type="button" class="ai-chip ai-file-chip" tabindex="-1" title={"Sent with your next question. Click to drop it"} onMouseDown={(e) => e.preventDefault()} onClick={() => props.onDrop(i())}>
              <FileIcon />
              <span class="ai-sr">file: </span>
              <span class="ai-file-name">{visible(f.name)}</span> <span class="ai-dim">{sizeLabel(textBytes(f.text))}{cut()[i()] ? ", start and end only" : ""}</span> <span aria-hidden="true">×</span>
            </button>
          )}
        </For>
        <InfoTip label="What happens to the file" tabIndex={-1} text={note()} />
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
          <FileIcon />
          <span class="ai-sr">file: </span>
          {visible(f.name)} ({sizeLabel(f.bytes)}
          {f.hidden ? `, ${f.hidden} hidden` : ""})
        </div>
      )}
    </For>
  );
}
