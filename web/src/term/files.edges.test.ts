// File transfer: the paths files.test.ts leaves out (default transport, odd answers, save, texts).
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError, setCsrfToken } from "../api";
import { downloadFile, errorOf, fileNameOf, pathProblem, saveBlob, setTransportForTest, tooLargeText, transferErrorText, uploadFile } from "./files";

afterEach(() => {
  setTransportForTest(undefined);
  setCsrfToken("");
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

const target = { token: "tok", cluster: "default" };
const file = new Blob(["abc"]);

/** An XHR that answers on send with what the test sets. */
function xhr(answer: (x: any) => void) {
  return () => {
    const x: any = { headers: {}, upload: { onprogress: null }, open() {}, abort: () => x.onabort?.(), setRequestHeader: (k: string, v: string) => (x.headers[k] = v), send: () => answer(x) };
    xhr.last = x;
    return x as XMLHttpRequest;
  };
}
xhr.last = undefined as any;

describe("upload edges", () => {
  const up = (o: object = {}) => uploadFile(target, { dir: "/tmp", file, name: "a", maxBytes: 100, ...o });

  it("uses the browser's XMLHttpRequest and fetch by default", async () => {
    const sent: string[] = [];
    vi.stubGlobal(
      "XMLHttpRequest",
      class {
        open(m: string) {
          sent.push(m);
        }
        setRequestHeader() {}
        status = 200;
        responseText = "";
        upload = null;
        onload?: () => void;
        send() {
          this.onload?.();
        }
      },
    );
    vi.stubGlobal("fetch", async () => new Response("hi"));
    for (let i = 0; i < 2; i++) {
      // Initially, and again after a test's transport was removed.
      await expect(up()).resolves.toEqual({ path: "", size: 3 });
      await expect((await downloadFile(target, { path: "/a" })).text()).resolves.toBe("hi");
      setTransportForTest({});
    }
    expect(sent).toEqual(["POST", "POST"]);
  });

  it("sends no CSRF header without a token, and reports progress of unknown length against the file", async () => {
    const progress = vi.fn();
    setTransportForTest({
      xhr: xhr((x) => {
        x.upload.onprogress({ loaded: 2, total: 0, lengthComputable: false });
        x.status = 200;
        x.responseText = "not json";
        x.onload();
      }),
    });
    await expect(up({ onProgress: progress })).resolves.toEqual({ path: "", size: 3 });
    expect(progress).toHaveBeenCalledWith({ loaded: 2, total: 3 });
    expect(xhr.last.headers["X-CSRF-Token"]).toBeUndefined();
  });

  it("fails when the server cannot be reached, and cancels on abort", async () => {
    setTransportForTest({ xhr: xhr((x) => x.onerror()) });
    await expect(up()).rejects.toMatchObject({ code: "network", message: "server unreachable" });
    const ctrl = new AbortController();
    setTransportForTest({ xhr: xhr(() => queueMicrotask(() => ctrl.abort())) });
    await expect(up({ signal: ctrl.signal })).rejects.toMatchObject({ code: "aborted" });
  });
});

describe("download edges", () => {
  const down = (res: Partial<Response> | (() => Promise<never>), o: object = {}) => {
    setTransportForTest({ fetch: (typeof res === "function" ? res : async () => res as Response) as typeof fetch });
    return downloadFile(target, { path: "/var/x", ...o });
  };
  const ok = (headers: Record<string, string>, extra: object) => ({ ok: true, headers: new Headers(headers), ...extra }) as Partial<Response>;

  it("reads a body that cannot be streamed, taking the size from the blob when not told", async () => {
    const progress = vi.fn();
    const onName = vi.fn();
    await down(ok({}, { body: null, blob: async () => new Blob(["abcd"]) }), { onProgress: progress, onName });
    expect(progress).toHaveBeenLastCalledWith({ loaded: 4, total: 4 });
    expect(onName).not.toHaveBeenCalled();
    await down(ok({ "Content-Length": "9", "Content-Disposition": 'attachment; filename="n.log"' }, { body: {}, blob: async () => new Blob(["ab"]) }), { onProgress: progress, onName });
    expect(progress).toHaveBeenLastCalledWith({ loaded: 2, total: 9 });
    expect(onName).toHaveBeenCalledWith("n.log");
  });

  it("skips empty chunks and falls back to a plain type", async () => {
    const chunks = [{ done: false, value: undefined }, { done: false, value: new Uint8Array([1, 2]) }, { done: true }];
    const b = await down(ok({}, { body: { getReader: () => ({ read: async () => chunks.shift() }) } }));
    expect(b.size).toBe(2);
    expect(b.type).toBe("application/octet-stream");
  });

  it("reports an unreadable error answer and an abort", async () => {
    await expect(down({ ok: false, status: 500, statusText: "Boom", text: () => Promise.reject(new Error("x")) })).rejects.toMatchObject({ status: 500 });
    const ctrl = new AbortController();
    ctrl.abort();
    await expect(down(() => Promise.reject(new Error("x")), { signal: ctrl.signal })).rejects.toMatchObject({ code: "aborted" });
    await expect(down(() => Promise.reject(new Error("x")))).rejects.toMatchObject({ code: "network" });
  });

  it("saves a blob through a temporary link and frees it later", () => {
    vi.useFakeTimers();
    const a = { click: vi.fn(), remove: vi.fn() } as any;
    const append = vi.fn();
    vi.stubGlobal("document", { createElement: () => a, body: { appendChild: append } });
    const revoke = vi.fn();
    vi.stubGlobal("URL", { createObjectURL: () => "blob:1", revokeObjectURL: revoke });
    saveBlob(new Blob(), "x.log");
    expect(a).toMatchObject({ href: "blob:1", download: "x.log", rel: "noopener" });
    expect(append).toHaveBeenCalledWith(a);
    expect(a.click).toHaveBeenCalled();
    expect(a.remove).toHaveBeenCalled();
    vi.advanceTimersByTime(30_000);
    expect(revoke).toHaveBeenCalledWith("blob:1");
  });
});

describe("transfer texts", () => {
  it("words the size, the path and the names", () => {
    expect(tooLargeText(1024)).toContain("File too large. The limit is 1 KiB");
    expect(tooLargeText(1024, 1025)).toContain("(just over 1 KiB)");
    expect(tooLargeText(5 * 1024 ** 2, 5 * 1024 ** 2 + 1)).toContain("(just over 5 MiB)");
    expect(tooLargeText(1024, 2048)).toContain("(2 KiB)");
    expect(pathProblem("  ", "file")).toBe("type the path of the file");
    expect(pathProblem("", "directory")).toBe("type the directory");
    expect(pathProblem("a", "file")).toBe("the path must be absolute (start with /)");
    expect(fileNameOf('attachment; filename="a/.."')).toBe("");
    expect(errorOf(400, "Bad", JSON.stringify({ code: "x" })).message).toBeTruthy();
    expect(errorOf(400, "Bad", JSON.stringify({ error: { message: "why" } })).message).toBe("why");
  });

  it("adds the server's words only where there are any", () => {
    const t = (code: string, message: string, status = 400, max?: number) => transferErrorText(new ApiError(status, code, message), max);
    expect(t("file_too_large", "File too large already", 413, 1024)).toBe("File too large already");
    expect(t("file_too_large", "too big", 413, 1024)).toContain("The limit is 1 KiB");
    expect(t("file_too_large", "too big", 400, 1024)).toBe("too big");
    expect(t("not_found", "HTTP 404")).toBe("not found in the container");
    expect(t("not_found", "/x")).toBe("not found in the container: /x");
    for (const [code, head] of [
      ["invalid_name", "the server refused the file name"],
      ["invalid_path", "the server refused the path"],
      ["write_failed", "the file could not be written in the container"],
      ["read_failed", "the file could not be read in the container"],
    ] as const) {
      expect(t(code, "")).toBe(head);
      expect(t(code, "why")).toBe(`${head}: why`);
    }
    expect(t("other", "")).toBeTruthy();
    expect(t("other", "said")).toBe("said");
    expect(transferErrorText(new Error("plain"))).toBe("plain");
  });
});
