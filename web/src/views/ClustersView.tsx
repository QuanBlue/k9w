// Admin > Clusters: the primary cluster and the remote clusters an admin added, as a k9s-style
// table (ID NAME MARK SERVER AUTH MODE STATUS VERSION NODES CPU MEM LATENCY ACCESS RBAC UPDATED LAST ERROR; the
// monitor's snapshot fills the middle ones). Every action is a key; a row has one edit button that opens a
// modal with its actions (EditModal), and the toolbar has add and access. a add, p metrics source,
// e edit, x access, m mark, t test, y RBAC YAML, i what the columns mean, ctrl-d delete, Enter open (switch to that cluster). Changes need
// a recent two-factor step-up (withStepUp); the table is re-read every minute, as the monitor checks.
// The primary cluster is the one k9w runs with: it is tested and opened like the others, and its edit
// changes the kubeconfig and context settings (the settings store: summary, restart, confirm or roll back).

import { createEffect, createSignal, For, onCleanup, Show, type JSX } from "solid-js";
import { adminRows, CONNECTION_ADMIN_ONLY, rbacCell } from "../access";
import {
  addCluster,
  ApiError,
  clearMetricsSource,
  getSizingSwitch,
  putSizingSwitch,
  type SizingSwitch,
  deleteCluster,
  errorText,
  failedTest,
  getMetricsSource,
  isAdmin,
  isSuperAdmin,
  listAdminClusters,
  markRbacApplied,
  putClusterAccess,
  putMetricsSource,
  testMetricsSource,
  testNewCluster,
  testStoredCluster,
  updateCluster,
  type AccessEntry,
  type AdminCluster,
  type ClusterTest,
  type MetricsBody,
  type MetricsTest,
  type PromotedLink,
} from "../api";
import { withStepUp } from "../auth/stepup";
import { RowActions, ToolbarActions, type BarItem } from "../components/AdminBar";
import { AccessDialog } from "../components/AccessDialog";
import { PromotedLinksDialog } from "../components/AccountDialogs";
import { ClusterDialog, type SaveFailure } from "../components/ClusterDialog";
import { ConfirmDialog } from "../components/Dialogs";
import { PrimaryDialog, type PrimaryValues } from "../components/PrimaryDialog";
import { LookDialog } from "../components/LookDialog";
import { MetricsDialog } from "../components/MetricsDialog";
import { RbacDialog } from "../components/RbacDialog";
import { CLUSTER_COLS, clusterBody, clusterRows, errorDetail, lookClass, modeClass, modeText, rbacClass, statusClass, statusLabel, testSummary, type ClusterForm, type Look } from "../clusters";
import { ClusterMark } from "../components/ClusterMark";
import { EditModal } from "../components/EditModal";
import { columnUnderMouse, GlossaryDialog } from "../components/GlossaryDialog";
import { lazyDialog } from "../components/Lazy";
import { CLUSTER_PAGES, pageOfColumn } from "../glossary";
import { visible } from "../text/visible";
import type { Action, Binding } from "../keys";
import { DEFAULT_ROUTE } from "../router";
import { createTableModel } from "../table/model";
import { useEnv } from "./env";
import type { SettingsStore } from "./settingsStore";
import { focusGrid, tableKeys, TableFrame } from "./TableView";

const REFRESH_MS = 60_000;

const ClusterAlertsDialog = lazyDialog(
  () => import("./alerts/ClusterAlertsDialog"),
  "the cluster alerts dialog",
  (p) => p.onCancel(),
);

type Dlg = { k: "info"; page: number } | { k: "form"; cluster?: AdminCluster } | { k: "confirm"; id: string } | { k: "primary" } | { k: "access"; cluster: AdminCluster } | { k: "promoted"; links: PromotedLink[]; then?: () => void } | { k: "look"; cluster: AdminCluster } | { k: "metrics"; cluster: AdminCluster } | { k: "alerts"; cluster: AdminCluster } | { k: "sizing"; sw: SizingSwitch };

const PRIMARY_KEYS = ["kubeconfig", "context"] as const;

export function ClustersView(props: { store: SettingsStore }): JSX.Element {
  const env = useEnv();
  // A k9w cluster admin: its clusters only (the server lists no other), their name, label, colour,
  // test and the viewer or editor rows it may give.
  const restricted = () => !isSuperAdmin(env.me);
  /** Deleting a cluster drops its table: not for this caller when its rows that grant cluster-admin rights were edited. */
  const keptRows = (c: AdminCluster) => restricted() && adminRows(c.access) !== adminRows([]);
  /** Deleting a cluster is for super-admins. */
  const noDelete = (c: AdminCluster) => restricted() || keptRows(c);
  const st = props.store;
  const m = createTableModel();
  onCleanup(() => m.dispose());
  const [err, setErr] = createSignal<string | null>(isAdmin(env.me) ? null : "cluster administration is for members of k9w:super-admin and k9w cluster admins, in local mode");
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
    m.apply({ id: "", t: "rows", rows: clusterRows(list()) });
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
      if (e.code === "stepup_required") return `${what}: cancelled, it needs a two-factor verification`;
      if (e.code === "admin_required") return `${what}: only members of k9w:super-admin can do this`;
      if (e.code === "clusters_unavailable") return `${what}: ${e.message}`;
      return `${what}: ${e.message}`;
    }
    return `${what}: ${errorText(e)}`;
  }

  /** The cluster under the cursor, unless it is the primary one (its connection is not stored here: only test and edit apply). */
  function target(what: string): AdminCluster | undefined {
    const c = cur();
    if (!c) return undefined;
    if (c.primary) {
      env.flash(`${what}: the primary cluster is the one k9w runs with; only test and edit apply to it`, "warn");
      return undefined;
    }
    return c;
  }

  const setting = (key: string) => st.state()?.settings.find((x) => x.key === key);

  function openPrimary() {
    if (!st.state()) return env.flash("the settings are still loading", "warn");
    setDlg({ k: "primary" });
  }

  // The primary's connection goes through the settings store, like the Server section's rows did:
  // the same summary, restart and confirmation. A refused save or a cancelled summary drops the edits.
  let primaryEdits = false;
  function dropPrimaryEdits() {
    if (!primaryEdits) return;
    primaryEdits = false;
    for (const k of PRIMARY_KEYS) st.unedit(k);
  }
  createEffect(() => {
    const e = st.error();
    if (e && primaryEdits) {
      env.flash(e, "err");
      dropPrimaryEdits();
    }
  });
  onCleanup(dropPrimaryEdits);

  function savePrimary(v: PrimaryValues) {
    const was = { kubeconfig: setting("kubeconfig"), context: setting("context") };
    close();
    primaryEdits = true;
    for (const k of PRIMARY_KEYS) {
      const s = was[k];
      if (!s) continue;
      if (v[k] === s.value) st.unedit(k);
      else if (v[k] === "" && s.source === "web") st.edit(s, null);
      else st.edit(s, v[k]);
    }
    if (st.changes().length === 0) {
      primaryEdits = false;
      return env.flash("the connection is unchanged", "warn");
    }
    st.requestSave(
      () => {
        primaryEdits = false;
        load(false);
      },
      dropPrimaryEdits,
    );
  }

  /** Writes need a place to store the clusters. */
  function canWrite(what: string): boolean {
    if (writable()) return true;
    env.flash(`${what}: ${problem() || "the clusters cannot be saved here"}`, "err");
    return false;
  }

  function openForm(cluster?: AdminCluster) {
    setDlg({ k: "form", cluster });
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
    env.flash(`${id}: ${testSummary(t)}${warn}`, t.ok && (t.canImpersonate || t.mode === "shared") && !t.warnings?.length ? "info" : "warn");
  }

  function open(c: AdminCluster) {
    env.router.navigate({ cluster: c.id, ...DEFAULT_ROUTE });
  }

  function act(b: Binding) {
    if (tableKeys(env, m, b)) return;
    let c: AdminCluster | undefined;
    switch (b.action) {
      case "clusterAdd":
        if (restricted()) return void env.flash(`add cluster: ${CONNECTION_ADMIN_ONLY}`, "warn");
        if (canWrite("add cluster")) openForm();
        return;
      case "clusterEdit":
        if (cur()?.primary && restricted()) return void env.flash(`edit: ${CONNECTION_ADMIN_ONLY} Press m for the label and colour.`, "warn");
        if (cur()?.primary) return openPrimary();
        if (canWrite("edit cluster") && (c = target("edit"))) openForm(c);
        return;
      case "clusterAccess":
        if (canWrite("access") && (c = cur())) setDlg({ k: "access", cluster: c });
        return;
      case "clusterLook":
        if (canWrite("label") && (c = cur())) setDlg({ k: "look", cluster: c });
        return;
      case "clusterSizing":
        if (restricted()) return void env.flash("right-sizing on or off: only members of k9w:super-admin can switch it", "warn");
        return void openSizing();
      case "clusterMetrics":
        if (!(c = cur())) return;
        // The address is an outbound connection of k9w: super-admins set it, a cluster admin only
        // sees whether there is one and of what kind (the server leaves the address out).
        if (restricted()) return void metricsLook(c);
        if (canWrite("metrics source")) setDlg({ k: "metrics", cluster: c });
        return;
      case "clusterAlerts":
        if ((c = cur())) setDlg({ k: "alerts", cluster: c });
        return;
      case "clusterTest":
        if ((c = cur())) void runTest(c);
        return;
      case "clusterRefresh":
        load(false);
        return;
      case "clusterInfo":
        // On the page of the column under the mouse, else the overview.
        return setDlg({ k: "info", page: Math.max(0, pageOfColumn(CLUSTER_PAGES, columnUnderMouse())) });
      case "clusterRbac":
        if (restricted()) return void env.flash("RBAC YAML: the manifest is for members of k9w:super-admin to apply", "warn");
        setRbac(cur()?.id ?? "");
        return;
      case "clusterDelete": {
        if (!canWrite("delete cluster") || !(c = target("delete"))) return;
        if (noDelete(c)) return void env.flash(`delete cluster: ${c.id}: ${CONNECTION_ADMIN_ONLY}`, "warn");
        return setDlg({ k: "confirm", id: c.id });
      }
      case "select":
        if ((c = cur())) open(c);
        return;
    }
  }

  // ---- dialogs ----

  async function onTest(f: ClusterForm): Promise<ClusterTest> {
    const c = dlgCluster();
    const body = clusterBody(f, !!c, false, c);
    delete body.id;
    return withStepUp(() => (c ? testStoredCluster(c.id, body) : testNewCluster(body)));
  }
  const dlgCluster = (): AdminCluster | undefined => {
    const d = dlg();
    return d?.k === "form" ? d.cluster : undefined;
  };

  async function onSave(f: ClusterForm, force: boolean): Promise<SaveFailure | null> {
    const edit = dlgCluster();
    // A k9w cluster admin sends only the name, label and colour: anything of the connection is refused.
    const full = clusterBody(f, !!edit, force, edit);
    const body = edit && restricted() ? { displayName: f.displayName.trim() || undefined, label: full.label, color: full.color } : full;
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
        if (e.code === "stepup_required") return { text: "cancelled: saving needs a two-factor verification" };
      }
      return { text: errorText(e).replace(/^\d+ /, "") };
    }
  }

  async function onAccessSave(access: AccessEntry[]): Promise<string | null> {
    const c = dlg();
    if (c?.k !== "access") return null;
    try {
      const r = await withStepUp(() => putClusterAccess(c.cluster.id, access));
      close();
      load(false);
      // The new links first, then the manifest to apply.
      const manifest = r.cluster.rbacStale ? () => void setRbac(c.cluster.id) : undefined;
      if (r.cluster.rbacStale) env.flash(`access to ${c.cluster.id} saved; its RBAC manifest is out of date: apply it on the cluster`, "warn");
      else env.flash(`access to ${c.cluster.id} saved`);
      if (r.promoted?.length) setDlg({ k: "promoted", links: r.promoted, then: manifest });
      else manifest?.();
      return null;
    } catch (e) {
      if (e instanceof ApiError && e.code === "stepup_required") return "cancelled: saving needs a two-factor verification";
      return errorText(e).replace(/^\d+ /, "");
    }
  }

  async function onLookSave(look: Look): Promise<string | null> {
    const d = dlg();
    if (d?.k !== "look") return null;
    try {
      await withStepUp(() => updateCluster(d.cluster.id, look));
      close();
      load(false);
      env.flash(`header label of ${d.cluster.id} saved: it shows in the header within a minute`);
      return null;
    } catch (e) {
      if (e instanceof ApiError && e.code === "stepup_required") return "cancelled: saving needs a two-factor verification";
      return errorText(e).replace(/^\d+ /, "");
    }
  }

  /** R: right-sizing on or off for every replica, asked for with what decides it now. */
  async function openSizing() {
    try {
      setDlg({ k: "sizing", sw: await getSizingSwitch() });
    } catch (e) {
      env.flash(`right-sizing: ${errorText(e)}`, "warn");
    }
  }

  async function doSizing(on: boolean) {
    close();
    try {
      const v = await withStepUp(() => putSizingSwitch(on));
      env.flash(`right-sizing is ${v.enabled ? "on" : "off"}: every replica follows within seconds; reload the page to see its command`);
    } catch (e) {
      if (e instanceof ApiError && e.code === "stepup_required") return void env.flash("cancelled: this needs a two-factor verification", "warn");
      env.flash(`right-sizing: ${errorText(e).replace(/^\d+ /, "")}`, "err");
    }
  }

  /** A cluster admin: whether the cluster has a metrics source and its kind, no address. */
  async function metricsLook(c: AdminCluster) {
    try {
      const v = await getMetricsSource(c.id);
      const what = v.source === "override" ? (v.override?.kind ?? "set") : v.source === "default" ? "the deployment's Prometheus" : "none";
      env.flash(`metrics source of ${c.id}: ${what}. Only members of k9w:super-admin set or test it.`, "info");
    } catch (e) {
      env.flash(`metrics source: ${errorText(e)}`, "warn");
    }
  }

  async function onMetricsSave(body: MetricsBody): Promise<string | null> {
    const d = dlg();
    if (d?.k !== "metrics") return null;
    try {
      await withStepUp(() => putMetricsSource(d.cluster.id, body));
      close();
      env.flash(`metrics source of ${d.cluster.id} saved`);
      return null;
    } catch (e) {
      if (e instanceof ApiError && e.code === "stepup_required") return "cancelled: saving needs a two-factor verification";
      return errorText(e).replace(/^\d+ /, "");
    }
  }

  async function onMetricsTest(body: MetricsBody): Promise<MetricsTest> {
    const d = dlg();
    const id = d?.k === "metrics" ? d.cluster.id : "";
    const { secret, ...config } = body;
    return withStepUp(() => testMetricsSource(id, { config, secret }));
  }

  async function onMetricsClear(): Promise<string | null> {
    const d = dlg();
    if (d?.k !== "metrics") return null;
    try {
      await withStepUp(() => clearMetricsSource(d.cluster.id));
      close();
      env.flash(`metrics source of ${d.cluster.id} removed`);
      return null;
    } catch (e) {
      if (e instanceof ApiError && e.code === "stepup_required") return "cancelled: removing needs a two-factor verification";
      return errorText(e).replace(/^\d+ /, "");
    }
  }

  /** The manifest was applied on the cluster: remember it, so it stops being out of date. */
  async function onApplied(id: string): Promise<boolean> {
    try {
      await withStepUp(() => markRbacApplied(id));
      env.flash(`${id}: the RBAC manifest is recorded as applied`);
      load(false);
      return true;
    } catch (e) {
      env.flash(adminError("mark applied", e), "err");
      return false;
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

  /** The actions on a cluster, in its edit modal: what the keys do to the row. */
  function clusterItems(uid: string): BarItem[] {
    const c = list().find((x) => x.id === uid);
    if (!c) return [];
    const go = (action: Action) => () => onRow(uid, action);
    // Open is Enter and a double click. The primary's connection is not stored here: no delete.
    return [
      c.primary
        ? { key: "e", label: "edit connection", title: restricted() ? CONNECTION_ADMIN_ONLY : "Edit the kubeconfig and context (e)", disabled: restricted(), onClick: go("clusterEdit") }
        : { key: "e", label: "edit connection", title: "Edit (e)", disabled: !writable(), onClick: go("clusterEdit") },
      { key: "x", label: "access", title: "Who may use the cluster (x)", disabled: !writable(), onClick: go("clusterAccess") },
      { key: "m", label: "mark", title: "Header label and colour (m)", disabled: !writable(), onClick: go("clusterLook") },
      { key: "p", label: "metrics", title: "Prometheus or VictoriaMetrics for right-sizing (p)", disabled: !writable(), onClick: go("clusterMetrics") },
      { key: "t", label: "test", title: "Test the connection (t)", onClick: go("clusterTest") },
      {
        key: "^d",
        label: "delete",
        title: noDelete(c) ? CONNECTION_ADMIN_ONLY : "Delete the cluster (ctrl-d)",
        danger: true,
        hidden: c.primary,
        disabled: !writable() || noDelete(c),
        onClick: go("clusterDelete"),
      },
    ];
  }

  /** The row whose edit modal is open; null when none is. */
  const [editing, setEditing] = createSignal<string | null>(null);
  // The cluster went away (deleted elsewhere): no modal for it.
  createEffect(() => {
    const e = editing();
    if (e !== null && !list().some((x) => x.id === e)) setEditing(null);
  });

  /** The button of one row: edit, which opens the modal with the actions. */
  function rowItems(uid: string): BarItem[] {
    if (!isAdmin(env.me)) return [];
    if (!list().some((x) => x.id === uid)) return [];
    return [
      {
        label: "edit",
        title: `Edit cluster ${uid}`,
        onClick: () => {
          m.selectKeyWhere((r) => r.uid === uid);
          setEditing(uid);
        },
      },
    ];
  }

  /** Puts the cursor on a cluster's row (a chip in a notice). */
  function goTo(id: string) {
    m.selectKeyWhere((r) => r.uid === id);
    focusGrid();
  }

  /** The ids of the clusters a notice is about, as chips that move the cursor to their row. */
  const chips = (cs: readonly AdminCluster[]) => (
    <span class="cl-chips">
      <For each={cs}>
        {(c, i) => (
          <>
            <button type="button" tabindex="-1" class="cl-chip" title={`Go to ${c.id}`} onMouseDown={(e) => e.preventDefault()} onClick={() => goTo(c.id)}>
              {c.id}
            </button>
            <ClusterMark cluster={c} />
            {i() < cs.length - 1 ? "," : ""}
          </>
        )}
      </For>
    </span>
  );

  const more = () => (
    <button type="button" tabindex="-1" class="linklike" title="What the columns and terms mean (i)" onMouseDown={(e) => e.preventDefault()} onClick={() => act({ action: "clusterInfo" } as Binding)}>
      (i) more
    </button>
  );

  const toolbar = (): BarItem[] => [
    {
      key: "a",
      label: "add cluster",
      title: restricted() ? CONNECTION_ADMIN_ONLY : writable() ? "Add a remote cluster (a)" : `Cannot add: ${problem() || "the clusters cannot be saved here"}`,
      disabled: restricted() || !writable(),
      onClick: () => act({ action: "clusterAdd" } as Binding),
    },
    {
      key: "x",
      label: "access",
      title: writable() ? "Who may use the selected cluster, with which role (x)" : `Cannot change: ${problem() || "the clusters cannot be saved here"}`,
      disabled: !writable() || !cur(),
      onClick: () => act({ action: "clusterAccess" } as Binding),
    },
  ];

  createEffect(() =>
    env.setView({
      ctxs: isAdmin(env.me) ? ["global", "nav", "table", "clusters"] : ["global", "nav", "table"],
      labels: { select: "Open" },
      infos: { select: "Switch to this cluster and browse its resources. Available to any admin with access." },
      helpTitle: "Clusters",
      act,
      filter: { value: m.filter, set: m.setFilter, label: "Filter" },
    }),
  );

  const cellClass = (col: string, text: string, key: string): string | undefined => {
    if (col === "STATUS") return statusClass(text);
    if (col === "MODE") return modeClass(text);
    if (col === "RBAC") return rbacClass(text);
    if (col === "MARK" && text !== "") return `cl-markc ${lookClass(list().find((x) => x.id === key)?.color)}`.trimEnd();
    return undefined;
  };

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
            <div class="adm-toolbar">
              <Show when={isAdmin(env.me)} fallback={<span />}>
                <ToolbarActions label="Cluster actions" items={toolbar()} />
              </Show>
              <span class="role-hint">
                <button type="button" tabindex="-1" class="linklike" title="What the columns and terms mean (i)" onMouseDown={(e) => e.preventDefault()} onClick={() => act({ action: "clusterInfo" } as Binding)}>
                  ⓘ Columns (i)
                </button>
              </span>
              <p class="set-keyhint">? keys</p>
            </div>
            <Show when={list().filter((x) => x.rbacStale)} keyed>
              {(stale) => (
                <Show when={stale.length > 0}>
                  <div class="cl-warn cl-stale cl-note" role="status" aria-label="RBAC manifest out of date">
                    <span aria-hidden="true">⚠</span> {chips(stale)} <span>· RBAC manifest out of date — y view · apply with kubectl · mark applied</span> {more()}
                  </div>
                </Show>
              )}
            </Show>
            <Show when={list().filter((x) => x.mode === "shared")} keyed>
              {(shared) => (
                <Show when={shared.length > 0}>
                  <div class="cl-warn cl-shared cl-note" role="status" aria-label="Shared identity">
                    <span aria-hidden="true">ⓘ</span> {chips(shared)} <span>· shared identity — Kubernetes audits them as the kubeconfig, not per user</span> {more()}
                  </div>
                </Show>
              )}
            </Show>
          </>
        }
        // The last error of the row under the cursor: under the table, so the rows stay put as the
        // cursor moves on and off a cluster with an error.
        foot={
          <Show when={errorDetail(list().find((x) => x.id === m.selectedKey()))} keyed>
            {(d) => (
              <div class="cl-lasterr" role="status">
                {d}
              </div>
            )}
          </Show>
        }
        rowActions={(uid) => <RowActions label="Row actions" items={rowItems(uid)} />}
        onActivate={() => act({ action: "select" } as Binding)}
      />
      <Show when={dlg()} keyed>
        {(d) =>
          d.k === "info" ? (
            <GlossaryDialog title="Clusters: columns and terms" pages={CLUSTER_PAGES} start={d.page} onClose={close} />
          ) : d.k === "primary" ? (
            <PrimaryDialog kubeconfig={setting("kubeconfig")} context={setting("context")} managed={st.readOnly()} restricted={restricted()} onSave={savePrimary} onCancel={close} />
          ) : d.k === "promoted" ? (
            <PromotedLinksDialog
              links={d.links}
              onClose={() => {
                close();
                d.then?.();
              }}
            />
          ) : d.k === "access" ? (
            <AccessDialog cluster={d.cluster} restricted={restricted()} onSave={onAccessSave} onCancel={close} />
          ) : d.k === "look" ? (
            <LookDialog cluster={d.cluster} onSave={onLookSave} onCancel={close} />
          ) : d.k === "metrics" ? (
            <MetricsDialog cluster={d.cluster} load={() => getMetricsSource(d.cluster.id)} onSave={onMetricsSave} onTest={onMetricsTest} onClear={onMetricsClear} onCancel={close} />
          ) : d.k === "alerts" ? (
            <ClusterAlertsDialog cluster={d.cluster} onCancel={close} onFlash={env.flash} />
          ) : d.k === "sizing" ? (
            <ConfirmDialog
              title={d.sw.enabled ? "Turn right-sizing off" : "Turn right-sizing on"}
              confirmLabel={d.sw.enabled ? "Turn off" : "Turn on"}
              message={
                <>
                  <p>
                    Right-sizing is <b>{d.sw.enabled ? "on" : "off"}</b> ({d.sw.enabledSource === "web" ? "set here" : "the default of the deployment"}; the chart value is {d.sw.deploymentEnabled ? "on" : "off"}).
                  </p>
                  <p>
                    {d.sw.enabled
                      ? "Off: k9w stops sampling metrics-server and asking Prometheus for it, frees its memory, and hides :rightsizing and the assistant tool. The stored samples stay."
                      : "On: k9w samples metrics-server every minute (unless a Prometheus is set) and shows :rightsizing. The sampling needs the ClusterRole of the chart value rightsizing.enabled=true; without it the API server refuses the sampler (a Prometheus source needs none)."}
                  </p>
                  <p>It applies to every replica without a restart.</p>
                </>
              }
              onCancel={close}
              onConfirm={() => void doSizing(!d.sw.enabled)}
            />
          ) : d.k === "form" ? (
            <ClusterDialog cluster={d.cluster} restricted={restricted()} onTest={onTest} onSave={onSave} onCancel={close} onRbac={() => setRbac(d.cluster?.id ?? "")} />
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
      <Show when={editing()} keyed>
        {(id) => (
          // The list is re-read every minute: the modal follows the cluster.
          <Show when={list().find((x) => x.id === id)}>
            {(c) => (
              <EditModal
                title={`Edit cluster ${c().id}`}
                head={[
                  ["Name", visible(c().displayName)],
                  ["Server", visible(c().server)],
                  ["Mode", <span class={modeClass(modeText(c()))}>{modeText(c())}</span>],
                  ["Status", <span class={statusClass(c().status)}>{statusLabel(c().status)}</span>],
                  ["RBAC", <span class={rbacClass(rbacCell(c()))}>{rbacCell(c())}</span>],
                  ["Mark", c().label || c().color ? <ClusterMark cluster={c()} /> : "none (m sets one)"],
                ]}
                items={clusterItems(id)}
                note={!writable() ? `Read-only: ${problem() || "the clusters cannot be saved here"}.` : undefined}
                onClose={() => {
                  setEditing(null);
                  focusGrid();
                }}
              />
            )}
          </Show>
        )}
      </Show>
      <Show when={rbac() !== null}>
        <RbacDialog
          cluster={rbac() || undefined}
          stale={!!list().find((x) => x.id === rbac())?.rbacStale}
          shared={list().find((x) => x.id === rbac())?.mode === "shared"}
          onApplied={rbac() ? () => onApplied(rbac()!) : undefined}
          onFlash={env.flash}
          onCancel={() => setRbac(null)}
        />
      </Show>
    </>
  );
}
