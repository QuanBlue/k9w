import { describe, expect, it } from "vitest";
import type { UserKeyProvider } from "../adminApi";
import { anyUserKeys, keyRow, keyRows } from "./rows";

const prov = (id: string, extra: Partial<UserKeyProvider> = {}): UserKeyProvider => ({
  id,
  label: extra.label ?? id.toUpperCase(),
  type: "openai",
  allowUserKeys: true,
  hasOwnKey: false,
  hasSharedKey: false,
  ...extra,
});

describe("ai/keys/rows", () => {
  it("maps every provider key state and action", () => {
    expect(keyRow(prov("p1", { ownKeyStale: true }))).toMatchObject({
      state: "your key was entered for another address of this provider: enter it again",
      action: "Replace",
      hasOwn: false,
    });
    expect(keyRow(prov("p2", { sharedKeyStale: true, hasSharedKey: false }))).toMatchObject({
      state: "the shared key must be entered again (the provider's address changed): ask an admin",
      action: "Set",
    });
    expect(keyRow(prov("p3", { allowUserKeys: false, hasOwnKey: true }))).toMatchObject({
      canSet: false,
      hasOwn: false,
      state: "shared key only",
      action: "Replace",
    });
    expect(keyRow(prov("p4", { hasOwnKey: true }))).toMatchObject({
      canSet: true,
      hasOwn: true,
      state: "your key is set and used",
      action: "Replace",
    });
    expect(keyRow(prov("p5", { hasSharedKey: true }))).toMatchObject({
      state: "no key of yours: the shared key is used",
      action: "Set",
    });
    expect(keyRow(prov("p6", { label: "" }))).toMatchObject({
      label: "p6",
      state: "no key: add yours to use this provider",
      action: "Set",
    });
  });

  it("orders user-key providers first while preserving relative order, and detects anyUserKeys", () => {
    const list = [
      prov("shared1", { allowUserKeys: false }),
      prov("user1", { allowUserKeys: true }),
      prov("shared2", { allowUserKeys: false }),
      prov("user2", { allowUserKeys: true }),
    ];
    expect(keyRows(list).map((r) => r.id)).toEqual(["user1", "user2", "shared1", "shared2"]);
    expect(anyUserKeys(list)).toBe(true);
    expect(anyUserKeys([prov("s", { allowUserKeys: false })])).toBe(false);
  });
});
