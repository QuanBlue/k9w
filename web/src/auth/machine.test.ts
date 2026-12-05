import { describe, expect, it } from "vitest";
import type { Me } from "../api";
import { reduce, type AuthEvent, type AuthState, COOKIE_LOST } from "./machine";

const me = (mode: "dev" | "local"): Me => ({
  username: mode === "dev" ? "dev" : "alice",
  groups: [],
  features: { readOnly: true, exec: false, secretReveal: false, portForward: false },
  csrfToken: "t",
  mode,
});

const run = (events: AuthEvent[], from: AuthState = { s: "loading" }) => events.reduce((st, ev) => reduce(st, ev), from);

describe("auth state machine", () => {
  it("switch account: totp/enroll -> an empty login form, other states untouched", () => {
    const t = run([{ e: "login", next: "totp", user: "alice" }]);
    expect(t).toEqual({ s: "totp", user: "alice" });
    expect(run([{ e: "switchAccount" }], t)).toEqual({ s: "login" });
    expect(run([{ e: "switchAccount" }], { s: "enroll", user: "bob" })).toEqual({ s: "login" });
    expect(run([{ e: "switchAccount" }], { s: "recovery", codes: ["a"] }).s).toBe("recovery");
  });

  it("a temporary password: login -> choose a new password -> TOTP enrollment -> app", () => {
    let st = run([{ e: "me401", code: "unauthenticated" }, { e: "login", next: "change_password", user: "bob" }]);
    expect(st).toEqual({ s: "changePw", user: "bob" });
    expect(run([{ e: "login", next: "change_password" }])).toEqual({ s: "changePw" });
    // The password step hands over to the next one with the same event.
    expect(run([{ e: "login", next: "enroll_totp", user: "bob" }], st)).toEqual({ s: "enroll", user: "bob" });
    expect(run([{ e: "login", next: "totp", user: "bob" }], st)).toEqual({ s: "totp", user: "bob" });
    expect(run([{ e: "switchAccount" }], st)).toEqual({ s: "login" });
    expect(run([{ e: "me401", code: "password_change_required" }]).s).toBe("changePw");
    // A 401 from another call does not pull the user out of the step.
    expect(run([{ e: "expired", code: "unauthenticated" }], st).s).toBe("changePw");
    st = run([{ e: "me", me: me("local") }], st);
    expect(st.s).toBe("app");
  });

  it("a login that ended asks to resume where it was; an explicit sign-out does not", () => {
    expect(run([{ e: "me401", code: "unauthenticated" }])).toEqual({ s: "login", resume: true });
    const ended = run([{ e: "me", me: me("local") }, { e: "expired", code: "unauthenticated" }]);
    expect(ended.s === "login" && ended.resume).toBe(true);
    expect(run([{ e: "me", me: me("local") }, { e: "loggedOut" }])).toEqual({ s: "login", notice: "Signed out." });
    expect(run([{ e: "switchAccount" }], { s: "totp" })).toEqual({ s: "login" });
  });

  it("dev mode goes straight in", () => {
    expect(run([{ e: "me", me: me("dev") }])).toEqual({ s: "app", me: me("dev") });
  });

  it.each([
    ["unauthenticated", "login"],
    ["totp_required", "totp"],
    ["enroll_required", "enroll"],
    ["password_change_required", "changePw"],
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

  it("keeps the account's second factors for the next screen", () => {
    const methods = { totp: false, passkey: true, recovery: true, enrolled: true, webauthn: { available: true } };
    const start = [{ e: "me401", code: "unauthenticated" }] as const;
    expect(run([...start, { e: "login", next: "totp", user: "alice", methods }])).toEqual({ s: "totp", user: "alice", methods });
    expect(run([...start, { e: "login", next: "enroll_totp", methods }])).toEqual({ s: "enroll", methods });
    // After a reload nothing is known: the screen asks the server.
    expect(run([{ e: "me401", code: "totp_required" }])).toEqual({ s: "totp" });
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
    expect(run([{ e: "codesSaved" }], st)).toEqual({ s: "loading" });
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

describe("a sign-in step whose cookie did not come back", () => {
  const lost = { e: "me401", code: "unauthenticated" } as const;
  it("says why over plain http", () => {
    for (const s of ["totp", "enroll", "changePw"] as const) {
      expect(reduce({ s }, lost, true)).toEqual({ s: "login", notice: COOKIE_LOST, resume: true });
      expect(reduce({ s }, lost, false)).toEqual({ s: "login", resume: true });
    }
    // A page that was never signed in says nothing.
    expect(reduce({ s: "loading" }, lost, true)).toEqual({ s: "login", resume: true });
    // Without a second factor the first request after the password is the one that fails.
    const signedIn = reduce({ s: "login" }, { e: "login", next: "done" }, true);
    expect(reduce(signedIn, lost, true)).toEqual({ s: "login", notice: COOKIE_LOST, resume: true });
  });
});
