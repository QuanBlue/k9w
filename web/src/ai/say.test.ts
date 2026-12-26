import { afterEach, describe, expect, it, vi } from "vitest";
import { say } from "./say";
import { starters } from "./suggest";

afterEach(() => vi.unstubAllGlobals());

describe("say", () => {
  it("words the suggested questions in Vietnamese when that is the answer language", () => {
    vi.stubGlobal("localStorage", { getItem: () => "vi" });
    expect(say("Stop", "Dừng")).toBe("Dừng");
    expect(starters(null, 1)).toEqual(["Những pod nào đang lỗi?"]);
  });

  it("stays English otherwise, also without storage", () => {
    vi.stubGlobal("localStorage", { getItem: () => "auto" });
    expect(starters(null, 1)).toEqual(["Which pods are failing?"]);
    vi.stubGlobal("localStorage", undefined);
    expect(say("Stop", "Dừng")).toBe("Stop");
  });
});
