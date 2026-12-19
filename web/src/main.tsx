// First: moves settings saved under the old w9s name, then pins an explicit theme
// choice on <html> before anything renders.
import "./legacy";
import "./theme";
import { createEffect, createMemo, createSignal, lazy, Match, on, onCleanup, Show, Suspense, Switch, type JSX } from "solid-js";
import { render } from "solid-js/web";
import { ApiError, errorText, getMe, getSession, lastRequestAt, logout, reportSessionLost, SESSION_CODES, sessionLossHeld, setCsrfToken, setStatePauseHandler, setSessionLostHandler, setSessionRotatedHandler, type AuthMethods, type Me, type StatePause } from "./api";
import { isAbortError } from "./apiProblem";
import { ClusterHost } from "./ClusterHost";
import { currentCluster, DEFAULT_CLUSTER } from "./cluster";
import { ChangePasswordScreen, DeniedScreen, EnrollScreen, ErrorScreen, LoginScreen, RecoveryScreen, StepUpDialog, TotpScreen } from "./auth/AuthScreens";
import { chunkText, orElse } from "./components/ChunkFailed";
import { takeEnrollToken } from "./auth/enrollLink";
import { takeTgSecretToken } from "./auth/tgSecretLink";
import { takeConvLink } from "./ai/convLink";
import { clearReturnTo, rememberReturnTo, takeReturnTo } from "./auth/returnTo";
import { canExtend, clockText, leftText, noteSession, phaseAt, sessionEnd } from "./auth/sessionEnd";
import { createKeepAlive, installKeepAlive } from "./auth/keepalive";
import { claimUser, clearUserState } from "./userState";
import { startPrefsSync, stopPrefsSync } from "./prefs";
import { clearLastViewedRoute, readStartRoute } from "./startPage";
import { reduce, type AuthEvent, type AuthState } from "./auth/machine";
import { finishStepUp, stepUpPending } from "./auth/stepup";
import { BASE, withBase } from "./base";
import { createRouter, DEFAULT_ROUTE, type Router } from "./router";
import { wsURL, WsClient, type GateVerdict } from "./ws/client";
import { terminals } from "./term/sessions";
import "./styles.css";
import "./themes.css";

const LinkScreen = lazy(
  orElse(
    () => import("./auth/LinkScreen"),
    () => (
      <p class="boot" role="alert">
        {chunkText("the account setup")}
      </p>
    ),
  ),
);

const TgSecretScreen = lazy(
  orElse(
    () => import("./auth/TgSecretScreen"),
    () => (
      <p class="boot" role="alert">
        {chunkText("the Secret viewer")}
      </p>
    ),
  ),
);

// Before the router reads the address: the token of an enrollment or Telegram Secret link leaves it at once.
const enrollToken = takeEnrollToken(window.location, window.history);
const tgSecretToken = takeTgSecretToken(window.location, window.history);
takeConvLink(window.location, window.history);
window.addEventListener("hashchange", () => takeConvLink(window.location, window.history));
// A link pasted into this tab changes the fragment only: load again to take it.
window.addEventListener("hashchange", () => (window.location.hash.startsWith("#enroll=") || window.location.hash.startsWith("#tgsecret=")) && window.location.reload());

const router = createRouter(window.history, window.location.pathname, window.location.search, BASE);
window.addEventListener("popstate", (e) => router.sync(window.location.pathname, window.location.search, e.state));

const ws = new WsClient(wsURL(window.location, BASE, currentCluster()));
window.addEventListener("online", () => ws.retryNow());
if (typeof navigator !== "undefined" && "serviceWorker" in navigator) {
  window.addEventListener("load", () => {
    void navigator.serviceWorker.register(withBase("/sw.js"), { scope: withBase("/") }).catch(() => {});
  });
}
// A step-up replaces the session cookie for every tab. What is open stays open (ws.sessionReplaced).
const tabs = typeof BroadcastChannel === "function" ? new BroadcastChannel(`k9w-session${BASE}`) : undefined;
tabs?.addEventListener("message", () => {
  ws.sessionReplaced();
  terminals().sessionReplaced();
});
setSessionRotatedHandler(() => {
  ws.sessionReplaced();
  // The terminal tabs have sockets of their own (one per cluster).
  terminals().sessionReplaced();
  tabs?.postMessage("rotated");
});

/**
 * Keeps a notice (the session end, a restore) inside the bottom-right corner of the main frame,
 * above its bottom border, instead of a fixed offset that lands on the border when the footer
 * is taller or shorter. Without a frame (the sign-in screens) the CSS position stays.
 */
function insideFrame(el: HTMLElement): void {
  if (typeof window === "undefined" || typeof document?.querySelector !== "function") return;
  const pickFrame = () => document.querySelector<HTMLElement>(".frame:not(.admin-side)") ?? document.querySelector<HTMLElement>(".frame");
  let observed: HTMLElement | null = null;
  const ro = typeof ResizeObserver === "undefined" ? undefined : new ResizeObserver(() => place());
  const place = () => {
    const frame = pickFrame();
    const st = (el as { style?: CSSStyleDeclaration }).style;
    if (!st) return;
    if (!frame) {
      if (observed) {
        (ro as { unobserve?: (t: Element) => void } | undefined)?.unobserve?.(observed);
        observed = null;
      }
      st.removeProperty?.("bottom");
      st.removeProperty?.("right");
      st.removeProperty?.("maxWidth");
      return;
    }
    if (frame !== observed) {
      if (observed) (ro as { unobserve?: (t: Element) => void } | undefined)?.unobserve?.(observed);
      ro?.observe(frame);
      observed = frame;
    }
    const r = frame.getBoundingClientRect();
    st.bottom = `${Math.max(4, window.innerHeight - r.bottom + 8)}px`;
    st.right = `${Math.max(4, window.innerWidth - r.right + 8)}px`;
    st.maxWidth = `${Math.max(200, r.width - 16)}px`;
  };
  const mo =
    typeof MutationObserver === "undefined"
      ? undefined
      : new MutationObserver(() => place());
  const rootEl = typeof document?.getElementById === "function" ? document.getElementById("root") : null;
  if (mo && rootEl) mo.observe(rootEl, { childList: true, subtree: true });
  requestAnimationFrame(place);
  window.addEventListener("resize", place);
  onCleanup(() => {
    window.removeEventListener("resize", place);
    ro?.disconnect();
    mo?.disconnect();
  });
}

export function Root(props: { enroll?: string; tgSecret?: string; router?: Router } = {}): JSX.Element {
  const nav = props.router ?? router;
  const initialTgSecret = props.tgSecret ?? tgSecretToken;
  const initialEnroll = props.enroll ?? enrollToken;
  const [st, setSt] = createSignal<AuthState>(
    initialTgSecret ? { s: "tgSecret", token: initialTgSecret } : initialEnroll ? { s: "link", token: initialEnroll } : { s: "loading" },
  );
  // Opening the root address "/" applies the saved start page (k9w.start) once, including
  // if account preferences arrive after the first paint, unless the user has already navigated.
  let startDone = !nav.openedAtRoot;
  let startGen = 0;
  const dispatch = (ev: AuthEvent) => {
    // Whose browser state this is must be settled before the app of this account is built.
    if (ev.e === "me") {
      const foreign = claimUser(ev.me.username);
      if (ev.me.mode === "dev") {
        if (!startDone && !nav.hasNavigated()) {
          startDone = true;
          const target = readStartRoute();
          if (target) nav.applyStart(target);
        }
      } else if (!startDone && !nav.hasNavigated()) {
        if (!foreign) {
          const cached = readStartRoute();
          if (cached) nav.applyStart(cached);
        }
        const gen = ++startGen;
        void startPrefsSync({ foreign }).then(() => {
          if (gen !== startGen || startDone) return;
          startDone = true;
          if (!nav.hasNavigated()) nav.applyStart(readStartRoute() ?? DEFAULT_ROUTE);
        });
      } else {
        // The account's UI preferences (theme, wrap, panel sizes, timezone, start page).
        void startPrefsSync({ foreign });
      }
    }
    // The session is gone: nothing more is sent (the next sign-in starts again).
    if (ev.e === "expired" || ev.e === "denied" || ev.e === "loggedOut") {
      startGen++;
      stopPrefsSync();
    }
    if (ev.e === "loggedOut") {
      startDone = true;
      clearLastViewedRoute();
    }
    setSt((s) => reduce(s, ev, globalThis.location?.protocol === "http:"));
    // After the app is gone, so that nothing of it is written back.
    if (ev.e === "loggedOut") clearUserState();
  };

  const isDenied = (e: unknown): e is ApiError => e instanceof ApiError && e.status === 403 && e.code === "forbidden";
  const deniedText = (e: ApiError) => `${e.message || "this account may not use k9w"}. Ask a k9w administrator to check your account.`;

  /** The cluster of the URL answered 404 unknown_cluster when the page loaded. */
  const [missing, setMissing] = createSignal<string | undefined>();
  let meCtrl: AbortController | undefined;
  onCleanup(() => meCtrl?.abort());

  async function loadMe() {
    meCtrl?.abort();
    const ctrl = new AbortController();
    meCtrl = ctrl;
    try {
      // Not signed in is an ordinary answer here, not a 401 in the browser's console.
      const probe = await getSession({ signal: ctrl.signal }).catch(() => undefined);
      if (ctrl.signal.aborted) return;
      if (probe && !probe.authenticated && probe.code && SESSION_CODES.has(probe.code)) {
        dispatch({ e: "me401", code: probe.code });
        return;
      }
      const me = await getMe({ signal: ctrl.signal });
      if (ctrl.signal.aborted) return;
      noteSession(me);
      dispatch({ e: "me", me });
    } catch (e) {
      if (ctrl.signal.aborted || isAbortError(e)) return;
      if (e instanceof ApiError && e.status === 404 && e.code === "unknown_cluster") {
        // Signed in, but the cluster in the address is not there for this user: the app shows a notice with a way back.
        try {
          const me = await getMe({ cluster: DEFAULT_CLUSTER, signal: ctrl.signal });
          if (ctrl.signal.aborted) return;
          noteSession(me);
          setMissing(currentCluster());
          dispatch({ e: "me", me });
          return;
        } catch (e2) {
          if (ctrl.signal.aborted || isAbortError(e2)) return;
          e = e2;
        }
      }
      // Keep the loading screen until the state poll can retry this initial request.
      if (e instanceof ApiError && e.status === 503 && e.code === "state_unreadable") return;
      if (e instanceof ApiError && e.status === 401 && SESSION_CODES.has(e.code)) dispatch({ e: "me401", code: e.code });
      else if (isDenied(e)) dispatch({ e: "denied", message: deniedText(e) });
      else dispatch({ e: "meFailed", message: errorText(e) });
    } finally {
      if (meCtrl === ctrl) meCtrl = undefined;
    }
  }

  createEffect(on(() => st().s, (s) => s === "loading" && void loadMe()));

  /** Re-checks the session with /api/me and routes by the answer (B.5). */
  async function checkSession(background = false): Promise<GateVerdict> {
    if (st().s !== "app") return "stop";
    try {
      noteSession(await getMe({ background }));
      return "ok";
    } catch (e) {
      if (e instanceof ApiError && e.status === 401 && SESSION_CODES.has(e.code)) {
        // A restore made from this page keeps it until its result was read.
        if (sessionLossHeld()) reportSessionLost(e.code);
        else dispatch({ e: "expired", code: e.code });
        return "stop";
      }
      if (isDenied(e)) {
        dispatch({ e: "denied", message: deniedText(e) });
        return "stop";
      }
      // The cluster of this socket is gone (the app shows the notice): no new socket for it.
      if (e instanceof ApiError && e.status === 404 && e.code === "unknown_cluster") return "stop";
      return "retry"; // server unreachable: try again after the backoff
    }
  }

  // Any 401 with a session code, or the socket closing while the session is gone.
  setSessionLostHandler((code) => dispatch({ e: "expired", code }));
  ws.gate = () => checkSession(true); // reconnects happen without the user
  onCleanup(() => setSessionLostHandler(undefined));

  // Only a confirmed restore signs everyone out. Keep one poll running across
  // repeated failures, including a restore first seen while the keys were unreadable.
  const [pause, setPause] = createSignal<StatePause>();
  let pollTimer: ReturnType<typeof setTimeout> | undefined;
  let pollCtrl: AbortController | undefined;
  const poll = async () => {
    pollCtrl?.abort();
    const ctrl = new AbortController();
    pollCtrl = ctrl;
    const timeout = setTimeout(() => ctrl.abort(), 15_000);
    try {
      const res = await fetch(withBase("/api/me"), {
        credentials: "same-origin",
        cache: "no-store",
        headers: { "X-K9w-Background": "1" },
        signal: ctrl.signal,
      });
      if (res.status !== 503) {
        if (pause() === "restore_in_progress") return window.location.reload();
        if (pause() === "state_unreadable") {
          setPause(undefined);
          if (st().s === "loading") void loadMe();
        }
        return;
      }
      if (pause() === "state_unreadable") {
        const body = await res.json();
        if (pause() && body.error?.code === "restore_in_progress") setPause("restore_in_progress");
      }
    } catch {
      // The server may be unreachable while it reloads.
    } finally {
      clearTimeout(timeout);
      if (pollCtrl === ctrl) pollCtrl = undefined;
    }
    if (pause()) pollTimer = setTimeout(() => void poll(), 3000);
  };
  setStatePauseHandler((reason) => {
    if (!pause()) pollTimer = setTimeout(() => void poll(), 3000);
    if (pause() !== "restore_in_progress") setPause(reason);
  });
  onCleanup(() => {
    setStatePauseHandler(undefined);
    setPause(undefined);
    clearTimeout(pollTimer);
    pollCtrl?.abort();
  });

  // Back to where the user was: the address is kept while the sign-in screen shows because the
  // session ended or was missing, and restored after a full login.
  createEffect(
    on(
      () => st(),
      (s, prev) => {
        if (s.s === "login") {
          // Do not lock returnTo to the synthetic default route when the user opened root "/":
          // after signing in, their own k9w.start preference should take effect instead.
          if (s.resume && (!nav.openedAtRoot || nav.hasNavigated())) rememberReturnTo(window.location, BASE);
          else if (s.notice === "Signed out." || (s.resume && nav.openedAtRoot && !nav.hasNavigated())) clearReturnTo();
        }
        if (s.s === "app" && prev?.s !== "app") {
          const rt = takeReturnTo();
          if (rt && rt !== window.location.pathname + window.location.search) {
            window.history.replaceState(window.history.state, "", rt);
            nav.sync(window.location.pathname, window.location.search, window.history.state);
          }
        }
      },
    ),
  );

  // The end of the login: shown in the header, warned about 10 minutes before, and re-checked with
  // the server when it passes (a session that activity extended answers /api/me and moves the end).
  const [now, setNow] = createSignal(Date.now());
  const [dismissed, setDismissed] = createSignal<number | undefined>(undefined);
  createEffect(() => {
    if (st().s !== "app") return;
    const tick = () => setNow(Date.now());
    const t = setInterval(tick, 15_000);
    document.addEventListener("visibilitychange", tick);
    onCleanup(() => {
      clearInterval(t);
      document.removeEventListener("visibilitychange", tick);
    });
  });
  createEffect(() => {
    const end = sessionEnd();
    if (st().s !== "app" || end === undefined) return;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const check = async () => {
      const v = await checkSession();
      // Still valid for the server (or unreachable): look again shortly. "stop": the session is gone and
      // the screen has changed; the socket was closed with it.
      if (v !== "stop") timer = setTimeout(() => void check(), 30_000);
    };
    timer = setTimeout(() => void check(), Math.max(0, end - Date.now()) + 500);
    onCleanup(() => clearTimeout(timer));
  });
  const warning = () => (st().s === "app" && phaseAt(sessionEnd(), now()) === "warn" && dismissed() !== sessionEnd() ? sessionEnd() : undefined);
  // Requests other than /api/me slide the idle timeout too: before the warning is believed, ask
  // again (in the background, so that asking is not activity).
  const warned = createMemo(() => st().s === "app" && phaseAt(sessionEnd(), now()) === "warn");
  createEffect(on(warned, (w) => w && void checkSession(true), { defer: true }));
  const [extending, setExtending] = createSignal(false);
  const [extendErr, setExtendErr] = createSignal<string | null>(null);
  createEffect(() => {
    if (!warning()) setExtendErr(null);
  });
  async function extendSession() {
    if (extending()) return;
    setExtending(true);
    setExtendErr(null);
    try {
      const v = await checkSession(false);
      if (v === "ok") setDismissed(undefined);
      else if (v === "retry") setExtendErr("Could not reach the server to extend your session. Try again.");
    } finally {
      setExtending(false);
    }
  }
  async function signInAgain() {
    try {
      await logout();
    } catch {
      // The session may be gone already; the sign-in screen is where it leads.
    }
    dispatch({ e: "expired", code: "unauthenticated" });
  }

  // Keep-alive while the user is active, local mode only (dev has no session).
  const onActivity = createKeepAlive({ ping: () => checkSession(), lastRequest: lastRequestAt });
  createEffect(
    on(
      () => st().s === "app" && (st() as { me: Me }).me.mode === "local",
      (active) => {
        if (!active) return;
        const off = installKeepAlive(onActivity);
        onCleanup(off);
      },
    ),
  );

  // Leaving the app (logout, expiry) drops the socket, the CSRF token and any pending step-up.
  createEffect(
    on(
      () => st().s === "app",
      (inApp) => {
        if (inApp) return;
        ws.stop();
        setCsrfToken("");
        finishStepUp(false);
      },
    ),
  );

  return (
    <>
      <Switch>
        <Match when={st().s === "loading"}>
          <div class="boot" role="status">
            Loading…
          </div>
        </Match>
        <Match when={st().s === "app" && (st() as { me: Me }).me}>
          {(me) => <ClusterHost router={nav} ws={ws} me={me()} missing={missing()} onLoggedOut={() => dispatch({ e: "loggedOut" })} onDenied={(e) => dispatch({ e: "denied", message: deniedText(e) })} />}
        </Match>
        <Match when={st().s === "login"}>
          <LoginScreen dispatch={dispatch} notice={(st() as { notice?: string }).notice} />
        </Match>
        <Match when={st().s === "link" && (st() as { token: string }).token}>
          {(token) => (
            <Suspense>
              <LinkScreen token={token()} dispatch={dispatch} />
            </Suspense>
          )}
        </Match>
        <Match when={st().s === "tgSecret" && (st() as { token: string }).token}>
          {(token) => (
            <Suspense>
              <TgSecretScreen token={token()} onDone={() => dispatch({ e: "retry" })} />
            </Suspense>
          )}
        </Match>
        <Match when={st().s === "totp"}>
          <TotpScreen dispatch={dispatch} user={(st() as { user?: string }).user} methods={(st() as { methods?: AuthMethods }).methods} />
        </Match>
        <Match when={st().s === "changePw"}>
          <ChangePasswordScreen dispatch={dispatch} user={(st() as { user?: string }).user} />
        </Match>
        <Match when={st().s === "enroll"}>
          <EnrollScreen dispatch={dispatch} user={(st() as { user?: string }).user} methods={(st() as { methods?: AuthMethods }).methods} />
        </Match>
        <Match when={st().s === "recovery" && (st() as { codes: string[] }).codes}>
          {(codes) => <RecoveryScreen codes={codes()} dispatch={dispatch} />}
        </Match>
        <Match when={st().s === "error" && (st() as { message: string }).message}>
          {(m) => <ErrorScreen message={m()} onRetry={() => dispatch({ e: "retry" })} />}
        </Match>
        <Match when={st().s === "denied" && (st() as { message: string }).message}>
          {(m) => <DeniedScreen message={m()} onRetry={() => dispatch({ e: "retry" })} onSignOut={() => dispatch({ e: "loggedOut" })} />}
        </Match>
      </Switch>
      <Show when={warning()}>
        {(end) => (
          <div class="session-warn" role="status" aria-live="polite" data-session-warning ref={insideFrame}>
            <span class="session-warn-msg">
              Your session ends at {clockText(end())} ({leftText(end(), now())} left).
            </span>
            <span class="session-warn-acts">
              <Show
                when={canExtend(now())}
                fallback={
                  <button type="button" class="btn btn-extend" onClick={() => void signInAgain()}>
                    &lt;Sign in again&gt;
                  </button>
                }
              >
                <button type="button" class="btn btn-extend" disabled={extending()} onClick={() => void extendSession()}>
                  {extending() ? "<Extending…>" : "<Extend session>"}
                </button>
              </Show>
              <button type="button" class="link" onClick={() => setDismissed(end())} aria-label="Dismiss the session warning">
                Dismiss
              </button>
            </span>
            <Show when={extendErr()}>
              {(err) => (
                <span class="session-warn-err" role="alert">
                  {err()}
                </span>
              )}
            </Show>
          </div>
        )}
      </Show>
      <Show when={pause()}>
        <div class="session-warn" role="status" aria-live="polite" data-restore-wait ref={insideFrame}>
          <span>{pause() === "restore_in_progress"
            ? "A restore of k9w's state is in progress; this page loads again when it ends (everyone signs in again)."
            : "k9w cannot read its state right now. Retrying…"}</span>
        </div>
      </Show>
      <Show when={stepUpPending() && st().s === "app"}>
        <div data-stepup class="overlay-host">
          <StepUpDialog />
        </div>
      </Show>
    </>
  );
}

render(() => <Root />, document.getElementById("root")!);
