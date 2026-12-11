// Auth state machine (pure). Screens dispatch events; "loading" means the
// root re-fetches /api/me. Recovery codes live only inside the "recovery"
// state and are dropped as soon as the user confirms.

import type { AuthMethods, LoginNext, Me } from "../api";

export type AuthState =
  /** signedIn: a password was just accepted with no further step. */
  | { s: "loading"; signedIn?: boolean }
  /** An enrollment link was opened: its owner chooses a password. */
  | { s: "link"; token: string }
  /** A Telegram one-time Secret link (#tgsecret=) was opened: reveals once without creating a session. */
  | { s: "tgSecret"; token: string }
  /** resume: the screen shows because the session ended or was missing, so the address is kept for after sign-in. */
  | { s: "login"; notice?: string; resume?: boolean }
  /** A temporary password (set by an admin) must be replaced before anything else. */
  | { s: "changePw"; user?: string }
  /** The second factor: a code, a passkey or a recovery code. methods is unknown after a reload (the screen asks). */
  | { s: "totp"; user?: string; methods?: AuthMethods }
  | { s: "enroll"; user?: string; methods?: AuthMethods }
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
  | { e: "login"; next: LoginNext; user?: string; methods?: AuthMethods }
  | { e: "totpOk" }
  | { e: "enrolled"; codes: string[] }
  | { e: "codesSaved" }
  /** A 401 from any call, or /api/me failing after the socket was closed. */
  | { e: "expired"; code: string }
  | { e: "loggedOut" }
  /** "Not you?" on a half-authenticated step: the pending session is already ended; back to an empty login form. */
  | { e: "switchAccount" }
  | { e: "retry" };

/** The state of a sign-in step, without keys for what is not known. */
function step(s: "totp" | "enroll", user?: string, methods?: AuthMethods): AuthState {
  return { s, ...(user ? { user } : {}), ...(methods ? { methods } : {}) };
}

function from401(code: string, notice?: string): AuthState {
  if (code === "totp_required") return { s: "totp" };
  if (code === "enroll_required") return { s: "enroll" };
  if (code === "password_change_required") return { s: "changePw" };
  return notice ? { s: "login", notice, resume: true } : { s: "login", resume: true };
}

/**
 * Said when a sign-in step over plain http answers "not signed in": the browser did not keep the
 * Secure session cookie. Chromium and Firefox keep it for http://localhost and 127.0.0.1; WebKit
 * (Safari) does not (assess-1 r2web-6). k9w does not drop Secure for it.
 */
export const COOKIE_LOST =
  "The sign-in cookie did not come back. WebKit browsers (Safari) do not keep it over http://, localhost included: open k9w over https, or use Chrome or Firefox. If this browser is one of those, the sign-in step took too long: sign in again.";

/** plainHttp: the page itself was loaded over http (only a loopback address works at all). */
export function reduce(st: AuthState, ev: AuthEvent, plainHttp = false): AuthState {
  switch (ev.e) {
    case "me":
      // While the one-time recovery codes are on screen, stay there.
      if (st.s === "recovery") return st;
      return { s: "app", me: ev.me };
    case "me401":
      if (st.s === "recovery") return st;
      // Only right after a password: a page that merely loads signed out says nothing.
      if (plainHttp && ev.code === "unauthenticated" && (st.s === "totp" || st.s === "enroll" || st.s === "changePw" || (st.s === "loading" && st.signedIn)))
        return { s: "login", notice: COOKIE_LOST, resume: true };
      return from401(ev.code);
    case "meFailed":
      return { s: "error", message: ev.message };
    case "denied":
      return { s: "denied", message: ev.message };
    case "login":
      if (ev.next === "change_password") return ev.user ? { s: "changePw", user: ev.user } : { s: "changePw" };
      if (ev.next === "totp") return step("totp", ev.user, ev.methods);
      if (ev.next === "enroll_totp") return step("enroll", ev.user, ev.methods);
      return { s: "loading", signedIn: true };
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
