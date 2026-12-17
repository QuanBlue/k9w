// The ⬆ upload and ⬇ download dialogs of a terminal tab (term/files.ts does the transfer).

import { createSignal, onCleanup, onMount, Show, type JSX } from "solid-js";
import { Modal } from "../components/Dialogs";
import { InfoTip } from "../components/InfoTip";
import { Hints } from "../components/MenuBox";
import { baseName, DEFAULT_UPLOAD_DIR, downloadFile, fmtBytes, nameProblem, pathProblem, percent, saveBlob, transferErrorText, uploadFile, type Progress, type TransferTarget } from "../term/files";

type Level = "ok" | "err";

export interface FileDialogProps {
  /** The tab's name, for the title. */
  label: string;
  target: TransferTarget;
  maxBytes: number;
  onClose: () => void;
  /** The transfer is done: the message for the status line. */
  onDone: (text: string, level: Level) => void;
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
  const [progress, setProgress] = createSignal<Progress | null>(null);
  const [error, setError] = createSignal("");
  let ctrl: AbortController | undefined;
  let first: HTMLInputElement | undefined;
  onMount(() => first?.focus());
  onCleanup(() => ctrl?.abort());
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
    <Modal title={`Upload to ${props.label}`} onCancel={props.onClose} class="term-file-dialog" foot={<Hints items={[["tab", "next"], ["enter", "upload"], ["esc", "cancel"]]} />}>
      <form
        class="auth-form term-file-form"
        data-term-upload=""
        onSubmit={(e) => {
          e.preventDefault();
          void submit();
        }}
      >
        <label for="term-up-file">
          File{" "}
          <InfoTip for="term-up-file" text={`A file of this computer, at most ${fmtBytes(props.maxBytes)}. You can also drop a file on the terminal.`} />
        </label>
        <input
          ref={first}
          id="term-up-file"
          type="file"
          disabled={busy()}
          onChange={(e) => {
            setFile(e.currentTarget.files?.[0] ?? undefined);
            setError("");
          }}
        />
        <Show when={file()}>{(f) => <div class="term-file-name">{f().name} ({fmtBytes(f().size)})</div>}</Show>
        <label for="term-up-dir">
          Directory in the container{" "}
          <InfoTip for="term-up-dir" text="An absolute path of a directory that exists in the container; the file keeps its name and replaces a file of the same name." />
        </label>
        <input id="term-up-dir" value={dir()} autocomplete="off" spellcheck={false} disabled={busy()} onInput={(e) => setDir(e.currentTarget.value)} />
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
            &lt;Cancel&gt;
          </button>
        </div>
      </form>
    </Modal>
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
    <Modal title={`Download from ${props.label}`} onCancel={props.onClose} class="term-file-dialog" foot={<Hints items={[["enter", "download"], ["esc", "cancel"]]} />}>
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
          placeholder="/tmp/file"
          autocomplete="off"
          spellcheck={false}
          disabled={busy()}
          onInput={(e) => {
            setPath(e.currentTarget.value);
            setError("");
          }}
        />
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
            &lt;Cancel&gt;
          </button>
        </div>
      </form>
    </Modal>
  );
}
