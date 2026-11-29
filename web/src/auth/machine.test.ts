import { describe, expect, it } from "vitest";
import type { Me } from "../api";
import { reduce, type AuthEvent, type AuthState } from "./machine";

const me = (mode: "dev" | "local"): Me => ({
  username: mode === "dev" ? "dev" : "alice",
  groups: [],
  features: { readOnly: true, exec: false, secretReveal: false, portForward: false },
  csrfToken: "t",
  mode,
});

const run = (events: AuthEvent[], from: AuthState = { s: "loading" }) => events.reduce(reduce, from);

describe("auth state machine", () => {
  it("switch account: totp/enroll -> an empty login form, other states untouched", () => {
    const t = run([{ e: "login", next: "totp", user: "alice" }]);
    expect(t).toEqual({ s: "totp", user: "alice" });
    expect(run([{ e: "switchAccount" }], t)).toEqual({ s: "login" });
    expect(run([{ e: "switchAccount" }], { s: "enroll", user: "bob" })).toEqual({ s: "login" });
    expect(run([{ e: "switchAccount" }], { s: "recovery", codes: ["a"] }).s).toBe("recovery");
  });

  it("dev mode goes straight in", () => {
    expect(run([{ e: "me", me: me("dev") }])).toEqual({ s: "app", me: me("dev") });
  });

  it.each([
    ["unauthenticated", "login"],
    ["totp_required", "totp"],
    ["enroll_required", "enroll"],
    ["something_else", "login"],
  ])("401 %s -> %s", (code, s) => {
    expect(run([{ e: "me401", code }]).s).toBe(s);
  });

  it("login with TOTP: login -> totp -> loading -> app", () => {
    const st = run([{ e: "me401", code: "unauthenticated" }, { e: "login", next: "totp" }]);
    expect(st.s).toBe("totp");
    const after = run([{ e: "totpOk" }], st);
    expect(after.s).toBe("loading");
    expect(run([{ e: "me", me: me("local") }], after).s).toBe("app");
  });

  it("login without 2FA: done -> loading", () => {
    expect(run([{ e: "me401", code: "unauthenticated" }, { e: "login", next: "done" }]).s).toBe("loading");
  });

  it("enrollment: enroll -> recovery codes -> loading -> app, codes dropped", () => {
    let st = run([{ e: "me401", code: "unauthenticated" }, { e: "login", next: "enroll_totp" }]);
    expect(st.s).toBe("enroll");
    st = run([{ e: "enrolled", codes: ["a", "b"] }], st);
    expect(st).toEqual({ s: "recovery", codes: ["a", "b"] });
    // A stray /api/me answer must not skip the codes screen.
    expect(run([{ e: "me", me: me("local") }], st).s).toBe("recovery");
    expect(run([{ e: "me401", code: "unauthenticated" }], st).s).toBe("recovery");
    st = run([{ e: "codesSaved" }], st);
    expect(st).toEqual({ s: "loading" });
    expect(run([{ e: "me", me: me("local") }], st).s).toBe("app");
  });

  it("session expiry in the app returns to login with a notice", () => {
    const st = run([{ e: "me", me: me("local") }, { e: "expired", code: "unauthenticated" }]);
    expect(st.s).toBe("login");
    expect(st.s === "login" && st.notice).toMatch(/session ended/i);
    expect(run([{ e: "me", me: me("local") }, { e: "expired", code: "totp_required" }]).s).toBe("totp");
  });

  it("expiry is ignored outside the app (auth screens handle their own 401s)", () => {
    expect(run([{ e: "expired", code: "unauthenticated" }], { s: "enroll" }).s).toBe("enroll");
  });

  it("logout, errors and retry", () => {
    expect(run([{ e: "me", me: me("local") }, { e: "loggedOut" }])).toEqual({ s: "login", notice: "Signed out." });
    expect(run([{ e: "meFailed", message: "down" }])).toEqual({ s: "error", message: "down" });
    expect(run([{ e: "meFailed", message: "down" }, { e: "retry" }]).s).toBe("loading");
  });

  it("403 forbidden from /api/me shows a message, not the login form", () => {
    expect(run([{ e: "denied", message: "no" }])).toEqual({ s: "denied", message: "no" });
    expect(run([{ e: "me", me: me("local") }, { e: "denied", message: "no" }]).s).toBe("denied");
    expect(run([{ e: "denied", message: "no" }, { e: "retry" }]).s).toBe("loading");
  });
});
