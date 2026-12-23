// The ⬆ upload and ⬇ download popovers of a terminal tab (term/files.ts does the transfer).
// Anchored directly beneath the toolbar buttons with no backdrop so the terminal stays visible
// and usable (e.g. to inspect or copy file paths); stays open on unfocus until explicitly closed.

import { createSignal, onCleanup, onMount, Show, type JSX } from "solid-js";
import { InfoTip } from "../components/InfoTip";
import { baseName, DEFAULT_UPLOAD_DIR, downloadFile, fmtBytes, nameProblem, pathProblem, percent, saveBlob, transferErrorText, uploadFile, type Progress, type TransferTarget } from "../term/files";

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

export function UploadDialog(props: FileDialogProps & { file?: File }): JSX.Element {
  const [file, setFile] = createSignal<File | undefined>(props.file);
  const [dir, setDir] = createSignal(DEFAULT_UPLOAD_DIR);
  const [busy, setBusy] = createSignal(false);
  const [dragOver, setDragOver] = createSignal(false);
  const [progress, setProgress] = createSignal<Progress | null>(null);
  const [error, setError] = createSignal("");
  let dragDepth = 0;
  let ctrl: AbortController | undefined;
  let dirInput: HTMLInputElement | undefined;
  let fileInput: HTMLInputElement | undefined;
  onMount(() => {
    dirInput?.focus();
    dirInput?.select(); // typing replaces the default directory
  });
  onCleanup(() => ctrl?.abort());
  const pickFile = (f: File | undefined) => {
    setFile(f);
    setError("");
  };
  const tooBig = () => {
    const f = file();
    return f && f.size > props.maxBytes ? `${f.name} is ${fmtBytes(f.size)}: a terminal takes files up to ${fmtBytes(props.maxBytes)}` : "";
  };
  const problem = () => (!file() ? "choose a file" : tooBig() || nameProblem(file()!.name) || pathProblem(dir(), "directory"));
  async function submit() {
    const f = file();
    if (!f || problem() || busy()) return;
    setBusy(true);
    setError("");
    setProgress({ loaded: 0, total: f.size });
    ctrl = new AbortController();
    try {
      const r = await uploadFile(props.target, { dir: dir(), file: f, name: f.name, maxBytes: props.maxBytes, onProgress: setProgress, signal: ctrl.signal });
      props.onDone(`uploaded ${f.name} to ${r.path || `${dir().replace(/\/+$/, "")}/${f.name}`} (${fmtBytes(r.size)})`, "ok");
    } catch (e) {
      setBusy(false);
      setError(transferErrorText(e, props.maxBytes));
    }
  }
  return (
    <FilePopover title={`Upload to ${props.label}`} onClose={props.onClose}>
      <form
        class="auth-form term-file-form"
        data-term-upload=""
        onSubmit={(e) => {
          e.preventDefault();
          void submit();
        }}
      >
        <label for="term-up-dir">
          Directory in the container{" "}
          <InfoTip for="term-up-dir" text="An absolute path of a directory that exists in the container; the file keeps its name and replaces a file of the same name." />
        </label>
        <input ref={dirInput} id="term-up-dir" value={dir()} autocomplete="off" spellcheck={false} disabled={busy()} onInput={(e) => setDir(e.currentTarget.value)} />
        <Show when={props.isNode}>
          <div class="term-file-hint">Node filesystem is mounted at <code>/host</code> (e.g. <code>/host/tmp</code>).</div>
        </Show>
        <label for="term-up-file">
          File{" "}
          <InfoTip for="term-up-file" text={`A file of this computer, at most ${fmtBytes(props.maxBytes)}. Drop a file here or onto the terminal.`} />
        </label>
        <div
          class="term-dropzone"
          classList={{ "term-dropzone-active": dragOver(), "term-dropzone-has": !!file(), "term-dropzone-busy": busy() }}
          data-term-dropzone=""
          onDragEnter={(e) => {
            if (busy()) return;
            e.preventDefault();
            e.stopPropagation();
            dragDepth++;
            setDragOver(true);
          }}
          onDragOver={(e) => {
            if (busy()) return;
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
            if (busy()) return;
            const dropped = e.dataTransfer?.files?.[0];
            if (dropped) pickFile(dropped);
          }}
          onClick={() => !busy() && fileInput?.click()}
        >
          <input
            ref={fileInput}
            id="term-up-file"
            class="term-dropzone-input"
            type="file"
            disabled={busy()}
            onClick={(e) => e.stopPropagation()}
            onChange={(e) => pickFile(e.currentTarget.files?.[0] ?? undefined)}
          />
          <svg class="term-dropzone-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <path d="M12 16V4" />
            <path d="M7.5 8.5L12 4L16.5 8.5" />
            <path d="M4 16.5V18.5A1.5 1.5 0 0 0 5.5 20H18.5A1.5 1.5 0 0 0 20 18.5V16.5" />
          </svg>
          <Show
            when={!dragOver()}
            fallback={<span class="term-dropzone-label term-dropzone-ready">Release to drop file</span>}
          >
            <Show
              when={file()}
              fallback={
                <span class="term-dropzone-label">
                  Drop a file here, or <b>click to choose</b>
                </span>
              }
            >
              {(f) => (
                <div class="term-dropzone-picked">
                  <span class="term-file-name">
                    {f().name} ({fmtBytes(f().size)})
                  </span>
                  <span class="term-dropzone-sub">Drop another file or click to replace</span>
                </div>
              )}
            </Show>
          </Show>
        </div>
        <Show when={busy() || progress()}>
          <ProgressBar p={progress()} />
        </Show>
        <Show when={error() || (file() && problem())}>
          <div class="err" role="alert" data-term-file-error="">
            {error() || problem()}
          </div>
        </Show>
        <div class="row">
          <button type="submit" class="btn btn-save" disabled={!!problem() || busy()}>
            &lt;Upload&gt;
          </button>
          <button type="button" class="btn btn-dim" onClick={() => props.onClose()}>
            &lt;Close&gt;
          </button>
        </div>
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
  onMount(() => first?.focus());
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
          <InfoTip for="term-down-path" text={`An absolute path, such as /var/log/app.log. Files up to ${fmtBytes(props.maxBytes)}; your browser saves it under its own name.`} />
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
          <div class="term-file-hint">Node filesystem is mounted at <code>/host</code> (after <code>chroot /host</code>, prepend <code>/host</code>).</div>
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
