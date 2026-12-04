// Dialogs of the account administration (:users). The enrollment link lives in component
// memory only and is dropped when its dialog closes. (:passwd: ChangePasswordDialog.tsx.)

import type { PromotedLink } from "../api";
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
  /** Groups the caller may not give (cluster-admin rights, k9w:admin only). */
  locked?: readonly string[];
  initial: readonly string[];
  existing: readonly string[];
  /** Shows what a group can do (the button beside it, and i on its box). */
  onInfo?: (group: string) => void;
  onSave: (name: string, groups: string[]) => void;
  onCancel: () => void;
}): JSX.Element {
  let nameInput: HTMLInputElement | undefined;
  let firstBox: HTMLInputElement | undefined;
  const [name, setName] = createSignal(props.name ?? "");
  const [picked, setPicked] = createSignal(new Set(props.initial));
  const adding = props.name === undefined;
  const nameErr = () => (adding ? (props.existing.includes(name()) ? "a user with this name exists" : usernameProblem(name())) : "");
  const changed = () => adding || picked().size !== props.initial.length || props.initial.some((g) => !picked().has(g));
  const valid = () => name() !== "" && nameErr() === "" && picked().size > 0 && changed();
  onMount(() => (adding ? nameInput : firstBox)?.focus());
  const initial = { name: name(), picked: new Set(picked()) };
  const guard = useDiscardGuard(() => isDirty(initial, { name: name(), picked: picked() }), () => props.onCancel());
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
          if (valid()) props.onSave(name(), props.groups.filter((g) => picked().has(g)));
        }}
        onKeyDown={(e) => {
          if (e.key !== "i" || e.ctrlKey || e.metaKey || e.altKey) return;
          const g = (e.target as HTMLElement).dataset?.group;
          if (!g || !props.onInfo) return;
          e.preventDefault();
          e.stopPropagation();
          props.onInfo(g);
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
              <div class="acct-row">
                <label class="check">
                  <input
                    ref={(el) => i() === props.groups.findIndex((x) => !props.locked?.includes(x)) && (firstBox = el)}
                    type="checkbox"
                    data-group={g}
                    checked={picked().has(g)}
                    disabled={props.locked?.includes(g)}
                    onChange={(e) => toggle(g, e.currentTarget.checked)}
                  />
                  <span class="acct-group">{g}</span>
                  <Show when={GROUP_NOTES[g] || props.locked?.includes(g)}>
                    <span class="acct-note">{props.locked?.includes(g) ? "only members of k9w:admin can give it" : GROUP_NOTES[g]}</span>
                  </Show>
                </label>
                <Show when={props.onInfo}>
                  <button type="button" class="linklike acct-info" aria-label={`About ${g}`} title="What this group can do (i)" onClick={() => props.onInfo!(g)}>
                    ⓘ
                  </button>
                </Show>
              </div>
            )}
          </For>
        </fieldset>
        <Show when={!adding}>
          <p class="acct-hint">Saving ends the user's sessions: they sign in again with the new groups.</p>
        </Show>
        <Show when={adding}>
          <p class="acct-hint">You get a one-time link. With it the user chooses their own password, then sets up two-factor sign-in.</p>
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

/** The new links of the accounts a change gave rights to, one dialog after another. */
export function PromotedLinksDialog(props: { links: PromotedLink[]; onClose: () => void }): JSX.Element {
  const [at, setAt] = createSignal(0);
  const next = () => (at() + 1 < props.links.length ? setAt(at() + 1) : props.onClose());
  return (
    <Show when={props.links[at()]} keyed>
      {(l) =>
        l.url ? (
          <EnrollLinkDialog user={l.username} url={l.url} expiresAt={l.expiresAt!} created={false} promoted onClose={next} />
        ) : (
          <Modal title={`${l.username} gained rights`} onCancel={next}>
            <div class="auth-form acct-form">
              <p class="confirm-msg" role="alert">
                <b>{l.username}</b> could not be signed out and given a new link. Reset their password (p) now.
              </p>
              <div class="row">
                <button type="button" class="btn btn-dim" ref={(el) => queueMicrotask(() => el.focus())} onClick={next}>
                  &lt;Done&gt;
                </button>
              </div>
            </div>
          </Modal>
        )
      }
    </Show>
  );
}

/** Shows an enrollment link the server made, once, with a copy button. */
export function EnrollLinkDialog(props: { user: string; url: string; expiresAt: string; created: boolean; promoted?: boolean; onClose: () => void }): JSX.Element {
  let ok!: HTMLButtonElement;
  let code!: HTMLElement;
  const [copied, setCopied] = createSignal("");
  onMount(() => ok.focus());
  async function copy() {
    try {
      await navigator.clipboard.writeText(props.url);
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
    <Modal title={props.created ? `User ${props.user} created` : `New password link for ${props.user}`} onCancel={props.onClose}>
      <div class="auth-form acct-form">
        <Show when={props.promoted}>
          <p class="confirm-msg" role="note">
            <b>{props.user}</b> gained rights, so their sessions ended and the link or password they had no longer works.
          </p>
        </Show>
        <p class="confirm-msg">
          Give this link to <b>{props.user}</b> over a safe channel. It is shown <b>only now</b>: whoever opens it first chooses the password.
        </p>
        <code ref={code} class="acct-password acct-link" aria-label="Enrollment link">
          {props.url}
        </code>
        <div class="auth-notice" role="status">
          {copied()}
        </div>
        <p class="acct-hint">It works once, until {new Date(props.expiresAt).toLocaleString()}. If it is lost or expired, reset the password (p) for a new one.</p>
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
