// The small helpers of backup/api.ts, on the inputs the other tests do not send.
import { describe, expect, it } from "vitest";
import { ApiError } from "../../api";
import { bucketFailure, bucketURL, MIN_PASSPHRASE, readRestore, strength } from "./api";

describe("backup api edges", () => {
  it("reads a safetyDone without a checksum, and skips lines it does not know", async () => {
    const body = [{ start: { name: "s.k9wb" } }, { safety: Buffer.from("x").toString("base64") }, { safetyDone: { name: "s.k9wb" } }, { progress: 3 }, { done: { written: ["users"], lockReleased: true } }]
      .map((l) => JSON.stringify(l))
      .join("\n");
    const sums: string[] = [];
    const r = await readRestore(new Response(body), () => {}, (s) => sums.push(s.sha256));
    expect(sums).toEqual([""]);
    expect(r).toMatchObject({ ok: true, safetyComplete: true, written: ["users"] });
  });

  it("counts the characters still needed, and scores a passphrase without lowercase letters", () => {
    expect(strength("x".repeat(MIN_PASSPHRASE - 1)).text).toBe("1 more character needed");
    expect(strength("x".repeat(MIN_PASSPHRASE - 2)).text).toBe("2 more characters needed");
    const upper = strength("CORRECT-HORSE-BATTERY-STAPLE-42");
    expect(upper.level).toBeGreaterThan(0);
    // Without lowercase letters the pool is smaller than with them.
    expect(strength("correct-horse-battery-staple-42").level).toBeGreaterThanOrEqual(upper.level);
  });

  it("takes the error's own message and no written parts when the detail has none", () => {
    expect(bucketFailure(new ApiError(500, "restore_failed", "boom", undefined, { error: "restore_failed" }))).toEqual({
      message: "boom",
      part: undefined,
      written: [],
      lockReleased: false,
      safety: undefined,
      safetySHA256: undefined,
      safetyNote: undefined,
    });
    expect(bucketURL({ bucket: "b" })).toBe("s3://b/");
    expect(bucketURL({})).toBe("s3:///");
  });
});
