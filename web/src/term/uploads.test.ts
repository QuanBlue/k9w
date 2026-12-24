import { describe, expect, it, vi } from "vitest";
import { ApiError } from "../api";
import { createUploadQueue, droppedFiles, uploadsFor } from "./uploads";

const file = (name: string, size = 3) => ({ name, size }) as File;
const tick = () => new Promise((r) => setTimeout(r, 0));

function setup() {
  const calls: { o: any; ok: (v: { path: string; size: number }) => void; fail: (e: unknown) => void }[] = [];
  const send = vi.fn(
    (_t: unknown, o: any) =>
      new Promise<{ path: string; size: number }>((ok, fail) => {
        calls.push({ o, ok, fail });
        o.signal.addEventListener("abort", () => fail(new ApiError(0, "aborted", "upload cancelled")));
      }),
  );
  const q = createUploadQueue({ token: "t", cluster: "default" }, send as any);
  return { q, calls, states: () => q.items().map((i) => i.state) };
}

describe("upload queue", () => {
  it("sends files at once, one after the other, to the directory set when they were added", async () => {
    const { q, calls, states } = setup();
    q.setDir("/data/");
    q.add([{ file: file("a") }, { file: file("b") }], 100);
    q.setDir("/other");
    expect(states()).toEqual(["sending", "waiting"]);
    expect(calls).toHaveLength(1);
    expect(calls[0]!.o).toMatchObject({ dir: "/data/", name: "a", maxBytes: 100 });
    calls[0]!.o.onProgress({ loaded: 1, total: 3 });
    expect(q.items()[0]!.progress).toEqual({ loaded: 1, total: 3 });
    calls[0]!.ok({ path: "", size: 3 });
    await tick();
    expect(states()).toEqual(["done", "sending"]);
    expect(q.items()[0]!.path).toBe("/data/a");
    expect(calls[1]!.o.dir).toBe("/data/");
  });

  it("goes on after a failure; retry sends to the directory set now", async () => {
    const { q, calls, states } = setup();
    q.add([{ file: file("a") }, { file: file("b") }], 100);
    calls[0]!.fail(new ApiError(422, "write_failed", "permission denied"));
    await tick();
    expect(states()).toEqual(["failed", "sending"]);
    expect(q.items()[0]!.error).toContain("permission denied");
    calls[1]!.ok({ path: "/tmp/b", size: 3 });
    await tick();
    q.setDir("/data");
    q.retry(q.items()[0]!.id);
    expect(calls[2]!.o.dir).toBe("/data");
    q.retry(q.items()[1]!.id);
    expect(states()).toEqual(["sending", "done"]);
  });

  it("cancels the running upload and drops a waiting one", async () => {
    const { q, states } = setup();
    q.add([{ file: file("a") }, { file: file("b") }], 100);
    q.cancel(q.items()[1]!.id);
    expect(states()).toEqual(["sending"]);
    q.cancel(q.items()[0]!.id);
    await tick();
    expect(states()).toEqual(["failed"]);
    expect(q.items()[0]!.error).toBe("cancelled");
  });

  it("keeps running when the popover closes, and tells the result then", async () => {
    const { q, calls, states } = setup();
    const notify = vi.fn();
    const close = q.watch(notify);
    q.add([{ file: file("a") }, { file: file("b") }, { file: file("c") }], 100);
    calls[0]!.ok({ path: "/tmp/a", size: 3 });
    await tick();
    expect(notify).not.toHaveBeenCalled();
    close();
    expect(states()).toEqual(["sending", "waiting"]);
    calls[1]!.ok({ path: "/tmp/b", size: 3 });
    await tick();
    expect(notify).toHaveBeenLastCalledWith("uploaded b to /tmp/b (3 B)", "ok");
    calls[2]!.fail(new ApiError(0, "network", "server unreachable"));
    await tick();
    expect(notify).toHaveBeenLastCalledWith("upload of c failed: server unreachable", "err");
  });

  it("refuses a folder and a file over the limit, and keeps one queue per terminal", () => {
    const { q, calls, states } = setup();
    q.add([{ file: file("dir"), folder: true }], 100);
    expect(states()).toEqual(["failed"]);
    q.retry(q.items()[0]!.id);
    expect(calls).toHaveLength(0);
    q.add([{ file: file("big", 101) }, { file: file("ok", 100) }], 100);
    expect(states()).toEqual(["failed", "failed", "sending"]);
    expect(q.items()[1]!.error).toMatch(/^File too large \(101 B\)\. The limit is 100 B per file\./);
    expect(uploadsFor({ token: "x", cluster: "a" })).toBe(uploadsFor({ token: "x", cluster: "a" }));
    expect(uploadsFor({ token: "y", cluster: "a" })).not.toBe(uploadsFor({ token: "x", cluster: "a" }));
  });

  it("reads the files of a drop", () => {
    const f = file("a");
    const item = (isDirectory: boolean) => ({ kind: "file", getAsFile: () => f, webkitGetAsEntry: () => ({ isDirectory }) });
    expect(droppedFiles({ items: [item(false), item(true), { kind: "string" }], files: [] } as any)).toEqual([
      { file: f, folder: false },
      { file: f, folder: true },
    ]);
    expect(droppedFiles({ files: [f] } as any)).toEqual([{ file: f }]);
    expect(droppedFiles(null)).toEqual([]);
  });
});
