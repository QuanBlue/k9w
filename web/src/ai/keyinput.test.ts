import { describe, expect, it, vi } from "vitest";
import { sendKey, takeKey } from "./keyinput";

describe("ai/keyinput", () => {
  it("takeKey trims valid keys and rejects empty or invalid keys", () => {
    expect(takeKey({ value: "  sk-valid-key  " })).toEqual({ key: "sk-valid-key" });
    expect(takeKey({ value: "   " })).toEqual({ problem: expect.any(String) });
    expect(takeKey({ value: "bad\nkey" })).toEqual({ problem: expect.any(String) });
  });

  it("sendKey returns problem without calling send or clearing when invalid", async () => {
    const field = { value: "   " };
    const send = vi.fn();
    const res = await sendKey(field, send);
    expect(res.problem).toBeTruthy();
    expect(send).not.toHaveBeenCalled();
    expect(field.value).toBe("   ");
  });

  it("sendKey calls send with trimmed key and clears field on success and failure", async () => {
    const field = { value: "  sk-secret  " };
    const send = vi.fn(async () => {});
    await expect(sendKey(field, send)).resolves.toEqual({});
    expect(send).toHaveBeenCalledWith("sk-secret");
    expect(field.value).toBe("");

    const field2 = { value: "sk-fail" };
    const fail = vi.fn(async () => {
      throw new Error("boom");
    });
    await expect(sendKey(field2, fail)).rejects.toThrow("boom");
    expect(field2.value).toBe("");
  });
});
