import { describe, expect, it } from "vitest";
import { isAdmin, type AdminUser, type Me } from "../api";
import { parseCommand } from "../command";
import { usernameProblem } from "../components/AccountDialogs";
import { Registry } from "../resources";
import { DISCOVERY } from "../test/fixtures";
import { userRows, userStatus } from "./UsersView";

const u = (o: Partial<AdminUser>): AdminUser => ({ username: "alice", groups: ["k9w:viewer"], totp: true, recoveryCodes: 10, disabled: false, ...o });

describe("users view", () => {
  it("says what an account can do now", () => {
    expect(userStatus(u({}))).toBe("Active");
    expect(userStatus(u({ totp: false }))).toBe("Pending 2FA");
    expect(userStatus(u({ disabled: true, totp: false }))).toBe("Disabled");
  });

  it("makes one row per account, the own one marked, keyed by the plain name", () => {
    const rows = userRows([u({}), u({ username: "root", groups: ["k9w:admin", "k9w:viewer"], self: true, recoveryCodes: 8 })]);
    expect(rows.map((r) => [r.name, r.cells])).toEqual([
      ["alice", ["alice", "k9w:viewer", "enrolled", 10, "Active"]],
      ["root", ["root(*)", "k9w:admin,k9w:viewer", "enrolled", 8, "Active"]],
    ]);
  });

  it("checks usernames like the server", () => {
    expect(usernameProblem("")).toBe("");
    expect(usernameProblem("bob.smith-2")).toBe("");
    expect(usernameProblem("Bob")).toMatch(/only a-z/);
    expect(usernameProblem("-bob")).toMatch(/start and end/);
    expect(usernameProblem("bob.")).toMatch(/start and end/);
    expect(usernameProblem("a".repeat(65))).toMatch(/64/);
  });

  it("is for admins in local mode only", () => {
    const me = (mode: "dev" | "local", groups: string[]) => ({ username: "x", groups, mode, features: {}, csrfToken: "" }) as unknown as Me;
    expect(isAdmin(me("local", ["k9w:admin"]))).toBe(true);
    expect(isAdmin(me("local", ["k9w:viewer"]))).toBe(false);
    expect(isAdmin(me("dev", ["k9w:admin"]))).toBe(false);
  });

  it("parses :users and :passwd (:users opens the Users section of the admin console)", () => {
    const reg = new Registry(DISCOVERY);
    for (const c of ["users", "accounts", "admin"]) expect(parseCommand(c, reg)).toEqual({ kind: "admin", section: "users" });
    for (const c of ["passwd", "password"]) expect(parseCommand(c, reg)).toEqual({ kind: "passwd" });
  });
});
