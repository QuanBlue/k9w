// Login, TOTP, enrollment (QR generated client-side) and recovery codes.
// Secrets never leave component memory: inputs are uncontrolled, read once
// on submit and cleared right after; nothing goes to storage.

import { createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { DialogBox, Hints } from "../components/MenuBox";
import { ApiError, choosePassword, enrollConfirm, enrollStart, errorText, login, logout, stepUp, verifyRecovery, verifyTotp } from "../api";
import type { AuthEvent } from "./machine";
import { Logo } from "../components/Logo";
import { finishStepUp } from "./stepup";
import { CODE_LENGTH, CodeInput } from "./CodeInput";
import { MIN_PASSWORD } from "../components/AccountDialogs";

type Dispatch = (e: AuthEvent) => void;

function useRateLimit() {
  const [until, setUntil] = createSignal(0);
  const [now, setNow] = createSignal(Date.now());
  const t = setInterval(() => setNow(Date.now()), 500);
  onCleanup(() => clearInterval(t));
  const wait = () => Math.max(0, Math.ceil((until() - now()) / 1000));
  return {
    wait,
    note(e: unknown) {
      if (e instanceof ApiError && e.code === "rate_limited") setUntil(Date.now() + (e.retryAfter ?? 30) * 1000);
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
function AuthBox(props: { title: string; children: JSX.Element; wide?: boolean; keys?: JSX.Element }): JSX.Element {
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
              {location.host}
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

function ErrLine(props: { text: string | null; wait?: number }): JSX.Element {
  return (
    <div class="auth-err" role="alert" aria-live="assertive">
      <Show when={props.wait && props.wait > 0} fallback={props.text ?? ""}>
        Too many attempts. Try again in {props.wait} s.
      </Show>
    </div>
  );
}

/** "Not you?": ends the pending (password-only) session on the server, then back to an empty login form. */
function SwitchAccount(props: { dispatch: Dispatch; user?: string; onError: (m: string) => void; disabled?: boolean }): JSX.Element {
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
    pass.value = "";
    if (!u || !p) {
      setErr("enter a username and a password");
      (u ? pass : user).focus();
      return;
    }
    setBusy(true);
    setErr(null);
    try {
      const r = await login(u, p);
      p = "";
      props.dispatch({ e: "login", next: r.next, user: u });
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
          <span class="auth-2fa">two-factor (TOTP) required</span>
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
        <input ref={pass} id="login-pass" name="password" type="password" autocomplete="current-password" required />
        <ErrLine text={err()} wait={rl.wait()} />
        <button type="submit" class="btn btn-primary" disabled={busy() || rl.wait() > 0}>
          {busy() ? "Signing in…" : "<Sign in>"}
        </button>
      </form>
    </AuthBox>
  );
}

export function TotpScreen(props: { dispatch: Dispatch; user?: string }): JSX.Element {
  let input!: HTMLInputElement;
  const [recovery, setRecovery] = createSignal(false);
  const [code, setCode] = createSignal("");
  const [err, setErr] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  const rl = useRateLimit();
  onMount(() => input.focus());

  async function submit(e?: Event) {
    e?.preventDefault();
    if (busy() || rl.wait() > 0) return;
    let v = recovery() ? input.value.trim() : code();
    if (recovery()) input.value = "";
    if (!recovery() && v.length !== CODE_LENGTH) {
      setErr("enter the 6-digit code from your authenticator app");
      input.focus();
      return;
    }
    if (recovery() && v === "") {
      setErr("enter one of your recovery codes");
      input.focus();
      return;
    }
    setBusy(true);
    setErr(null);
    try {
      await (recovery() ? verifyRecovery(v) : verifyTotp(v));
      v = "";
      props.dispatch({ e: "totpOk" });
    } catch (ex) {
      v = "";
      setCode("");
      rl.note(ex);
      if (ex instanceof ApiError && ex.status === 401 && ex.code === "unauthenticated") {
        props.dispatch({ e: "me401", code: "unauthenticated" });
        return;
      }
      setErr(ex instanceof ApiError && ex.code === "invalid_credentials" ? "that code is not valid" : errorText(ex));
      input.focus();
    } finally {
      setBusy(false);
    }
  }

  function toggle() {
    setRecovery(!recovery());
    setErr(null);
    setCode("");
    queueMicrotask(() => input.focus());
  }

  return (
    <AuthBox title="Two-factor verification">
      <form class="auth-form" onSubmit={submit}>
        <Show
          when={recovery()}
          fallback={
            <>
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
            </>
          }
        >
          <label for="totp-recovery">Recovery code</label>
          <input ref={input} id="totp-recovery" name="recoveryCode" autocomplete="off" autocapitalize="off" inputmode="text" spellcheck={false} required />
        </Show>
        <ErrLine text={err()} wait={rl.wait()} />
        <button type="submit" class="btn" disabled={busy() || rl.wait() > 0 || (!recovery() && code().length !== CODE_LENGTH)}>
          {busy() ? "Verifying…" : "<Verify>"}
        </button>
        <button type="button" class="link" onClick={toggle}>
          {recovery() ? "Use an authenticator code instead" : "Use a recovery code"}
        </button>
        <SwitchAccount dispatch={props.dispatch} user={props.user} onError={setErr} disabled={busy()} />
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
      props.dispatch({ e: "login", next: r.next, user: props.user });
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
        <input ref={cur} id="newpw-cur" name="temporary" type="password" autocomplete="off" required />
        <label for="newpw-new">new:</label>
        <input ref={next} id="newpw-new" name="new-password" type="password" autocomplete="new-password" required />
        <label for="newpw-again">again:</label>
        <input ref={again} id="newpw-again" name="new-password-again" type="password" autocomplete="new-password" required />
        <ErrLine text={err()} wait={rl.wait()} />
        <button type="submit" class="btn btn-primary" disabled={busy() || rl.wait() > 0}>
          {busy() ? "Saving…" : "<Save password>"}
        </button>
        <SwitchAccount dispatch={props.dispatch} user={props.user} onError={setErr} disabled={busy()} />
      </form>
    </AuthBox>
  );
}

export function groupSecret(s: string): string {
  return s.replace(/\s+/g, "").replace(/(.{4})/g, "$1 ").trim();
}

export function EnrollScreen(props: { dispatch: Dispatch; user?: string }): JSX.Element {
  let input!: HTMLInputElement;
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
  onMount(() => void startEnroll());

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
      <p class="auth-help">
        This server requires a TOTP authenticator. Scan the code with your app (or type the secret), then enter the 6-digit code it shows.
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
            <input ref={pass} id="enroll-pass" name="password" type="password" autocomplete="current-password" required />
          </Show>
          <ErrLine text={err()} wait={rl.wait()} />
          <button type="submit" class="btn" disabled={busy() || !secret() || rl.wait() > 0 || code().length !== CODE_LENGTH}>
            {busy() ? "Confirming…" : "<Confirm>"}
          </button>
          <SwitchAccount dispatch={props.dispatch} user={props.user} onError={setErr} disabled={busy()} />
          <Show when={err() && !secret()}>
            <button type="button" class="link" onClick={() => void startEnroll()}>
              Try again
            </button>
          </Show>
        </form>
      </div>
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
        <label class="check">
          <input ref={check} type="checkbox" checked={saved()} onChange={(e) => setSaved(e.currentTarget.checked)} /> I saved my recovery codes
        </label>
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
export function DeniedScreen(props: { message: string; onRetry: () => void }): JSX.Element {
  let btn!: HTMLButtonElement;
  onMount(() => btn.focus());
  return (
    <AuthBox title="Access denied">
      <p class="auth-err" role="alert">
        {props.message}
      </p>
      <button ref={btn} type="button" class="btn" onClick={() => props.onRetry()}>
        &lt;Retry&gt;
      </button>
    </AuthBox>
  );
}

/** Modal for stepup_required: posts the code, then the caller retries. */
export function StepUpDialog(): JSX.Element {
  let input!: HTMLInputElement;
  const [code, setCode] = createSignal("");
  const [err, setErr] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  const rl = useRateLimit();
  const prevFocus = document.activeElement as HTMLElement | null;
  onMount(() => input.focus());
  onCleanup(() => prevFocus?.focus?.());

  async function submit(e?: Event) {
    e?.preventDefault();
    if (busy() || rl.wait() > 0) return;
    let v = code();
    if (v.length !== CODE_LENGTH) {
      setErr("enter the 6-digit code from your authenticator app");
      input.focus();
      return;
    }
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
      input.focus();
    } finally {
      setBusy(false);
    }
  }

  return (
    <div class="overlay menu-backdrop menu-page" role="dialog" aria-modal="true" aria-labelledby="stepup-title" onMouseDown={(e) => e.target === e.currentTarget && finishStepUp(false)}>
      <DialogBox title="Verify it's you" titleId="stepup-title" class="dialog-auth" foot={<Hints items={[["enter", "verify"], ["esc", "cancel"]]} />}>
        <p class="auth-help">This action needs a recent two-factor verification. Enter the code from your authenticator app.</p>
        <form
          class="auth-form"
          onSubmit={submit}
          onKeyDown={(e) => {
            if (e.key === "Escape") {
              e.preventDefault();
              e.stopPropagation();
              finishStepUp(false);
            }
          }}
        >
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
          <ErrLine text={err()} wait={rl.wait()} />
          <div class="row">
            <button type="submit" class="btn" disabled={busy() || rl.wait() > 0 || code().length !== CODE_LENGTH}>
              {busy() ? "Verifying…" : "<Verify>"}
            </button>
            <button type="button" class="btn btn-dim" onClick={() => finishStepUp(false)}>
              &lt;Cancel&gt;
            </button>
          </div>
        </form>
      </DialogBox>
    </div>
  );
}
