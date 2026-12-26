// Admin > Clusters: the primary cluster and the remote clusters an admin added, as a k9s-style
// table (ID NAME MARK SERVER AUTH MODE STATUS VERSION NODES CPU MEM LATENCY ACCESS RBAC UPDATED LAST ERROR; the
// monitor's snapshot fills the middle ones). `e` (and each row's edit button) opens one tabbed
// "Edit cluster <id>" modal (General, Label & colour, Access, RBAC YAML, Metrics source, Right-sizing);
// `x`, `m`, `p`, `shift-r` and `y` open the modal directly on their tab. `a` adds a remote cluster,
// `t` tests, `ctrl-d` deletes, `i` explains the columns, Enter opens the cluster. Changes need a
// recent two-factor step-up (withStepUp); the table is re-read every minute, as the monitor checks.
// The primary cluster is the one k9w runs with: its General tab edits the kubeconfig and context
// settings (the settings store: summary, restart, confirm or roll back).

import { createEffect, createSignal, For, lazy, onCleanup, Show, Suspense, type JSX } from "solid-js";
import { adminRows, CONNECTION_ADMIN_ONLY } from "../access";
import {
  addCluster,
  ApiError,
  checkClusterAccess,
  clearMetricsSource,
  deleteCluster,
  resetClusterDebug,
  errorText,
  failedTest,
  getClusterAI,
  getClusterDebug,
  getClusterSizing,
  getMe,
  getMetricsSource,
  isAdmin,
  isSuperAdmin,
  listAdminClusters,
  markRbacApplied,
  putClusterAI,
  putClusterAccess,
  putClusterDebug,
  putClusterSizing,
  putMetricsSource,
  testClusterDebug,
  testMetricsSource,
  testNewCluster,
  testStoredCluster,
  updateCluster,
  type AccessEntry,
  type AdminCluster,
  type ClusterAIBody,
  type ClusterAIView,
  type ClusterDebugBody,
  type ClusterDebugTestResult,
  type ClusterDebugView,
  type ClusterTest,
  type MetricsBody,
  type MetricsTest,
  type PromotedLink,
} from "../api";
import { getClusterTraffic, putClusterTraffic, type TrafficAdmin, type TrafficAdminSource } from "../traffic";
import { getClusterSecurity, putClusterSecurity, type SecurityAdmin } from "../security";
import { withStepUp } from "../auth/stepup";
import { RowActions, ToolbarActions, type BarItem } from "../components/AdminBar";
import { PromotedLinksDialog } from "../components/AccountDialogs";
import { ClusterDialog, type SaveFailure } from "../components/ClusterDialog";
import { ClusterEditModal, type ClusterEditSavedEvent } from "../components/ClusterEditModal";
import { CLUSTER_EDIT_TABS, generalBody, saveFlashText, type ClusterEditExtraTab, type ClusterEditTabId } from "../components/clusterEdit";
import { ConfirmDialog } from "../components/Dialogs";
import type { PrimaryValues } from "../components/PrimaryDialog";
import { RbacDialog } from "../components/RbacDialog";
import { CLUSTER_COLS, alertClass, clusterBody, clusterRows, errorDetail, errorRecovered, lookClass, modeClass, notifyClustersChanged, rbacClass, statusClass, takeClusterEditPreset, testSummary, type ClusterForm, type Look } from "../clusters";
import { ClusterMark } from "../components/ClusterMark";
import { columnUnderMouse, GlossaryDialog } from "../components/GlossaryDialog";
import { CLUSTER_PAGES, pageOfColumn } from "../glossary";
import { listAlertsOverview, type ClusterAlertSummary } from "./alerts/api";
import type { ClusterAlertsPanelHandle } from "./alerts/ClusterAlertsPanel";
import type { Binding } from "../keys";
import { adminRoute } from "../admin";
import { presetSettingFocus } from "../adminSettings";
import { DEFAULT_ROUTE } from "../router";
import { createTableModel } from "../table/model";
import { useEnv } from "./env";
import type { SettingsStore } from "./settingsStore";
import { focusGrid, tableKeys, TableFrame } from "./TableView";

const REFRESH_MS = 60_000;

const LazyClusterAlertsPanel = lazy(() => import("./alerts/ClusterAlertsPanel"));

const TAB_LABELS: Partial<Record<ClusterEditTabId, string>> = {
  ...Object.fromEntries(CLUSTER_EDIT_TABS.map((t) => [t.id, t.label])),
  look: "Label & colour",
  rightsizing: "Right-sizing",
  traffic: "Traffic map",
  security: "Security check",
  ai: "AI Assistant",
  alerts: "Alerts",
};

type Dlg =
  | { k: "info"; page: number }
  | { k: "add" }
  | { k: "edit"; cluster: AdminCluster; tab: ClusterEditTabId }
  | { k: "confirm"; id: string };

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
  const [alertsMap, setAlertsMap] = createSignal<ReadonlyMap<string, ClusterAlertSummary>>(new Map());
  const [writable, setWritable] = createSignal(true);
  const [problem, setProblem] = createSignal("");
  const [dlg, setDlg] = createSignal<Dlg | null>(null);
  const [alertsDirty, setAlertsDirty] = createSignal(false);
  let alertsHandle: ClusterAlertsPanelHandle | undefined;
  // New password links after an access save promoted unenrolled accounts (stacks over the edit modal on partial save).
  const [promoted, setPromoted] = createSignal<{ links: PromotedLink[]; then?: () => void } | null>(null);
  // The standalone generic RBAC manifest dialog (opened from Add cluster, or `y` on an empty table).
  const [rbac, setRbac] = createSignal(false);
  let alive = true;
  let inflight = false;
  let reread = false;
  let first = true;

  function rebuild() {
    const uid = m.selectedKey();
    // Not in a batch: the cols frame must empty the grid before the rows come.
    m.apply({ id: "", t: "cols", cols: CLUSTER_COLS });
    m.apply({ id: "", t: "rows", rows: clusterRows(list(), Date.now(), alertsMap()) });
    if (uid !== undefined) m.selectKeyWhere((row) => row.uid === uid);
  }

  function load(background = true) {
    if (!isAdmin(env.me)) return;
    if (inflight) {
      if (!background) reread = true;
      return;
    }
    inflight = true;
    listAlertsOverview({ background })
      .then((ov) => {
        if (!alive || !ov) return;
        setAlertsMap(new Map(ov.clusters.map((a) => [a.cluster, a])));
        if (!first) rebuild();
      })
      .catch(() => {});
    listAdminClusters({ background })
      .then((r) => {
        if (!alive) return;
        setList(r.clusters);
        setWritable(r.writable);
        setProblem(r.storeProblem ?? "");
        setErr(null);
        rebuild();
        // A reload asked for after a change: the header and the picker read the clusters too.
        if (!background && !first) notifyClustersChanged();
        first = false;
        const preset = takeClusterEditPreset();
        if (preset) {
          const hit = (preset.clusterId ? r.clusters.find((c) => c.id === preset.clusterId) : undefined) ?? r.clusters.find((c) => c.primary) ?? r.clusters[0];
          if (hit) setDlg({ k: "edit", cluster: hit, tab: preset.tab });
        }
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

  /** The cluster under the cursor, unless it is the primary one (the primary cluster cannot be deleted). */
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

  function openEdit(cluster: AdminCluster, tab: ClusterEditTabId) {
    setAlertsDirty(false);
    alertsHandle = undefined;
    setDlg({ k: "edit", cluster, tab });
  }

  function alertsTabFor(cluster: AdminCluster): ClusterEditExtraTab {
    return {
      id: "alerts",
      label: "Alerts",
      shortcut: "n",
      dirty: alertsDirty,
      shortcuts: [
        ["j / k / ↑ / ↓", "Move row cursor"],
        ["g / G", "First / last row"],
        ["Enter / Space", "Toggle or edit focused row"],
        ["u", "Undo focused row's change"],
        ["R", "Reset focused row to default"],
        ["l", "Generate link code (super-admin)"],
        ["U", "Unlink focused channel (super-admin)"],
        ["t", "Send test alert to configured channels"],
        ["r", "Refresh status and delivery log"],
        ["x", "Toggle clear bot token (applied on Save; super-admin)"],
      ],
      save: () => alertsHandle?.save() ?? Promise.resolve(null),
      discard: () => {
        alertsHandle?.discard();
        setAlertsDirty(false);
      },
      render: () => (
        <Suspense fallback={<div class="cl-note">Loading alert settings…</div>}>
          <LazyClusterAlertsPanel
            cluster={list().find((x) => x.id === cluster.id) ?? cluster}
            embedded
            onChanged={() => load(false)}
            onFlash={env.flash}
            onDirtyChange={setAlertsDirty}
            onOpenSetting={
              isSuperAdmin(env.me)
                ? (key) => {
                    close();
                    presetSettingFocus(key);
                    env.router.navigate(adminRoute("server"));
                  }
                : undefined
            }
            ref={(api) => (alertsHandle = api)}
          />
        </Suspense>
      ),
    };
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
        if (canWrite("add cluster")) setDlg({ k: "add" });
        return;
      case "clusterEdit":
        if ((c = cur())) openEdit(c, "general");
        return;
      case "clusterAccess":
        if ((c = cur())) openEdit(c, "access");
        return;
      case "clusterLook":
        if ((c = cur())) openEdit(c, "look");
        return;
      case "clusterSizing":
        if (restricted()) return void env.flash("right-sizing on or off: only members of k9w:super-admin can switch it", "warn");
        if ((c = cur() ?? list()[0])) openEdit(c, "rightsizing");
        return;
      case "clusterMetrics":
        if ((c = cur())) openEdit(c, "metrics");
        return;
      case "clusterAlerts":
        if ((c = cur())) openEdit(c, "alerts");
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
        if ((c = cur())) openEdit(c, "rbac");
        else setRbac(true);
        return;
      case "clusterDelete": {
        if (!canWrite("delete cluster") || !(c = target("delete"))) return;
        if (c.managed) return void env.flash(`delete cluster: ${c.id} is managed by --clusters-config (Helm clusters.remote); remove it in your Helm values`, "warn");
        if (noDelete(c)) return void env.flash(`delete cluster: ${c.id}: ${CONNECTION_ADMIN_ONLY}`, "warn");
        return setDlg({ k: "confirm", id: c.id });
      }
      case "select":
        if ((c = cur())) open(c);
        return;
    }
  }

  // ---- Add cluster dialog callbacks ----

  async function onAddTest(f: ClusterForm): Promise<ClusterTest> {
    const body = clusterBody(f, false, false);
    delete body.id;
    return withStepUp(() => testNewCluster(body));
  }

  async function onAddSave(f: ClusterForm, force: boolean): Promise<SaveFailure | null> {
    const body = clusterBody(f, false, force);
    try {
      const r = await withStepUp(() => addCluster(body));
      close();
      env.flash(`cluster ${r.cluster.id} added: :ctx ${r.cluster.id} opens it`, "ok");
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

  // ---- Unified Edit cluster modal callbacks ----

  async function onEditTest(id: string, f: ClusterForm | null): Promise<ClusterTest> {
    if (f === null) return withStepUp(() => testStoredCluster(id));
    const body = generalBody(f, false, false);
    delete body.id;
    return withStepUp(() => testStoredCluster(id, body));
  }

  async function onEditSaveGeneral(id: string, f: ClusterForm, force: boolean): Promise<SaveFailure | null> {
    const body = generalBody(f, restricted(), force);
    try {
      await withStepUp(() => updateCluster(id, body));
      return null;
    } catch (e) {
      const t = failedTest(e);
      if (t) return { text: errorText(e).replace(/^\d+ /, ""), test: t };
      if (e instanceof ApiError) {
        if (e.code === "invalid_cluster") return { text: e.message };
        if (e.code === "stepup_required") return { text: "cancelled: saving needs a two-factor verification" };
      }
      return { text: errorText(e).replace(/^\d+ /, "") };
    }
  }

  async function onEditSaveAccess(id: string, access: AccessEntry[]): Promise<{ error?: string; rbacStale?: boolean; promoted?: PromotedLink[] }> {
    try {
      const r = await withStepUp(() => putClusterAccess(id, access));
      return { rbacStale: r.cluster.rbacStale, promoted: r.promoted };
    } catch (e) {
      if (e instanceof ApiError && e.code === "stepup_required") return { error: "cancelled: saving needs a two-factor verification" };
      return { error: errorText(e).replace(/^\d+ /, "") };
    }
  }

  async function onEditSaveLook(id: string, look: Look): Promise<string | null> {
    try {
      await withStepUp(() => updateCluster(id, look));
      return null;
    } catch (e) {
      if (e instanceof ApiError && e.code === "stepup_required") return "cancelled: saving needs a two-factor verification";
      return errorText(e).replace(/^\d+ /, "");
    }
  }

  async function onEditSaveMetrics(id: string, body: MetricsBody): Promise<string | null> {
    try {
      await withStepUp(() => putMetricsSource(id, body));
      return null;
    } catch (e) {
      if (e instanceof ApiError && e.code === "stepup_required") return "cancelled: saving needs a two-factor verification";
      return errorText(e).replace(/^\d+ /, "");
    }
  }

  async function onEditTestMetrics(id: string, body: MetricsBody | null): Promise<MetricsTest> {
    if (!body) return withStepUp(() => testMetricsSource(id));
    const { secret, ...config } = body;
    return withStepUp(() => testMetricsSource(id, { config, secret }));
  }

  async function onEditClearMetrics(id: string): Promise<string | null> {
    try {
      await withStepUp(() => clearMetricsSource(id));
      return null;
    } catch (e) {
      if (e instanceof ApiError && e.code === "stepup_required") return "cancelled: removing needs a two-factor verification";
      return errorText(e).replace(/^\d+ /, "");
    }
  }

  async function onEditSaveSizing(id: string, enabled: boolean): Promise<{ enabled?: boolean; error?: string }> {
    try {
      const v = await withStepUp(() => putClusterSizing(id, enabled));
      return { enabled: v.enabled };
    } catch (e) {
      if (e instanceof ApiError && e.code === "stepup_required") return { error: "cancelled: saving needs a two-factor verification" };
      return { error: errorText(e).replace(/^\d+ /, "") };
    }
  }

  async function onEditSaveTraffic(
    id: string,
    body: { enabled?: boolean; source?: TrafficAdminSource },
  ): Promise<{ view?: TrafficAdmin; error?: string }> {
    try {
      const view = await withStepUp(() => putClusterTraffic(id, body));
      return { view };
    } catch (e) {
      if (e instanceof ApiError && e.code === "stepup_required") return { error: "cancelled: saving needs a two-factor verification" };
      return { error: errorText(e).replace(/^\d+ /, "") };
    }
  }

  async function onEditSaveSecurity(
    id: string,
    body: { enabled: boolean },
  ): Promise<{ view?: SecurityAdmin; error?: string }> {
    try {
      const view = await withStepUp(() => putClusterSecurity(id, body));
      return { view };
    } catch (e) {
      if (e instanceof ApiError && e.code === "stepup_required") return { error: "cancelled: saving needs a two-factor verification" };
      return { error: errorText(e).replace(/^\d+ /, "") };
    }
  }

  async function onEditSaveAI(id: string, body: ClusterAIBody): Promise<{ view?: ClusterAIView; error?: string }> {
    try {
      const view = await withStepUp(() => putClusterAI(id, body));
      return { view };
    } catch (e) {
      if (e instanceof ApiError && e.code === "stepup_required") return { error: "cancelled: saving needs a two-factor verification" };
      return { error: errorText(e).replace(/^\d+ /, "") };
    }
  }

  async function onEditSaveDebug(id: string, body: ClusterDebugBody): Promise<{ view?: ClusterDebugView; error?: string }> {
    try {
      const view = await withStepUp(() => putClusterDebug(id, body));
      return { view };
    } catch (e) {
      if (e instanceof ApiError && e.code === "stepup_required") return { error: "cancelled: saving needs a two-factor verification" };
      return { error: errorText(e).replace(/^\d+ /, "") };
    }
  }

  async function onEditResetDebug(id: string): Promise<{ view?: ClusterDebugView; error?: string }> {
    try {
      const res = await withStepUp(() => resetClusterDebug(id));
      const view = res ?? (await getClusterDebug(id));
      return { view };
    } catch (e) {
      if (e instanceof ApiError && e.code === "stepup_required") return { error: "cancelled: saving needs a two-factor verification" };
      return { error: errorText(e).replace(/^\d+ /, "") };
    }
  }

  async function onEditTestDebug(id: string, nodeNamespace?: string): Promise<ClusterDebugTestResult> {
    return withStepUp(() => testClusterDebug(id, nodeNamespace));
  }

  function onEditSaved(cluster: AdminCluster, ev: ClusterEditSavedEvent) {
    load(false);
    if (ev.saved.includes("ai")) {
      void import("../ai/store").then((m) => m.refreshAiInfo());
    }
    if (ev.saved.includes("debug") || ev.saved.includes("traffic") || ev.saved.includes("security")) {
      void getMe({ background: true, cluster: cluster.id }).catch(() => {});
    }
    if (ev.saved.length > 0) {
      const msg = saveFlashText(cluster.id, ev.saved, TAB_LABELS, {
        rbacStale: ev.rbacStale,
        sizingEnabled: ev.sizingEnabled,
        trafficEnabled: ev.trafficEnabled,
        securityEnabled: ev.securityEnabled,
        metricsCleared: ev.metricsCleared,
      });
      env.flash(msg.text, msg.kind);
    }
    if (ev.promoted?.length) {
      const then =
        ev.allDone && ev.rbacStale && !restricted() && !ev.primaryPending
          ? () => {
              const latest = list().find((x) => x.id === cluster.id) ?? cluster;
              openEdit({ ...latest, rbacStale: true }, "rbac");
            }
          : undefined;
      setPromoted({ links: ev.promoted, then });
    }
  }

  /** The manifest was applied on the cluster: remember it, so it stops being out of date. */
  async function onApplied(id: string): Promise<boolean> {
    try {
      await withStepUp(() => markRbacApplied(id));
      env.flash(`${id}: the RBAC manifest is recorded as applied`, "ok");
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
      env.flash(`cluster ${id} deleted`, "ok");
    } catch (e) {
      env.flash(adminError("delete", e), "err");
    }
    load(false);
  }

  // ---- the mouse: row edit button & toolbar ----

  /** The button of one row: edit, which opens the unified tabbed Edit cluster modal. */
  function rowItems(uid: string): BarItem[] {
    if (!isAdmin(env.me)) return [];
    const c = list().find((x) => x.id === uid);
    if (!c) return [];
    return [
      {
        label: "edit",
        title: `Edit cluster ${uid} (e)`,
        onClick: () => {
          m.selectKeyWhere((r) => r.uid === uid);
          openEdit(c, "general");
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
    if (col === "ALERTS") return alertClass(text);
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
            </div>
          </>
        }
        // Under the table, so the clusters come first and the rows stay put: the last error of the
        // row under the cursor, then the notices (RBAC manifests out of date, shared identity).
        foot={
          <>
            <Show when={errorDetail(list().find((x) => x.id === m.selectedKey()))} keyed>
              {(d) => (
                <div class="cl-lasterr" classList={{ "cl-lasterr-old": errorRecovered(list().find((x) => x.id === m.selectedKey())) }} role="status">
                  {d}
                </div>
              )}
            </Show>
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
        rowActions={(uid) => <RowActions label="Row actions" items={rowItems(uid)} />}
        onActivate={() => act({ action: "select" } as Binding)}
      />
      <Show when={dlg()} keyed>
        {(d) =>
          d.k === "info" ? (
            <GlossaryDialog title="Clusters: columns and terms" pages={CLUSTER_PAGES} start={d.page} onClose={close} />
          ) : d.k === "add" ? (
            <ClusterDialog restricted={restricted()} onTest={onAddTest} onSave={onAddSave} onCancel={close} onRbac={() => setRbac(true)} />
          ) : d.k === "edit" ? (
            <ClusterEditModal
              cluster={list().find((x) => x.id === d.cluster.id) ?? d.cluster}
              initialTab={d.tab}
              restricted={restricted()}
              writable={writable()}
              storeProblem={problem()}
              kubeconfig={setting("kubeconfig")}
              context={setting("context")}
              settingsLoading={!restricted() && !st.state()}
              managed={st.readOnly()}
              inCluster={!!env.me.inCluster}
              extraTabs={[alertsTabFor(d.cluster)]}
              onTestCluster={(f) => onEditTest(d.cluster.id, f)}
              onSaveGeneral={(f, force) => onEditSaveGeneral(d.cluster.id, f, force)}
              onSavePrimary={savePrimary}
              onSaveAccess={(access) => onEditSaveAccess(d.cluster.id, access)}
              onCheckAccess={(refresh) => checkClusterAccess(d.cluster.id, { refresh })}
              onSaveLook={(look) => onEditSaveLook(d.cluster.id, look)}
              onLoadMetrics={() => getMetricsSource(d.cluster.id)}
              onSaveMetrics={(body) => onEditSaveMetrics(d.cluster.id, body)}
              onTestMetrics={(body) => onEditTestMetrics(d.cluster.id, body)}
              onClearMetrics={() => onEditClearMetrics(d.cluster.id)}
              onLoadSizing={() => getClusterSizing(d.cluster.id)}
              onSaveSizing={(en) => onEditSaveSizing(d.cluster.id, en)}
              onLoadTraffic={() => getClusterTraffic(d.cluster.id)}
              onSaveTraffic={(body) => onEditSaveTraffic(d.cluster.id, body)}
              onLoadSecurity={() => getClusterSecurity(d.cluster.id)}
              onSaveSecurity={(body) => onEditSaveSecurity(d.cluster.id, body)}
              onLoadAI={() => getClusterAI(d.cluster.id)}
              onSaveAI={(body) => onEditSaveAI(d.cluster.id, body)}
              onLoadDebug={() => getClusterDebug(d.cluster.id)}
              onSaveDebug={(body) => onEditSaveDebug(d.cluster.id, body)}
              onResetDebug={() => onEditResetDebug(d.cluster.id)}
              onTestDebug={(ns) => onEditTestDebug(d.cluster.id, ns)}
              onOpenSetting={
                isSuperAdmin(env.me)
                  ? (key) => {
                      close();
                      presetSettingFocus(key);
                      env.router.navigate(adminRoute("server"));
                    }
                  : undefined
              }
              onMarkRbacApplied={() => onApplied(d.cluster.id)}
              onSaved={(ev) => onEditSaved(d.cluster, ev)}
              onFlash={env.flash}
              onClose={close}
            />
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
      <Show when={promoted()} keyed>
        {(p) => (
          <PromotedLinksDialog
            links={p.links}
            onClose={() => {
              setPromoted(null);
              if (p.then) p.then();
              else if (!dlg()) focusGrid();
            }}
          />
        )}
      </Show>
      <Show when={rbac()}>
        <RbacDialog onFlash={env.flash} onCancel={() => setRbac(false)} />
      </Show>
    </>
  );
}
