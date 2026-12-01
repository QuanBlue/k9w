// Who may use a cluster, with which role, in which namespaces (Admin > Clusters, key x). A table of
// entries: subject (user or group), name (completed from the known users and groups), role, and the
// namespaces ("all", or chips). k9w:admin is the fixed first row: it is cluster admin everywhere and
// cannot be changed. Save needs a step-up and answers with the table the server stored; the
// cluster's RBAC is what enforces it, so a change also makes the RBAC manifest out of date.

import { createSignal, For, Index, onMount, Show, type JSX } from "solid-js";
import { getNamespaces, listGroups, listUsers, type AccessEntry, type AccessRole, type AdminCluster } from "../api";
import { ADMIN_GROUP, cleanTable, nameProblem, nsProblem, ROLE_NOTE, ROLES, tableProblem } from "../access";
import { Modal, useDiscardGuard } from "./Dialogs";
import { Hints } from "./MenuBox";

interface Row {
  subject: "user" | "group";
  name: string;
  role: AccessRole | "custom";
  namespaces: string[];
  /** The text being typed into the namespaces box. */
  draft: string;
}

const rowOf = (e: AccessEntry): Row => ({ subject: e.subject, name: e.name, role: e.role as Row["role"], namespaces: [...e.namespaces], draft: "" });
/** The rows as entries: a half-typed namespace counts. */
const entries = (rows: readonly Row[]): AccessEntry[] =>
  cleanTable(rows.map((r) => ({ subject: r.subject, name: r.name, role: r.role as AccessRole, namespaces: r.draft.trim() ? [...r.namespaces, r.draft.trim()] : r.namespaces })));

const HINTS = [
  ["tab", "next"],
  ["enter", "save"],
  ["esc", "cancel"],
] as const;

export function AccessDialog(props: {
  cluster: AdminCluster;
  /** Saves the table; resolves with an error text, or null when it is stored (the caller closes the dialog). */
  onSave: (access: AccessEntry[]) => Promise<string | null>;
  onCancel: () => void;
}): JSX.Element {
  const [rows, setRows] = createSignal<Row[]>((props.cluster.access ?? []).map(rowOf));
  const [users, setUsers] = createSignal<string[]>([]);
  const [groups, setGroups] = createSignal<string[]>([]);
  const [spaces, setSpaces] = createSignal<string[]>([]);
  const [err, setErr] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  const initial = JSON.stringify(entries(rows()));
  const guard = useDiscardGuard(() => JSON.stringify(entries(rows())) !== initial, () => props.onCancel());
  let add!: HTMLButtonElement;

  onMount(() => {
    add.focus();
    // Hints only: a name can be typed that is not listed (a user of the identity provider, a group of the cluster).
    listUsers({ background: true }).then((r) => setUsers(r.users.map((u) => u.username)), () => {});
    listGroups({ background: true }).then((r) => setGroups(r.groups.map((g) => g.name)), () => {});
    getNamespaces().then(setSpaces, () => {});
  });

  const patch = (i: number, p: Partial<Row>) => {
    setErr("");
    setRows((rs) => rs.map((r, j) => (j === i ? { ...r, ...p } : r)));
  };
  const addRow = () => {
    setErr("");
    setRows((rs) => [...rs, { subject: "user", name: "", role: "viewer", namespaces: [], draft: "" }]);
    queueMicrotask(() => document.querySelectorAll<HTMLInputElement>(".ac-name").forEach((el, k, all) => k === all.length - 1 && el.focus()));
  };
  const remove = (i: number) => setRows((rs) => rs.filter((_, j) => j !== i));
  /** Moves the typed namespace into the chips. */
  const commit = (i: number) => {
    const r = rows()[i];
    const v = r?.draft.trim() ?? "";
    if (!r || v === "") return;
    const p = nsProblem(v);
    if (p) return setErr(`namespace "${v}": ${p}`);
    patch(i, { namespaces: r.namespaces.includes(v) ? r.namespaces : [...r.namespaces, v], draft: "" });
  };

  async function save() {
    if (busy()) return;
    const all = entries(rows());
    const p = tableProblem(all);
    if (p) return setErr(p);
    setBusy(true);
    const msg = await props.onSave(all);
    setBusy(false);
    if (msg) setErr(msg);
  }

  return (
    <>
      <Modal title={`Access to ${props.cluster.id}`} class="ac-dialog" onCancel={guard.request} foot={<Hints items={HINTS} />}>
        <form
          class="auth-form ac-form"
          onSubmit={(e) => {
            e.preventDefault();
            void save();
          }}
        >
          <p class="cl-hint">
            Who may use this cluster, with which role. Nobody listed has no access: the cluster is hidden from them. The roles are enforced by the cluster's own RBAC (see the RBAC YAML), so a change needs the manifest applied there.
          </p>
          <datalist id="ac-users">
            <For each={users()}>{(u) => <option value={u} />}</For>
          </datalist>
          <datalist id="ac-groups">
            <For each={groups()}>{(g) => <option value={g} />}</For>
          </datalist>
          <datalist id="ac-spaces">
            <For each={spaces()}>{(n) => <option value={n} />}</For>
          </datalist>
          <div class="ac-table" role="table" aria-label="Access entries">
            <div class="ac-row ac-head" role="row">
              <span role="columnheader">Subject</span>
              <span role="columnheader">Name</span>
              <span role="columnheader">Role</span>
              <span role="columnheader">Namespaces</span>
              <span />
            </div>
            <div class="ac-row ac-fixed" role="row" title="Always cluster admin on every cluster and namespace; it is not editable">
              <span role="cell">group</span>
              <span role="cell">{ADMIN_GROUP}</span>
              <span role="cell">admin</span>
              <span role="cell">all (fixed)</span>
              <span />
            </div>
            <Index each={rows()}>
              {(r, i) => (
                <div class="ac-row" role="row">
                  <select aria-label={`row ${i + 1} subject`} value={r().subject} disabled={r().role === "custom"} onChange={(e) => patch(i, { subject: e.currentTarget.value as Row["subject"] })}>
                    <option value="user">user</option>
                    <option value="group">group</option>
                  </select>
                  <input
                    class="ac-name"
                    aria-label={`row ${i + 1} name`}
                    list={r().subject === "user" ? "ac-users" : "ac-groups"}
                    autocomplete="off"
                    autocapitalize="off"
                    spellcheck={false}
                    placeholder={r().subject === "user" ? "username" : "group"}
                    aria-invalid={nameProblem(r().subject, r().name.trim()) !== ""}
                    value={r().name}
                    onInput={(e) => patch(i, { name: e.currentTarget.value })}
                  />
                  <select aria-label={`row ${i + 1} role`} title={ROLE_NOTE[r().role]} value={r().role} onChange={(e) => patch(i, { role: e.currentTarget.value as Row["role"] })}>
                    <Show when={r().role === "custom"}>
                      <option value="custom">custom</option>
                    </Show>
                    <Show when={r().role !== "custom"}>
                      <For each={ROLES}>{(x) => <option value={x}>{x}</option>}</For>
                    </Show>
                  </select>
                  <div class="ac-ns" classList={{ "ac-ns-off": r().role === "custom" }}>
                    <Show when={r().namespaces.length === 0 && r().draft === ""}>
                      <span class="ac-all">all</span>
                    </Show>
                    <For each={r().namespaces}>
                      {(n) => (
                        <span class="ac-chip">
                          {n}
                          <button type="button" aria-label={`remove namespace ${n}`} title="Remove this namespace" onClick={() => patch(i, { namespaces: r().namespaces.filter((x) => x !== n) })}>
                            ×
                          </button>
                        </span>
                      )}
                    </For>
                    <Show when={r().role !== "custom"}>
                      <input
                        class="ac-nsin"
                        aria-label={`row ${i + 1} add namespace`}
                        list="ac-spaces"
                        autocomplete="off"
                        autocapitalize="off"
                        spellcheck={false}
                        placeholder={r().namespaces.length === 0 ? "all; type to limit" : "add"}
                        value={r().draft}
                        onInput={(e) => {
                          const v = e.currentTarget.value;
                          // A pick from the list arrives as a whole value; a comma ends a name.
                          if (v.endsWith(",")) {
                            patch(i, { draft: v.slice(0, -1) });
                            commit(i);
                          } else patch(i, { draft: v });
                        }}
                        onKeyDown={(e) => {
                          if (e.key === "Enter" && r().draft.trim() !== "") {
                            e.preventDefault();
                            e.stopPropagation();
                            commit(i);
                          } else if (e.key === "Backspace" && r().draft === "" && r().namespaces.length > 0) {
                            patch(i, { namespaces: r().namespaces.slice(0, -1) });
                          }
                        }}
                        onChange={() => commit(i)}
                      />
                    </Show>
                  </div>
                  <button type="button" class="btn btn-dim ac-del" aria-label={`remove row ${i + 1}`} title="Remove this entry" onClick={() => remove(i)}>
                    &lt;x&gt;
                  </button>
                </div>
              )}
            </Index>
          </div>
          <Show when={rows().some((r) => r.role === "custom")}>
            <div class="cl-hint">custom: a group kept from the old allowlist as it is; the cluster's own bindings for that group decide what it may do. Change its role to make it a k9w role.</div>
          </Show>
          <Show when={err()}>
            <div class="cl-err" role="alert">
              {err()}
            </div>
          </Show>
          <div class="row">
            <button type="submit" class="btn" disabled={busy()}>
              &lt;{busy() ? "Saving…" : "Save"}&gt;
            </button>
            <button ref={add} type="button" class="btn" onClick={addRow}>
              &lt;Add entry&gt;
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
