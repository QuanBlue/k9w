// First: moves settings saved under the old w9s name, then pins an explicit theme
// choice on <html> before anything renders.
import "./legacy";
import "./theme";
import { createEffect, createSignal, Match, on, onCleanup, Show, Switch, type JSX } from "solid-js";
import { render } from "solid-js/web";
import { ApiError, errorText, getMe, lastRequestAt, SESSION_CODES, setCsrfToken, setSessionLostHandler, setSessionRotatedHandler, type Me } from "./api";
import { App } from "./App";
import { DeniedScreen, EnrollScreen, ErrorScreen, LoginScreen, RecoveryScreen, StepUpDialog, TotpScreen } from "./auth/AuthScreens";
import { createKeepAlive, installKeepAlive } from "./auth/keepalive";
import { reduce, type AuthEvent, type AuthState } from "./auth/machine";
import { finishStepUp, stepUpPending } from "./auth/stepup";
import { BASE } from "./base";
import { createRouter } from "./router";
import { wsURL, WsClient, type GateVerdict } from "./ws/client";
import "./styles.css";
import "./themes.css";

const router = createRouter(window.history, window.location.pathname, window.location.search, BASE);
window.addEventListener("popstate", (e) => router.sync(window.location.pathname, window.location.search, e.state));

const ws = new WsClient(wsURL(window.location, BASE));
window.addEventListener("online", () => ws.retryNow());
setSessionRotatedHandler(() => ws.restart());

function Root(): JSX.Element {
  const [st, setSt] = createSignal<AuthState>({ s: "loading" });
  const dispatch = (ev: AuthEvent) => setSt((s) => reduce(s, ev));

  const isDenied = (e: unknown): e is ApiError => e instanceof ApiError && e.status === 403 && e.code === "forbidden";
  const deniedText = (e: ApiError) => `${e.message || "this account may not use k9w"}. Ask a k9w administrator to check your account.`;

  async function loadMe() {
    try {
      dispatch({ e: "me", me: await getMe() });
    } catch (e) {
      if (e instanceof ApiError && e.status === 401 && SESSION_CODES.has(e.code)) dispatch({ e: "me401", code: e.code });
      else if (isDenied(e)) dispatch({ e: "denied", message: deniedText(e) });
      else dispatch({ e: "meFailed", message: errorText(e) });
    }
  }

  createEffect(on(() => st().s, (s) => s === "loading" && void loadMe()));

  /** Re-checks the session with /api/me and routes by the answer (B.5). */
  async function checkSession(background = false): Promise<GateVerdict> {
    if (st().s !== "app") return "stop";
    try {
      await getMe({ background });
      return "ok";
    } catch (e) {
      if (e instanceof ApiError && e.status === 401 && SESSION_CODES.has(e.code)) {
        dispatch({ e: "expired", code: e.code });
        return "stop";
      }
      if (isDenied(e)) {
        dispatch({ e: "denied", message: deniedText(e) });
        return "stop";
      }
      return "retry"; // server unreachable: try again after the backoff
    }
  }

  // Any 401 with a session code, or the socket closing while the session is gone.
  setSessionLostHandler((code) => dispatch({ e: "expired", code }));
  ws.gate = () => checkSession(true); // reconnects happen without the user
  onCleanup(() => setSessionLostHandler(undefined));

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
          {(me) => <App router={router} ws={ws} me={me()} onLoggedOut={() => dispatch({ e: "loggedOut" })} />}
        </Match>
        <Match when={st().s === "login"}>
          <LoginScreen dispatch={dispatch} notice={(st() as { notice?: string }).notice} />
        </Match>
        <Match when={st().s === "totp"}>
          <TotpScreen dispatch={dispatch} user={(st() as { user?: string }).user} />
        </Match>
        <Match when={st().s === "enroll"}>
          <EnrollScreen dispatch={dispatch} user={(st() as { user?: string }).user} />
        </Match>
        <Match when={st().s === "recovery" && (st() as { codes: string[] }).codes}>
          {(codes) => <RecoveryScreen codes={codes()} dispatch={dispatch} />}
        </Match>
        <Match when={st().s === "error" && (st() as { message: string }).message}>
          {(m) => <ErrorScreen message={m()} onRetry={() => dispatch({ e: "retry" })} />}
        </Match>
        <Match when={st().s === "denied" && (st() as { message: string }).message}>
          {(m) => <DeniedScreen message={m()} onRetry={() => dispatch({ e: "retry" })} />}
        </Match>
      </Switch>
      <Show when={stepUpPending() && st().s === "app"}>
        <div data-stepup class="overlay-host">
          <StepUpDialog />
        </div>
      </Show>
    </>
  );
}

render(() => <Root />, document.getElementById("root")!);
