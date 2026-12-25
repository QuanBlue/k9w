// Access tab of ClusterEditModal: per-cluster role/namespace table and collapsible RBAC YAML.

import { createEffect, createSignal, For, Index, onCleanup, Show, type JSX } from "solid-js";
import { ADMIN_GROUP, ADMIN_ROWS_ONLY, ALL_ROLES, nameProblem, ROLE_NOTE, roleName } from "../../access";
import { SHARED_AUDIT_NOTE } from "../../clusters";
import { InfoTip } from "../InfoTip";
import { RbacBody } from "../RbacDialog";
import { Combobox, Select } from "../Select";
import type { ClusterEditStore } from "./store";
import { SUBJECTS, wholeCluster, type AccessRow } from "./types";

/** Tooltip for a saved namespace that Helm no longer allows (rbac.accessNamespaces shrank). */
export function removedFromHelmTitle(ns: string): string {
  return `${ns} is not (or no longer) in rbac.accessNamespaces in Helm, so the users of this row cannot see namespace ${ns}. Add it in Helm and run helm upgrade, or remove it here.`;
}

/** Tooltip for a saved group that Helm no longer allows (auth.groups shrank). */
export function removedGroupFromHelmTitle(group: string): string {
  return `${group} is no longer in auth.groups in Helm, so this row gives no access. Add it back in Helm and run helm upgrade, or remove the row here.`;
}

const REMOVED_FROM_HELM = {
  status: "removed_from_helm" as string | undefined,
  mark: "!",
  markCls: "ac-st ac-st-removed",
  missing: true,
  ok: false,
  nobind: false,
  unknown: false,
};

function chipStatus(ns: string, role: AccessRow["role"], store: ClusterEditStore) {
  // In-cluster primary with a known Helm list: a saved namespace outside it is a leftover
  // from a smaller rbac.accessNamespaces. Its row can only be removed, never edited.
  if (!store.shared() && store.acAllowedNs() !== undefined && store.acIsMissingNs(ns)) {
    return { ...REMOVED_FROM_HELM, aria: "removed from Helm rbac.accessNamespaces", title: removedFromHelmTitle(ns) };
  }
  if (store.shared()) {
    return {
      status: undefined as string | undefined,
      mark: "",
      markCls: "",
      missing: false,
      ok: false,
      nobind: false,
      unknown: false,
      title: undefined as string | undefined,
      aria: undefined as string | undefined,
    };
  }
  const chk = store.acCheckOf(ns, role);
  const isHelmPrimary = store.acAllowedNs() !== undefined;
  const staticMissing = store.acIsMissingNs(ns);
  if (chk) {
    switch (chk.status) {
      case "ok":
        return {
          status: "ok",
          mark: "✓",
          markCls: "ac-st ac-st-ok",
          missing: false,
          ok: true,
          nobind: false,
          unknown: false,
          aria: "ready",
          title: `${ns} (${role}): ready`,
        };
      case "impersonation_not_allowed":
        return {
          status: "impersonation_not_allowed",
          mark: "⚠",
          markCls: "ac-st ac-st-warn",
          missing: true,
          ok: false,
          nobind: false,
          unknown: false,
          aria: isHelmPrimary ? "not allowed by Helm (rbac.accessNamespaces)" : "impersonation not allowed",
          title: isHelmPrimary
            ? `${ns}: not allowed by Helm (rbac.accessNamespaces)`
            : `${ns}: impersonation not allowed — apply the RBAC YAML below`,
        };
      case "no_binding":
        return {
          status: "no_binding",
          mark: "⚠",
          markCls: "ac-st ac-st-warn",
          missing: false,
          ok: false,
          nobind: true,
          unknown: false,
          aria: "no RoleBinding",
          title:
            isHelmPrimary && role !== "admin"
              ? `${ns} (${role}): no RoleBinding${chk.message ? ` (${chk.message})` : ""} — Set rbac.accessBindings: true in Helm, or apply the RoleBindings from RBAC YAML below`
              : `${ns} (${role}): no RoleBinding${chk.message ? ` (${chk.message})` : ""} — apply the RoleBindings from RBAC YAML below`,
        };
      case "unknown":
        return {
          status: "unknown",
          mark: "?",
          markCls: "ac-st ac-st-unknown",
          missing: false,
          ok: false,
          nobind: false,
          unknown: true,
          aria: "unknown",
          title: `${ns} (${role}): unknown${chk.message ? ` — ${chk.message}` : ""}`,
        };
    }
  }
  return {
    status: undefined,
    mark: "",
    markCls: "",
    missing: staticMissing,
    ok: false,
    nobind: false,
    unknown: false,
    aria: undefined,
    title: staticMissing ? `${ns} is not in Helm rbac.accessNamespaces` : undefined,
  };
}

function RbacSection(props: { store: ClusterEditStore }): JSX.Element {
  return (
    <Show when={!props.store.restricted()}>
      <div class="ce-section ce-rbac-section" ref={(el) => props.store.setRbacSectionEl(el)}>
        <div class="ce-rbac-head">
          <div class="ce-rbac-title-group">
            <button
              type="button"
              class="ce-rbac-toggle"
              aria-expanded={props.store.rbacOpen()}
              onClick={() => props.store.toggleRbacOpen()}
            >
              <span class="ce-rbac-caret" aria-hidden="true">
                {props.store.rbacOpen() ? "▾" : "▸"}
              </span>
              RBAC YAML
            </button>
            <Show
              when={props.store.rbacStale()}
              fallback={<span class="cl-hint">{props.store.shared() ? "shared identity" : "in sync"}</span>}
            >
              <span class="ce-dirty">stale — apply manifest</span>
            </Show>
          </div>
          <Show when={props.store.rbacOpen() && props.store.rbacActs()}>
            {(a) => (
              <span class="ce-rbac-acts">
                <button type="button" class="btn" disabled={!a().ready()} title="Copy the manifest" onClick={() => a().copy()}>
                  &lt;Copy&gt;
                </button>
                <button type="button" class="btn" disabled={!a().ready()} title="Download the manifest as a file" onClick={() => a().download()}>
                  &lt;Download&gt;
                </button>
                <Show when={props.store.rbacStale() && !props.store.shared() && !props.store.configManaged() && props.store.getOnMarkRbacApplied()}>
                  <button type="button" class="btn" disabled={!a().ready() || a().busy()} title="Record that this manifest is applied on the cluster" onClick={() => a().applied()}>
                    &lt;Applied&gt;
                  </button>
                </Show>
              </span>
            )}
          </Show>
        </div>
        <Show when={props.store.rbacOpen()}>
          <RbacBody
            cluster={props.store.cluster().id}
            stale={props.store.rbacStale()}
            shared={props.store.shared()}
            reloadKey={props.store.rbacReloadKey()}
            onApplied={props.store.getOnMarkRbacApplied()}
            onAppliedDone={() => props.store.onRbacAppliedDone()}
            onFlash={props.store.getOnFlash()}
            focusBox={props.store.rbacFocus()}
            yamlBoxRef={(el) => props.store.setRbacBox(el)}
            barActs={props.store.setRbacActs}
          />
        </Show>
      </div>
    </Show>
  );
}

export function AccessTab(props: { store: ClusterEditStore }): JSX.Element {
  const [copiedNs, setCopiedNs] = createSignal(false);
  const [copiedPicker, setCopiedPicker] = createSignal(false);
  let nsTimer: ReturnType<typeof setTimeout> | undefined;
  let pickerTimer: ReturnType<typeof setTimeout> | undefined;
  onCleanup(() => {
    clearTimeout(nsTimer);
    clearTimeout(pickerTimer);
  });

  createEffect(() => {
    props.store.acMissingSnippet();
    clearTimeout(nsTimer);
    setCopiedNs(false);
  });

  createEffect(() => {
    props.store.acPickerSnippet();
    clearTimeout(pickerTimer);
    setCopiedPicker(false);
  });

  function copyMissingSnippet() {
    const text = props.store.acMissingSnippet();
    if (!text) return;
    const p = typeof navigator !== "undefined" ? navigator.clipboard?.writeText(text) : undefined;
    if (p) {
      void p.then(
        () => {
          setCopiedNs(true);
          clearTimeout(nsTimer);
          nsTimer = setTimeout(() => setCopiedNs(false), 2000);
          props.store.getOnFlash()?.("Copied Helm values snippet.", "ok");
        },
        () => props.store.getOnFlash()?.("Could not copy to clipboard; select the snippet and press Ctrl-C.", "warn"),
      );
    }
  }

  function copyPickerSnippet() {
    const text = props.store.acPickerSnippet();
    if (!text) return;
    const p = typeof navigator !== "undefined" ? navigator.clipboard?.writeText(text) : undefined;
    if (p) {
      void p.then(
        () => {
          setCopiedPicker(true);
          clearTimeout(pickerTimer);
          pickerTimer = setTimeout(() => setCopiedPicker(false), 2000);
          props.store.getOnFlash()?.("Copied Helm values snippet.", "ok");
        },
        () => props.store.getOnFlash()?.("Could not copy to clipboard; select the snippet and press Ctrl-C.", "warn"),
      );
    }
  }

  return (
    <div class="auth-form ac-form">
      <p class="cl-hint">
        Who may use this cluster, with which role. Nobody listed has no access: the cluster is hidden from them; a row with no namespaces ("none") gives nothing yet. A row for a user replaces what the user's groups give here. {ADMIN_GROUP} is admin on all namespaces unless its row is lowered here.{" "}
        {props.store.shared()
          ? "This cluster runs with a shared identity: k9w enforces the roles itself, and only what the kubeconfig can back may be given."
          : "The roles are enforced by the cluster's own RBAC (see the RBAC YAML section), so a change needs the manifest applied there."}
      </p>
      <Show when={props.store.shared()}>
        <div class="cl-warn" role="note" aria-label="Shared identity">
          Shared identity: {SHARED_AUDIT_NOTE}{" "}
          {props.store.ceiling()?.known
            ? `The kubeconfig${props.store.ceiling()!.identity ? ` (${props.store.ceiling()!.identity})` : ""} can back ${props.store.ceiling()!.wide === "none" ? "no role on all namespaces" : `${props.store.ceiling()!.wide} on all namespaces`}${props.store.ceiling()!.namespaces.length > 0 ? `; ${props.store.ceiling()!.namespaces.map((n) => `${n.max} in ${n.name}`).join(", ")}` : ""}${props.store.ceiling()!.hidden > 0 ? `; ${props.store.ceiling()!.hidden} namespace(s) it cannot read are hidden` : ""}.`
            : `The kubeconfig's rights are not known${props.store.ceiling()?.error ? ` (${props.store.ceiling()!.error})` : ""}: nobody has access until they are.`}
        </div>
      </Show>
      <div class="ac-table ce-ac-table" role="table" aria-label="Access entries">
        <div class="ac-row ac-head" role="row">
          <span role="columnheader">Subject</span>
          <span role="columnheader">Name</span>
          <span role="columnheader">Role</span>
          <span role="columnheader">Namespaces</span>
          <span />
        </div>
        <Index each={props.store.acRows()}>
          {(r, i) => {
            // Every namespace of the row was removed from Helm: the row gives nothing and can only be removed.
            const rowRemovedNs = () =>
              !props.store.shared() &&
              props.store.acAllowedNs() !== undefined &&
              !wholeCluster(r().role) &&
              r().namespaces.length > 0 &&
              r().namespaces.every((n) => props.store.acIsMissingNs(n));
            // Group subject was removed from Helm auth.groups: keep row intact, mark stale ("!"), delete-only.
            const rowStaleGroup = () => r().subject === "group" && props.store.acIsStaleGroup(r().name);
            const rowRemovedFromHelm = () => rowRemovedNs() || rowStaleGroup();
            const rowEditable = () => props.store.clusterEditable() && !props.store.isAcFixed(r()) && !rowRemovedFromHelm();
            const rowEditing = () => rowEditable() && !!props.store.acEditing()[i];
            const roleTitle = () =>
              props.store.acOver(i) ? `${ROLE_NOTE[r().role]} — above the kubeconfig's rights: ${props.store.acOver(i)}` : ROLE_NOTE[r().role];
            const rowDel = () => (
              <Show
                when={!props.store.acLastAdmin(i)}
                fallback={<span class="ac-fixed" title={`Without this row ${ADMIN_GROUP} is admin on all namespaces; change its role or namespaces instead`} />}
              >
                <button type="button" class="btn btn-danger ac-del" aria-label={`remove row ${i + 1}`} title="Remove this entry" onClick={() => props.store.acRemove(i)}>
                  &lt;x&gt;
                </button>
              </Show>
            );
            return (
              <fieldset
                class="ac-row"
                classList={{ "ac-over": props.store.acOver(i) !== "", "ac-removed": rowRemovedFromHelm() }}
                role="row"
                disabled={!rowEditable() && !(rowRemovedFromHelm() && props.store.clusterEditable())}
                title={
                  rowStaleGroup()
                    ? removedGroupFromHelmTitle(r().name)
                    : rowRemovedNs()
                      ? `${r().namespaces.join(", ")}: not (or no longer) in rbac.accessNamespaces in Helm, so this row gives no access. Add the namespaces in Helm, or remove the row.`
                      : props.store.isAcFixed(r())
                        ? ADMIN_ROWS_ONLY
                        : props.store.acOver(i)
                          ? `above the kubeconfig's rights: ${props.store.acOver(i)}`
                          : undefined
                }
              >
                <Show
                  when={rowEditing()}
                  fallback={
                    <>
                      <span class="ac-val">{r().subject}</span>
                      <span class="ac-val" classList={{ "ac-val-dim": r().name === "" }}>
                        {r().name || "?"}
                        <Show when={rowStaleGroup()}>
                          {" "}
                          <span
                            class="ac-st ac-st-removed"
                            data-ac-group-status="removed_from_helm"
                            aria-label="removed from Helm auth.groups"
                            title={removedGroupFromHelmTitle(r().name)}
                          >
                            !
                          </span>
                        </Show>
                      </span>
                      <span class="ac-val" title={roleTitle()}>
                        {roleName(r().role)}
                      </span>
                      <div class="ac-ns" classList={{ "ac-ns-off": wholeCluster(r().role) }}>
                        <Show when={!wholeCluster(r().role)} fallback={<span class="ac-all">all</span>}>
                          <Show
                            when={r().namespaces.length > 0}
                            fallback={
                              <span class="ac-all" classList={{ "ac-none": r().none }}>
                                {r().none ? "none" : "all"}
                              </span>
                            }
                          >
                            <For each={r().namespaces}>
                              {(n) => {
                                const st = () => chipStatus(n, r().role, props.store);
                                return (
                                  <span
                                    class="ac-chip"
                                    classList={{
                                      "ac-chip-missing": st().missing,
                                      "ac-chip-ok": st().ok,
                                      "ac-chip-nobind": st().nobind,
                                      "ac-chip-unknown": st().unknown,
                                    }}
                                    data-ac-status={st().status}
                                    title={st().title}
                                  >
                                    {n}
                                    <Show when={st().mark}>
                                      <span class={st().markCls} aria-label={st().aria}>
                                        {st().mark}
                                      </span>
                                    </Show>
                                  </span>
                                );
                              }}
                            </For>
                          </Show>
                        </Show>
                      </div>
                      <span class="ac-acts">
                        <Show when={rowEditable()}>
                          <button
                            type="button"
                            class="btn ac-edit"
                            aria-label={`edit row ${i + 1}`}
                            title="Edit this entry"
                            onClick={() => props.store.setAcEditing((p) => ({ ...p, [i]: true }))}
                          >
                            &lt;Edit&gt;
                          </button>
                        </Show>
                        {rowDel()}
                      </span>
                    </>
                  }
                >
                  <Select
                    aria-label={`row ${i + 1} subject`}
                    value={r().subject}
                    options={SUBJECTS}
                    disabled={r().role === "custom" || props.store.restricted()}
                    onChange={(v) => props.store.acPatch(i, { subject: v as AccessRow["subject"] })}
                  />
                  <Combobox
                    class="ac-name"
                    caret
                    aria-label={`row ${i + 1} name`}
                    options={r().subject === "user" ? props.store.acUsers() : props.store.acGroups()}
                    placeholder={r().subject === "user" ? "username" : "group"}
                    aria-invalid={nameProblem(r().subject, r().name.trim()) !== ""}
                    value={r().name}
                    onInput={(v) => props.store.acPatch(i, { name: v })}
                    onPick={(v) => props.store.acPatch(i, { name: v })}
                  />
                  <Select
                    aria-label={`row ${i + 1} role`}
                    title={roleTitle()}
                    aria-invalid={props.store.acOver(i) !== ""}
                    value={r().role}
                    options={
                      r().role === "custom"
                        ? ["custom"]
                        : props.store.acRoleOptions(i, props.store.restricted() && !props.store.isAcFixed(r()) ? ALL_ROLES.filter((x) => x === "viewer" || x === "editor") : ALL_ROLES)
                    }
                    onChange={(v) => {
                      const role = v as AccessRow["role"];
                      props.store.acPatch(i, role === "cluster-admin" ? { role, namespaces: [], none: false, draft: "" } : { role });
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
                            props.store.restricted()
                              ? "No namespace yet: type the namespaces (a k9w cluster admin gives no row on all namespaces)."
                              : r().none
                                ? props.store.acNsEmpty()
                                  ? "No namespace yet: the row gives nothing. Click for all namespaces (no namespaces are listed in Helm rbac.accessNamespaces)."
                                  : "No namespace yet: the row gives nothing. Click for all namespaces, or type some."
                                : "All namespaces, kube-system included. Click for none."
                          }
                          disabled={props.store.restricted() && r().none}
                          onClick={() => props.store.acPatch(i, { none: !r().none })}
                        >
                          {r().none ? "none" : "all"}
                        </button>
                      </Show>
                    </Show>
                    <For each={r().namespaces}>
                      {(n) => {
                        const st = () => chipStatus(n, r().role, props.store);
                        return (
                          <span
                            class="ac-chip"
                            classList={{
                              "ac-chip-missing": st().missing,
                              "ac-chip-ok": st().ok,
                              "ac-chip-nobind": st().nobind,
                              "ac-chip-unknown": st().unknown,
                            }}
                            data-ac-status={st().status}
                            title={st().title}
                          >
                            {n}
                            <Show when={st().mark}>
                              <span class={st().markCls} aria-label={st().aria}>
                                {st().mark}
                              </span>
                            </Show>
                            <button type="button" aria-label={`remove namespace ${n}`} title="Remove this namespace" onClick={() => props.store.acPatch(i, { namespaces: r().namespaces.filter((x) => x !== n) })}>
                              ×
                            </button>
                          </span>
                        );
                      }}
                    </For>
                    <Show when={!wholeCluster(r().role)}>
                      <Combobox
                        class="ac-nsin"
                        aria-label={`row ${i + 1} add namespace`}
                        options={props.store.acNsOptions(i)}
                        disabled={props.store.acNsEmpty()}
                        title={
                          props.store.acNsEmpty()
                            ? "Only namespaces in the Helm value rbac.accessNamespaces can be granted here."
                            : undefined
                        }
                        placeholder={
                          props.store.acNsEmpty()
                            ? "none in Helm"
                            : r().namespaces.length === 0
                              ? r().none
                                ? "type to assign"
                                : "type to limit"
                              : "add"
                        }
                        value={r().draft}
                        onPick={(v) => {
                          props.store.acPatch(i, { draft: v });
                          props.store.acCommit(i);
                        }}
                        onInput={(v) => {
                          if (v.endsWith(",")) {
                            props.store.acPatch(i, { draft: v.slice(0, -1) });
                            props.store.acCommit(i);
                          } else props.store.acPatch(i, { draft: v });
                        }}
                        onKeyDown={(e) => {
                          if (e.key === "Enter" && r().draft.trim() !== "") {
                            e.preventDefault();
                            e.stopPropagation();
                            props.store.acCommit(i);
                          } else if (e.key === "Backspace" && r().draft === "" && r().namespaces.length > 0) {
                            props.store.acPatch(i, { namespaces: r().namespaces.slice(0, -1) });
                          }
                        }}
                        onChange={() => props.store.acCommit(i)}
                      />
                    </Show>
                  </div>
                  <span class="ac-acts">
                    <button
                      type="button"
                      class="btn ac-done"
                      aria-label={`done editing row ${i + 1}`}
                      title="Finish editing this entry"
                      onClick={() => props.store.acDoneEditing(i)}
                    >
                      &lt;Done&gt;
                    </button>
                    {rowDel()}
                  </span>
                </Show>
              </fieldset>
            );
          }}
        </Index>
      </div>
      <div class="ce-tab-acts">
        <button
          type="button"
          class="btn"
          disabled={!props.store.clusterEditable() || props.store.busy() || (props.store.restricted() && props.store.acNsEmpty())}
          title={
            props.store.restricted() && props.store.acNsEmpty()
              ? "Only namespaces in the Helm value rbac.accessNamespaces can be granted here."
              : undefined
          }
          onClick={() => props.store.acAddRow()}
        >
          &lt;Add entry&gt;
        </button>
        <Show when={!props.store.shared() && props.store.hasAccessCheck() && (props.store.acHasNsRows() || props.store.acChecking() || props.store.acCheckErr() !== "")}>
          <button
            type="button"
            class="btn ac-recheck"
            data-ac-recheck=""
            disabled={props.store.acChecking() || props.store.busy()}
            title="Recheck namespace impersonation and RoleBindings (r)"
            onClick={() => props.store.recheckAccess()}
          >
            &lt;{props.store.acChecking() ? "Checking…" : "Recheck"}&gt;
          </button>
          <InfoTip
            id="ac-check-help"
            label="About live access checks"
            text="Verifies each saved namespace-scoped (namespace, role) group by impersonating k9w:ns:<ns>:<role> and running SelfSubjectAccessReview (✓ ready, ⚠ not allowed or no RoleBinding, ? unknown). Cached for 2 minutes; Recheck (r) queries live."
          />
        </Show>
      </div>
      <Show when={props.store.acNonExistentNs() !== ""}>
        <div class="cl-hint" role="status" data-ac-ns-nonexistent="">
          Namespace <code>{props.store.acNonExistentNs()}</code> is in <code>rbac.accessNamespaces</code>, but does not exist in this cluster.
        </div>
      </Show>
      <Show when={props.store.acShowPickerNote()}>
        <div class="cl-warn ac-ns-warn" role="note" aria-label="Helm rbac.accessNamespaces limit" data-ac-ns-picker-note="">
          <Show when={props.store.acWantedNs() !== ""}>
            <div class="ac-ns-warn-head" data-ac-ns-blocked="">
              <span>
                Namespace <strong>{props.store.acWantedNs()}</strong> is not in Helm <code>rbac.accessNamespaces</code> and cannot be added here.
              </span>
            </div>
          </Show>
          <div class="ac-ns-warn-head">
            <span>
              Only namespaces in the Helm value <code>rbac.accessNamespaces</code> can be granted here. To grant more, add them in Helm and run <code>helm upgrade</code>:
            </span>
            <InfoTip
              id="ac-picker-ns-help"
              label="About rbac.accessNamespaces"
              text="rbac.accessNamespaces only adds impersonation of namespace-scoped groups (k9w:ns:<ns>:<role>). All-namespaces rows, k9w:super-admin, and k9w:cluster-admin stay available regardless of this list."
            />
          </div>
          <div class="ac-snippet-wrap">
            <pre class="ac-snippet" data-ac-picker-snippet="">
              <code>{props.store.acPickerSnippet()}</code>
            </pre>
            <button
              type="button"
              class="btn ac-copy"
              data-ac-picker-copy=""
              title="Copy Helm values snippet"
              onClick={copyPickerSnippet}
            >
              &lt;{copiedPicker() ? "Copied" : "Copy"}&gt;
            </button>
          </div>
          <div>
            Set <code>rbac.accessBindings: true</code> to let the chart create the RoleBindings.
          </div>
        </div>
      </Show>
      <Show when={props.store.acRows().map((_, i) => props.store.acOver(i)).some((x) => x !== "")}>
        <div class="cl-warn" role="note" aria-label="Rows above the kubeconfig's rights">
          Exceeds the kubeconfig's rights (kept; k9w caps what these rows give to what the kubeconfig can back):
          <For each={props.store.acRows().map((r, i) => ({ r, i, why: props.store.acOver(i) })).filter((x) => x.why !== "")}>
            {(x) => (
              <div class="ac-over-line">
                row {x.i + 1} ({x.r.name || "?"}, {roleName(x.r.role)}): {x.why}
              </div>
            )}
          </For>
        </div>
      </Show>
      <Show when={props.store.restricted()}>
        <div class="cl-hint" classList={{ "cl-err": props.store.acRefused() }} role="note" aria-label="Rows for k9w:super-admin only">
          {ADMIN_ROWS_ONLY}
        </div>
      </Show>
      <Show when={props.store.acMissingNs().length > 0}>
        <div class="cl-warn ac-ns-warn" role="note" aria-label="Namespaces missing from Helm rbac.accessNamespaces" data-ac-missing-ns="">
          <div class="ac-ns-warn-head">
            <span>
              <span aria-hidden="true">⚠</span> Not allowed by Helm (<code>rbac.accessNamespaces</code>): <strong>{props.store.acMissingNs().join(", ")}</strong>.
            </span>
            <InfoTip
              id="ac-ns-help"
              label="About rbac.accessNamespaces"
              text="rbac.accessNamespaces only adds impersonation of namespace-scoped groups (k9w:ns:<ns>:<role>). It never limits k9w:super-admin, admin rows on all namespaces (k9w:admin), cluster admins (k9w:cluster-admin), or global viewer/editor rows."
            />
          </div>
          <div>
            Add them to your Helm values and run <code>helm upgrade</code>, then apply the RoleBindings from the RBAC YAML section (or set <code>rbac.accessBindings: true</code> for viewer/editor rows):
          </div>
          <div class="ac-snippet-wrap">
            <pre class="ac-snippet" data-ac-ns-snippet="">
              <code>{props.store.acMissingSnippet()}</code>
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
      <Show when={props.store.acRemoteImpersonationDenied().length > 0}>
        <div class="cl-warn ac-ns-warn" role="note" aria-label="Impersonation not allowed on this cluster" data-ac-remote-imp="">
          <div class="ac-ns-warn-head">
            <span>
              <span aria-hidden="true">⚠</span> Impersonation not allowed:{" "}
              <strong>{props.store.acRemoteImpersonationDenied().map((x) => `${x.namespace} (${x.role})`).join(", ")}</strong>.
            </span>
          </div>
          <div>
            Apply the updated RBAC manifest from the RBAC YAML section below so this cluster&apos;s impersonator ClusterRole allows those groups.
            <Show when={!props.store.restricted()}>
              {" "}
              <button type="button" class="linklike" onClick={() => props.store.openRbacSection()}>
                &lt;Open RBAC YAML&gt;
              </button>
            </Show>
          </div>
        </div>
      </Show>
      <Show when={props.store.acNoBindingItems().length > 0}>
        {(() => {
          const hasViewerOrEditor = () => props.store.acNoBindingItems().some((x) => x.role === "viewer" || x.role === "editor");
          const hasAdmin = () => props.store.acNoBindingItems().some((x) => x.role === "admin");
          const isHelmPrimary = () => props.store.acAllowedNs() !== undefined;
          return (
            <div class="cl-warn ac-bind-warn" role="note" aria-label="Missing RoleBindings for namespace rows" data-ac-no-binding="">
              <div class="ac-ns-warn-head">
                <span>
                  <span aria-hidden="true">⚠</span> No RoleBinding:{" "}
                  <strong>{props.store.acNoBindingItems().map((x) => `${x.namespace} (${x.role})`).join(", ")}</strong>.
                </span>
                <InfoTip
                  id="ac-bind-help"
                  label="About namespace RoleBindings"
                  text={
                    isHelmPrimary()
                      ? "Impersonation succeeded for these groups, but Kubernetes RBAC denied their baseline action in the namespace (viewer: list pods; editor: list pods + patch deployments; admin: list pods + patch deployments + create rolebindings). Note: rbac.accessBindings binds viewer and editor only; admin RoleBindings must be applied from RBAC YAML below."
                      : "Impersonation succeeded for these groups, but Kubernetes RBAC denied their baseline action in the namespace (viewer: list pods; editor: list pods + patch deployments; admin: list pods + patch deployments + create rolebindings)."
                  }
                />
              </div>
              <div>
                <Show
                  when={isHelmPrimary() && hasViewerOrEditor()}
                  fallback={
                    <Show
                      when={isHelmPrimary() && hasAdmin()}
                      fallback={<>Apply the RoleBindings from the RBAC YAML section below.</>}
                    >
                      Admin RoleBindings must be applied manually from RBAC YAML below (Helm <code>rbac.accessBindings</code> only creates viewer and editor bindings).
                    </Show>
                  }
                >
                  Set <code>rbac.accessBindings: true</code> in Helm, or apply the RoleBindings from the RBAC YAML section below.
                  <Show when={hasAdmin()}>
                    {" "}
                    Admin RoleBindings must be applied manually from RBAC YAML below (Helm <code>rbac.accessBindings</code> only creates viewer and editor bindings).
                  </Show>
                </Show>
                <Show when={!props.store.restricted()}>
                  {" "}
                  <button type="button" class="linklike" onClick={() => props.store.openRbacSection()}>
                    &lt;Open RBAC YAML&gt;
                  </button>
                </Show>
              </div>
            </div>
          );
        })()}
      </Show>
      <Show when={props.store.acUnknownItems().length > 0 || props.store.acCheckErr() !== ""}>
        <div class="cl-hint ac-check-unknown" role="status" aria-label="Unverified namespace access entries" data-ac-check-unknown="">
          <Show when={props.store.acUnknownItems().length > 0}>
            <div>
              <span aria-hidden="true">?</span> Unknown status:{" "}
              {props.store.acUnknownItems().map((x) => `${x.namespace} (${x.role})${x.message ? `: ${x.message}` : ""}`).join("; ")}.
            </div>
          </Show>
          <Show when={props.store.acCheckErr() !== ""}>
            <div>
              <span aria-hidden="true">?</span> Access check failed: {props.store.acCheckErr()}.
            </div>
          </Show>
        </div>
      </Show>
      <Show when={props.store.acWide().length > 0}>
        <div class="cl-warn" role="note">
          All namespaces (except system namespaces while <code>protect.systemNamespaces</code> is on): {props.store.acWide().map((e) => `${e.name} (${e.role})`).join(", ")}. An editor there is close to cluster-admin; list the namespaces instead unless that is meant.
        </div>
      </Show>
      <Show when={props.store.acRows().some((r) => r.role === "cluster-admin")}>
        <div class="cl-hint" role="note">
          k9w cluster admin: manages this cluster's accounts in k9w and gives them viewer or editor in listed namespaces. On the cluster it is the ClusterRole admin with kube-system and the protected namespaces kept out by k9w. It is not the Kubernetes ClusterRole cluster-admin.
        </div>
      </Show>
      <Show when={props.store.acRows().some((r) => r.role === "custom")}>
        <div class="cl-hint">custom: a group kept from the old allowlist as it is; the cluster's own bindings for that group decide what it may do. Change its role to make it a k9w role.</div>
      </Show>
      <Show when={props.store.acErr()}>
        <div class="cl-err" role="alert">
          {props.store.acErr()}
        </div>
      </Show>
      <RbacSection store={props.store} />
    </div>
  );
}
