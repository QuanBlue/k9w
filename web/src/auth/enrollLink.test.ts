import { describe, expect, it, vi } from "vitest";
import type { AdminUser } from "../api";
import { parseCommand } from "../command";
import { passkeyHostLine } from "../views/UsersView";
import { userStatus } from "../views/userStatus";
import { takeEnrollToken } from "./enrollLink";
import { reduce } from "./machine";

describe("enrollment links", () => {
  it("takes the token out of the address at once", () => {
    const history = { state: { k: 1 }, replaceState: vi.fn() };
    expect(takeEnrollToken({ hash: "#enroll=ann.abc_-9", pathname: "/k9w/", search: "" }, history)).toBe("ann.abc_-9");
    expect(history.replaceState).toHaveBeenCalledWith({ k: 1 }, "", "/k9w/");
  });

  it("leaves every other address alone", () => {
    const history = { state: null, replaceState: vi.fn() };
    expect(takeEnrollToken({ hash: "#section", pathname: "/", search: "" }, history)).toBe("");
    expect(history.replaceState).not.toHaveBeenCalled();
  });

  it("goes from the link screen to the second factor, or to sign-in", () => {
    const link = { s: "link", token: "t" } as const;
    expect(reduce(link, { e: "login", next: "enroll_totp", user: "ann" })).toEqual({ s: "enroll", user: "ann" });
    expect(reduce(link, { e: "retry" })).toEqual({ s: "loading" });
    // A background 401 does not take the screen away.
    expect(reduce(link, { e: "expired", code: "unauthenticated" })).toBe(link);
  });

  it("shows a pending or expired link as the account's status", () => {
    const u: AdminUser = { username: "ann", groups: [], totp: false, recoveryCodes: 0, disabled: false, linkExpiresAt: "2030-01-02T00:00:00Z" };
    expect(userStatus(u, Date.parse("2030-01-01T00:00:00Z"))).toBe("Link pending");
    expect(userStatus(u, Date.parse("2030-01-03T00:00:00Z"))).toBe("Link expired");
    expect(userStatus({ ...u, disabled: true })).toBe("Disabled");
    expect(userStatus({ ...u, linkExpiresAt: undefined, totp: true, suspectPasskeys: 1 })).toBe("Active, passkey disabled");
  });

  it("names the accounts a host name change left without a second factor", () => {
    const base = { delayed: [], unknownNames: 0, cap: 100, capPer: "1h0m0s" };
    expect(passkeyHostLine(base)).toBe("");
    expect(passkeyHostLine({ ...base, passkeys: { rpId: "new.example", here: 0, hereAccounts: 0, hereOnly: null, orphaned: 2, stranded: ["ann"] } })).toBe(
      "2 passkeys made for another host name cannot be used at new.example. No second factor left, reset two-factor (t): ann.",
    );
  });

  it("has a :sessions command", () => {
    expect(parseCommand("sessions", { list: [] } as never)).toEqual({ kind: "sessions" });
  });
});
