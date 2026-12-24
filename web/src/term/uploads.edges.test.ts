// The upload queue: one transfer at a time, late results, drops the browser gives in odd ways.
import { describe, expect, it, vi } from "vitest";
import { createUploadQueue, droppedFiles } from "./uploads";

const f = (name: string) => ({ name, size: 1 }) as File;
const flush = () => new Promise((r) => setTimeout(r, 0));

describe("upload queue edges", () => {
  it("sends one at a time and tells a failure after the popover closed", async () => {
    const done: ((e?: Error) => void)[] = [];
    const send = vi.fn(() => new Promise<{ path: string; size: number }>((ok, fail) => done.push((e) => (e ? fail(e) : ok({ path: "", size: 1 })))));
    const q = createUploadQueue({ token: "t", cluster: "default" }, send);
    const notify = vi.fn();
    const close = q.watch(notify);
    q.add([{ file: f("a") }], 10);
    q.add([{ file: f("b") }], 10);
    expect(send).toHaveBeenCalledTimes(1);
    close();
    done[0]!(new Error("broke"));
    await flush();
    expect(notify).toHaveBeenCalledWith("upload of a failed: broke", "err");
    expect(send).toHaveBeenCalledTimes(2);
  });

  it("records a failure nobody was there to hear about", async () => {
    const q = createUploadQueue({ token: "t", cluster: "default" }, async () => Promise.reject(new Error("broke")));
    q.add([{ file: f("a") }], 10);
    await flush();
    expect(q.items()[0]).toMatchObject({ state: "failed", error: "broke" });
    // With the popover open the row says it; no notice is raised.
    const notify = vi.fn();
    q.watch(notify);
    q.add([{ file: f("b") }], 10);
    await flush();
    expect(q.items()[1]).toMatchObject({ state: "failed" });
    expect(notify).not.toHaveBeenCalled();
  });

  it("keeps the other viewers' list while one is still open", async () => {
    const q = createUploadQueue({ token: "t", cluster: "default" }, async () => ({ path: "/tmp/a", size: 1 }));
    const a = q.watch(vi.fn());
    q.watch(vi.fn());
    q.add([{ file: f("a") }], 10);
    await flush();
    a();
    expect(q.items()).toHaveLength(1);
  });

  it("skips dropped entries that give no file", () => {
    const item = (file: File | null, dir = false) => ({ kind: "file", webkitGetAsEntry: () => ({ isDirectory: dir }), getAsFile: () => file });
    const x = f("x");
    expect(droppedFiles({ items: [item(null), item(x, true), { kind: "string" }] } as unknown as DataTransfer)).toEqual([{ file: x, folder: true }]);
    expect(droppedFiles(null)).toEqual([]);
  });
});
