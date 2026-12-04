// Dialogs of the group management (Admin > Users): add a group (name, role, scope) and add members to one.

import { createMemo, createSignal, For, onMount, Show, type JSX } from "solid-js";
import type { AdminUser } from "../api";
import { groupNameProblem, namespaceProblem, parseNamespaces, rbacPreview, ROLES, type GroupRole } from "../groups";
import { isDirty } from "../dirty";
import { Modal, useDiscardGuard } from "./Dialogs";
import { Hints } from "./MenuBox";

export type Scope = "cluster" | "namespaces";

/** Add a group: the name, the role its members get, and where (the whole cluster or some namespaces). onSave answers with an error text to show inline, or null when done. */
export function GroupDialog(props: {
  existing: readonly string[];
  onSave: (name: string, role: GroupRole, namespaces: string[]) => Promise<string | null>;
  onCancel: () => void;
}): JSX.Element {
  let nameInput!: HTMLInputElement;
  let nsInput: HTMLInputElement | undefined;
  const [name, setName] = createSignal("");
  const [role, setRole] = createSignal<GroupRole>("view");
  const [scope, setScope] = createSignal<Scope>("cluster");
  const [nsText, setNsText] = createSignal("");
  const [err, setErr] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  onMount(() => nameInput.focus());
  const guard = useDiscardGuard(() => isDirty(["", "view", "cluster", ""], [name(), role(), scope(), nsText()]), () => props.onCancel());

  const nsList = createMemo(() => parseNamespaces(nsText()));
  const nameErr = () => (props.existing.includes(name()) ? "this group exists" : groupNameProblem(name()));
  const nsErr = () => {
    for (const n of nsList()) {
      const p = namespaceProblem(n);
      if (p) return `${n}: ${p}`;
    }
    return "";
  };
  const namespaces = () => (scope() === "cluster" ? [] : nsList());
  const valid = () => name() !== "" && nameErr() === "" && (scope() === "cluster" || (nsList().length > 0 && nsErr() === ""));
  const preview = () => (valid() ? rbacPreview(name(), role(), namespaces()) : []);
  const danger = () => role() === "cluster-admin";

  async function submit(e: Event) {
    e.preventDefault();
    if (!valid() || busy()) return;
    setBusy(true);
    setErr("");
    const problem = await props.onSave(name(), role(), namespaces());
    setBusy(false);
    if (problem) setErr(problem);
  }

  return (
    <>
    <Modal title="Add group" onCancel={guard.request} danger={danger()}>
      <form class="auth-form acct-form" onSubmit={(e) => void submit(e)}>
        <label for="grp-name">Group name</label>
        <input
          ref={nameInput}
          id="grp-name"
          autocomplete="off"
          autocapitalize="off"
          spellcheck={false}
          maxlength="64"
          value={name()}
          onInput={(e) => setName(e.currentTarget.value.trim().toLowerCase())}
        />
        <div class="acct-hint" classList={{ "acct-bad": nameErr() !== "" }}>
          {nameErr() || "lowercase letters, digits, ':', '.', '_' and '-', like team-a:dev"}
        </div>
        <fieldset class="acct-groups">
          <legend>Role (Kubernetes ClusterRole)</legend>
          <For each={ROLES}>
            {(r) => (
              <label class="check">
                <input type="radio" name="grp-role" checked={role() === r.id} onChange={() => setRole(r.id)} />
                <span class="acct-group" classList={{ "acct-danger": "danger" in r }}>
                  {r.id}
                </span>
                <span class="acct-note">{r.note}</span>
              </label>
            )}
          </For>
        </fieldset>
        <fieldset class="acct-groups">
          <legend>Scope</legend>
          <label class="check">
            <input type="radio" name="grp-scope" checked={scope() === "cluster"} onChange={() => setScope("cluster")} />
            <span class="acct-group">whole cluster</span>
            <span class="acct-note">one ClusterRoleBinding</span>
          </label>
          <label class="check">
            <input
              type="radio"
              name="grp-scope"
              checked={scope() === "namespaces"}
              onChange={() => {
                setScope("namespaces");
                queueMicrotask(() => nsInput?.focus());
              }}
            />
            <span class="acct-group">namespaces</span>
            <span class="acct-note">one RoleBinding in each</span>
          </label>
          <Show when={scope() === "namespaces"}>
            <input
              ref={nsInput}
              id="grp-ns"
              aria-label="Namespaces"
              placeholder="team-a, team-b"
              autocomplete="off"
              autocapitalize="off"
              spellcheck={false}
              value={nsText()}
              onInput={(e) => setNsText(e.currentTarget.value.toLowerCase())}
            />
            <div class="acct-chips" aria-label="Namespaces to bind">
              <For each={nsList()}>{(n) => <span class="acct-chip" classList={{ "acct-bad": namespaceProblem(n) !== "" }}>{n}</span>}</For>
            </div>
            <div class="acct-hint" classList={{ "acct-bad": nsErr() !== "" }}>
              {nsErr() || "separate them with commas or spaces; a namespace that does not exist is refused"}
            </div>
          </Show>
        </fieldset>
        <Show when={danger()}>
          <p class="acct-hint acct-bad">cluster-admin gives the members full control of the cluster, not only of k9w.</p>
        </Show>
        <Show when={preview().length > 0}>
          <div class="acct-preview" aria-label="What will be created">
            <div class="acct-hint">Creates</div>
            <For each={preview()}>{(l) => <code>{l}</code>}</For>
          </div>
        </Show>
        <div class="auth-err" role="alert">
          {err()}
        </div>
        <div class="row">
          <button type="submit" class="btn" classList={{ "btn-danger": danger() }} disabled={!valid() || busy()}>
            {busy() ? "Creating…" : "<Create>"}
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

const FILTER_FROM = 8;

const TYPING = 'input:not([type="checkbox"]), textarea, select';

/** Add members to a group: the users that are not in it yet, filterable when there are many, or a new one. */
export function MembersDialog(props: {
  group: string;
  candidates: readonly AdminUser[];
  /** Accounts made from this dialog, already in the group. */
  added?: readonly string[];
  /** Opens the add-user dialog over this one (button and the a key). */
  onNewUser?: () => void;
  /** Why no user can be made for this group; empty: one can. */
  newUserOff?: string;
  /** Shows what the group can do (button and the i key). */
  onInfo?: () => void;
  onSave: (names: string[]) => void;
  onCancel: () => void;
}): JSX.Element {
  let filterInput: HTMLInputElement | undefined;
  let firstBox: HTMLInputElement | undefined;
  let newButton: HTMLButtonElement | undefined;
  const [q, setQ] = createSignal("");
  const [picked, setPicked] = createSignal(new Set<string>());
  const added = () => props.added ?? [];
  const others = createMemo(() => props.candidates.filter((u) => !added().includes(u.username)));
  const shown = createMemo(() => others().filter((u) => u.username.includes(q().trim().toLowerCase())));
  const canCreate = () => !!props.onNewUser && !props.newUserOff;
  // With nobody to tick, the new user is what there is to do.
  onMount(() => (filterInput ?? firstBox ?? (canCreate() ? newButton : undefined))?.focus());
  // The filter text is not data: only the ticked users count.
  const guard = useDiscardGuard(() => isDirty(new Set<string>(), picked()), () => props.onCancel());
  function toggle(n: string, on: boolean) {
    const s = new Set(picked());
    if (on) s.add(n);
    else s.delete(n);
    setPicked(s);
  }
  return (
    <>
    <Modal title={`Add members to ${props.group}`} onCancel={guard.request} foot={<Hints items={[["tab", "next"], ["a", "new user"], ["i", "group info"], ["esc", "cancel"]]} />}>
      <form
        class="auth-form acct-form"
        onSubmit={(e) => {
          e.preventDefault();
          if (picked().size > 0) props.onSave(others().filter((u) => picked().has(u.username)).map((u) => u.username));
        }}
        onKeyDown={(e) => {
          // "a" and "i" as in the users list; a text field keeps its letters.
          if ((e.key !== "a" && e.key !== "i") || e.ctrlKey || e.metaKey || e.altKey || (e.target as HTMLElement).matches?.(TYPING)) return;
          e.preventDefault();
          e.stopPropagation();
          if (e.key === "i") props.onInfo?.();
          else if (canCreate()) props.onNewUser!();
        }}
      >
        <Show when={props.onInfo}>
          <button type="button" class="linklike acct-info" onClick={() => props.onInfo!()}>
            ⓘ What {props.group} can do (i)
          </button>
        </Show>
        <Show when={others().length === 0}>
          <p class="acct-hint">Every other user is a member already.</p>
        </Show>
        <Show when={others().length >= FILTER_FROM}>
          <label for="mem-filter">Filter</label>
          <input ref={filterInput} id="mem-filter" autocomplete="off" spellcheck={false} value={q()} onInput={(e) => setQ(e.currentTarget.value)} />
        </Show>
        <fieldset class="acct-groups acct-members">
          <legend>Users ({picked().size} selected)</legend>
          <For each={added()}>
            {(n) => (
              <label class="check">
                <input type="checkbox" checked disabled />
                <span class="acct-group">{n}</span>
                <span class="acct-note">new, added to {props.group}</span>
              </label>
            )}
          </For>
          <For each={shown()}>
            {(u, i) => (
              <label class="check">
                <input ref={(el) => i() === 0 && (firstBox = el)} type="checkbox" checked={picked().has(u.username)} onChange={(e) => toggle(u.username, e.currentTarget.checked)} />
                <span class="acct-group">{u.username}</span>
                <span class="acct-note">{u.groups.join(", ")}</span>
              </label>
            )}
          </For>
        </fieldset>
        <p class="acct-hint">The users' sessions end: they sign in again with the new groups.</p>
        <Show when={props.newUserOff}>
          <p class="acct-hint" role="note">
            New user: {props.newUserOff}
          </p>
        </Show>
        <div class="row">
          <button type="submit" class="btn" disabled={picked().size === 0}>
            {"<Add>"}
          </button>
          <Show when={props.onNewUser}>
            <button ref={newButton} type="button" class="btn" disabled={!!props.newUserOff} title={props.newUserOff || "New user in this group (a)"} onClick={() => props.onNewUser!()}>
              {"<New user>"}
            </button>
          </Show>
          <button type="button" class="btn btn-dim" onClick={() => guard.request()}>
            {added().length > 0 ? "<Close>" : "<Cancel>"}
          </button>
        </div>
      </form>
    </Modal>
    {guard.dialog()}
    </>
  );
}
