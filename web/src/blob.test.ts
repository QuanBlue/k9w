import { afterEach, describe, expect, it, vi } from "vitest";
import { copyImage, downloadBlob } from "./blob";

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("downloadBlob", () => {
  it("clicks a temporary download link and frees the URL later", () => {
    vi.useFakeTimers();
    const a = { href: "", download: "", rel: "", click: vi.fn(), remove: vi.fn() };
    const append = vi.fn();
    vi.stubGlobal("document", { createElement: () => a, body: { append } });
    vi.spyOn(URL, "createObjectURL").mockReturnValue("blob:1");
    const revoke = vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => {});
    downloadBlob("report.csv", new Blob(["x"]));
    expect([a.href, a.download, a.rel]).toEqual(["blob:1", "report.csv", "noopener"]);
    expect(append).toHaveBeenCalledWith(a);
    expect(a.click).toHaveBeenCalled();
    expect(a.remove).toHaveBeenCalled();
    expect(revoke).not.toHaveBeenCalled();
    vi.advanceTimersByTime(10_000);
    expect(revoke).toHaveBeenCalledWith("blob:1");
  });
});

describe("copyImage", () => {
  it("writes the PNG to the clipboard, or says it needs https", async () => {
    const png = Promise.resolve(new Blob(["p"], { type: "image/png" }));
    const write = vi.fn(async () => {});
    vi.stubGlobal("navigator", { clipboard: { write } });
    vi.stubGlobal("ClipboardItem", class {
      constructor(readonly items: Record<string, Promise<Blob>>) {}
    });
    await copyImage(png);
    expect(write).toHaveBeenCalledWith([expect.objectContaining({ items: { "image/png": png } })]);

    vi.stubGlobal("ClipboardItem", undefined);
    await expect(copyImage(png)).rejects.toThrow("https only");
    vi.stubGlobal("navigator", {});
    await expect(copyImage(png)).rejects.toThrow("https only");
  });
});
