// ":passwd": its own chunk. The inputs are uncontrolled: the passwords are read once on
// submit and cleared; nothing keeps them.

import { createSignal, onMount, type JSX } from "solid-js";
import { MIN_PASSWORD } from "../auth/password";
import { Modal } from "./Dialogs";
import { InfoTip } from "./InfoTip";
import { PasswordInput } from "./PasswordInput";

/** :passwd: the current password, the new one twice. */
export function ChangePasswordDialog(props: { onSubmit: (current: string, next: string) => Promise<string | null>; onCancel: () => void }): JSX.Element {
  let cur!: HTMLInputElement;
  let next!: HTMLInputElement;
  let again!: HTMLInputElement;
  const [err, setErr] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  onMount(() => cur.focus());
  async function submit(e: Event) {
    e.preventDefault();
    if (busy()) return;
    const c = cur.value;
    const n = next.value;
    const a = again.value;
    const fail = (msg: string, el: HTMLInputElement) => {
      setErr(msg);
      el.focus();
    };
    if (!c) return fail("enter your current password", cur);
    if ([...n].length < MIN_PASSWORD) return fail(`the new password needs at least ${MIN_PASSWORD} characters`, next);
    if (n !== a) {
      again.value = "";
      return fail("the two new passwords differ", again);
    }
    if (n === c) return fail("the new password must differ from the current one", next);
    setBusy(true);
    setErr("");
    const problem = await props.onSubmit(c, n);
    setBusy(false);
    if (problem) {
      cur.value = "";
      setErr(problem);
      cur.focus();
    }
  }
  return (
    <Modal title="Change your password" onCancel={props.onCancel}>
      <form class="auth-form acct-form" onSubmit={submit}>
        <label for="pw-current">Current password</label>
        <PasswordInput ref={cur} id="pw-current" autocomplete="current-password" />
        <label for="pw-new">
          New password
          <InfoTip
            id="pw-new-help"
            for="pw-new"
            text={`At least ${MIN_PASSWORD} characters; a passphrase of a few words is easy to type and hard to guess.`}
          />
        </label>
        <PasswordInput ref={next} id="pw-new" aria-describedby="pw-new-help" autocomplete="new-password" />
        <label for="pw-again">New password again</label>
        <PasswordInput ref={again} id="pw-again" autocomplete="new-password" />
        <p class="acct-hint">All your sessions end: you sign in again.</p>
        <div class="auth-err" role="alert">
          {err()}
        </div>
        <div class="row">
          <button type="submit" class="btn btn-save" disabled={busy()}>
            {busy() ? "<Changing…>" : "<Change>"}
          </button>
          <button type="button" class="btn btn-dim" onClick={() => props.onCancel()}>
            &lt;Cancel&gt;
          </button>
        </div>
      </form>
    </Modal>
  );
}
