// The uploads of one terminal: files start on their own as soon as they are dropped or picked, one
// after the other (the server allows three transfers per user), each with its own state for the list
// of the upload popover. The queue outlives the popover: closing it does not stop an upload.

import { createSignal } from "solid-js";
import { DEFAULT_UPLOAD_DIR, fmtBytes, tooLargeText, transferErrorText, uploadFile, type Progress, type TransferTarget } from "./files";

export interface PickedFile {
  file: File;
  /** A dropped folder: the browser gives it as a file it cannot read. */
  folder?: boolean;
}

export interface UploadItem {
  id: number;
  file: File;
  /** Refused before it was sent, for good: a folder, or a file over the limit. */
  refused: boolean;
  dir: string;
  state: "waiting" | "sending" | "done" | "failed";
  progress: Progress | null;
  /** Where the file is, once done. */
  path: string;
  error: string;
}

export type UploadNotice = (text: string, level: "ok" | "err") => void;

export interface UploadQueue {
  items: () => UploadItem[];
  dir: () => string;
  setDir: (d: string) => void;
  add: (files: PickedFile[], maxBytes: number) => void;
  /** Sends a failed file again, to the directory set now. */
  retry: (id: number) => void;
  cancel: (id: number) => void;
  /** The popover opened: results show there. The returned function is for when it closes: notify tells the later results. */
  watch: (notify: UploadNotice) => () => void;
}

export function createUploadQueue(t: TransferTarget, send: typeof uploadFile = uploadFile): UploadQueue {
  const [items, setItems] = createSignal<UploadItem[]>([]);
  const [dir, setDir] = createSignal(DEFAULT_UPLOAD_DIR);
  let nextId = 1;
  let max = 0;
  let running: { id: number; ctrl: AbortController } | undefined;
  let viewers = 0;
  let notify: UploadNotice | undefined;
  const patch = (id: number, p: Partial<UploadItem>) => setItems((l) => l.map((i) => (i.id === id ? { ...i, ...p } : i)));

  async function run(): Promise<void> {
    if (running) return;
    const it = items().find((i) => i.state === "waiting");
    if (!it) return;
    const ctrl = new AbortController();
    running = { id: it.id, ctrl };
    patch(it.id, { state: "sending", progress: { loaded: 0, total: it.file.size } });
    const name = it.file.name;
    try {
      const r = await send(t, { dir: it.dir, file: it.file, name, maxBytes: max, onProgress: (progress) => patch(it.id, { progress }), signal: ctrl.signal });
      const path = r.path || `${it.dir.replace(/\/+$/, "")}/${name}`;
      patch(it.id, { state: "done", path });
      if (!viewers) notify?.(`uploaded ${name} to ${path} (${fmtBytes(r.size)})`, "ok");
    } catch (e) {
      const error = transferErrorText(e, max);
      patch(it.id, { state: "failed", error });
      if (!viewers) notify?.(`upload of ${name} failed: ${error}`, "err");
    }
    running = undefined;
    void run();
  }

  return {
    items,
    dir,
    setDir,
    add(files, maxBytes) {
      max = maxBytes;
      setItems((l) => [
        ...l,
        ...files.map(({ file, folder }): UploadItem => {
          const error = folder ? "This is a folder. Compress it and upload the archive." : file.size > maxBytes ? tooLargeText(maxBytes, file.size) : "";
          return { id: nextId++, file, refused: !!error, dir: dir(), state: error ? "failed" : "waiting", progress: null, path: "", error };
        }),
      ]);
      void run();
    },
    retry(id) {
      if (!items().some((i) => i.id === id && i.state === "failed" && !i.refused)) return;
      patch(id, { state: "waiting", dir: dir(), error: "", progress: null });
      void run();
    },
    cancel(id) {
      if (running?.id === id) running.ctrl.abort();
      else setItems((l) => l.filter((i) => i.id !== id || i.state !== "waiting"));
    },
    watch(n) {
      viewers++;
      notify = n;
      return () => {
        viewers--;
        if (!viewers) setItems((l) => l.filter((i) => i.state === "waiting" || i.state === "sending"));
      };
    },
  };
}

const queues = new Map<string, UploadQueue>();

/** The queue of the terminal with this session token. */
export function uploadsFor(t: TransferTarget): UploadQueue {
  let q = queues.get(t.token);
  if (!q) queues.set(t.token, (q = createUploadQueue({ ...t })));
  return q;
}

/** The files of a drop, folders marked. */
export function droppedFiles(dt: DataTransfer | null | undefined): PickedFile[] {
  const items = [...(dt?.items ?? [])].filter((i) => i.kind === "file");
  if (items.length && typeof items[0]!.webkitGetAsEntry === "function") {
    return items.flatMap((i) => {
      const folder = i.webkitGetAsEntry()?.isDirectory === true;
      const file = i.getAsFile();
      return file ? [{ file, folder }] : [];
    });
  }
  return [...(dt?.files ?? [])].map((file) => ({ file }));
}
