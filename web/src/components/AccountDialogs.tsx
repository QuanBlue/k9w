// Dialogs of the account administration (:users). The enrollment link lives in component
// memory only and is dropped when its dialog closes. (:passwd: ChangePasswordDialog.tsx.)

import type { NewAccess, PromotedLink } from "../api";
import { nsProblem, SCOPED_OUT_NAMESPACE } from "../access";
import { formatLocaleDateTime } from "../timezone";
import { createSignal, For, onMount, Show, type JSX } from "solid-js";
import { isDirty } from "../dirty";
import { Modal, useDiscardGuard } from "./Dialogs";
import { Check } from "./Check";
import { InfoTip, suppressFocusTip } from "./InfoTip";
import { Select } from "./Select";

/** What each default group lets a user do; other allowlisted groups show without a note. */
const GROUP_NOTES: Record<string, string> = {
  "k9w:viewer": "read only (Kubernetes role view)",
  "k9w:editor": "change workloads and config (role edit)",
  "k9w:super-admin": "everything in k9w, and admin on every cluster",
};

/** The built-in groups are levels, each including the one below: a user has one of them, or none (custom groups only). */
const ROLES = ["k9w:viewer", "k9w:editor", "k9w:super-admin"] as const;
const isRole = (g: string): boolean => (ROLES as readonly string[]).includes(g);

/** One role only: of several built-in groups the highest is kept. */
export function oneRole(groups: readonly string[]): string[] {
  const top = [...ROLES].reverse().find((r) => groups.includes(r));
  return groups.filter((g) => !isRole(g) || g === top);
}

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
  /** Groups the caller may not give (cluster-admin rights, k9w:super-admin only). */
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
  const [picked, setPicked] = createSignal(new Set(oneRole(props.initial)));
  const adding = props.name === undefined;
  const nameErr = () => (adding ? (props.existing.includes(name()) ? "a user with this name exists" : usernameProblem(name())) : "");
  const changed = () => adding || picked().size !== props.initial.length || props.initial.some((g) => !picked().has(g));
  const valid = () => name() !== "" && nameErr() === "" && picked().size > 0 && changed();
  onMount(() => suppressFocusTip(() => (adding ? nameInput : firstBox)?.focus()));
  const initial = { name: name(), picked: new Set(picked()) };
  const guard = useDiscardGuard(() => isDirty(initial, { name: name(), picked: picked() }), () => props.onCancel());
  function toggle(g: string, on: boolean) {
    const s = new Set(picked());
    // A role replaces the other role: they are levels, not additions.
    if (on && isRole(g)) for (const r of ROLES) s.delete(r);
    if (on) s.add(g);
    else s.delete(g);
    setPicked(s);
  }
  const roles = () => ROLES.filter((r) => props.groups.includes(r));
  const others = () => props.groups.filter((g) => !isRole(g));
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
          <span class="info-tip-label">
            <label for="acct-name">Username</label>
            <InfoTip
              id="acct-name-help"
              for="acct-name"
              label="Info for Username"
              text="lowercase letters, digits, '.', '_' and '-'"
            />
          </span>
          <input
            ref={nameInput}
            id="acct-name"
            autocomplete="off"
            autocapitalize="off"
            spellcheck={false}
            maxlength="64"
            aria-describedby="acct-name-help"
            value={name()}
            onInput={(e) => setName(e.currentTarget.value.trim().toLowerCase())}
          />
          <Show when={nameErr() !== ""}>
            <div class="acct-hint acct-bad" role="alert">
              {nameErr()}
            </div>
          </Show>
        </Show>
        <fieldset class="acct-groups">
          <legend>Role</legend>
          <For each={roles()}>
            {(g, i) => (
              <div class="acct-row">
                <label class="check">
                  <input
                    ref={(el) => i() === roles().findIndex((x) => !props.locked?.includes(x)) && (firstBox = el)}
                    type="radio"
                    name="acct-role"
                    data-group={g}
                    checked={picked().has(g)}
                    disabled={props.locked?.includes(g)}
                    onChange={(e) => e.currentTarget.checked && toggle(g, true)}
                  />
                  <span class="acct-group">{g}</span>
                  <Show when={GROUP_NOTES[g] || props.locked?.includes(g)}>
                    <span class="acct-note">{props.locked?.includes(g) ? "only members of k9w:super-admin can give it" : GROUP_NOTES[g]}</span>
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
          {/* Only custom groups, no built-in role: allowed, the custom group's bindings are all the user gets. */}
          <Show when={others().length > 0}>
            <div class="acct-row">
              <label class="check">
                <input type="radio" name="acct-role" data-group="" checked={!roles().some((r) => picked().has(r))} onChange={(e) => e.currentTarget.checked && setPicked(new Set([...picked()].filter((g) => !isRole(g))))} />
                <span class="acct-group">none</span>
                <span class="acct-note">only the groups below</span>
              </label>
            </div>
          </Show>
        </fieldset>
        <Show when={others().length > 0}>
          <fieldset class="acct-groups">
            <legend>Other groups</legend>
            <For each={others()}>
              {(g) => (
                <div class="acct-row">
                  <Check class="check" dataGroup={g} checked={picked().has(g)} disabled={props.locked?.includes(g)} onChange={(v) => toggle(g, v)}>
                    <span class="acct-group">{g}</span>
                    <Show when={props.locked?.includes(g)}>
                      <span class="acct-note">only members of k9w:super-admin can give it</span>
                    </Show>
                  </Check>
                  <Show when={props.onInfo}>
                    <button type="button" class="linklike acct-info" aria-label={`About ${g}`} title="What this group can do (i)" onClick={() => props.onInfo!(g)}>
                      ⓘ
                    </button>
                  </Show>
                </div>
              )}
            </For>
          </fieldset>
        </Show>
        <Show when={!adding}>
          <p class="acct-hint">Saving ends the user's sessions: they sign in again with the new groups.</p>
        </Show>
        <Show when={adding}>
          <p class="acct-hint">You get a one-time link. With it the user chooses their own password, then sets up two-factor sign-in.</p>
        </Show>
        <div class="row">
          <button type="submit" class="btn btn-save" disabled={!valid()}>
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
        ) : l.hidden ? (
          <Modal title={`${l.username} gained rights`} onCancel={next}>
            <div class="auth-form acct-form">
              <p class="confirm-msg" role="status">
                <b>{l.username}</b> has rights outside the clusters you administer: their sessions ended and their pending link or password was replaced. A member of k9w:super-admin gives them a new link (reset password).
              </p>
              <div class="row">
                <button type="button" class="btn btn-dim" ref={(el) => queueMicrotask(() => el.focus())} onClick={next}>
                  &lt;Done&gt;
                </button>
              </div>
            </div>
          </Modal>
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
        <p class="acct-hint">It works once, until {formatLocaleDateTime(props.expiresAt)}. If it is lost or expired, reset the password (p) for a new one.</p>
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

/** The namespaces typed into one box: split on commas and spaces, unique. */
export const splitNamespaces = (v: string): string[] => [...new Set(v.split(/[\s,]+/).filter((x) => x !== ""))];

/** Why the namespaces of a k9w cluster admin's new account are refused, or "". */
export function scopedNamespacesProblem(ns: readonly string[]): string {
  if (ns.length === 0) return "list one or more namespaces: a k9w cluster admin gives no role on all namespaces";
  for (const n of ns) {
    if (n === SCOPED_OUT_NAMESPACE) return `${SCOPED_OUT_NAMESPACE} is for members of k9w:super-admin`;
    const p = nsProblem(n);
    if (p) return `namespace "${n}": ${p}`;
  }
  return "";
}

/**
 * Add a user as a k9w cluster admin: no groups, and a row on one of the clusters it administers with
 * viewer or editor in listed namespaces. The server checks the same and refuses a name an access table
 * already names.
 */
export function ScopedUserDialog(props: {
  /** The clusters the caller administers. */
  clusters: readonly string[];
  /** Picked first: the cluster selected in the header when it is one of them. */
  cluster?: string;
  existing: readonly string[];
  onSave: (name: string, access: NewAccess) => void;
  onCancel: () => void;
}): JSX.Element {
  let nameInput: HTMLInputElement | undefined;
  const [name, setName] = createSignal("");
  const [cluster, setCluster] = createSignal(props.cluster && props.clusters.includes(props.cluster) ? props.cluster : (props.clusters[0] ?? ""));
  const [role, setRole] = createSignal<NewAccess["role"]>("viewer");
  const [ns, setNs] = createSignal("");
  const nameErr = () => (props.existing.includes(name()) ? "a user with this name exists" : usernameProblem(name()));
  const nsErr = () => (ns().trim() === "" ? "" : scopedNamespacesProblem(splitNamespaces(ns())));
  const valid = () => name() !== "" && nameErr() === "" && cluster() !== "" && splitNamespaces(ns()).length > 0 && nsErr() === "";
  onMount(() => suppressFocusTip(() => nameInput?.focus()));
  const guard = useDiscardGuard(() => name() !== "" || ns() !== "", () => props.onCancel());
  return (
    <>
      <Modal title="Add user" onCancel={guard.request}>
        <form
          class="auth-form acct-form"
          onSubmit={(e) => {
            e.preventDefault();
            if (valid()) props.onSave(name(), { cluster: cluster(), role: role(), namespaces: splitNamespaces(ns()).sort() });
          }}
        >
          <span class="info-tip-label">
            <label for="acct-name">Username</label>
            <InfoTip
              id="acct-name-help"
              for="acct-name"
              label="Info for Username"
              text="lowercase letters, digits, '.', '_' and '-'"
            />
          </span>
          <input
            ref={nameInput}
            id="acct-name"
            autocomplete="off"
            autocapitalize="off"
            spellcheck={false}
            maxlength="64"
            aria-describedby="acct-name-help"
            value={name()}
            onInput={(e) => setName(e.currentTarget.value.trim().toLowerCase())}
          />
          <Show when={nameErr() !== ""}>
            <div class="acct-hint acct-bad" role="alert">
              {nameErr()}
            </div>
          </Show>
          <label for="acct-cluster">Cluster</label>
          <Select id="acct-cluster" value={cluster()} options={props.clusters} onChange={setCluster} />
          <label for="acct-role">Role</label>
          <Select
            id="acct-role"
            value={role()}
            options={[
              { value: "viewer", label: "viewer", note: "read most objects, not Secrets" },
              { value: "editor", label: "editor", note: "change workloads and config, not Secrets" },
            ]}
            onChange={(v) => setRole(v as NewAccess["role"])}
          />
          <span class="info-tip-label">
            <label for="acct-ns">Namespaces</label>
            <InfoTip
              id="acct-ns-help"
              for="acct-ns"
              label="Info for Namespaces"
              text="one or more namespaces of that cluster; not kube-system or a protected namespace"
            />
          </span>
          <input
            id="acct-ns"
            autocomplete="off"
            autocapitalize="off"
            spellcheck={false}
            placeholder="team-a, team-b"
            aria-describedby="acct-ns-help"
            value={ns()}
            onInput={(e) => setNs(e.currentTarget.value)}
          />
          <Show when={nsErr() !== ""}>
            <div class="acct-hint acct-bad" role="alert">
              {nsErr()}
            </div>
          </Show>
          <p class="acct-hint">No groups: the account gets this row only. You get a one-time link with which the user chooses their own password, then sets up two-factor sign-in.</p>
          <div class="row">
            <button type="submit" class="btn btn-save" disabled={!valid()}>
              &lt;Create&gt;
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
