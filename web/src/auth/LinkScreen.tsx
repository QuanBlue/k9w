// The screen behind an enrollment link (#enroll=<token>): its owner chooses a
// password, then goes on to the second factor as after a sign-in. The token
// lives in memory only; main.tsx takes it out of the address bar.

import { createSignal, onMount, Show, type JSX } from "solid-js";
import { ApiError, enrollLinkInfo, errorText, redeemEnrollLink } from "../api";
import { AuthBox, ErrLine, useRateLimit } from "./AuthScreens";
import type { AuthEvent } from "./machine";
import { MIN_PASSWORD } from "./password";
import { PasswordInput } from "../components/PasswordInput";

const DEAD = "This link was already used, has expired or was replaced. Ask your administrator for a new one.";

export default function LinkScreen(props: { token: string; dispatch: (ev: AuthEvent) => void }): JSX.Element {
  let next: HTMLInputElement | undefined;
  let again: HTMLInputElement | undefined;
  let signIn: HTMLButtonElement | undefined;
  const [user, setUser] = createSignal<string>();
  const [dead, setDead] = createSignal(false);
  const [err, setErr] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  const rl = useRateLimit();

  /** Handles a failure; true when the link itself is the problem. */
  function note(ex: unknown): boolean {
    rl.note(ex);
    if (ex instanceof ApiError && ex.code === "invalid_link") {
      setDead(true);
      queueMicrotask(() => signIn?.focus());
      return true;
    }
    setErr(ex instanceof ApiError && ex.code === "weak_password" ? ex.message : errorText(ex));
    return false;
  }

  async function check() {
    setErr(null);
    try {
      const r = await enrollLinkInfo(props.token);
      setUser(r.username);
      queueMicrotask(() => next?.focus());
    } catch (ex) {
      note(ex);
    }
  }
  onMount(() => void check());

  async function submit(e: Event) {
    e.preventDefault();
    if (busy() || rl.wait() > 0 || !next || !again) return;
    const fail = (m: string, el: HTMLInputElement) => {
      setErr(m);
      el.focus();
    };
    const pw = next.value;
    if ([...pw].length < MIN_PASSWORD) return fail(`the password needs at least ${MIN_PASSWORD} characters`, next);
    if (pw !== again.value) return fail("the two passwords differ", again);
    setBusy(true);
    setErr(null);
    try {
      const r = await redeemEnrollLink(props.token, pw);
      next.value = again.value = "";
      props.dispatch({ e: "login", next: r.next, user: user(), methods: r.methods });
    } catch (ex) {
      if (!note(ex)) queueMicrotask(() => next?.focus());
    } finally {
      setBusy(false);
    }
  }

  return (
    <AuthBox
      title="Set up your account"
      keys={
        <span>
          <kbd>&lt;tab&gt;</kbd> next field · <kbd>&lt;enter&gt;</kbd> save
        </span>
      }
    >
      <Show
        when={!dead()}
        fallback={
          <div class="auth-form">
            <div class="auth-err" role="alert">
              {DEAD}
            </div>
            <button ref={signIn} type="button" class="btn" onClick={() => props.dispatch({ e: "retry" })}>
              &lt;Go to sign-in&gt;
            </button>
          </div>
        }
      >
        <Show
          when={user()}
          fallback={
            <div class="auth-form">
              <Show when={err() || rl.text()} fallback={<p class="auth-help" role="status">Checking the link…</p>}>
                <ErrLine text={err()} limit={rl.text()} />
                <button type="button" class="btn" disabled={rl.wait() > 0} onClick={() => void check()}>
                  &lt;Try again&gt;
                </button>
              </Show>
            </div>
          }
        >
          <p class="auth-help">
            Choose the password of <b>{user()}</b>; then you set up two-factor sign-in. Use a long one you use nowhere else: common words and your username are
            refused.
          </p>
          <form class="auth-form auth-prompt" onSubmit={submit} autocomplete="off">
            <input type="text" name="username" autocomplete="username" value={user()} readOnly hidden />
            <label for="link-new">new:</label>
            <PasswordInput ref={next} id="link-new" name="new-password" autocomplete="new-password" required />
            <label for="link-again">again:</label>
            <PasswordInput ref={again} id="link-again" name="new-password-again" autocomplete="new-password" required />
            <ErrLine text={err()} limit={rl.text()} />
            <button type="submit" class="btn btn-primary" disabled={busy() || rl.wait() > 0}>
              {busy() ? "<Saving…>" : "<Save password>"}
            </button>
          </form>
        </Show>
      </Show>
    </AuthBox>
  );
}
