import { describe, expect, it } from "vitest";
import { cellText, decodeBinary, encodeBinary, parseFrame } from "./protocol";

describe("binary frame codec (B.4)", () => {
  it("lays out [N][id][payload]", () => {
    const b = encodeBinary("12", "ls\r");
    expect([...b]).toEqual([2, 0x31, 0x32, 0x6c, 0x73, 0x0d]);
  });

  it("round-trips bytes and UTF-8", () => {
    const payload = new Uint8Array([0, 1, 2, 255, 0x1b, 0x5b]);
    const d = decodeBinary(encodeBinary("3", payload).buffer);
    expect(d?.id).toBe("3");
    expect([...d!.payload]).toEqual([...payload]);
    const u = decodeBinary(encodeBinary("abc", "héllo ✓"));
    expect(new TextDecoder().decode(u!.payload)).toBe("héllo ✓");
  });

  it("accepts ids up to 255 bytes and an empty payload", () => {
    const id = "x".repeat(255);
    const d = decodeBinary(encodeBinary(id, ""));
    expect(d).toEqual({ id, payload: new Uint8Array() });
  });

  it("rejects bad ids on encode", () => {
    expect(() => encodeBinary("", "x")).toThrow();
    expect(() => encodeBinary("x".repeat(256), "x")).toThrow();
    expect(() => encodeBinary("é", "x")).toThrow();
  });

  it("rejects truncated or malformed frames on decode", () => {
    expect(decodeBinary(new Uint8Array())).toBeNull();
    expect(decodeBinary(new Uint8Array([0, 1]))).toBeNull();
    expect(decodeBinary(new Uint8Array([5, 0x31]))).toBeNull();
    expect(decodeBinary(new Uint8Array([1, 0x0a, 0x41]))).toBeNull();
  });
});

describe("parseFrame", () => {
  it("parses stream frames and err reasons", () => {
    expect(parseFrame('{"id":"2","t":"log","lines":["a","b"]}')).toEqual({ id: "2", t: "log", lines: ["a", "b"] });
    expect(parseFrame('{"id":"2","t":"end"}')).toEqual({ id: "2", t: "end" });
    expect(parseFrame('{"id":"3","t":"exit","code":130}')).toEqual({ id: "3", t: "exit", code: 130 });
    expect(parseFrame('{"id":"3","t":"err","code":401,"reason":"stepup_required","message":"x"}')).toEqual({
      id: "3",
      t: "err",
      code: 401,
      reason: "stepup_required",
      message: "x",
    });
    expect(parseFrame('{"id":"1","t":"err","code":403}')).toEqual({ id: "1", t: "err", code: 403, message: "" });
    expect(parseFrame('{"id":"1","t":"err","reason":""}')).toEqual({ id: "1", t: "err", code: 0, message: "" });
    expect(parseFrame('{"id":"1","t":"diff","add":[],"del":[]}')).toEqual({ id: "1", t: "diff", add: [], del: [] });
    expect(parseFrame('{"id":"1","t":"stale","code":503,"message":"lag"}')).toEqual({ id: "1", t: "stale", code: 503, message: "lag" });
    expect(parseFrame('{"id":"1","t":"stale"}')).toEqual({ id: "1", t: "stale", code: 0, message: "" });
    expect(parseFrame('{"id":"2","t":"log","lines":["a",123]}')).toEqual({ id: "2", t: "log", lines: ["a", "123"] });
    expect(parseFrame('{"id":"3","t":"exit"}')).toEqual({ id: "3", t: "exit", code: -1 });
    expect(parseFrame('{"id":"4","t":"stats","cpu":12.6,"mem":"bad","reason":"ok"}')).toEqual({ id: "4", t: "stats", cpu: 13, mem: null, reason: "ok" });
    expect(parseFrame('{"id":"4","t":"stats","cpu":1,"mem":2,"history":[[3,4.4],null]}')).toEqual({
      id: "4",
      t: "stats",
      cpu: 1,
      mem: 2,
      history: [
        { cpu: 3, mem: 4 },
        { cpu: null, mem: null },
      ],
    });
    expect(parseFrame('{"id":"5","t":"ai","ev":"done"}')).toEqual({ id: "5", t: "ai", ev: "done" });
    expect(parseFrame('{"id":"6","t":"debugStatus","text":"pulling image busybox:1.36"}')).toEqual({
      id: "6",
      t: "debugStatus",
      text: "pulling image busybox:1.36",
    });
    expect(parseFrame('{"id":"6","t":"debugReady","pod":"web-0","container":"debugger-ab12c","ns":"default"}')).toEqual({
      id: "6",
      t: "debugReady",
      pod: "web-0",
      container: "debugger-ab12c",
      ns: "default",
    });
    expect(
      parseFrame('{"id":"7","t":"term","session":"q2N4b3BxcnN0dXZ3eHl6MA","cluster":"default","ns":"web","pod":"api-0","container":"app"}'),
    ).toEqual({ id: "7", t: "term", session: "q2N4b3BxcnN0dXZ3eHl6MA", cluster: "default", ns: "web", pod: "api-0", container: "app" });
    // The pod's default container: an empty container name.
    expect(parseFrame('{"id":"7","t":"term","session":"tok","cluster":"prod","ns":"web","pod":"api-0","container":""}')).toEqual({
      id: "7",
      t: "term",
      session: "tok",
      cluster: "prod",
      ns: "web",
      pod: "api-0",
      container: "",
    });
    // No token: nothing to transfer files with.
    expect(parseFrame('{"id":"7","t":"term","cluster":"default","ns":"web","pod":"api-0","container":"app"}')).toBeNull();
    expect(parseFrame('{"id":"7","t":"term","session":"","cluster":"default"}')).toBeNull();
    expect(parseFrame('{"id":"7","t":"term","session":42}')).toBeNull();
    for (const cleanup of ["deleted", "kept", "failed", "ephemeral"] as const) {
      expect(parseFrame(`{"id":"6","t":"exit","code":0,"cleanup":"${cleanup}"}`)).toEqual({
        id: "6",
        t: "exit",
        code: 0,
        cleanup,
      });
      expect(parseFrame(`{"id":"6","t":"err","code":500,"reason":"pull_failed","message":"ErrImagePull","cleanup":"${cleanup}"}`)).toEqual({
        id: "6",
        t: "err",
        code: 500,
        reason: "pull_failed",
        message: "ErrImagePull",
        cleanup,
      });
    }
    // Unknown cleanup value is ignored rather than failing the frame.
    expect(parseFrame('{"id":"6","t":"exit","code":0,"cleanup":"bogus"}')).toEqual({ id: "6", t: "exit", code: 0 });
    expect(parseFrame('{"id":"6","t":"err","code":403,"reason":"rbac","message":"no","cleanup":"bogus"}')).toEqual({
      id: "6",
      t: "err",
      code: 403,
      reason: "rbac",
      message: "no",
    });
    // Per-subscription API server timeout/unavailable frames (both string code and numeric code + reason).
    expect(parseFrame('{"id":"7","t":"err","code":"apiserver_timeout","message":"slow"}')).toEqual({
      id: "7",
      t: "err",
      code: 504,
      reason: "apiserver_timeout",
      message: "slow",
    });
    expect(parseFrame('{"id":"7","t":"err","code":"apiserver_unavailable","message":"down"}')).toEqual({
      id: "7",
      t: "err",
      code: 503,
      reason: "apiserver_unavailable",
      message: "down",
    });
    expect(parseFrame('{"id":"7","t":"stale","code":"apiserver_timeout","message":"waiting"}')).toEqual({
      id: "7",
      t: "stale",
      code: 504,
      reason: "apiserver_timeout",
      message: "waiting",
    });
  });
  it("ignores junk", () => {
    expect(parseFrame("nope")).toBeNull();
    expect(parseFrame("null")).toBeNull();
    expect(parseFrame('{"t":"log","lines":[]}')).toBeNull();
    expect(parseFrame('{"id":"1","t":"cols"}')).toBeNull();
    expect(parseFrame('{"id":"1","t":"rows"}')).toBeNull();
    expect(parseFrame('{"id":"1","t":"log"}')).toBeNull();
    expect(parseFrame('{"id":"1","t":"ai"}')).toBeNull();
    expect(parseFrame('{"id":"1","t":"debugStatus"}')).toBeNull();
    expect(parseFrame('{"id":"1","t":"debugStatus","text":123}')).toBeNull();
    expect(parseFrame('{"id":"1","t":"debugReady","pod":"p"}')).toBeNull();
    expect(parseFrame('{"id":"1","t":"debugReady","pod":"p","container":"c"}')).toBeNull();
    expect(parseFrame('{"id":"1","t":"other"}')).toBeNull();
  });
});

describe("cellText", () => {
  it("formats primitives, nullish values, and objects", () => {
    expect(cellText(null)).toBe("<none>");
    expect(cellText(undefined)).toBe("<none>");
    expect(cellText("ok")).toBe("ok");
    expect(cellText(42)).toBe("42");
    expect(cellText(true)).toBe("true");
    expect(cellText({ a: 1 })).toBe('{"a":1}');
  });
});

describe("a stale frame with an empty reason", () => {
  it("has no reason", () => {
    expect(parseFrame('{"id":"1","t":"stale","code":503,"message":"lag","reason":""}')).toEqual({ id: "1", t: "stale", code: 503, message: "lag" });
    expect(parseFrame('{"id":"1","t":"stale","code":503,"message":"lag","reason":"apiserver_unavailable"}')).toEqual({ id: "1", t: "stale", code: 503, message: "lag", reason: "apiserver_unavailable" });
  });
});
