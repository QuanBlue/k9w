import { describe, expect, it } from "vitest";
import { decodeBinary, encodeBinary, parseFrame } from "./protocol";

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
  });
  it("ignores junk", () => {
    expect(parseFrame("nope")).toBeNull();
    expect(parseFrame('{"t":"log","lines":[]}')).toBeNull();
    expect(parseFrame('{"id":"1","t":"log"}')).toBeNull();
    expect(parseFrame('{"id":"1","t":"other"}')).toBeNull();
  });
});
