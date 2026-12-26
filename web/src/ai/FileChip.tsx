// The files held for the next question, and those a sent message carried. Logic is in files.ts.

import { For, Show, type JSX } from "solid-js";
import { InfoTip } from "../components/InfoTip";
import { filesToSend, sizeLabel, textBytes, type HeldFile } from "./files";
import { visible } from "./safe";
import type { FileInfo } from "./wire";

export type FileKind = "text" | "table" | "config" | "script" | "log";

const KINDS: Record<string, FileKind> = {};
for (const [kind, exts] of [
  ["table", "csv tsv"],
  ["config", "yaml yml json toml ini conf cfg env properties xml tf hcl"],
  ["script", "sh bash zsh ps1 py js mjs ts go java rb php sql"],
  ["log", "log out err trace"],
] as [FileKind, string][])
  for (const ext of exts.split(" ")) KINDS[ext] = kind;

/** By the last extension; the number of a rotated file (app.log.1) is not one. */
export function fileKind(name: string): FileKind {
  const base = name.toLowerCase().replace(/(\.\d+)+$/, "");
  const ext = base.slice(base.lastIndexOf(".") + 1);
  return Object.hasOwn(KINDS, ext) ? KINDS[ext]! : "text";
}

/** One outline per kind, told apart by shape: the chip keeps its one colour. */
const SHAPES: Record<FileKind, string> = {
  text: "M9.5 1.5h-6v13h9v-10zM9.5 1.5v3h3M5.8 8h4.4M5.8 11h4.4", // a sheet with a folded corner
  table: "M2 3h12v10H2zM2 6.5h12M2 9.8h12M6.5 6.5V13",
  config: "M6 2.5c-3 0-.8 4.5-3.5 5.5 2.7 1 .5 5.5 3.5 5.5M10 2.5c3 0 .8 4.5 3.5 5.5-2.7 1-.5 5.5-3.5 5.5", // braces
  script: "M2 3h12v10H2zM4.5 6l2.5 2-2.5 2M8.5 10.5h3", // a terminal
  log: "M6 4h8M6 8h8M6 12h8M2.5 4h.5M2.5 8h.5M2.5 12h.5",
};

export function FileIcon(props: { name?: string }): JSX.Element {
  const kind = () => fileKind(props.name ?? "");
  return (
    <svg class="ai-file-ico" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" data-kind={kind()}>
      <path d={SHAPES[kind()]} />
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
              <FileIcon name={f.name} />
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
          <FileIcon name={f.name} />
          <span class="ai-sr">file: </span>
          {visible(f.name)} ({sizeLabel(f.bytes)}
          {f.hidden ? `, ${f.hidden} hidden` : ""})
        </div>
      )}
    </For>
  );
}
