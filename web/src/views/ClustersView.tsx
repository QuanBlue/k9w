// Admin > Clusters: the primary cluster and the remote clusters an admin added, as a k9s-style
// table (ID NAME SERVER AUTH STATUS VERSION NODES CPU MEM LATENCY GROUPS UPDATED LAST ERROR; the
// monitor's snapshot fills the middle ones). Every action is a key and a toolbar button: a add,
// e edit, t test, y RBAC YAML, ctrl-d delete, Enter open (switch to that cluster). Changes need
// a recent TOTP step-up (withStepUp); the table is re-read every minute, as the monitor checks.
// The primary cluster comes from k9w's own kubeconfig: it is listed, opened and nothing else.

import { createEffect, createSignal, onCleanup, Show, type JSX } from "solid-js";
import {
  addCluster,
  ApiError,
  deleteCluster,
  errorText,
  failedTest,
  isAdmin,
  listAdminClusters,
  listGroups,
  testNewCluster,
  testStoredCluster,
  updateCluster,
  type AdminCluster,
  type ClusterTest,
} from "../api";
import { withStepUp } from "../auth/stepup";
import { AdminBar, RowActions, type BarItem } from "../components/AdminBar";
import { ClusterDialog, type SaveFailure } from "../components/ClusterDialog";
import { ConfirmDialog } from "../components/Dialogs";
import { RbacDialog } from "../components/RbacDialog";
import { CLUSTER_COLS, clusterBody, clusterRows, errorDetail, statusClass, testSummary, type ClusterForm } from "../clusters";
import type { Action, Binding } from "../keys";
import { pressKey } from "../pressKey";
import { createTableModel } from "../table/model";
import { useEnv } from "./env";
import { focusGrid, tableKeys, TableFrame } from "./TableView";

const REFRESH_MS = 60_000;
/** Width kept free at the right end of a row for its buttons (edit, test, delete). */
const PAD_CH = 17;

type Dlg = { k: "form"; cluster?: AdminCluster; groups: string[] } | { k: "confirm"; id: string };

export function ClustersView(): JSX.Element {
  const env = useEnv();
  const m = createTableModel();
  onCleanup(() => m.dispose());
  const [err, setErr] = createSignal<string | null>(isAdmin(env.me) ? null : "cluster administration is for members of k9w:admin, in local mode");
  const [list, setList] = createSignal<AdminCluster[]>([]);
  const [writable, setWritable] = createSignal(true);
  const [problem, setProblem] = createSignal("");
  const [dlg, setDlg] = createSignal<Dlg | null>(null);
  // The RBAC manifest dialog: over the form when opened from it. "" is the generic manifest.
  const [rbac, setRbac] = createSignal<string | null>(null);
  let alive = true;
  let inflight = false;
  let reread = false;
  let first = true;

  function rebuild() {
    const uid = m.selectedKey();
    // Not in a batch: the cols frame must empty the grid before the rows come.
    m.apply({ id: "", t: "cols", cols: CLUSTER_COLS });
    // The last column is padded: the buttons of the selected row sit over it, not over GROUPS.
    m.apply({ id: "", t: "rows", rows: clusterRows(list()).map((r) => ({ ...r, cells: r.cells.map((c, i) => (i === r.cells.length - 1 ? `${c}${" ".repeat(PAD_CH)}` : c)) })) });
    if (uid !== undefined) m.selectKeyWhere((row) => row.uid === uid);
  }

  function load(background = true) {
    if (!isAdmin(env.me)) return;
    if (inflight) {
      if (!background) reread = true;
      return;
    }
    inflight = true;
    listAdminClusters({ background })
      .then((r) => {
        if (!alive) return;
        setList(r.clusters);
        setWritable(r.writable);
        setProblem(r.storeProblem ?? "");
        setErr(null);
        rebuild();
        first = false;
      })
      .catch((e) => {
        if (!alive) return;
        setErr(`cannot read the clusters: ${errorText(e)}`);
        if (first) m.apply({ id: "", t: "rows", rows: [] });
        first = false;
      })
      .finally(() => {
        inflight = false;
        if (reread && alive) {
          reread = false;
          load(false);
        }
      });
  }
  m.clear(false);
  load(false);
  const timer = setInterval(load, REFRESH_MS);
  onCleanup(() => {
    alive = false;
    clearInterval(timer);
  });
  focusGrid();

  const cur = (): AdminCluster | undefined => {
    const k = m.selectedKey();
    return k === undefined ? undefined : list().find((c) => c.id === k);
  };

  function close() {
    setDlg(null);
    focusGrid();
  }

  /** What the API refusals mean for an admin, in words. */
  function adminError(what: string, e: unknown): string {
    if (e instanceof ApiError) {
      if (e.code === "stepup_required") return `${what}: cancelled, it needs your authenticator code`;
      if (e.code === "admin_required") return `${what}: only members of k9w:admin can manage clusters`;
      if (e.code === "clusters_unavailable") return `${what}: ${e.message}`;
      return `${what}: ${e.message}`;
    }
    return `${what}: ${errorText(e)}`;
  }

  /** The cluster under the cursor, unless it is the primary one (which only opens). */
  function target(what: string): AdminCluster | undefined {
    const c = cur();
    if (!c) return undefined;
    if (c.primary) {
      env.flash(`${what}: the primary cluster is the one k9w runs with; change it with the serve flags, not here`, "warn");
      return undefined;
    }
    return c;
  }

  /** Writes need a place to store the clusters. */
  function canWrite(what: string): boolean {
    if (writable()) return true;
    env.flash(`${what}: ${problem() || "the clusters cannot be saved here"}`, "err");
    return false;
  }

  async function openForm(cluster?: AdminCluster) {
    let groups: string[] = [];
    try {
      groups = (await listGroups()).groups.map((g) => g.name);
    } catch (e) {
      env.flash(`the group list could not be read (${errorText(e)}); the groups already set stay`, "warn");
    }
    setDlg({ k: "form", cluster, groups });
  }

  async function runTest(c: AdminCluster) {
    try {
      const t = await withStepUp(() => testStoredCluster(c.id));
      showTest(c.id, t);
    } catch (e) {
      env.flash(adminError(`test ${c.id}`, e), "err");
    }
    load(false);
  }

  function showTest(id: string, t: ClusterTest) {
    const warn = t.warnings?.length ? ` (${t.warnings.join("; ")})` : "";
    env.flash(`${id}: ${testSummary(t)}${warn}`, t.ok && t.canImpersonate && !t.warnings?.length ? "info" : "warn");
  }

  function open(c: AdminCluster) {
    env.router.navigate({ cluster: c.id, ns: "default", resource: "pods" });
  }

  function act(b: Binding) {
    if (tableKeys(env, m, b)) return;
    let c: AdminCluster | undefined;
    switch (b.action) {
      case "clusterAdd":
        if (canWrite("add cluster")) void openForm();
        return;
      case "clusterEdit":
        if (canWrite("edit cluster") && (c = target("edit"))) void openForm(c);
        return;
      case "clusterTest":
        if ((c = target("test"))) void runTest(c);
        return;
      case "clusterRbac":
        setRbac(cur()?.primary === false ? cur()!.id : "");
        return;
      case "clusterDelete": {
        if (!canWrite("delete cluster") || !(c = target("delete"))) return;
        return setDlg({ k: "confirm", id: c.id });
      }
      case "select":
        if ((c = cur())) open(c);
        return;
    }
  }

  // ---- dialogs ----

  async function onTest(f: ClusterForm): Promise<ClusterTest> {
    const body = clusterBody(f, !!dlgCluster());
    delete body.id;
    const c = dlgCluster();
    return c ? withStepUp(() => testStoredCluster(c.id, body)) : testNewCluster(body);
  }
  const dlgCluster = (): AdminCluster | undefined => {
    const d = dlg();
    return d?.k === "form" ? d.cluster : undefined;
  };

  async function onSave(f: ClusterForm, force: boolean): Promise<SaveFailure | null> {
    const edit = dlgCluster();
    const body = clusterBody(f, !!edit, force);
    try {
      const r = await withStepUp(() => (edit ? updateCluster(edit.id, body) : addCluster(body)));
      close();
      env.flash(edit ? `cluster ${r.cluster.id} saved` : `cluster ${r.cluster.id} added: :ctx ${r.cluster.id} opens it`);
      load(false);
      return null;
    } catch (e) {
      const t = failedTest(e);
      if (t) return { text: errorText(e).replace(/^\d+ /, ""), test: t };
      if (e instanceof ApiError) {
        if (e.code === "invalid_cluster") return { text: e.message };
        if (e.code === "cluster_exists") return { field: "id", text: "a cluster with this id already exists" };
        if (e.code === "stepup_required") return { text: "cancelled: saving needs your authenticator code" };
      }
      return { text: errorText(e).replace(/^\d+ /, "") };
    }
  }

  async function doDelete(id: string) {
    try {
      await withStepUp(() => deleteCluster(id));
      env.flash(`cluster ${id} deleted`);
    } catch (e) {
      env.flash(adminError("delete", e), "err");
    }
    load(false);
  }

  // ---- the mouse: the same actions, through act, as the keys ----

  function onRow(uid: string, action: Action) {
    m.selectKeyWhere((r) => r.uid === uid);
    act({ action } as Binding);
  }

  function rowItems(uid: string): BarItem[] {
    if (!isAdmin(env.me)) return [];
    const c = list().find((x) => x.id === uid);
    if (!c) return [];
    const go = (action: Action) => () => onRow(uid, action);
    // Open is the toolbar's, Enter and a double click: the primary cluster has no row buttons.
    if (c.primary) return [];
    return [
      { key: "e", label: "edit", title: "Edit (e)", disabled: !writable(), onClick: go("clusterEdit") },
      { key: "t", label: "test", title: "Test the connection (t)", onClick: go("clusterTest") },
      { key: "^d", label: "delete", title: "Delete the cluster (ctrl-d)", danger: true, disabled: !writable(), onClick: go("clusterDelete") },
    ];
  }

  const barItems = (): BarItem[] => {
    const admin = isAdmin(env.me);
    const c = cur();
    const row = !!c && !c.primary;
    const none = "Select a remote cluster first (the primary one cannot be changed)";
    const ro = writable() ? undefined : problem() || "the clusters cannot be saved here";
    return [
      { key: "a", label: "Add cluster", disabled: !admin || !writable(), title: ro ?? "Add a remote cluster (a)", onClick: () => act({ action: "clusterAdd" } as Binding) },
      { key: "e", label: "Edit", disabled: !admin || !writable() || !row, title: ro ?? (row ? `Edit ${c!.id} (e)` : none), onClick: () => act({ action: "clusterEdit" } as Binding) },
      { key: "t", label: "Test", disabled: !admin || !row, title: row ? `Test the connection of ${c!.id} (t)` : none, onClick: () => act({ action: "clusterTest" } as Binding) },
      { key: "y", label: "RBAC YAML", disabled: !admin, title: row ? `The RBAC manifest for ${c!.id} (y)` : "The RBAC manifest to apply on a cluster before adding it (y)", onClick: () => act({ action: "clusterRbac" } as Binding) },
      { key: "^d", label: "Delete", danger: true, disabled: !admin || !writable() || !row, title: ro ?? (row ? `Delete ${c!.id} (ctrl-d)` : none), onClick: () => act({ action: "clusterDelete" } as Binding) },
      { key: "Enter", label: "Open", disabled: !c, title: c ? `Switch to ${c.displayName} (Enter)` : "Select a cluster first", onClick: () => act({ action: "select" } as Binding) },
      { key: "/", label: "Filter", onClick: () => pressKey("/") },
      { label: "Refresh", title: "Read the clusters again", onClick: () => load(false) },
    ];
  };

  createEffect(() =>
    env.setView({
      ctxs: isAdmin(env.me) ? ["global", "nav", "table", "clusters"] : ["global", "nav", "table"],
      labels: { select: "Open cluster" },
      helpTitle: "Clusters",
      act,
      filter: { value: m.filter, set: m.setFilter, label: "Filter" },
    }),
  );

  const cellClass = (col: string, text: string): string | undefined => (col === "STATUS" ? statusClass(text) : undefined);

  return (
    <>
      <TableFrame
        m={m}
        title="Clusters"
        label="Clusters"
        error={err()}
        cellClass={cellClass}
        bar={
          <>
            <Show when={!writable()}>
              <div class="cl-readonly" role="alert">
                Read-only: {problem() || "the clusters cannot be saved here"}. Changes are disabled.
              </div>
            </Show>
            <AdminBar label="Clusters actions" items={barItems()} />
            <Show when={errorDetail(list().find((x) => x.id === m.selectedKey()))} keyed>
              {(d) => (
                <div class="cl-lasterr" role="status">
                  {d}
                </div>
              )}
            </Show>
          </>
        }
        rowActions={(uid) => <RowActions label="Row actions" items={rowItems(uid)} />}
        onActivate={() => act({ action: "select" } as Binding)}
      />
      <Show when={dlg()} keyed>
        {(d) =>
          d.k === "form" ? (
            <ClusterDialog cluster={d.cluster} groups={d.groups} onTest={onTest} onSave={onSave} onCancel={close} onRbac={() => setRbac(d.cluster?.id ?? "")} />
          ) : (
            <ConfirmDialog
              title="Delete cluster"
              confirmLabel="Delete"
              danger
              typeName={d.id}
              message={
                <p>
                  Delete the cluster <b>{d.id}</b>? k9w forgets its credentials. Users who have it open get "unknown cluster" and go back to the default one. The cluster itself is not touched.
                </p>
              }
              onCancel={close}
              onConfirm={() => {
                close();
                void doDelete(d.id);
              }}
            />
          )
        }
      </Show>
      <Show when={rbac() !== null}>
        <RbacDialog cluster={rbac() || undefined} onFlash={env.flash} onCancel={() => setRbac(null)} />
      </Show>
    </>
  );
}
