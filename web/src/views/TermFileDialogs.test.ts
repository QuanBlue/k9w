// The ⬆ upload and ⬇ download popovers of a terminal, over a fake queue and transfer.
import { createSignal } from "solid-js";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import type { UploadItem } from "../term/uploads";
import { DownloadDialog, UploadDialog, type FileDialogProps } from "./TermFileDialogs";

const h = vi.hoisted(() => ({ queue: null as any, download: vi.fn(), save: vi.fn() }));
vi.mock("../term/uploads", async (orig) => ({ ...(await orig<typeof import("../term/uploads")>()), uploadsFor: () => h.queue }));
vi.mock("../term/files", async (orig) => ({
  ...(await orig<typeof import("../term/files")>()),
  downloadFile: (...a: unknown[]) => h.download(...a),
  saveBlob: (...a: unknown[]) => h.save(...a),
}));
vi.mock("../components/InfoTip", () => ({ InfoTip: (p: { text: string }) => p.text, suppressFocusTip: (fn: () => void) => fn() }));

const walk = (n: Node): Node[] => [n, ...n.kids.flatMap(walk)];
const byClass = (root: Node, c: string) => walk(root).filter((n) => String(n.props.class ?? "").split(" ").includes(c));
const button = (root: Node, label: string) => findAll(root, "button").find((b) => b.props["aria-label"] === label || textOf(b).trim() === label)!;
const flush = () => new Promise<void>((r) => setTimeout(r, 0));
const ev = (o: Record<string, unknown> = {}) => ({ preventDefault: vi.fn(), stopPropagation: vi.fn(), ...o }) as any;

function fakeQueue() {
  const [items, setItems] = createSignal<UploadItem[]>([]);
  const [dir, setDir] = createSignal("/tmp");
  return { items, setItems, dir, setDir, add: vi.fn(), retry: vi.fn(), cancel: vi.fn(), watch: vi.fn(() => stopped), stopped: false };
}
const stopped = vi.fn();
const item = (o: Partial<UploadItem>): UploadItem => ({ id: 1, file: { name: "a.txt", size: 2048 } as File, refused: false, dir: "/tmp", state: "waiting", progress: null, path: "", error: "", ...o });

function mount(C: (p: FileDialogProps) => any, o: Partial<FileDialogProps> = {}) {
  const calls = { close: vi.fn(), done: vi.fn() };
  const root = createNode("root");
  const dispose = render(() => createComponent(C, { label: "web/app", target: { token: "t", cluster: "default" }, maxBytes: 4096, onClose: calls.close, onDone: calls.done, ...o }) as any, root);
  return { root, dispose, calls };
}

beforeEach(() => {
  // The test nodes have no select(); the dialog selects the default directory on mount.
  Object.defineProperty(Object.prototype, "select", { configurable: true, writable: true, value: () => {} });
  h.queue = fakeQueue();
  h.download.mockReset();
  h.save.mockReset();
  stopped.mockClear();
});
afterEach(() => void delete (Object.prototype as { select?: unknown }).select);

describe("upload popover", () => {
  it("keeps its keys to itself, closes with × and stops watching when gone", () => {
    const t = mount(UploadDialog);
    const dialog = walk(t.root).find((n) => n.props.role === "dialog")!;
    expect(dialog.props["aria-label"]).toBe("Upload to web/app");
    const typed = ev({ key: "a" });
    dialog.props.onKeyDown(typed);
    expect(typed.stopPropagation).toHaveBeenCalled();
    const esc = ev({ key: "Escape" });
    dialog.props.onKeyDown(esc);
    expect(esc.stopPropagation).not.toHaveBeenCalled();
    button(t.root, "Close").props.onClick();
    expect(t.calls.close).toHaveBeenCalled();
    expect(h.queue.watch).toHaveBeenCalledWith(t.calls.done);
    t.dispose();
    expect(stopped).toHaveBeenCalled();
  });

  it("takes the destination and says when it cannot be used", () => {
    const t = mount(UploadDialog, { isNode: true });
    const dir = findAll(t.root, "input")[0]!;
    expect(dir.props.value).toBe("/tmp");
    dir.props.onInput({ currentTarget: { value: "var" } });
    expect(textOf(t.root)).toContain("the directory must be absolute");
    expect(textOf(t.root)).toContain("Node filesystem is mounted at /host");
    findAll(t.root, "form")[0]!.props.onSubmit(ev());
    t.dispose();
  });

  it("adds dropped and chosen files, and opens the chooser on a click", () => {
    const t = mount(UploadDialog);
    const zone = byClass(t.root, "term-dropzone")[0]!;
    const chooser = byClass(t.root, "term-dropzone-input")[0]!;
    let clicked = 0;
    (chooser as any).click = () => clicked++;
    zone.props.onClick();
    expect(clicked).toBe(1);
    const stop = ev();
    chooser.props.onClick(stop);
    expect(stop.stopPropagation).toHaveBeenCalled();

    const label = () => textOf(byClass(t.root, "term-dropzone-label")[0]!);
    zone.props.onDragEnter(ev());
    zone.props.onDragEnter(ev());
    expect(label()).toBe("Release to upload");
    zone.props.onDragLeave(ev());
    expect(label()).toBe("Release to upload");
    zone.props.onDragLeave(ev());
    expect(label()).toBe("Drag your files here");
    zone.props.onDragLeave(ev());
    const dt = { dropEffect: "none" };
    zone.props.onDragOver(ev({ dataTransfer: dt }));
    expect(dt.dropEffect).toBe("copy");
    expect(label()).toBe("Release to upload");
    zone.props.onDragOver(ev({ dataTransfer: null }));

    const f = { name: "x" };
    zone.props.onDrop(ev({ dataTransfer: { files: [f] } }));
    expect(label()).toBe("Drag your files here");
    expect(h.queue.add).toHaveBeenLastCalledWith([{ file: f }], 4096);
    zone.props.onDrop(ev({ dataTransfer: { files: [] } }));
    expect(h.queue.add).toHaveBeenCalledTimes(1);

    const target = { files: [f], value: "C:\\x" };
    chooser.props.onChange({ currentTarget: target });
    expect(h.queue.add).toHaveBeenCalledTimes(2);
    expect(target.value).toBe("");
    chooser.props.onChange({ currentTarget: { files: null, value: "" } });
    expect(h.queue.add).toHaveBeenCalledTimes(2);
    t.dispose();
  });

  it("shows each file's state, with cancel and retry", () => {
    const t = mount(UploadDialog);
    const rows = () => findAll(t.root, "li");
    h.queue.setItems([
      item({ id: 1 }),
      item({ id: 2, state: "sending", progress: { loaded: 1024, total: 2048 } }),
      item({ id: 3, state: "sending", progress: { loaded: 2048, total: 2048 } }),
      item({ id: 4, state: "done", path: "/tmp/a.txt" }),
      item({ id: 5, state: "failed", error: "boom", progress: { loaded: 5 } }),
      item({ id: 6, state: "failed", error: "folder", refused: true }),
      item({ id: 7, state: "sending", progress: null }),
    ]);
    const text = rows().map((r) => textOf(r));
    expect(text[0]).toContain("waiting");
    expect(text[1]).toContain("1 KiB of 2 KiB");
    expect(text[1]).toContain("50%");
    expect(text[2]).toContain("writing in the container…");
    expect(text[3]).toContain("2 KiB in /tmp");
    expect(text[4]).toContain("⚠ boom");
    expect(text[4]).toContain("100%");
    expect(text[5]).not.toContain("%");
    expect(text[6]).toContain("0 B of 2 KiB");
    expect(findAll(rows()[3]!, "svg")).toHaveLength(1);
    button(rows()[0]!, "Cancel a.txt").props.onClick();
    expect(h.queue.cancel).toHaveBeenCalledWith(1);
    button(rows()[4]!, "Retry a.txt").props.onClick();
    expect(h.queue.retry).toHaveBeenCalledWith(5);
    expect(button(rows()[5]!, "Retry a.txt")).toBeUndefined();
    t.dispose();
  });
});

describe("download popover", () => {
  const setup = (o: Partial<FileDialogProps> = {}) => {
    const t = mount(DownloadDialog, o);
    const input = () => findAll(t.root, "input")[0]!;
    const type = (v: string) => input().props.onInput({ currentTarget: { value: v } });
    const submit = async () => {
      findAll(t.root, "form")[0]!.props.onSubmit(ev());
      await flush();
    };
    const error = () => walk(t.root).find((n) => n.props["data-term-file-error"] !== undefined);
    return { ...t, input, type, submit, error };
  };

  it("asks for a path and saves the file under the server's name", async () => {
    h.download.mockImplementation(async (_t: unknown, o: any) => {
      o.onProgress({ loaded: 512, total: 1024 });
      o.onName("served.log");
      return new Blob(["ab"]);
    });
    const t = setup();
    expect(walk(t.root).find((n) => n.props.role === "dialog")!.props["aria-label"]).toBe("Download from web/app");
    expect(textOf(t.root)).toContain("Files up to 4 KiB");
    expect(t.input().props.placeholder).toBe("/tmp/file");
    button(t.root, "Close").props.onClick();
    expect(t.calls.close).toHaveBeenCalled();
    await t.submit();
    expect(textOf(t.error()!)).toBe("type the path of the file");
    t.type("/var/log/app.log");
    await t.submit();
    expect(h.save).toHaveBeenCalledWith(expect.any(Blob), "served.log");
    expect(t.calls.done).toHaveBeenCalledWith("downloaded /var/log/app.log (2 B)", "ok");
    expect(textOf(t.root)).toContain("512 B of 1 KiB (50%)");
    t.dispose();
  });

  it("shows progress of unknown size, ignores a second submit and aborts when closed", async () => {
    let signal!: AbortSignal;
    h.download.mockImplementation((_t: unknown, o: any) => {
      signal = o.signal;
      o.onProgress({ loaded: 100 });
      return new Promise(() => {});
    });
    const t = setup({ isNode: true });
    expect(t.input().props.placeholder).toBe("/host/path/to/file");
    expect(textOf(t.root)).toContain("put /host before the path it shows");
    t.type("/host/etc/hosts");
    await t.submit();
    await t.submit();
    expect(h.download).toHaveBeenCalledTimes(1);
    expect(t.input().props.disabled).toBe(true);
    const row = byClass(t.root, "term-progress-row")[0] ?? walk(t.root).find((n) => n.props["data-term-progress"] !== undefined)!;
    expect(textOf(row)).toBe("100 B");
    button(t.root, "&lt;Close&gt;").props.onClick();
    expect(t.calls.close).toHaveBeenCalled();
    t.dispose();
    expect(signal.aborted).toBe(true);
  });

  it("says why a download failed until the path is changed", async () => {
    h.download.mockRejectedValue(new ApiError(403, "forbidden", "no"));
    const t = setup();
    t.type("/etc/shadow");
    await t.submit();
    expect(textOf(t.error()!)).toBe("file transfer is not allowed for your role here");
    expect(t.input().props.disabled).toBe(false);
    t.type("/etc/hosts");
    expect(t.error()).toBeUndefined();
    t.dispose();
  });
});
