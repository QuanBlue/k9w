// Who may use a cluster, with which role, in which namespaces (Admin > Clusters, key x). A table of
// entries: subject (user or group), name (completed from the known users and groups), role, and the
// namespaces ("all", "none" or chips). The k9w:super-admin row is admin on all namespaces unless it is
// lowered here (assess-1 D4); it can be changed but not removed (without it the server gives that
// default). A new row has no namespaces ("none") until some are typed or "all" is picked, and a row
// on all namespaces is warned about (assess-1 D3). Save needs a step-up and answers with the table
// the server stored; the cluster's RBAC is what enforces it, so a change also makes the RBAC
// manifest out of date. The role "cluster-admin" is the k9w cluster admin (shown so, never as the
// Kubernetes ClusterRole of that name): super-admins give it. A k9w cluster admin edits only user rows
// with viewer or editor in listed namespaces; every other row is read-only for it.
//
// A cluster with a shared identity (its kubeconfig may not impersonate: k9w enforces the roles) has a
// ceiling: the roles above what the kubeconfig can back in a row's namespaces are greyed out, with the
// reason, and the rows saved before the ceiling dropped are marked "above the kubeconfig's rights" (kept,
// and capped by the server; nothing is rewritten). The namespaces offered are those the kubeconfig reads.

import { createMemo, createSignal, For, Index, onMount, Show, type JSX } from "solid-js";
import { getNamespaces, listGroups, listUsers, type AccessEntry, type AdminCluster } from "../api";
import { accessNamespacesSnippet, ADMIN_GROUP, ADMIN_ROWS_ONLY, adminRows, ALL_ROLES, allNamespacesRow, ceilingProblem, cleanTable, effective, grantsClusterAdmin, missingAccessNamespaces, nameProblem, nsProblem, ROLE_NOTE, roleName, tableProblem } from "../access";
import { SHARED_AUDIT_NOTE } from "../clusters";
import { Modal, useDiscardGuard } from "./Dialogs";
import { InfoTip } from "./InfoTip";
import { Hints } from "./MenuBox";
import { Combobox, Select } from "./Select";

interface Row {
  subject: "user" | "group";
  name: string;
  role: AccessEntry["role"];
  namespaces: string[];
  /** No namespace yet: the row gives nothing. */
  none: boolean;
  /** The text being typed into the namespaces box. */
  draft: string;
}

const rowOf = (e: AccessEntry): Row => ({ subject: e.subject, name: e.name, role: e.role as Row["role"], namespaces: [...e.namespaces], none: !!e.none, draft: "" });
/** The rows as entries: a half-typed namespace counts. */
const entries = (rows: readonly Row[]): AccessEntry[] =>
  cleanTable(
    rows.map((r) => ({ subject: r.subject, name: r.name, role: r.role, namespaces: r.draft.trim() ? [...r.namespaces, r.draft.trim()] : r.namespaces, none: r.none && !r.draft.trim() })),
  );
const SUBJECTS = ["user", "group"];
const isAdminRow = (r: Row) => r.subject === "group" && r.name.trim() === ADMIN_GROUP;
/** A role on all namespaces by itself: no namespaces to pick. */
const wholeCluster = (role: Row["role"]) => role === "custom" || role === "cluster-admin";

const HINTS = [
  ["tab", "next"],
  ["enter", "save"],
  ["esc", "cancel"],
] as const;

export function AccessDialog(props: {
  cluster: AdminCluster;
  /** The caller is a k9w cluster admin: only user rows with viewer or editor in listed namespaces can be added or changed. */
  restricted?: boolean;
  /** Saves the table; resolves with an error text, or null when it is stored (the caller closes the dialog). */
  onSave: (access: AccessEntry[]) => Promise<string | null>;
  onCancel: () => void;
}): JSX.Element {
  const [rows, setRows] = createSignal<Row[]>(effective(props.cluster.access).map(rowOf));
  const [users, setUsers] = createSignal<string[]>([]);
  const [groups, setGroups] = createSignal<string[]>([]);
  const [spaces, setSpaces] = createSignal<string[]>([]);
  const [err, setErr] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  const initial = JSON.stringify(entries(rows()));
  const guard = useDiscardGuard(() => JSON.stringify(entries(rows())) !== initial, () => props.onCancel());
  let add!: HTMLButtonElement;
  /** The rows that were there and are read-only for this caller. */
  const fixed = new WeakSet<Row>(props.restricted ? rows().filter((r) => grantsClusterAdmin(entries([r])[0]!)) : []);
  const refused = () => !!props.restricted && adminRows(entries(rows())) !== adminRows(props.cluster.access);
  /** Shared identity: the ceiling of the kubeconfig decides which roles can be given. */
  const shared = props.cluster.mode === "shared";
  const ceiling = shared ? props.cluster.ceiling : undefined;
  /** The rows as they were, to tell a kept row (which may exceed) from a new or changed one (which may not). */
  const before = new Set(entries(rows()).map((e) => JSON.stringify(e)));
  /** Why row i gives more than the kubeconfig can back, "" when it does not (shared identity only). */
  const over = (i: number): string => {
    if (!shared) return "";
    const e = entries([rows()[i]!])[0]!;
    return ceilingProblem(ceiling, e.role, e.namespaces, e.none);
  };
  /** The role options of row i: those above the ceiling greyed out with the reason. */
  const roleOptions = (i: number, list: readonly AccessEntry["role"][]) =>
    list.map((x) => {
      const r = rows()[i]!;
      const ns = r.draft.trim() ? [...r.namespaces, r.draft.trim()] : r.namespaces;
      const why = shared ? ceilingProblem(ceiling, x, x === "cluster-admin" ? [] : ns, x !== "cluster-admin" && r.none && ns.length === 0) : "";
      return { value: x, label: roleName(x), disabled: why !== "", note: why || undefined };
    });

  onMount(() => {
    add.focus();
    // Hints only: a name can be typed that is not listed (a user of the identity provider, a group of the cluster).
    listUsers({ background: true }).then((r) => setUsers(r.users.map((u) => u.username)), () => {});
    listGroups({ background: true }).then((r) => setGroups(r.groups.map((g) => g.name)), () => {});
    // With a shared identity only the namespaces the kubeconfig reads can be given.
    if (ceiling?.known) setSpaces(ceiling.namespaces.map((n) => n.name));
    else getNamespaces().then(setSpaces, () => {});
  });

  const patch = (i: number, p: Partial<Row>) => {
    setErr("");
    setRows((rs) => rs.map((r, j) => (j === i ? { ...r, ...p } : r)));
  };
  const addRow = () => {
    setErr("");
    setRows((rs) => [...rs, { subject: "user", name: "", role: "viewer", namespaces: [], none: true, draft: "" }]);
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
    patch(i, { namespaces: r.namespaces.includes(v) ? r.namespaces : [...r.namespaces, v], none: false, draft: "" });
  };
  /** The only k9w:super-admin row cannot go: without it the server gives k9w:super-admin admin on all namespaces. */
  const lastAdmin = (i: number) => isAdminRow(rows()[i]!) && rows().filter(isAdminRow).length === 1;
  /** The rows on every namespace, kube-system included (the default k9w:super-admin row aside). */
  const wide = () => entries(rows()).filter((e) => e.name !== "" && allNamespacesRow(e));
  const allowedNs = () => (props.cluster.primary && !shared ? props.cluster.accessNamespaces : undefined);
  const missingNs = createMemo(() => missingAccessNamespaces(entries(rows()), allowedNs()));
  const missingSnippet = createMemo(() => (missingNs().length > 0 ? accessNamespacesSnippet(allowedNs() ?? [], missingNs()) : ""));
  const isMissingNs = (ns: string) => {
    const allowed = allowedNs();
    return allowed !== undefined && !allowed.includes(ns);
  };
  const [copiedNs, setCopiedNs] = createSignal(false);
  function copyMissingSnippet() {
    const text = missingSnippet();
    if (!text) return;
    const p = typeof navigator !== "undefined" ? navigator.clipboard?.writeText(text) : undefined;
    if (p) void p.then(() => setCopiedNs(true), () => {});
  }

  async function save() {
    if (busy()) return;
    const all = entries(rows());
    const p = tableProblem(all);
    if (p) return setErr(p);
    if (refused()) return setErr(ADMIN_ROWS_ONLY);
    // A new or changed row above the kubeconfig's rights is refused by the server: say so first.
    for (const [i, e] of all.entries()) {
      if (!shared || before.has(JSON.stringify(e))) continue;
      const why = ceilingProblem(ceiling, e.role, e.namespaces, e.none);
      if (why) return setErr(`row ${i + 1} (${e.name}): ${roleName(e.role)} is above what the kubeconfig can back: ${why}`);
    }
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
            Who may use this cluster, with which role. Nobody listed has no access: the cluster is hidden from them; a row with no namespaces ("none") gives nothing yet. {ADMIN_GROUP} is admin on all namespaces unless its row is lowered here.{" "}
            {shared
              ? "This cluster runs with a shared identity: k9w enforces the roles itself, and only what the kubeconfig can back may be given."
              : "The roles are enforced by the cluster's own RBAC (see the RBAC YAML), so a change needs the manifest applied there."}
          </p>
          <Show when={shared}>
            <div class="cl-warn" role="note" aria-label="Shared identity">
              Shared identity: {SHARED_AUDIT_NOTE}{" "}
              {ceiling?.known
                ? `The kubeconfig${ceiling.identity ? ` (${ceiling.identity})` : ""} can back ${ceiling.wide === "none" ? "no role on all namespaces" : `${ceiling.wide} on all namespaces`}${ceiling.namespaces.length > 0 ? `; ${ceiling.namespaces.map((n) => `${n.max} in ${n.name}`).join(", ")}` : ""}${ceiling.hidden > 0 ? `; ${ceiling.hidden} namespace(s) it cannot read are hidden` : ""}.`
                : `The kubeconfig's rights are not known${ceiling?.error ? ` (${ceiling.error})` : ""}: nobody has access until they are.`}
            </div>
          </Show>
          <div class="ac-table" role="table" aria-label="Access entries">
            <div class="ac-row ac-head" role="row">
              <span role="columnheader">Subject</span>
              <span role="columnheader">Name</span>
              <span role="columnheader">Role</span>
              <span role="columnheader">Namespaces</span>
              <span />
            </div>
            <Index each={rows()}>
              {(r, i) => (
                // A fieldset disables every control of a read-only row at once.
                <fieldset class="ac-row" classList={{ "ac-over": over(i) !== "" }} role="row" disabled={fixed.has(r())} title={fixed.has(r()) ? ADMIN_ROWS_ONLY : over(i) ? `above the kubeconfig's rights: ${over(i)}` : undefined}>
                  <Select aria-label={`row ${i + 1} subject`} value={r().subject} options={SUBJECTS} disabled={r().role === "custom" || !!props.restricted} onChange={(v) => patch(i, { subject: v as Row["subject"] })} />
                  <Combobox
                    class="ac-name"
                    caret
                    aria-label={`row ${i + 1} name`}
                    options={r().subject === "user" ? users() : groups()}
                    placeholder={r().subject === "user" ? "username" : "group"}
                    aria-invalid={nameProblem(r().subject, r().name.trim()) !== ""}
                    value={r().name}
                    onInput={(v) => patch(i, { name: v })}
                    onPick={(v) => patch(i, { name: v })}
                  />
                  <Select
                    aria-label={`row ${i + 1} role`}
                    title={over(i) ? `${ROLE_NOTE[r().role]} — above the kubeconfig's rights: ${over(i)}` : ROLE_NOTE[r().role]}
                    aria-invalid={over(i) !== ""}
                    value={r().role}
                    options={
                      r().role === "custom"
                        ? ["custom"]
                        : roleOptions(i, props.restricted && !fixed.has(r()) ? ALL_ROLES.filter((x) => x === "viewer" || x === "editor") : ALL_ROLES)
                    }
                    onChange={(v) => {
                      const role = v as Row["role"];
                      // A cluster admin is on all namespaces.
                      patch(i, role === "cluster-admin" ? { role, namespaces: [], none: false, draft: "" } : { role });
                    }}
                  />
                  <div class="ac-ns" classList={{ "ac-ns-off": wholeCluster(r().role) }}>
                    <Show when={r().namespaces.length === 0 && r().draft === ""}>
                      <Show when={!wholeCluster(r().role)} fallback={<span class="ac-all">all</span>}>
                        <button
                          type="button"
                          class="ac-all ac-scope"
                          classList={{ "ac-none": r().none }}
                          aria-label={`row ${i + 1} scope: ${r().none ? "no namespace" : "all namespaces"}`}
                          title={
                            props.restricted
                              ? "No namespace yet: type the namespaces (a k9w cluster admin gives no row on all namespaces)."
                              : r().none
                                ? "No namespace yet: the row gives nothing. Click for all namespaces, or type some."
                                : "All namespaces, kube-system included. Click for none."
                          }
                          disabled={!!props.restricted && r().none}
                          onClick={() => patch(i, { none: !r().none })}
                        >
                          {r().none ? "none" : "all"}
                        </button>
                      </Show>
                    </Show>
                    <For each={r().namespaces}>
                      {(n) => (
                        <span
                          class="ac-chip"
                          classList={{ "ac-chip-missing": isMissingNs(n) }}
                          title={isMissingNs(n) ? `${n} is not in Helm rbac.accessNamespaces` : undefined}
                        >
                          {n}
                          <button type="button" aria-label={`remove namespace ${n}`} title="Remove this namespace" onClick={() => patch(i, { namespaces: r().namespaces.filter((x) => x !== n) })}>
                            ×
                          </button>
                        </span>
                      )}
                    </For>
                    <Show when={!wholeCluster(r().role)}>
                      <Combobox
                        class="ac-nsin"
                        aria-label={`row ${i + 1} add namespace`}
                        options={spaces().filter((n) => !r().namespaces.includes(n))}
                        placeholder={r().namespaces.length === 0 ? (r().none ? "type to assign" : "type to limit") : "add"}
                        value={r().draft}
                        onPick={(v) => {
                          patch(i, { draft: v });
                          commit(i);
                        }}
                        onInput={(v) => {
                          // A comma ends a name.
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
                  <Show when={!lastAdmin(i)} fallback={<span class="ac-fixed" title={`Without this row ${ADMIN_GROUP} is admin on all namespaces; change its role or namespaces instead`} />}>
                    <button type="button" class="btn btn-danger ac-del" aria-label={`remove row ${i + 1}`} title="Remove this entry" onClick={() => remove(i)}>
                      &lt;x&gt;
                    </button>
                  </Show>
                </fieldset>
              )}
            </Index>
          </div>
          <Show when={rows().map((_, i) => over(i)).some((x) => x !== "")}>
            <div class="cl-warn" role="note" aria-label="Rows above the kubeconfig's rights">
              Exceeds the kubeconfig's rights (kept; k9w caps what these rows give to what the kubeconfig can back):
              <For each={rows().map((r, i) => ({ r, i, why: over(i) })).filter((x) => x.why !== "")}>
                {(x) => (
                  <div class="ac-over-line">
                    row {x.i + 1} ({x.r.name || "?"}, {roleName(x.r.role)}): {x.why}
                  </div>
                )}
              </For>
            </div>
          </Show>
          <Show when={props.restricted}>
            <div class="cl-hint" classList={{ "cl-err": refused() }} role="note" aria-label="Rows for k9w:super-admin only">
              {ADMIN_ROWS_ONLY}
            </div>
          </Show>
          <Show when={missingNs().length > 0}>
            <div class="cl-warn ac-ns-warn" role="note" aria-label="Namespaces missing from Helm rbac.accessNamespaces" data-ac-missing-ns="">
              <div class="ac-ns-warn-head">
                <span>
                  Namespace(s) not in Helm <code>rbac.accessNamespaces</code>: <strong>{missingNs().join(", ")}</strong>.
                </span>
                <InfoTip
                  id="ac-dlg-ns-help"
                  label="About rbac.accessNamespaces"
                  text="rbac.accessNamespaces only adds impersonation of namespace-scoped groups (k9w:ns:<ns>:<role>). It never limits k9w:super-admin, admin rows on all namespaces (k9w:admin), cluster admins (k9w:cluster-admin), or global viewer/editor rows."
                />
              </div>
              <div>
                Add them to your Helm values and run <code>helm upgrade</code>, then apply the RoleBindings from Admin › Clusters (<code>y</code> on the row):
              </div>
              <div class="ac-snippet-wrap">
                <pre class="ac-snippet" data-ac-ns-snippet="">
                  <code>{missingSnippet()}</code>
                </pre>
                <button
                  type="button"
                  class="btn ac-copy"
                  data-ac-ns-copy=""
                  title="Copy Helm values snippet"
                  onClick={copyMissingSnippet}
                >
                  &lt;{copiedNs() ? "Copied" : "Copy"}&gt;
                </button>
              </div>
            </div>
          </Show>
          <Show when={wide().length > 0}>
            <div class="cl-warn" role="note">
              On all namespaces, kube-system and the other system namespaces included: {wide().map((e) => `${e.name} (${e.role})`).join(", ")}. An editor there is close to cluster-admin; list the namespaces instead unless that is meant.
            </div>
          </Show>
          <Show when={rows().some((r) => r.role === "cluster-admin")}>
            <div class="cl-hint" role="note">
              k9w cluster admin: manages this cluster's accounts in k9w and gives them viewer or editor in listed namespaces. On the cluster it is the ClusterRole admin with kube-system and the protected namespaces kept out by k9w. It is not the Kubernetes ClusterRole cluster-admin.
            </div>
          </Show>
          <Show when={rows().some((r) => r.role === "custom")}>
            <div class="cl-hint">custom: a group kept from the old allowlist as it is; the cluster's own bindings for that group decide what it may do. Change its role to make it a k9w role.</div>
          </Show>
          <Show when={err()}>
            <div class="cl-err" role="alert">
              {err()}
            </div>
          </Show>
          <div class="row">
            <button type="submit" class="btn btn-save" disabled={busy() || refused()} title={refused() ? ADMIN_ROWS_ONLY : undefined}>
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
