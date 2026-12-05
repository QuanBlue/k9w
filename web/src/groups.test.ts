import { describe, expect, it } from "vitest";
import { bindingSummary, buildTree, namespaceProblem } from "./groups";

describe("groups edge cases", () => {
  it("validates empty and overly long namespace names", () => {
    expect(namespaceProblem("")).toBe("");
    expect(namespaceProblem("a".repeat(64))).toBe("at most 63 characters");
  });

  it("deduplicates namespaces in bindingSummary", () => {
    expect(
      bindingSummary([
        { kind: "RoleBinding", name: "b1", role: "edit", namespace: "shop" },
        { kind: "RoleBinding", name: "b2", role: "edit", namespace: "shop" },
      ]),
    ).toBe("edit · ns shop");
  });

  it("skips unknown members and marks self in buildTree", () => {
    const rows = buildTree(
      [
        { username: "ann", groups: ["team"], self: true, totp: true, passkeys: 0, recoveryCodes: 4, locked: false, mustChangePw: false, createdAt: "", lastLoginAt: "" },
        { username: "bob", groups: ["team"], self: false, totp: false, passkeys: 0, recoveryCodes: 0, locked: false, mustChangePw: false, createdAt: "", lastLoginAt: "" },
      ],
      [{ name: "team", builtin: false, members: ["ann", "bob", "ghost"], bindings: [] }],
      new Set(),
    );
    expect(rows).toHaveLength(3);
    expect(rows[1]!.cells[0]).toBe("ann(*)");
    expect(rows[2]!.cells[2]).toBe("not set up");
  });
});
