// Auth state machine (pure). Screens dispatch events; "loading" means the
// root re-fetches /api/me. Recovery codes live only inside the "recovery"
// state and are dropped as soon as the user confirms.

import type { LoginNext, Me } from "../api";

export type AuthState =
  | { s: "loading" }
  /** resume: the screen shows because the session ended or was missing, so the address is kept for after sign-in. */
  | { s: "login"; notice?: string; resume?: boolean }
  /** A temporary password (set by an admin) must be replaced before anything else. */
  | { s: "changePw"; user?: string }
  | { s: "totp"; user?: string }
  | { s: "enroll"; user?: string }
  | { s: "recovery"; codes: string[] }
  | { s: "app"; me: Me }
  | { s: "error"; message: string }
  /** /api/me answered 403 forbidden: signed in, but the account may not use k9w. */
  | { s: "denied"; message: string };

export type AuthEvent =
  | { e: "me"; me: Me }
  | { e: "me401"; code: string }
  | { e: "meFailed"; message: string }
  | { e: "denied"; message: string }
  | { e: "login"; next: LoginNext; user?: string }
  | { e: "totpOk" }
  | { e: "enrolled"; codes: string[] }
  | { e: "codesSaved" }
  /** A 401 from any call, or /api/me failing after the socket was closed. */
  | { e: "expired"; code: string }
  | { e: "loggedOut" }
  /** "Not you?" on a half-authenticated step: the pending session is already ended; back to an empty login form. */
  | { e: "switchAccount" }
  | { e: "retry" };

function from401(code: string, notice?: string): AuthState {
  if (code === "totp_required") return { s: "totp" };
  if (code === "enroll_required") return { s: "enroll" };
  if (code === "password_change_required") return { s: "changePw" };
  return notice ? { s: "login", notice, resume: true } : { s: "login", resume: true };
}

export function reduce(st: AuthState, ev: AuthEvent): AuthState {
  switch (ev.e) {
    case "me":
      // While the one-time recovery codes are on screen, stay there.
      if (st.s === "recovery") return st;
      return { s: "app", me: ev.me };
    case "me401":
      if (st.s === "recovery") return st;
      return from401(ev.code);
    case "meFailed":
      return { s: "error", message: ev.message };
    case "denied":
      return { s: "denied", message: ev.message };
    case "login":
      if (ev.next === "change_password") return ev.user ? { s: "changePw", user: ev.user } : { s: "changePw" };
      if (ev.next === "totp") return ev.user ? { s: "totp", user: ev.user } : { s: "totp" };
      if (ev.next === "enroll_totp") return ev.user ? { s: "enroll", user: ev.user } : { s: "enroll" };
      return { s: "loading" };
    case "totpOk":
      return { s: "loading" };
    case "enrolled":
      return { s: "recovery", codes: ev.codes };
    case "codesSaved":
      return st.s === "recovery" ? { s: "loading" } : st;
    case "expired":
      if (st.s !== "app" && st.s !== "loading") return st;
      return from401(ev.code, "Your session ended. Sign in again to continue.");
    case "loggedOut":
      return { s: "login", notice: "Signed out." };
    case "switchAccount":
      return st.s === "totp" || st.s === "enroll" || st.s === "changePw" ? { s: "login" } : st;
    case "retry":
      return { s: "loading" };
  }
}
