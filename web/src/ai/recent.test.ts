import { describe, expect, it } from "vitest";
import { newestFirst } from "./recent";

const c = (id: string, updated: string) => ({ id, title: id, model: "m", updated });

describe("newestFirst", () => {
  it("puts the latest second first", () => {
    const list = [c("old", "2026-01-01T10:00:00Z"), c("new", "2026-01-01T10:00:05Z")];
    expect(newestFirst(list).map((x) => x.id)).toEqual(["new", "old"]);
  });

  it("keeps the server's order within one second", () => {
    const at = "2026-01-01T10:00:00Z";
    const list = [c("left", at), c("earlier", at), c("earliest", at), c("before", "2026-01-01T09:59:59Z")];
    expect(newestFirst(list).map((x) => x.id)).toEqual(["left", "earlier", "earliest", "before"]);
    expect(list[0]?.id).toBe("left");
  });
});
