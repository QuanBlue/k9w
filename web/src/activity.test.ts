import { afterEach, describe, expect, it } from "vitest";
import {
  activityCategory,
  activityEmptyMessage,
  activityFrom,
  activityObject,
  activitySourceNote,
  activityWhat,
  filterActivity,
  readsNote,
} from "./activity";
import type { AuditEvent } from "./api";
import { noteServerTimezone, setPersonalTimezone } from "./timezone";

const ev = (over: Partial<AuditEvent>): AuditEvent => ({
  time: "2026-06-15T12:30:00Z",
  user: "alice",
  sourceIP: "203.0.113.10",
  action: "totp_verify",
  resource: "auth",
  outcome: "success",
  ...over,
});

afterEach(() => {
  noteServerTimezone("");
  setPersonalTimezone("");
});

describe("activity formatting and filtering", () => {
  it("never presents password-step login success as a completed sign-in for 2FA accounts", () => {
    const pwOk = ev({ action: "login", outcome: "success" });
    const label = activityWhat(pwOk, { has2FA: true });
    expect(label.toLowerCase()).not.toContain("signed in");
    expect(label).toContain("Password check");
    // Default assumes 2FA
    expect(activityWhat(pwOk)).toBe(label);

    expect(activityWhat(ev({ action: "login", outcome: "failure" }))).toBe("Sign-in (password)");
    expect(activityWhat(ev({ action: "totp_verify", outcome: "success" }))).toBe("Signed in (authenticator)");
    expect(activityWhat(ev({ action: "webauthn_login", outcome: "success" }))).toBe("Signed in (passkey)");
    expect(activityWhat(ev({ action: "recovery_code", outcome: "success" }))).toBe("Signed in (recovery code)");
    expect(activityWhat(ev({ action: "totp_verify", outcome: "failure" }))).toBe("Authenticator check");
  });

  it("describes self-service authenticator lifecycle details", () => {
    expect(activityWhat(ev({ action: "totp_enroll", detail: "step=added" }))).toBe("Authenticator app added");
    expect(activityWhat(ev({ action: "totp_enroll", detail: "step=replaced" }))).toBe("Authenticator app moved");
    expect(activityWhat(ev({ action: "totp_enroll", detail: "step=removed" }))).toBe("Authenticator app removed");
    expect(activityWhat(ev({ action: "recovery_codes_renew" }))).toBe("Recovery codes regenerated");
  });

  it("shows actor name and NEVER an IP address for events performed by someone else", () => {
    const adminReset = ev({ user: "root", sourceIP: "198.51.100.77", action: "user_reset_2fa", resource: "users", name: "alice" });
    expect(activityFrom(adminReset, "alice")).toBe("by root");
    expect(activityFrom(adminReset, "alice")).not.toContain("198.51.100.77");
    expect(activityObject(adminReset, "alice")).toBe("your account");

    const cliEvent = ev({ user: "", sourceIP: "127.0.0.1", action: "user_unlock", resource: "users", name: "alice" });
    expect(activityFrom(cliEvent, "alice")).toBe("by server");
    expect(activityFrom(cliEvent, "alice")).not.toContain("127.0.0.1");

    const own = ev({ user: "alice", sourceIP: "203.0.113.10" });
    expect(activityFrom(own, "alice")).toBe("203.0.113.10");
    expect(activityFrom(ev({ user: "alice", sourceIP: undefined }), "alice")).toBe("—");
  });

  it("formats target objects cleanly", () => {
    expect(activityObject(ev({ resource: "pods", namespace: "prod", name: "api-0" }), "alice")).toBe("pods prod/api-0");
    expect(activityObject(ev({ resource: "nodes", name: "node-1" }), "alice")).toBe("nodes/node-1");
    expect(activityObject(ev({ resource: "auth" }), "alice")).toBe("—");
    expect(activityObject(ev({ resource: "users", name: "bob" }), "alice")).toBe("users/bob");
  });

  it("categorizes and filters All / Sign-in & security / Changes", () => {
    const list = [
      ev({ action: "totp_verify" }),
      ev({ action: "user_reset_2fa", user: "admin", resource: "users", name: "alice" }),
      ev({ action: "apply", resource: "deployments", namespace: "default", name: "web" }),
      ev({ action: "ai_key_set", resource: "ai", name: "openai" }),
      ev({ action: "logs", resource: "pods", namespace: "default", name: "web-0" }),
    ];
    expect(activityCategory(list[0]!)).toBe("security");
    expect(activityCategory(list[1]!)).toBe("security");
    expect(activityCategory(list[2]!)).toBe("changes");
    expect(activityCategory(list[3]!)).toBe("changes");
    expect(activityCategory(list[4]!)).toBe("other");
    expect(activityCategory(ev({ action: "debug_start" }))).toBe("changes");
    expect(activityCategory(ev({ action: "debug_end" }))).toBe("changes");
    expect(activityWhat(ev({ action: "debug_start" }))).toBe("Started debug session");
    expect(activityWhat(ev({ action: "debug_end" }))).toBe("Ended debug session");
    expect(activityCategory(ev({ action: "security_read" }))).toBe("security");
    expect(activityCategory(ev({ action: "security_scan" }))).toBe("security");
    for (const action of ["security_accept", "security_unaccept", "security_switch"]) {
      expect(activityCategory(ev({ action }))).toBe("changes");
    }
    expect(activityWhat(ev({ action: "security_switch" }))).toBe("Toggled the security check");
    expect(activityCategory(ev({ action: "terminal_file" }))).toBe("changes");
    expect(activityWhat(ev({ action: "terminal_file", detail: "dir=up path=/tmp/a size=3" }))).toBe("Uploaded a file into a terminal");
    expect(activityWhat(ev({ action: "terminal_file", detail: "dir=down path=/tmp/a size=3" }))).toBe("Downloaded a file from a terminal");
    expect(activityWhat(ev({ action: "terminal_file" }))).toBe("Terminal file transfer");

    expect(filterActivity(list, "all", "alice")).toHaveLength(5);
    expect(filterActivity(list, "security", "alice").map((e) => e.action)).toEqual(["totp_verify", "user_reset_2fa"]);
    expect(filterActivity(list, "changes", "alice").map((e) => e.action)).toEqual(["apply", "ai_key_set"]);
  });

  it("builds memory source note and honest empty-filter messages", () => {
    noteServerTimezone("UTC");
    expect(activitySourceNote({ source: "file" })).toBeNull();
    expect(activitySourceNote({ source: "memory", since: "2026-06-15T10:00:00Z" })).toBe(
      "Showing only what this k9w pod has kept since 2026-06-15 10:00:00.",
    );
    expect(activitySourceNote({ source: "memory" })).toBe("Showing only what this k9w pod has kept since it started.");

    expect(activityEmptyMessage(0, 0, "all", false)).toBe("No activity recorded yet.");
    expect(activityEmptyMessage(20, 0, "changes", true)).toContain("No matching events in the 20 loaded so far");
    expect(activityEmptyMessage(20, 0, "changes", true)).toContain("Older events exist");
    expect(activityEmptyMessage(20, 0, "changes", false)).toBe("No matching events in the 20 loaded.");
    expect(activityEmptyMessage(20, 3, "changes", true)).toBeNull();
  });
});

describe("writes that began", () => {
  const ev = (action: string, detail?: string): AuditEvent => ({ time: "2026-12-25T10:00:00Z", user: "alice", sourceIP: "", action, resource: "v1/pods", namespace: "shop", name: "api-0", outcome: "started", detail });

  it("shows one row per change, and the ones without an answer", () => {
    const list = [
      ev("delete", "op=aaaaaaaaaaaa cluster=prod"),
      ev("write_start", "op=aaaaaaaaaaaa action=delete cluster=prod"),
      ev("write_start", "op=bbbbbbbbbbbb action=scale cluster=prod"),
      ev("port_forward", "op=start id=1"),
      ev("write_start"),
    ];
    expect(filterActivity(list, "all").map((e) => e.detail)).toEqual([list[0]!.detail, list[2]!.detail, "op=start id=1", undefined]);
    expect(filterActivity(list, "changes")).toHaveLength(4);
    expect(filterActivity(list, "security")).toHaveLength(0);
    expect(activityWhat(list[2]!)).toBe("Change sent, no answer recorded");
  });

  it("says what is recorded of the reads", () => {
    expect(readsNote(undefined)).toBeNull();
    expect(readsNote("objects")).toBe("Administrators can see which objects you open.");
    expect(readsNote("all")).toBe("Administrators can see which lists and objects you open.");
  });
});
