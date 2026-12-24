import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, setCsrfToken } from "../api";
import { finishStepUp, stepUpPending } from "../auth/stepup";
import { baseName, downloadFile, errorOf, fileNameOf, fmtBytes, nameProblem, pathProblem, percent, setTransportForTest, transferErrorText, uploadFile } from "./files";

class FakeXhr {
  static all: FakeXhr[] = [];
  upload: { onprogress: ((e: { loaded: number; total: number; lengthComputable: boolean }) => void) | null } = { onprogress: null };
  status = 0;
  statusText = "";
  responseText = "";
  headers: Record<string, string> = {};
  method = "";
  url = "";
  body: unknown;
  withCredentials = false;
  onload: (() => void) | null = null;
  onerror: (() => void) | null = null;
  onabort: (() => void) | null = null;
  open(m: string, u: string) {
    this.method = m;
    this.url = u;
  }
  setRequestHeader(k: string, v: string) {
    this.headers[k] = v;
  }
  send(b: unknown) {
    this.body = b;
    FakeXhr.all.push(this);
  }
  abort() {
    this.onabort?.();
  }
  respond(status: number, body: string) {
    this.status = status;
    this.responseText = body;
    this.onload?.();
  }
}

const file = (n: number, name = "a.txt") => Object.assign(new Blob([new Uint8Array(n)]), { name });
const tick = () => new Promise((r) => setTimeout(r, 0));

beforeEach(() => {
  FakeXhr.all = [];
  setTransportForTest({ xhr: () => new FakeXhr() as unknown as XMLHttpRequest });
  setCsrfToken("csrf-1");
});
afterEach(() => {
  setTransportForTest(undefined);
  setCsrfToken("");
});

describe("terminal file upload", () => {
  it("refuses a file over the server's maximum before sending anything", async () => {
    const e = await uploadFile({ token: "tok", cluster: "default" }, { dir: "/tmp", file: file(2048), name: "big.bin", maxBytes: 1024 }).catch((x) => x);
    expect(e).toBeInstanceOf(ApiError);
    expect(e.code).toBe("file_too_large");
    expect(transferErrorText(e, 1024)).toBe("File too large (2 KiB). The limit is 1 KiB per file. Compress or split it, or ask an admin to raise the limit in Admin > Server.");
    expect(FakeXhr.all).toHaveLength(0);
  });

  it("refuses a relative directory or a bad name", async () => {
    const e = await uploadFile({ token: "tok", cluster: "default" }, { dir: "tmp", file: file(1), name: "a", maxBytes: 10 }).catch((x) => x);
    expect(e.message).toBe("the directory must be absolute (start with /)");
    const e2 = await uploadFile({ token: "tok", cluster: "default" }, { dir: "/tmp", file: file(1), name: "a/b", maxBytes: 10 }).catch((x) => x);
    expect(e2.code).toBe("invalid_name");
    expect(FakeXhr.all).toHaveLength(0);
  });

  it("posts the raw file with the CSRF token and the cluster, reports progress and the result", async () => {
    const progress = vi.fn();
    const p = uploadFile({ token: "t/k", cluster: "lab" }, { dir: "/var/tmp", file: file(10), name: "a b.txt", maxBytes: 100, onProgress: progress });
    await tick();
    const x = FakeXhr.all[0]!;
    expect(x.method).toBe("POST");
    expect(x.url).toBe("/api/terminal/t%2Fk/upload?dir=%2Fvar%2Ftmp&name=a%20b.txt");
    expect(x.headers).toMatchObject({ "X-CSRF-Token": "csrf-1", "Content-Type": "application/octet-stream" });
    // The server takes the cluster from the session.
    expect(x.headers["X-K9w-Cluster"]).toBeUndefined();
    expect(x.withCredentials).toBe(true);
    expect((x.body as Blob).size).toBe(10);
    x.upload.onprogress!({ loaded: 5, total: 10, lengthComputable: true });
    expect(progress).toHaveBeenCalledWith({ loaded: 5, total: 10 });
    x.respond(200, JSON.stringify({ path: "/var/tmp/a b.txt", size: 10 }));
    await expect(p).resolves.toEqual({ path: "/var/tmp/a b.txt", size: 10 });
  });

  it("sends no cluster header (the session names the cluster)", async () => {
    const p = uploadFile({ token: "tok", cluster: "default" }, { dir: "/tmp", file: file(1), name: "a", maxBytes: 10 });
    await tick();
    expect(FakeXhr.all[0]!.headers["X-K9w-Cluster"]).toBeUndefined();
    FakeXhr.all[0]!.respond(200, "{}");
    await expect(p).resolves.toEqual({ path: "", size: 1 });
  });

  it("maps the server's error codes to clear texts", async () => {
    const cases: [number, string, string][] = [
      [413, JSON.stringify({ code: "file_too_large", message: "too large" }), "File too large. The limit is 100 B per file. Compress or split it, or ask an admin to raise the limit in Admin > Server."],
      [404, JSON.stringify({ code: "unknown_session", message: "no such session" }), "the terminal session is gone (it ended, or the server restarted): open the terminal again"],
      [404, JSON.stringify({ error: { code: "not_found", message: "/tmp: no such directory" } }), "not found in the container: /tmp: no such directory"],
      [422, JSON.stringify({ code: "no_tools", message: "no sh" }), "the container image has no shell tools to copy files with (it needs sh and cat); use a debug container with a fuller image"],
      [500, "oops", "HTTP 500"],
    ];
    for (const [status, body, text] of cases) {
      FakeXhr.all = [];
      const p = uploadFile({ token: "tok", cluster: "default" }, { dir: "/tmp", file: file(1), name: "a", maxBytes: 100 }).catch((x) => x);
      await tick();
      FakeXhr.all[0]!.respond(status, body);
      expect(transferErrorText(await p, 100)).toBe(text);
    }
  });

  it("asks for a step-up and sends again", async () => {
    const p = uploadFile({ token: "tok", cluster: "default" }, { dir: "/tmp", file: file(1), name: "a", maxBytes: 10 });
    await tick();
    FakeXhr.all[0]!.respond(401, JSON.stringify({ error: { code: "stepup_required", message: "verify" } }));
    await tick();
    expect(stepUpPending()).toBe(true);
    finishStepUp(true);
    await tick();
    expect(FakeXhr.all).toHaveLength(2);
    FakeXhr.all[1]!.respond(200, JSON.stringify({ path: "/tmp/a", size: 1 }));
    await expect(p).resolves.toEqual({ path: "/tmp/a", size: 1 });

    const p2 = uploadFile({ token: "tok", cluster: "default" }, { dir: "/tmp", file: file(1), name: "a", maxBytes: 10 }).catch((x) => x);
    await tick();
    FakeXhr.all[2]!.respond(401, JSON.stringify({ error: { code: "stepup_required", message: "verify" } }));
    await tick();
    finishStepUp(false);
    expect(transferErrorText(await p2)).toBe("file transfer needs a recent two-factor verification (step-up cancelled)");
  });

  it("can be cancelled", async () => {
    const ctrl = new AbortController();
    const p = uploadFile({ token: "tok", cluster: "default" }, { dir: "/tmp", file: file(1), name: "a", maxBytes: 10, signal: ctrl.signal }).catch((x) => x);
    await tick();
    ctrl.abort();
    expect(transferErrorText(await p)).toBe("cancelled");
  });
});

describe("terminal file download", () => {
  it("streams the body with progress when the size is known", async () => {
    const fetchMock = vi.fn(async () => new Response(new Blob([new Uint8Array([1, 2, 3, 4, 5, 6])]).stream(), { status: 200, headers: { "X-K9w-File-Size": "6", "Content-Type": "text/plain", "Content-Disposition": "attachment; filename*=UTF-8''r%C3%A9sum%C3%A9.log" } }));
    setTransportForTest({ fetch: fetchMock as unknown as typeof fetch });
    const progress = vi.fn();
    const onName = vi.fn();
    const blob = await downloadFile({ token: "tok", cluster: "lab" }, { path: "/var/log/app.log", onProgress: progress, onName });
    expect(onName).toHaveBeenCalledWith("résumé.log");
    expect(blob.size).toBe(6);
    const [url, init] = fetchMock.mock.calls[0] as unknown as [string, RequestInit];
    expect(url).toBe("/api/terminal/tok/download?path=%2Fvar%2Flog%2Fapp.log");
    expect((init.headers as Record<string, string>)["X-K9w-Cluster"]).toBeUndefined();
    expect(progress).toHaveBeenCalledWith({ loaded: 0, total: 6 });
    expect(progress).toHaveBeenLastCalledWith({ loaded: 6, total: 6 });
  });

  it("refuses a relative path and reports the server's errors", async () => {
    const e = await downloadFile({ token: "tok", cluster: "default" }, { path: "log.txt" }).catch((x) => x);
    expect(e.message).toBe("the path must be absolute (start with /)");
    setTransportForTest({ fetch: (async () => new Response(JSON.stringify({ code: "not_found", message: "no such file" }), { status: 404 })) as unknown as typeof fetch });
    const e2 = await downloadFile({ token: "tok", cluster: "default" }, { path: "/nope" }).catch((x) => x);
    expect(transferErrorText(e2)).toBe("not found in the container: no such file");
    setTransportForTest({ fetch: (async () => Promise.reject(new TypeError("offline"))) as unknown as typeof fetch });
    const e3 = await downloadFile({ token: "tok", cluster: "default" }, { path: "/x" }).catch((x) => x);
    expect(e3.code).toBe("network");
  });
});

describe("file helpers", () => {
  it("checks upload names as the server does, and reads the served file name", () => {
    expect(nameProblem("a.txt")).toBe("");
    expect(nameProblem("")).not.toBe("");
    expect(nameProblem("a..b")).toBe("the file name may not contain ..");
    expect(nameProblem("a/b")).toBe("the file name may not contain /");
    expect(nameProblem("a\u0000b")).not.toBe("");
    expect(nameProblem("é".repeat(128))).toMatch(/255 bytes/);
    expect(nameProblem("e".repeat(255))).toBe("");
    expect(fileNameOf("attachment; filename*=UTF-8''a%20b.txt")).toBe("a b.txt");
    expect(fileNameOf('attachment; filename="x.log"')).toBe("x.log");
    expect(fileNameOf("attachment; filename*=UTF-8''..%2F..%2Fetc%2Fpasswd")).toBe("passwd");
    expect(fileNameOf("attachment; filename*=UTF-8''%E0%A4%A")).toBe("");
    expect(fileNameOf(null)).toBe("");
  });

  it("gives each server refusal a short text", () => {
    for (const [status, code] of [[400, "invalid_name"], [400, "invalid_path"], [400, "incomplete_body"], [411, "length_required"], [403, "not_readable"], [403, "feature_disabled"], [403, "namespace_protected"], [403, "forbidden"], [422, "write_failed"], [422, "read_failed"], [429, "too_many_transfers"], [502, "exec_failed"]] as const) {
      const t = transferErrorText(errorOf(status, "", JSON.stringify({ error: { code, message: "" } })));
      expect(t, code).not.toMatch(/^HTTP|^$/);
    }
    expect(transferErrorText(errorOf(429, "", JSON.stringify({ error: { code: "too_many_transfers", message: "x" } })))).toContain("at most 3");
  });

  it("formats sizes, percents, paths and names", () => {
    expect(fmtBytes(512)).toBe("512 B");
    expect(fmtBytes(1536)).toBe("1.5 KiB");
    expect(fmtBytes(20 * 1024 * 1024)).toBe("20 MiB");
    expect(percent({ loaded: 1, total: 4 })).toBe(25);
    expect(percent({ loaded: 1 })).toBeNull();
    expect(pathProblem("", "file")).toBe("type the path of the file");
    expect(pathProblem("/tmp/", "file")).toBe("the path names a directory: add the file name");
    expect(pathProblem("/tmp", "directory")).toBe("");
    expect(baseName("/var/log/app.log")).toBe("app.log");
    expect(baseName("/")).toBe("download");
    expect(errorOf(502, "Bad Gateway", "").message).toBe("k9w server not reachable through the proxy (HTTP 502)");
  });
});
