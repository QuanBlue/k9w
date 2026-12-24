// Login, the second factor (code, passkey, recovery code), enrollment (QR generated
// client-side; passkeys in PasskeyEnroll.tsx) and recovery codes.
// Secrets never leave component memory: inputs are uncontrolled, read once
// on submit and cleared right after; nothing goes to storage.

import { createSignal, For, lazy, Match, onCleanup, onMount, Show, Suspense, Switch, type JSX } from "solid-js";
import { chunkText, orElse } from "../components/ChunkFailed";
import { moveBetweenButtons } from "../components/Dialogs";
import { trapTab } from "../components/focusTrap";
import { DialogBox, Hints } from "../components/MenuBox";
import { ApiError, choosePassword, enrollConfirm, enrollStart, errorText, getAuthMethods, login, logout, stepUp, verifyRecovery, verifyTotp, waitText, type AuthMethods } from "../api";
import { appHost, readBase } from "../base";
import type { AuthEvent } from "./machine";
import { Logo } from "../components/Logo";
import { Message } from "../components/Message";
import { finishStepUp, stepUpAction } from "./stepup";
import { CODE_LENGTH, CodeInput } from "./CodeInput";
import { MIN_PASSWORD } from "./password";
import { PasswordInput } from "../components/PasswordInput";
import { Check } from "../components/Check";

type Dispatch = (e: AuthEvent) => void;

// The passkey code is its own chunk, fetched when a passkey is used.
const passkeys = () => import("./webauthn");
const PasskeyEnroll = lazy(
  orElse(
    () => import("./PasskeyEnroll"),
    () => <p class="auth-err" role="alert">{chunkText("the passkey form")}</p>,
  ),
);

/** One passkey request at a time; leaving (or choosing another way) cancels the browser's prompt. */
function usePasskeyRequest() {
  let current: AbortController | undefined;
  const [waiting, setWaiting] = createSignal(false);
  const cancel = () => {
    current?.abort();
    current = undefined;
    setWaiting(false);
  };
  onCleanup(cancel);
  return {
    waiting,
    cancel,
    /** Runs `use`; done is true when it succeeded, error is set when it failed, both are unset when cancelled. */
    async run(use: (m: Awaited<ReturnType<typeof passkeys>>, signal: AbortSignal) => Promise<void>): Promise<{ done?: true; error?: { ex: unknown; text: string } }> {
      cancel();
      const ac = (current = new AbortController());
      setWaiting(true);
      let m: Awaited<ReturnType<typeof passkeys>> | undefined;
      try {
        m = await passkeys();
        await use(m, ac.signal);
        return { done: true };
      } catch (ex) {
        if (ac.signal.aborted) return {};
        return { error: { ex, text: m ? m.passkeyError(ex, "get") : chunkText("the passkey code") } };
      } finally {
        if (current === ac) {
          current = undefined;
          setWaiting(false);
        }
      }
    },
  };
}

/** The refusals that come with a wait (Retry-After): the form stays disabled until it ends. */
export type LimitKind = "rate_limited" | "locked" | "busy";

/** The line shown during a wait of kind, wait seconds left. */
export function limitText(kind: LimitKind, wait: number): string {
  const w = waitText(wait);
  switch (kind) {
    case "locked":
      return `Too many failed sign-ins. Try again in ${w}, or ask an administrator to unlock the account.`;
    case "busy":
      return `The server is busy checking passwords. Try again in ${w}.`;
    default:
      return `Too many attempts from your address. Try again in ${w}.`;
  }
}

export function useRateLimit() {
  const [until, setUntil] = createSignal(0);
  const [kind, setKind] = createSignal<LimitKind>("rate_limited");
  const [now, setNow] = createSignal(Date.now());
  const t = setInterval(() => setNow(Date.now()), 500);
  onCleanup(() => clearInterval(t));
  const wait = () => Math.max(0, Math.ceil((until() - now()) / 1000));
  return {
    wait,
    /** The text of the running wait, null when there is none. */
    text: () => (wait() > 0 ? limitText(kind(), wait()) : null),
    note(e: unknown) {
      if (e instanceof ApiError && (e.code === "rate_limited" || e.code === "locked" || e.code === "busy")) {
        setKind(e.code);
        setUntil(Date.now() + (e.retryAfter ?? (e.code === "busy" ? 2 : 30)) * 1000);
      }
    },
  };
}

/** A compact `k9w --help` under the window (CSS hides it on short screens). */
const HELP_ROWS: readonly (readonly [string, string])[] = [
  [":pods :deploy :svc", "jump to any resource, live tables"],
  ["/filter  <enter>", "drill down, describe, YAML, logs"],
  ["s  shell", "exec into containers (2FA step-up)"],
  ["e  edit, scale, restart", "RBAC-aware: only what you may do"],
  [":admin", "users, audit log, server settings"],
];

function Intro(): JSX.Element {
  return (
    <aside class="auth-intro" aria-hidden="true">
      <div class="intro-cmd">
        <span class="ps">$</span> k9w --help <span class="intro-dim"># k9s for the web</span>
      </div>
      <div class="intro-help">
        <For each={HELP_ROWS}>
          {(r) => (
            <>
              <span class="intro-k">{r[0]}</span>
              <span class="intro-d">{r[1]}</span>
            </>
          )}
        </For>
      </div>
    </aside>
  );
}

/** The auth screens are one terminal window: a title bar, the logo, the screen, a key line. */
export function AuthBox(props: { title: string; children: JSX.Element; wide?: boolean; keys?: JSX.Element }): JSX.Element {
  return (
    <div class="auth">
      <div class="auth-layout">
        <section class="auth-box" classList={{ wide: !!props.wide }} aria-labelledby="auth-title">
          <header class="auth-bar">
            <span class="auth-dots" aria-hidden="true">
              <i />
              <i />
              <i />
            </span>
            <h1 class="auth-title" id="auth-title">
              {props.title}
            </h1>
            <span class="auth-host" aria-hidden="true">
              {appHost(location.host, readBase(typeof document === "undefined" ? undefined : document))}
            </span>
          </header>
          <div class="auth-body">
            <Logo class="auth-logo" />
            <p class="auth-tag" aria-hidden="true">
              keyboard-first Kubernetes, in your browser
            </p>
            {props.children}
          </div>
          <Show when={props.keys}>
            <footer class="auth-keys">{props.keys}</footer>
          </Show>
        </section>
        <Show when={!props.wide}>
          <Intro />
        </Show>
      </div>
    </div>
  );
}

/** The error line of a form; limit (from useRateLimit) replaces the text while a wait runs. */
export function ErrLine(props: { text: string | null; limit?: string | null }): JSX.Element {
  return (
    <div class="auth-err" role="alert" aria-live="assertive">
      <Show when={props.limit || props.text}>{(t) => <Message text={t()} />}</Show>
    </div>
  );
}

/** "Not you?": ends the pending (password-only) session on the server, then back to an empty login form. */
function SwitchAccount(props: { dispatch: Dispatch; onError: (m: string) => void; disabled?: boolean }): JSX.Element {
  const [busy, setBusy] = createSignal(false);
  async function go() {
    if (busy()) return;
    setBusy(true);
    try {
      await logout();
      props.dispatch({ e: "switchAccount" });
    } catch (ex) {
      props.onError(errorText(ex));
      setBusy(false);
    }
  }
  return (
    <button type="button" class="link switch-account" disabled={busy() || props.disabled} onClick={() => void go()}>
      Switch account
    </button>
  );
}

export function LoginScreen(props: { dispatch: Dispatch; notice?: string }): JSX.Element {
  let user!: HTMLInputElement;
  let pass!: HTMLInputElement;
  const [err, setErr] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  const rl = useRateLimit();
  onMount(() => (user.value ? pass : user).focus());

  async function submit(e: Event) {
    e.preventDefault();
    if (busy() || rl.wait() > 0) return;
    const u = user.value.trim();
    let p = pass.value;
    if (!u || !p) {
      setErr("enter a username and a password");
      (u ? pass : user).focus();
      return;
    }
    pass.value = "";
    setBusy(true);
    setErr(null);
    try {
      const r = await login(u, p);
      p = "";
      props.dispatch({ e: "login", next: r.next, user: u, methods: r.methods });
    } catch (ex) {
      p = "";
      rl.note(ex);
      setErr(errorText(ex));
      pass.focus();
    } finally {
      setBusy(false);
    }
  }

  return (
    <AuthBox
      title="Sign in to k9w"
      keys={
        <>
          <span>
            <kbd>&lt;tab&gt;</kbd> next field · <kbd>&lt;enter&gt;</kbd> sign in
          </span>
          <span class="auth-2fa">two-factor required</span>
        </>
      }
    >
      <Show when={props.notice}>
        <p class="auth-notice" role="status">
          {props.notice}
        </p>
      </Show>
      <form class="auth-form auth-prompt" onSubmit={submit} autocomplete="on">
        <label for="login-user">login:</label>
        <input ref={user} id="login-user" name="username" autocomplete="username" autocapitalize="off" spellcheck={false} required />
        <label for="login-pass">password:</label>
        <PasswordInput ref={pass} id="login-pass" name="password" autocomplete="current-password" required />
        <ErrLine text={err()} limit={rl.text()} />
        <button type="submit" class="btn btn-primary" disabled={busy() || rl.wait() > 0}>
          {busy() ? "<Signing in…>" : "<Sign in>"}
        </button>
      </form>
    </AuthBox>
  );
}

type Factor = "passkey" | "code" | "recovery";

const preferred = (m: AuthMethods | undefined): Factor => (m?.passkey ? "passkey" : m && !m.totp ? "recovery" : "code");

export function TotpScreen(props: { dispatch: Dispatch; user?: string; methods?: AuthMethods }): JSX.Element {
  let input: HTMLInputElement | undefined;
  let passkeyButton: HTMLButtonElement | undefined;
  const [methods, setMethods] = createSignal(props.methods);
  const [mode, setMode] = createSignal<Factor>(preferred(props.methods));
  const [code, setCode] = createSignal("");
  const [err, setErr] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  const rl = useRateLimit();
  const passkey = usePasskeyRequest();
  let alive = true;
  let chosen = false;
  onCleanup(() => (alive = false));
  const focus = () => queueMicrotask(() => alive && (mode() === "passkey" ? passkeyButton : input)?.focus());
  onMount(() => {
    focus();
    if (props.methods) return;
    // The page was reloaded: ask what this account can use.
    void getAuthMethods()
      .then((m) => {
        if (!alive) return;
        setMethods(m);
        // Unless the person has started something already.
        if (chosen || code() !== "" || busy()) return;
        setMode(preferred(m));
        focus();
      })
      .catch(() => {}); // the code form stays; submitting it says what is wrong
  });

  const gone = (ex: unknown) => {
    if (!(ex instanceof ApiError && ex.status === 401 && ex.code === "unauthenticated")) return false;
    props.dispatch({ e: "me401", code: "unauthenticated" });
    return true;
  };

  async function usePasskey() {
    if (passkey.waiting() || rl.wait() > 0) return;
    setErr(null);
    const r = await passkey.run((m, signal) => m.passkeyLogin(signal));
    if (r.done) return props.dispatch({ e: "totpOk" });
    if (!r.error) return;
    rl.note(r.error.ex);
    if (gone(r.error.ex)) return;
    setErr(r.error.text);
    focus(); // the button was disabled while waiting
  }

  async function submit(e?: Event) {
    e?.preventDefault();
    if (mode() === "passkey") return usePasskey();
    if (busy() || rl.wait() > 0) return;
    const recovery = mode() === "recovery";
    let v = recovery ? input!.value.trim() : code();
    if (recovery) input!.value = "";
    if (!recovery && v.length !== CODE_LENGTH) {
      setErr("enter the 6-digit code from your authenticator app");
      input!.focus();
      return;
    }
    if (recovery && v === "") {
      setErr("enter one of your recovery codes");
      input!.focus();
      return;
    }
    setBusy(true);
    setErr(null);
    try {
      await (recovery ? verifyRecovery(v) : verifyTotp(v));
      v = "";
      props.dispatch({ e: "totpOk" });
    } catch (ex) {
      v = "";
      setCode("");
      rl.note(ex);
      if (gone(ex)) return;
      setErr(ex instanceof ApiError && ex.code === "invalid_credentials" ? "that code is not valid" : errorText(ex));
      input?.focus();
    } finally {
      setBusy(false);
    }
  }

  function choose(m: Factor) {
    chosen = true;
    passkey.cancel();
    setMode(m);
    setErr(null);
    setCode("");
    focus();
  }

  /** The account has a second factor, but nothing here can answer except a recovery code. */
  const stranded = () => {
    const m = methods();
    return !!m && m.enrolled && !m.totp && !m.passkey;
  };

  return (
    <AuthBox title="Two-factor verification">
      <form class="auth-form" onSubmit={(e) => void submit(e)}>
        <Show when={stranded()}>
          <p class="auth-help">
            Your passkeys cannot be used at this address{methods()!.webauthn.reason ? `: ${methods()!.webauthn.reason}` : ""}. Enter a recovery code, or ask an
            administrator to reset your two-factor sign-in.
          </p>
        </Show>
        <Switch>
          <Match when={mode() === "passkey"}>
            <p class="auth-help">Use your passkey: fingerprint, face, screen lock or security key.</p>
            <ErrLine text={err()} limit={rl.text()} />
            <button ref={passkeyButton} type="button" class="btn btn-primary" disabled={passkey.waiting() || rl.wait() > 0} onClick={() => void usePasskey()}>
              {passkey.waiting() ? "<Waiting for the passkey…>" : "<Use passkey>"}
            </button>
          </Match>
          <Match when={mode() === "recovery"}>
            <label for="totp-recovery">Recovery code</label>
            <input ref={(el) => (input = el)} id="totp-recovery" name="recoveryCode" autocomplete="off" autocapitalize="off" inputmode="text" spellcheck={false} required />
            <ErrLine text={err()} limit={rl.text()} />
            <button type="submit" class="btn" disabled={busy() || rl.wait() > 0}>
              {busy() ? "<Verifying…>" : "<Verify>"}
            </button>
          </Match>
          <Match when={mode() === "code"}>
            <label for="totp-code">Authenticator code</label>
            <CodeInput
              ref={(el) => (input = el)}
              id="totp-code"
              value={code()}
              onValue={(v) => {
                setCode(v);
                setErr(null);
                if (v.length === CODE_LENGTH) void submit();
              }}
              onShort={() => setErr("enter the 6-digit code")}
              invalid={!!err()}
              busy={busy()}
            />
            <ErrLine text={err()} limit={rl.text()} />
            <button type="submit" class="btn" disabled={busy() || rl.wait() > 0 || code().length !== CODE_LENGTH}>
              {busy() ? "<Verifying…>" : "<Verify>"}
            </button>
          </Match>
        </Switch>
        <Show when={mode() !== "passkey" && methods()?.passkey}>
          <button type="button" class="link" onClick={() => choose("passkey")}>
            Use a passkey instead
          </button>
        </Show>
        <Show when={mode() !== "code" && methods()?.totp !== false}>
          <button type="button" class="link" onClick={() => choose("code")}>
            Use an authenticator code instead
          </button>
        </Show>
        <Show when={mode() !== "recovery"}>
          <button type="button" class="link" onClick={() => choose("recovery")}>
            Use a recovery code
          </button>
        </Show>
        <SwitchAccount dispatch={props.dispatch} onError={setErr} disabled={busy()} />
      </form>
    </AuthBox>
  );
}

/** An admin set a temporary password: it must be replaced before TOTP and everything else. */
export function ChangePasswordScreen(props: { dispatch: Dispatch; user?: string }): JSX.Element {
  let cur!: HTMLInputElement;
  let next!: HTMLInputElement;
  let again!: HTMLInputElement;
  const [err, setErr] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  const rl = useRateLimit();
  onMount(() => cur.focus());

  async function submit(e: Event) {
    e.preventDefault();
    if (busy() || rl.wait() > 0) return;
    let c = cur.value;
    let n = next.value;
    const a = again.value;
    const fail = (m: string, el: HTMLInputElement) => {
      setErr(m);
      el.focus();
    };
    if (!c) return fail("enter the temporary password you were given", cur);
    if ([...n].length < MIN_PASSWORD) return fail(`the new password needs at least ${MIN_PASSWORD} characters`, next);
    if (n !== a) return fail("the two new passwords differ", again);
    if (n === c) return fail("the new password must differ from the temporary one", next);
    setBusy(true);
    setErr(null);
    try {
      const r = await choosePassword(c, n);
      c = n = "";
      cur.value = next.value = again.value = "";
      props.dispatch({ e: "login", next: r.next, user: props.user, methods: r.methods });
    } catch (ex) {
      c = n = "";
      rl.note(ex);
      if (ex instanceof ApiError && ex.status === 401 && ex.code === "unauthenticated") {
        props.dispatch({ e: "me401", code: "unauthenticated" });
        return;
      }
      if (ex instanceof ApiError && ex.code === "invalid_credentials") fail("the temporary password is not right", cur);
      else setErr(errorText(ex));
    } finally {
      setBusy(false);
    }
  }

  return (
    <AuthBox
      title="Choose a new password"
      keys={
        <span>
          <kbd>&lt;tab&gt;</kbd> next field · <kbd>&lt;enter&gt;</kbd> save
        </span>
      }
    >
      <p class="auth-help">
        {props.user ? <b>{props.user}</b> : "This account"} signed in with a temporary password. Choose your own now; then you set up two-factor sign-in.
      </p>
      <form class="auth-form auth-prompt" onSubmit={submit} autocomplete="off">
        <label for="newpw-cur">temporary:</label>
        <PasswordInput ref={cur} id="newpw-cur" name="temporary" autocomplete="off" required />
        <label for="newpw-new">new:</label>
        <PasswordInput ref={next} id="newpw-new" name="new-password" autocomplete="new-password" required />
        <label for="newpw-again">again:</label>
        <PasswordInput ref={again} id="newpw-again" name="new-password-again" autocomplete="new-password" required />
        <ErrLine text={err()} limit={rl.text()} />
        <button type="submit" class="btn btn-primary" disabled={busy() || rl.wait() > 0}>
          {busy() ? "<Saving…>" : "<Save password>"}
        </button>
        <SwitchAccount dispatch={props.dispatch} onError={setErr} disabled={busy()} />
      </form>
    </AuthBox>
  );
}

export function groupSecret(s: string): string {
  return s.replace(/\s+/g, "").replace(/(.{4})/g, "$1 ").trim();
}

export function EnrollScreen(props: { dispatch: Dispatch; user?: string; methods?: AuthMethods }): JSX.Element {
  let input!: HTMLInputElement;
  // An authenticator app is the first choice; a passkey when this server and browser allow it.
  const [way, setWay] = createSignal<"totp" | "passkey">("totp");
  const [methods, setMethods] = createSignal(props.methods);
  const offerPasskey = () => !!methods()?.webauthn.available && typeof PublicKeyCredential === "function";
  let pass: HTMLInputElement | undefined;
  const [code, setCode] = createSignal("");
  const [needsPassword, setNeedsPassword] = createSignal(false);
  const [secret, setSecret] = createSignal<string | null>(null);
  const [qr, setQr] = createSignal<{ path: string; size: number } | null>(null);
  const [err, setErr] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  const [copied, setCopied] = createSignal("");
  const rl = useRateLimit();
  let alive = true;
  onCleanup(() => {
    alive = false;
    setSecret(null);
    setQr(null);
  });

  async function startEnroll() {
    setErr(null);
    try {
      const [r, mod] = await Promise.all([enrollStart(), import("./qr")]);
      if (!alive) return;
      setNeedsPassword(!!r.passwordRequired);
      setSecret(r.secret);
      const code = mod.encodeQr(r.otpauthUrl);
      setQr({ path: mod.qrPath(code), size: code.size + 8 });
      queueMicrotask(() => input?.focus());
    } catch (ex) {
      if (ex instanceof ApiError && ex.status === 401 && ex.code === "unauthenticated") {
        props.dispatch({ e: "me401", code: "unauthenticated" });
        return;
      }
      setErr(errorText(ex));
    }
  }
  onMount(() => {
    void startEnroll();
    if (!props.methods)
      void getAuthMethods()
        .then((m) => alive && setMethods(m))
        .catch(() => {});
  });
  function useApp() {
    setWay("totp");
    setErr(null);
    setCode("");
    queueMicrotask(() => input?.focus());
  }

  /** The secret without the blocks, for pasting into an authenticator app. */
  async function copySecret() {
    const s = secret();
    if (!s) return;
    try {
      await navigator.clipboard.writeText(s.replace(/\s+/g, ""));
      setCopied("Copied.");
    } catch {
      setCopied("Select the secret and press Ctrl-c.");
    }
    setTimeout(() => alive && setCopied(""), 4000);
  }

  async function submit(e?: Event) {
    e?.preventDefault();
    if (busy() || rl.wait() > 0) return;
    let v = code();
    if (v.length !== CODE_LENGTH) {
      setErr("enter the 6-digit code your app shows for k9w");
      input.focus();
      return;
    }
    let p = needsPassword() ? pass!.value : undefined;
    if (pass) pass.value = "";
    if (p === "") {
      setErr("enter your password");
      pass!.focus();
      return;
    }
    setBusy(true);
    setErr(null);
    try {
      const r = await enrollConfirm(v, p);
      p = undefined;
      v = "";
      setSecret(null);
      props.dispatch({ e: "enrolled", codes: r.recoveryCodes ?? [] });
    } catch (ex) {
      p = undefined;
      v = "";
      setCode("");
      rl.note(ex);
      if (ex instanceof ApiError && ex.status === 401 && ex.code === "unauthenticated") {
        props.dispatch({ e: "me401", code: "unauthenticated" });
        return;
      }
      const wrong = needsPassword() ? "the password or the code is not valid" : "that code is not valid, check the time on your device";
      setErr(ex instanceof ApiError && ex.code === "invalid_credentials" ? wrong : errorText(ex));
      input.focus();
    } finally {
      setBusy(false);
    }
  }

  return (
    <AuthBox title="Set up two-factor authentication" wide>
      <Show
        when={way() === "totp"}
        fallback={
          <>
            <p class="auth-help">
              This server requires a second factor. Name this passkey, then confirm with your fingerprint, face, screen lock or security key.
            </p>
            <Suspense fallback={<p class="auth-help" role="status">Loading…</p>}>
              <PasskeyEnroll dispatch={props.dispatch}>
                <button type="button" class="link" onClick={useApp}>
                  Use an authenticator app instead
                </button>
                <SwitchAccount dispatch={props.dispatch} onError={setErr} />
              </PasskeyEnroll>
            </Suspense>
          </>
        }
      >
      <p class="auth-help">
        This server requires a second factor. Scan the code with your authenticator app (or type the secret), then enter the 6-digit code it shows.
      </p>
      <div class="enroll">
        <div class="qr-box">
          <Show when={qr()} fallback={<div class="qr-wait">{err() ? "" : "Generating…"}</div>}>
            {(q) => (
              <svg
                class="qr"
                viewBox={`0 0 ${q().size} ${q().size}`}
                role="img"
                aria-label="QR code with the TOTP secret for your authenticator app"
                shape-rendering="crispEdges"
              >
                <rect class="qr-light" width={q().size} height={q().size} />
                <path class="qr-dark" d={q().path} />
              </svg>
            )}
          </Show>
        </div>
        <form class="auth-form" onSubmit={submit}>
          <span class="lbl">Secret</span>
          <code class="secret" aria-label="TOTP secret, to type into your app if you cannot scan">
            {secret() ? groupSecret(secret()!) : "…"}
          </code>
          <div class="secret-row">
            <button type="button" class="link" disabled={!secret()} onClick={() => void copySecret()}>
              Copy secret
            </button>
            <span class="auth-notice" role="status">
              {copied()}
            </span>
          </div>
          <label for="enroll-code">Code from your app</label>
          <CodeInput
            ref={(el) => (input = el)}
            id="enroll-code"
            value={code()}
            onValue={(v) => {
              setCode(v);
              setErr(null);
              if (v.length === CODE_LENGTH && !needsPassword()) void submit();
            }}
            onShort={() => setErr("enter the 6-digit code")}
            invalid={!!err()}
            busy={busy()}
            disabled={!secret()}
          />
          <Show when={needsPassword()}>
            <label for="enroll-pass">Your password</label>
            <PasswordInput ref={pass} id="enroll-pass" name="password" autocomplete="current-password" required />
          </Show>
          <ErrLine text={err()} limit={rl.text()} />
          <button type="submit" class="btn" disabled={busy() || !secret() || rl.wait() > 0 || code().length !== CODE_LENGTH}>
            {busy() ? "<Confirming…>" : "<Confirm>"}
          </button>
          <Show when={offerPasskey()}>
            <button type="button" class="link" disabled={busy()} onClick={() => setWay("passkey")}>
              Use a passkey instead
            </button>
          </Show>
          <SwitchAccount dispatch={props.dispatch} onError={setErr} disabled={busy()} />
          <Show when={err() && !secret()}>
            <button type="button" class="link" onClick={() => void startEnroll()}>
              Try again
            </button>
          </Show>
        </form>
      </div>
      </Show>
    </AuthBox>
  );
}

export function RecoveryScreen(props: { codes: string[]; dispatch: Dispatch }): JSX.Element {
  const [saved, setSaved] = createSignal(false);
  const [copied, setCopied] = createSignal<string | null>(null);
  let list!: HTMLOListElement;
  let check!: HTMLInputElement;
  onMount(() => check.focus());

  async function copy() {
    const text = props.codes.join("\n");
    try {
      await navigator.clipboard.writeText(text);
      setCopied("Copied to the clipboard.");
    } catch {
      // Clipboard API unavailable: select the list so Ctrl-c works.
      const r = document.createRange();
      r.selectNodeContents(list);
      const s = getSelection();
      s?.removeAllRanges();
      s?.addRange(r);
      setCopied("Selected: press Ctrl-c to copy.");
    }
  }

  return (
    <AuthBox title="Recovery codes" wide>
      <p class="auth-help">
        Each code works once if you lose your authenticator. They are shown <b>only now</b>; store them somewhere safe.
      </p>
      <ol class="codes" ref={list} aria-label="Recovery codes">
        <For each={props.codes}>{(c) => <li>{c}</li>}</For>
      </ol>
      <div class="auth-form">
        <button type="button" class="btn" onClick={() => void copy()}>
          &lt;Copy codes&gt;
        </button>
        <div class="auth-notice" role="status">
          {copied() ?? ""}
        </div>
        <Check class="check" inputRef={(el) => (check = el)} checked={saved()} onChange={setSaved}>
          I saved my recovery codes
        </Check>
        <button type="button" class="btn" disabled={!saved()} onClick={() => props.dispatch({ e: "codesSaved" })}>
          &lt;Continue&gt;
        </button>
      </div>
    </AuthBox>
  );
}

export function ErrorScreen(props: { message: string; onRetry: () => void }): JSX.Element {
  let btn!: HTMLButtonElement;
  onMount(() => btn.focus());
  const t = setTimeout(() => props.onRetry(), 5000);
  onCleanup(() => clearTimeout(t));
  return (
    <AuthBox title="Cannot reach the k9w API">
      <p class="auth-err" role="alert">
        {props.message}
      </p>
      <button ref={btn} type="button" class="btn" onClick={() => props.onRetry()}>
        &lt;Retry&gt;
      </button>
    </AuthBox>
  );
}

/** /api/me said 403 forbidden: the account exists but may not use k9w. No auto-retry. */
export function DeniedScreen(props: { message: string; onRetry: () => void; onSignOut?: () => void }): JSX.Element {
  let btn!: HTMLButtonElement;
  const [signingOut, setSigningOut] = createSignal(false);
  onMount(() => btn.focus());
  async function signOut() {
    if (signingOut()) return;
    setSigningOut(true);
    try {
      await logout();
    } catch {
      // The session may already be gone; signing out still returns to the sign-in screen.
    }
    props.onSignOut?.();
  }
  return (
    <AuthBox title="Access denied">
      <p class="auth-err" role="alert">
        {props.message}
      </p>
      <div class="auth-actions">
        <button ref={btn} type="button" class="btn" disabled={signingOut()} onClick={() => props.onRetry()}>
          &lt;Retry&gt;
        </button>
        <Show when={props.onSignOut}>
          <button type="button" class="btn btn-dim" disabled={signingOut()} onClick={() => void signOut()}>
            {signingOut() ? "<Signing out…>" : "<Sign out>"}
          </button>
        </Show>
      </div>
    </AuthBox>
  );
}

/** Modal for stepup_required: a code or a passkey, then the caller retries. */
export function StepUpDialog(): JSX.Element {
  let root!: HTMLDivElement;
  let input: HTMLInputElement | undefined;
  let passkeyButton: HTMLButtonElement | undefined;
  let cancelButton!: HTMLButtonElement;
  const [code, setCode] = createSignal("");
  const [err, setErr] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  // Unknown until the server answers: the code field is there at once.
  const [methods, setMethods] = createSignal<AuthMethods>();
  const hasCode = () => methods()?.totp !== false;
  const hasPasskey = () => !!methods()?.passkey;
  const rl = useRateLimit();
  const passkey = usePasskeyRequest();
  const prevFocus = document.activeElement as HTMLElement | null;
  let alive = true;
  onMount(() => {
    input!.focus();
    void getAuthMethods()
      .then((m) => {
        if (!alive) return;
        setMethods(m);
        // A passkey is the first choice, unless a code is being typed.
        if (code() === "") {
          queueMicrotask(() => alive && code() === "" && (passkeyButton ?? (hasCode() ? input! : cancelButton)).focus());
        }
      })
      .catch(() => {});
  });
  onCleanup(() => {
    alive = false;
    prevFocus?.focus?.();
  });

  async function usePasskey() {
    if (busy() || passkey.waiting() || rl.wait() > 0) return;
    setErr(null);
    const r = await passkey.run((m, signal) => m.passkeyStepUp(signal));
    if (r.done) return finishStepUp(true);
    if (!r.error || !alive) return;
    rl.note(r.error.ex);
    setErr(r.error.text);
    if (document.activeElement !== input && code() === "") passkeyButton?.focus();
  }

  async function submit(e?: Event) {
    e?.preventDefault();
    if (!hasCode() || busy() || rl.wait() > 0) return;
    let v = code();
    if (v.length !== CODE_LENGTH) {
      setErr("enter the 6-digit code from your authenticator app");
      input!.focus();
      return;
    }
    passkey.cancel();
    setBusy(true);
    setErr(null);
    try {
      await stepUp(v);
      v = "";
      finishStepUp(true);
    } catch (ex) {
      v = "";
      setCode("");
      rl.note(ex);
      setErr(ex instanceof ApiError && ex.code === "invalid_credentials" ? "that code is not valid" : errorText(ex));
      input?.focus();
    } finally {
      setBusy(false);
    }
  }

  const help = () => {
    if (hasPasskey()) return hasCode() ? "Use your passkey, or enter the code from your authenticator app." : "Use your passkey.";
    if (hasCode()) return "Enter the code from your authenticator app.";
    const why = methods()?.webauthn.reason;
    return `No second factor of this account works at this address${why ? ` (${why})` : ""}. Ask an administrator to reset your two-factor sign-in.`;
  };

  return (
    <div
      ref={root}
      class="overlay menu-backdrop menu-page"
      role="dialog"
      aria-modal="true"
      aria-labelledby="stepup-title"
      onMouseDown={(e) => e.target === e.currentTarget && (e.preventDefault(), finishStepUp(false))}
      onKeyDown={(e) => {
        if (e.key === "Escape") {
          e.preventDefault();
          e.stopPropagation();
          finishStepUp(false);
          return;
        }
        if (trapTab(root, e)) return;
        moveBetweenButtons(root, e);
      }}
    >
      <DialogBox title="Verify it's you" titleId="stepup-title" class="dialog-auth" foot={<Hints items={[["enter", "verify"], ["esc", "cancel"]]} />}>
        <Show when={stepUpAction()}>
          <p class="auth-action">
            <b>Confirming:</b> {stepUpAction()}
          </p>
        </Show>
        <p class="auth-help">This action needs a recent two-factor verification. {help()}</p>
        <form
          class="auth-form"
          onSubmit={submit}
          onKeyDown={(e) => {
            if (e.target === passkeyButton && /^\d$/.test(e.key) && !e.ctrlKey && !e.metaKey && !e.altKey) {
              input?.focus(); // typing a code: the digit goes into the field
            }
          }}
        >
          <Show when={hasPasskey()}>
            <button ref={passkeyButton} type="button" class="btn stepup-passkey" disabled={busy() || passkey.waiting() || rl.wait() > 0} onClick={() => void usePasskey()}>
              {passkey.waiting() ? "<Waiting for the passkey…>" : "<Use passkey>"}
            </button>
          </Show>
          <Show when={hasCode()}>
            <label for="stepup-code">Code</label>
            <CodeInput
              ref={(el) => (input = el)}
              id="stepup-code"
              value={code()}
              onValue={(v) => {
                setCode(v);
                setErr(null);
                if (v.length === CODE_LENGTH) void submit();
              }}
              onShort={() => setErr("enter the 6-digit code")}
              invalid={!!err()}
              busy={busy()}
            />
          </Show>
          <ErrLine text={err()} limit={rl.text()} />
          <div class="row">
            <Show when={hasCode()}>
              <button type="submit" class="btn" disabled={busy() || rl.wait() > 0 || code().length !== CODE_LENGTH}>
                {busy() ? "<Verifying…>" : "<Verify>"}
              </button>
            </Show>
            <button ref={cancelButton} type="button" class="btn btn-dim" onClick={() => finishStepUp(false)}>
              &lt;Cancel&gt;
            </button>
          </div>
        </form>
      </DialogBox>
    </div>
  );
}
