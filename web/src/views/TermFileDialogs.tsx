// The ⬆ upload and ⬇ download popovers of a terminal tab (term/files.ts does the transfer).
// Anchored directly beneath the toolbar buttons with no backdrop so the terminal stays visible
// and usable (e.g. to inspect or copy file paths); stays open on unfocus until explicitly closed.

import { createSignal, Index, onCleanup, onMount, Show, type JSX } from "solid-js";
import { InfoTip, suppressFocusTip } from "../components/InfoTip";
import { baseName, downloadFile, fmtBytes, pathProblem, percent, saveBlob, transferErrorText, type Progress, type TransferTarget } from "../term/files";
import { droppedFiles, uploadsFor, type PickedFile, type UploadItem, type UploadQueue } from "../term/uploads";

type Level = "ok" | "err";

export interface FileDialogProps {
  /** The tab's name, for the title. */
  label: string;
  target: TransferTarget;
  maxBytes: number;
  /** True for node debug tabs: the host's root filesystem is mounted at /host. */
  isNode?: boolean;
  onClose: () => void;
  /** The transfer is done: the message for the status line. */
  onDone: (text: string, level: Level) => void;
}

function FilePopover(props: { title: string; onClose: () => void; children: JSX.Element }): JSX.Element {
  return (
    <div
      class="term-file-popover"
      role="dialog"
      aria-label={props.title}
      onKeyDown={(e) => {
        // Keep typing inside the popover from triggering terminal/app hotkeys.
        if (e.key !== "Escape") e.stopPropagation();
      }}
    >
      <div class="term-file-pop-head">
        <span class="term-file-pop-title" title={props.title}>
          {props.title}
        </span>
        <button
          type="button"
          class="term-file-pop-close"
          aria-label="Close"
          title="Close"
          data-term-file-close=""
          onClick={() => props.onClose()}
        >
          ×
        </button>
      </div>
      <div class="term-file-pop-body">{props.children}</div>
    </div>
  );
}

function ProgressBar(props: { p: Progress | null }): JSX.Element {
  const pct = () => percent(props.p);
  return (
    <div class="term-progress-row" data-term-progress="">
      <div class="term-progress" role="progressbar" aria-valuemin={0} aria-valuemax={100} aria-valuenow={pct() ?? undefined}>
        <i style={{ width: `${pct() ?? 100}%` }} classList={{ "term-progress-unknown": pct() === null }} />
      </div>
      <span class="term-progress-text">
        {fmtBytes(props.p?.loaded ?? 0)}
        {props.p?.total ? ` of ${fmtBytes(props.p.total)} (${pct()}%)` : ""}
      </span>
    </div>
  );
}

/** One file of the upload list: its name, then ✓, or its progress and what went wrong. */
function UploadRow(props: { item: UploadItem; queue: UploadQueue }): JSX.Element {
  const it = () => props.item;
  const pct = () => percent(it().progress) ?? (it().progress ? 100 : 0);
  return (
    <li class="term-up-item" data-term-upload-item={it().state}>
      <div class="term-up-line">
        <span class="term-up-name" title={it().path || it().file.name}>
          {it().file.name}
        </span>
        <Show when={it().state === "done"}>
          <svg class="term-up-ok" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" role="img" aria-label="uploaded">
            <circle cx="12" cy="12" r="9.5" />
            <path d="M7.5 12.5L10.7 15.5L16.5 9" />
          </svg>
        </Show>
        <span class="term-up-note" title={it().state === "done" ? it().path : undefined}>
          {it().state === "waiting" ? "waiting" : it().state === "done" ? `${fmtBytes(it().file.size)} in ${it().dir}` : it().state === "sending" ? (pct() === 100 ? "writing in the container…" : `${fmtBytes(it().progress?.loaded ?? 0)} of ${fmtBytes(it().file.size)}`) : ""}
        </span>
        <Show when={it().state === "waiting" || it().state === "sending"}>
          <button type="button" class="term-up-act" aria-label={`Cancel ${it().file.name}`} onClick={() => props.queue.cancel(it().id)}>
            Cancel
          </button>
        </Show>
        <Show when={it().state === "failed" && !it().refused}>
          <button type="button" class="term-up-act" aria-label={`Retry ${it().file.name}`} title="Send it again, to the destination above" onClick={() => props.queue.retry(it().id)}>
            Retry
          </button>
        </Show>
      </div>
      <Show when={it().state === "sending" || (it().state === "failed" && it().progress)}>
        <div class="term-up-line" data-term-progress="">
          <span class="term-up-pct">{pct()}%</span>
          <div class="term-up-bar" role="progressbar" aria-label={it().file.name} aria-valuemin={0} aria-valuemax={100} aria-valuenow={pct()}>
            <i style={{ width: `${pct()}%` }} />
          </div>
        </div>
      </Show>
      <Show when={it().state === "failed"}>
        <div class="term-up-err" role="alert" data-term-file-error="">
          ⚠ {it().error}
        </div>
      </Show>
    </li>
  );
}

/** Files upload as soon as they are dropped or picked (term/uploads.ts); closing does not stop them. */
export function UploadDialog(props: FileDialogProps): JSX.Element {
  const q = uploadsFor(props.target);
  const [dragOver, setDragOver] = createSignal(false);
  let dragDepth = 0;
  let dirInput: HTMLInputElement | undefined;
  let fileInput: HTMLInputElement | undefined;
  onMount(() => {
    suppressFocusTip(() => dirInput?.focus());
    dirInput?.select(); // typing replaces the default directory
  });
  onCleanup(q.watch(props.onDone));
  const add = (files: PickedFile[]) => files.length && q.add(files, props.maxBytes);
  return (
    <FilePopover title={`Upload to ${props.label}`} onClose={props.onClose}>
      <form class="auth-form term-file-form" data-term-upload="" onSubmit={(e) => e.preventDefault()}>
        <label for="term-up-dir">
          Upload destination{" "}
          <InfoTip for="term-up-dir" text="An absolute path of a directory that exists in the container. Set it first: files upload as soon as you drop or choose them, and replace files of the same name." />
        </label>
        <input ref={dirInput} id="term-up-dir" value={q.dir()} autocomplete="off" spellcheck={false} onInput={(e) => q.setDir(e.currentTarget.value)} />
        <Show when={pathProblem(q.dir(), "directory")}>
          <div class="err" role="alert">
            {pathProblem(q.dir(), "directory")}
          </div>
        </Show>
        <Show when={props.isNode}>
          <div class="term-file-hint">Node filesystem is mounted at <code>/host</code> (e.g. <code>/host/tmp</code>).</div>
        </Show>
        <div
          class="term-dropzone"
          classList={{ "term-dropzone-active": dragOver() }}
          data-term-dropzone=""
          onDragEnter={(e) => {
            e.preventDefault();
            e.stopPropagation();
            dragDepth++;
            setDragOver(true);
          }}
          onDragOver={(e) => {
            e.preventDefault();
            e.stopPropagation();
            if (e.dataTransfer) e.dataTransfer.dropEffect = "copy";
            if (!dragOver()) setDragOver(true);
          }}
          onDragLeave={(e) => {
            e.preventDefault();
            e.stopPropagation();
            dragDepth = Math.max(0, dragDepth - 1);
            if (dragDepth === 0) setDragOver(false);
          }}
          onDrop={(e) => {
            e.preventDefault();
            e.stopPropagation();
            dragDepth = 0;
            setDragOver(false);
            add(droppedFiles(e.dataTransfer));
          }}
          onClick={() => fileInput?.click()}
        >
          <input
            ref={fileInput}
            id="term-up-file"
            class="term-dropzone-input"
            type="file"
            multiple
            aria-label="Choose files to upload"
            onClick={(e) => e.stopPropagation()}
            onChange={(e) => {
              add([...(e.currentTarget.files ?? [])].map((file) => ({ file })));
              e.currentTarget.value = ""; // the same file can be picked again
            }}
          />
          <svg class="term-dropzone-ico" viewBox="0 0 24 24" aria-hidden="true">
            <path fill="currentColor" fill-rule="evenodd" d="M6 2h8l6 6v12a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2zm7 1.5V9h5.5zM11 11v3H8v2h3v3h2v-3h3v-2h-3v-3z" />
          </svg>
          <span class="term-dropzone-label">{dragOver() ? "Release to upload" : "Drag your files here"}</span>
          <span class="term-dropzone-sub">
            or <b>browse your computer</b> (up to {fmtBytes(props.maxBytes)} each)
          </span>
        </div>
        <Show when={q.items().length > 0}>
          <ul class="term-up-list" aria-label="Uploads">
            <Index each={q.items()}>{(it) => <UploadRow item={it()} queue={q} />}</Index>
          </ul>
        </Show>
      </form>
    </FilePopover>
  );
}

export function DownloadDialog(props: FileDialogProps): JSX.Element {
  const [path, setPath] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  const [progress, setProgress] = createSignal<Progress | null>(null);
  const [error, setError] = createSignal("");
  const [touched, setTouched] = createSignal(false);
  let ctrl: AbortController | undefined;
  let first: HTMLInputElement | undefined;
  onMount(() => suppressFocusTip(() => first?.focus()));
  onCleanup(() => ctrl?.abort());
  const problem = () => pathProblem(path(), "file");
  async function submit() {
    setTouched(true);
    if (problem() || busy()) return;
    setBusy(true);
    setError("");
    setProgress({ loaded: 0 });
    ctrl = new AbortController();
    try {
      let name = baseName(path());
      const blob = await downloadFile(props.target, { path: path(), onProgress: setProgress, onName: (n) => (name = n), signal: ctrl.signal });
      saveBlob(blob, name);
      props.onDone(`downloaded ${path()} (${fmtBytes(blob.size)})`, "ok");
    } catch (e) {
      setBusy(false);
      setError(transferErrorText(e, props.maxBytes));
    }
  }
  return (
    <FilePopover title={`Download from ${props.label}`} onClose={props.onClose}>
      <form
        class="auth-form term-file-form"
        data-term-download=""
        onSubmit={(e) => {
          e.preventDefault();
          void submit();
        }}
      >
        <label for="term-down-path">
          File in the container{" "}
          <InfoTip for="term-down-path" text={`An absolute path, such as /var/log/app.log. Files up to ${fmtBytes(props.maxBytes)}; your browser saves it under its own name.${props.isNode ? " If your shell ran chroot /host, put /host before the path it shows." : ""}`} />
        </label>
        <input
          ref={first}
          id="term-down-path"
          value={path()}
          placeholder={props.isNode ? "/host/path/to/file" : "/tmp/file"}
          autocomplete="off"
          spellcheck={false}
          disabled={busy()}
          onInput={(e) => {
            setPath(e.currentTarget.value);
            setError("");
          }}
        />
        <Show when={props.isNode}>
          <div class="term-file-hint">Node filesystem is mounted at <code>/host</code> (e.g. <code>/host/tmp/file</code>).</div>
        </Show>
        <Show when={busy() || progress()}>
          <ProgressBar p={progress()} />
        </Show>
        <Show when={error() || (touched() && problem())}>
          <div class="err" role="alert" data-term-file-error="">
            {error() || problem()}
          </div>
        </Show>
        <div class="row">
          <button type="submit" class="btn btn-save" disabled={busy()}>
            &lt;Download&gt;
          </button>
          <button type="button" class="btn btn-dim" onClick={() => props.onClose()}>
            &lt;Close&gt;
          </button>
        </div>
      </form>
    </FilePopover>
  );
}
