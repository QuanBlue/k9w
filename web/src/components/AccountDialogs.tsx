// Dialogs of the account administration (:users) and of :passwd. Passwords live in
// component memory only: the one-time password is dropped when its dialog closes, and
// the :passwd inputs are uncontrolled, read once on submit and cleared.

import { createSignal, For, onMount, Show, type JSX } from "solid-js";
import { isDirty } from "../dirty";
import { Modal, useDiscardGuard } from "./Dialogs";

/** What each default group lets a user do; other allowlisted groups show without a note. */
const GROUP_NOTES: Record<string, string> = {
  "k9w:viewer": "read only (Kubernetes role view)",
  "k9w:editor": "change workloads and config (role edit)",
  "k9w:admin": "everything, and manage these accounts (cluster-admin)",
};

const NAME_RE = /^[a-z0-9]([a-z0-9._-]{0,62}[a-z0-9])?$/;

/** Why a username is not valid, or "" when it is; the same rule as the server. */
export function usernameProblem(v: string): string {
  if (v === "") return "";
  if (v.length > 64) return "at most 64 characters";
  if (/[^a-z0-9._-]/.test(v)) return "only a-z, 0-9, '.', '_' and '-'";
  if (!NAME_RE.test(v)) return "must start and end with a letter or digit";
  return "";
}

/** Add a user (name and groups) or edit the groups of one. */
export function UserDialog(props: {
  /** Set when editing: the name is fixed. */
  name?: string;
  groups: readonly string[];
  initial: readonly string[];
  existing: readonly string[];
  /** typed is the password the admin chose, or undefined to let the server make one. */
  onSave: (name: string, groups: string[], typed?: string) => void;
  onCancel: () => void;
}): JSX.Element {
  let nameInput: HTMLInputElement | undefined;
  let firstBox: HTMLInputElement | undefined;
  const [name, setName] = createSignal(props.name ?? "");
  const [picked, setPicked] = createSignal(new Set(props.initial));
  const [typed, setTyped] = createSignal("");
  const adding = props.name === undefined;
  const nameErr = () => (adding ? (props.existing.includes(name()) ? "a user with this name exists" : usernameProblem(name())) : "");
  const changed = () => adding || picked().size !== props.initial.length || props.initial.some((g) => !picked().has(g));
  const pwErr = () => (adding && typed() !== "" && [...typed()].length < MIN_PASSWORD ? `at least ${MIN_PASSWORD} characters` : "");
  const valid = () => name() !== "" && nameErr() === "" && picked().size > 0 && changed() && pwErr() === "";
  onMount(() => (adding ? nameInput : firstBox)?.focus());
  const initial = { name: name(), picked: new Set(picked()), typed: "" };
  const guard = useDiscardGuard(() => isDirty(initial, { name: name(), picked: picked(), typed: typed() }), () => props.onCancel());
  function toggle(g: string, on: boolean) {
    const s = new Set(picked());
    if (on) s.add(g);
    else s.delete(g);
    setPicked(s);
  }
  return (
    <>
    <Modal title={adding ? "Add user" : `Groups of ${props.name}`} onCancel={guard.request}>
      <form
        class="auth-form acct-form"
        onSubmit={(e) => {
          e.preventDefault();
          if (valid()) props.onSave(name(), props.groups.filter((g) => picked().has(g)), adding && typed() !== "" ? typed() : undefined);
        }}
      >
        <Show when={adding}>
          <label for="acct-name">Username</label>
          <input
            ref={nameInput}
            id="acct-name"
            autocomplete="off"
            autocapitalize="off"
            spellcheck={false}
            maxlength="64"
            value={name()}
            onInput={(e) => setName(e.currentTarget.value.trim().toLowerCase())}
          />
          <div class="acct-hint" classList={{ "acct-bad": nameErr() !== "" }}>
            {nameErr() || "lowercase letters, digits, '.', '_' and '-'"}
          </div>
        </Show>
        <fieldset class="acct-groups">
          <legend>Groups</legend>
          <For each={props.groups}>
            {(g, i) => (
              <label class="check">
                <input
                  ref={(el) => i() === 0 && (firstBox = el)}
                  type="checkbox"
                  checked={picked().has(g)}
                  onChange={(e) => toggle(g, e.currentTarget.checked)}
                />
                <span class="acct-group">{g}</span>
                <Show when={GROUP_NOTES[g]}>
                  <span class="acct-note">{GROUP_NOTES[g]}</span>
                </Show>
              </label>
            )}
          </For>
        </fieldset>
        <Show when={!adding}>
          <p class="acct-hint">Saving ends the user's sessions: they sign in again with the new groups.</p>
        </Show>
        <Show when={adding}>
          <label for="acct-pw">Password (optional)</label>
          <input id="acct-pw" type="password" autocomplete="new-password" autocapitalize="off" spellcheck={false} value={typed()} onInput={(e) => setTyped(e.currentTarget.value)} />
          <div class="acct-hint" classList={{ "acct-bad": pwErr() !== "" }}>
            {pwErr() || "leave empty and k9w makes a one-time password"}
          </div>
          <p class="acct-hint">Either way the user must choose a new password at the first sign-in, then set up two-factor sign-in.</p>
        </Show>
        <div class="row">
          <button type="submit" class="btn" disabled={!valid()}>
            {adding ? "<Create>" : "<Save>"}
          </button>
          <button type="button" class="btn btn-dim" onClick={() => guard.request()}>
            &lt;Cancel&gt;
          </button>
        </div>
      </form>
    </Modal>
    {guard.dialog()}
    </>
  );
}

/** Shows a password the server made, once, with a copy button. */
export function PasswordShownDialog(props: { user: string; password: string; created: boolean; onClose: () => void }): JSX.Element {
  let ok!: HTMLButtonElement;
  let code!: HTMLElement;
  const [copied, setCopied] = createSignal("");
  onMount(() => ok.focus());
  async function copy() {
    try {
      await navigator.clipboard.writeText(props.password);
      setCopied("Copied to the clipboard.");
    } catch {
      const r = document.createRange();
      r.selectNodeContents(code);
      const s = getSelection();
      s?.removeAllRanges();
      s?.addRange(r);
      setCopied("Selected: press Ctrl-c to copy.");
    }
  }
  return (
    <Modal title={props.created ? `User ${props.user} created` : `New password for ${props.user}`} onCancel={props.onClose}>
      <div class="auth-form acct-form">
        <p class="confirm-msg">
          Give this password to <b>{props.user}</b> over a safe channel. It is shown <b>only now</b>: k9w keeps only its hash.
        </p>
        <code ref={code} class="acct-password" aria-label="One-time password">
          {props.password}
        </code>
        <div class="auth-notice" role="status">
          {copied()}
        </div>
        <p class="acct-hint">
          {props.user} signs in with it, must choose a new password at once, then sets up two-factor sign-in.
        </p>
        <div class="row">
          <button type="button" class="btn" onClick={() => void copy()}>
            &lt;Copy&gt;
          </button>
          <button ref={ok} type="button" class="btn btn-dim" onClick={() => props.onClose()}>
            &lt;Done&gt;
          </button>
        </div>
      </div>
    </Modal>
  );
}

export const MIN_PASSWORD = 12;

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
        <input ref={cur} id="pw-current" type="password" autocomplete="current-password" />
        <label for="pw-new">New password</label>
        <input ref={next} id="pw-new" type="password" autocomplete="new-password" />
        <label for="pw-again">New password again</label>
        <input ref={again} id="pw-again" type="password" autocomplete="new-password" />
        <p class="acct-hint">At least {MIN_PASSWORD} characters; a passphrase of a few words is easy to type and hard to guess. All your sessions end: you sign in again.</p>
        <div class="auth-err" role="alert">
          {err()}
        </div>
        <div class="row">
          <button type="submit" class="btn" disabled={busy()}>
            {busy() ? "Changing…" : "<Change>"}
          </button>
          <button type="button" class="btn btn-dim" onClick={() => props.onCancel()}>
            &lt;Cancel&gt;
          </button>
        </div>
      </form>
    </Modal>
  );
}
