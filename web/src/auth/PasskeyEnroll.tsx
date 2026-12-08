// Enrollment with a passkey instead of an authenticator app: the other second factor of the
// first sign-in. Its own chunk, loaded when the person chooses it.

import { createSignal, onCleanup, onMount, Show, type JSX } from "solid-js";
import { ApiError } from "../api";
import { ErrLine, useRateLimit } from "./AuthScreens";
import type { AuthEvent } from "./machine";
import { beginRegistration, createCredential, finishRegistration, labelProblem, MAX_LABEL, passkeyError } from "./webauthn";
import { PasswordInput } from "../components/PasswordInput";

export default function PasskeyEnroll(props: { dispatch: (e: AuthEvent) => void; children?: JSX.Element }): JSX.Element {
  let label!: HTMLInputElement;
  let pass: HTMLInputElement | undefined;
  const [needsPassword, setNeedsPassword] = createSignal(false);
  const [err, setErr] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  const rl = useRateLimit();
  const ceremony = new AbortController();
  onCleanup(() => ceremony.abort());
  onMount(() =>
    queueMicrotask(() => {
      label.focus();
      label.select();
    }),
  );

  async function submit(e: Event) {
    e.preventDefault();
    if (busy() || rl.wait() > 0) return;
    const name = label.value.trim();
    const problem = labelProblem(name);
    if (problem) {
      setErr(problem);
      label.focus();
      return;
    }
    let password = needsPassword() ? pass!.value : undefined;
    if (password === "") {
      setErr("enter your password");
      pass!.focus();
      return;
    }
    setBusy(true);
    setErr(null);
    let after: HTMLElement | undefined;
    try {
      const o = await beginRegistration();
      // A signed-in account without a second factor also gives its password.
      if (o.passwordRequired && !needsPassword()) {
        setNeedsPassword(true);
        setErr("enter your password, then create the passkey");
        after = pass;
        return;
      }
      const credential = await createCredential(o.publicKey, ceremony.signal);
      const r = await finishRegistration(name, credential, password);
      password = undefined;
      if (pass) pass.value = "";
      props.dispatch({ e: "enrolled", codes: r.recoveryCodes ?? [] });
    } catch (ex) {
      if (ceremony.signal.aborted) return;
      rl.note(ex);
      if (ex instanceof ApiError && ex.status === 401 && ex.code === "unauthenticated") {
        props.dispatch({ e: "me401", code: "unauthenticated" });
        return;
      }
      const wrong = needsPassword() && ex instanceof ApiError && ex.code === "invalid_credentials";
      setErr(wrong ? "the password or the passkey is not valid" : passkeyError(ex, "create"));
    } finally {
      password = undefined;
      setBusy(false);
      // The button was disabled while busy and lost the focus.
      queueMicrotask(() => (after ?? pass ?? label)?.focus());
    }
  }

  return (
    <form class="auth-form passkey-enroll" onSubmit={submit}>
      <label for="passkey-label">Passkey name</label>
      <input ref={label} id="passkey-label" autocomplete="off" spellcheck={false} maxlength={MAX_LABEL} value="My passkey" />
      <Show when={needsPassword()}>
        <label for="passkey-pass">Your password</label>
        <PasswordInput ref={pass} id="passkey-pass" name="password" autocomplete="current-password" />
      </Show>
      <ErrLine text={err()} limit={rl.text()} />
      <button type="submit" class="btn btn-primary" disabled={busy() || rl.wait() > 0}>
        {busy() ? "<Waiting for the passkey…>" : "<Create passkey>"}
      </button>
      {props.children}
    </form>
  );
}
