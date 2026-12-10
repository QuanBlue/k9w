// Unified tabbed "Edit cluster <id>" modal (Admin > Clusters): folds General (name & connection,
// or primary kubeconfig/context), Label & colour, Access, RBAC YAML, Metrics source, Right-sizing
// (plus any pluggable extra tabs, such as per-cluster Alerts) into one viewport-fitted modal with a
// single Save/Discard footer.
//
// Keys inside the modal (when not typing in a field):
// - 1..n: switch directly to tab 1..n
// - [ / ]: previous / next tab (ArrowLeft / ArrowRight also switch when focused on a tab)
// - s: Save all changed tabs in a safe order
// - d: Discard all unsaved changes across tabs
// - Esc (or click backdrop): close, asking first when any tab has unsaved changes
// - On the RBAC YAML tab: j/k, arrows, PgUp/PgDn, g/G, Home/End, Ctrl-f/b, Space scroll the manifest.

import { createEffect, createMemo, createSignal, For, Index, on, onMount, Show, type JSX } from "solid-js";
import {
  ADMIN_GROUP,
  ADMIN_ROWS_ONLY,
  adminRows,
  ALL_ROLES,
  allNamespacesRow,
  ceilingProblem,
  cleanTable,
  CONNECTION_ADMIN_ONLY,
  effective,
  grantsClusterAdmin,
  nameProblem,
  nsProblem,
  ROLE_NOTE,
  roleName,
  tableProblem,
} from "../access";
import { MANAGED_SETTINGS_TEXT } from "../adminSettings";
import {
  errorText,
  getNamespaces,
  listGroups,
  listUsers,
  type AccessEntry,
  type AdminCluster,
  type ClusterTest,
  type MetricsBody,
  type MetricsStored,
  type MetricsTest,
  type MetricsView,
  type PromotedLink,
  type SettingInfo,
  type SizingSwitch,
} from "../api";
import {
  ceilingText,
  labelProblem,
  LOOK_COLORS,
  SHARED_AUDIT_NOTE,
  SHARED_IDENTITY,
  splitFieldError,
  type AuthMode,
  type ClusterForm,
  type FormField,
  type Look,
} from "../clusters";
import { isDirty } from "../dirty";
import { isTypingTarget } from "../keys";
import { parseKubeconfig } from "../kubeconfig";
import {
  emptyMetricsForm,
  METRICS_AUTHS,
  METRICS_KINDS,
  metricsBody,
  metricsForm,
  metricsProblem,
  metricsSourceText,
  metricsTestSummary,
  type MetricsForm,
} from "../metrics";
import type { SaveFailure } from "./ClusterDialog";
import { ClusterMark } from "./ClusterMark";
import {
  dirtyStatusText,
  generalFormOf,
  generalProblems,
  initialTabFor,
  partialSaveSummary,
  resolveTabId,
  saveOrderFor,
  stepTab,
  tabIndexFromKey,
  visibleTabsFor,
  type ClusterEditExtraTab,
  type ClusterEditTabId,
} from "./clusterEdit";
import { Modal, useDiscardGuard } from "./Dialogs";
import { Hints } from "./MenuBox";
import type { PrimaryValues } from "./PrimaryDialog";
import { RbacBody, scrollRbacKey, type RbacActs } from "./RbacDialog";
import { Combobox, Select } from "./Select";
import { ShortcutsModal } from "./ShortcutsModal";

interface AccessRow {
  subject: "user" | "group";
  name: string;
  role: AccessEntry["role"];
  namespaces: string[];
  none: boolean;
  draft: string;
}

const rowOf = (e: AccessEntry): AccessRow => ({
  subject: e.subject,
  name: e.name,
  role: e.role as AccessRow["role"],
  namespaces: [...e.namespaces],
  none: !!e.none,
  draft: "",
});

const entriesOf = (rows: readonly AccessRow[]): AccessEntry[] =>
  cleanTable(
    rows.map((r) => ({
      subject: r.subject,
      name: r.name,
      role: r.role,
      namespaces: r.draft.trim() ? [...r.namespaces, r.draft.trim()] : r.namespaces,
      none: r.none && !r.draft.trim(),
    })),
  );

const SUBJECTS = ["user", "group"];
const isAdminRow = (r: AccessRow) => r.subject === "group" && r.name.trim() === ADMIN_GROUP;
const wholeCluster = (role: AccessRow["role"]) => role === "custom" || role === "cluster-admin";

const AUTH_MODES: { id: AuthMode; label: string; note: string }[] = [
  { id: "kubeconfig", label: "kubeconfig", note: "paste a kubeconfig; its chosen context is used" },
  { id: "token", label: "token", note: "API server URL, CA and a bearer token" },
  { id: "clientCert", label: "client certificate", note: "API server URL, CA, certificate and key" },
];

const KEEP = "unchanged, leave empty to keep";

export interface ClusterEditSavedEvent {
  saved: ClusterEditTabId[];
  allDone: boolean;
  rbacStale?: boolean;
  promoted?: PromotedLink[];
  sizingEnabled?: boolean;
  metricsCleared?: boolean;
  primaryPending?: PrimaryValues;
}

export interface ClusterEditModalProps {
  cluster: AdminCluster;
  /** Which tab to open on (falls back to General if hidden for this role). */
  initialTab?: ClusterEditTabId;
  /** The caller is a k9w cluster admin, not in k9w:super-admin. */
  restricted?: boolean;
  /** Whether the clusters store is writable. */
  writable: boolean;
  /** Reason the clusters store is read-only, when !writable. */
  storeProblem?: string;
  /** Primary cluster settings (only relevant when cluster.primary). */
  kubeconfig?: SettingInfo;
  context?: SettingInfo;
  /** True while the settings store is still loading (super-admin on primary). */
  settingsLoading?: boolean;
  /** True when the Helm chart owns the settings (primary cluster). */
  managed?: boolean;
  /** Optional pluggable extra tabs (e.g. per-cluster Alerts). */
  extraTabs?: readonly ClusterEditExtraTab[];

  onTestCluster: (f: ClusterForm | null) => Promise<ClusterTest>;
  onSaveGeneral: (f: ClusterForm, force: boolean) => Promise<SaveFailure | null>;
  onSavePrimary: (v: PrimaryValues) => void;
  onSaveAccess: (access: AccessEntry[]) => Promise<{ error?: string; rbacStale?: boolean; promoted?: PromotedLink[] }>;
  onSaveLook: (look: Look) => Promise<string | null>;
  onLoadMetrics: () => Promise<MetricsView>;
  onSaveMetrics: (body: MetricsBody) => Promise<string | null>;
  onTestMetrics: (body: MetricsBody) => Promise<MetricsTest>;
  onClearMetrics: () => Promise<string | null>;
  onLoadSizing: () => Promise<SizingSwitch>;
  onSaveSizing: (enabled: boolean) => Promise<{ enabled?: boolean; error?: string }>;
  onMarkRbacApplied: () => Promise<boolean>;
  onSaved: (ev: ClusterEditSavedEvent) => void;
  onFlash?: (text: string, kind?: "info" | "warn" | "err") => void;
  onClose: () => void;
}

export function ClusterEditModal(props: ClusterEditModalProps): JSX.Element {
  const restricted = () => !!props.restricted;
  const primary = () => !!props.cluster.primary;
  const writable = () => props.writable;
  const configManaged = () => !primary() && !!props.cluster.managed;
  const clusterEditable = () => writable() && !configManaged();

  const tabs = createMemo(() => visibleTabsFor(props.cluster, restricted(), props.extraTabs));
  const [active, setActive] = createSignal<ClusterEditTabId>(initialTabFor(tabs(), props.initialTab, restricted()));
  const [busy, setBusy] = createSignal(false);
  const [showKeys, setShowKeys] = createSignal(false);
  const [saveSummary, setSaveSummary] = createSignal("");
  const [extraErrs, setExtraErrs] = createSignal<Partial<Record<ClusterEditTabId, string>>>({});
  const [visitedExtra, setVisitedExtra] = createSignal<Partial<Record<ClusterEditTabId, boolean>>>(
    props.initialTab ? { [props.initialTab]: true } : {},
  );
  createEffect(() => {
    const id = active();
    if (props.extraTabs?.some((t) => t.id === id) && !visitedExtra()[id]) {
      setVisitedExtra((v) => ({ ...v, [id]: true }));
    }
  });

  const tabBtns: (HTMLButtonElement | undefined)[] = [];
  let rbacBox: HTMLDivElement | undefined;
  let lookSectionEl: HTMLDivElement | undefined;
  let rbacSectionEl: HTMLDivElement | undefined;
  // Access tab's RBAC Copy / Download / Applied, drawn in the save bar so the modal has one bottom row.
  const [rbacActs, setRbacActs] = createSignal<RbacActs>();
  let rootEl!: HTMLDivElement;

  // ---- Tab 1: General (remote cluster) ----
  const [genInit, setGenInit] = createSignal<ClusterForm>(generalFormOf(props.cluster));
  const [genForm, setGenForm] = createSignal<ClusterForm>(generalFormOf(props.cluster));
  const [genErrs, setGenErrs] = createSignal<Partial<Record<FormField, string>>>({});
  const [genGeneralErr, setGenGeneralErr] = createSignal("");
  const [genTest, setGenTest] = createSignal<ClusterTest | null>(null);
  const [genUnreachable, setGenUnreachable] = createSignal(false);
  const [genTesting, setGenTesting] = createSignal(false);
  const [genEditCreds, setGenEditCreds] = createSignal<Record<string, boolean>>({});
  const genCredStored = (k: "kubeconfig" | "token" | "clientCert" | "clientKey") =>
    k === "kubeconfig"
      ? !!props.cluster.fromKubeconfig
      : k === "token"
        ? !props.cluster.fromKubeconfig && props.cluster.authKind === "token"
        : !props.cluster.fromKubeconfig && props.cluster.authKind === "clientCert";

  const setGen = <K extends keyof ClusterForm>(k: K, v: ClusterForm[K]) => {
    setGenForm((x) => ({ ...x, [k]: v }));
    if (genErrs()[k as FormField]) setGenErrs((e) => ({ ...e, [k]: undefined }));
    setGenGeneralErr("");
    setGenUnreachable(false);
    setSaveSummary("");
  };

  const kcInfo = createMemo(() => parseKubeconfig(genForm().kubeconfig));
  const kcContexts = () => kcInfo()?.contexts ?? [];
  createEffect(
    on(kcInfo, (i) => {
      if (!i || i.contexts.length === 0) return;
      if (!i.contexts.includes(genForm().context)) {
        setGen("context", i.current && i.contexts.includes(i.current) ? i.current : i.contexts[0]!);
      }
    }),
  );

  // ---- Tab 1: General (primary cluster) ----
  const [primInit, setPrimInit] = createSignal<PrimaryValues>({
    kubeconfig: props.kubeconfig?.value ?? "",
    context: props.context?.value ?? "",
  });
  const [primKc, setPrimKc] = createSignal(props.kubeconfig?.value ?? "");
  const [primCtx, setPrimCtx] = createSignal(props.context?.value ?? "");
  const [primTouched, setPrimTouched] = createSignal(false);
  const [primErr, setPrimErr] = createSignal("");

  createEffect(() => {
    const k = props.kubeconfig?.value ?? "";
    const c = props.context?.value ?? "";
    if (!primTouched()) {
      setPrimInit({ kubeconfig: k, context: c });
      setPrimKc(k);
      setPrimCtx(c);
    }
  });

  const fromSource = (s?: SettingInfo) =>
    s ? `from ${s.source === "default" ? "the default" : s.source === "env" ? "the environment" : s.source === "flag" ? "a flag" : "this page"}` : "";

  const genConnDirty = createMemo(() => {
    if (primary()) {
      if (props.managed || restricted() || props.settingsLoading) return false;
      return primKc().trim() !== primInit().kubeconfig.trim() || primCtx().trim() !== primInit().context.trim();
    }
    if (!clusterEditable()) return false;
    return isDirty(genInit(), genForm());
  });

  // ---- Tab 2: Access ----
  const makeInitialAccess = (list: readonly AccessEntry[] | undefined) => {
    const initialRows = effective(list).map(rowOf);
    const fixedSet = new WeakSet<AccessRow>(restricted() ? initialRows.filter((r) => grantsClusterAdmin(entriesOf([r])[0]!)) : []);
    const beforeSet = new Set(entriesOf(initialRows).map((e) => JSON.stringify(e)));
    return { initialRows, fixedSet, beforeSet, json: JSON.stringify(entriesOf(initialRows)) };
  };
  let acBase: readonly AccessEntry[] | undefined = props.cluster.access;
  const acStart = makeInitialAccess(acBase);
  const [acRows, setAcRows] = createSignal<AccessRow[]>(acStart.initialRows);
  const [acEditing, setAcEditing] = createSignal<Record<number, boolean>>({});
  const [acInitJson, setAcInitJson] = createSignal(acStart.json);
  let acFixed = acStart.fixedSet;
  let acBefore = acStart.beforeSet;
  const [acUsers, setAcUsers] = createSignal<string[]>([]);
  const [acGroups, setAcGroups] = createSignal<string[]>([]);
  const [acSpaces, setAcSpaces] = createSignal<string[]>([]);
  const [acErr, setAcErr] = createSignal("");
  let acHintsLoaded = false;

  const shared = () => props.cluster.mode === "shared";
  const ceiling = () => (shared() ? props.cluster.ceiling : undefined);
  const acRefused = () => restricted() && adminRows(entriesOf(acRows())) !== adminRows(acBase);

  const acOver = (i: number): string => {
    if (!shared()) return "";
    const e = entriesOf([acRows()[i]!])[0]!;
    return ceilingProblem(ceiling(), e.role, e.namespaces, e.none);
  };

  const acRoleOptions = (i: number, list: readonly AccessEntry["role"][]) =>
    list.map((x) => {
      const r = acRows()[i]!;
      const ns = r.draft.trim() ? [...r.namespaces, r.draft.trim()] : r.namespaces;
      const why = shared() ? ceilingProblem(ceiling(), x, x === "cluster-admin" ? [] : ns, x !== "cluster-admin" && r.none && ns.length === 0) : "";
      return { value: x, label: roleName(x), disabled: why !== "", note: why || undefined };
    });

  const acPatch = (i: number, p: Partial<AccessRow>) => {
    setAcErr("");
    setSaveSummary("");
    setAcRows((rs) => rs.map((r, j) => (j === i ? { ...r, ...p } : r)));
  };
  const acAddRow = () => {
    setAcErr("");
    setSaveSummary("");
    const idx = acRows().length;
    setAcRows((rs) => [...rs, { subject: "user", name: "", role: "viewer", namespaces: [], none: true, draft: "" }]);
    setAcEditing((p) => ({ ...p, [idx]: true }));
    queueMicrotask(() => document.querySelectorAll<HTMLInputElement>(".ac-name").forEach((el, k, all) => k === all.length - 1 && el.focus()));
  };
  const acRemove = (i: number) => {
    setAcErr("");
    setSaveSummary("");
    setAcRows((rs) => rs.filter((_, j) => j !== i));
    setAcEditing((prev) => {
      const next: Record<number, boolean> = {};
      for (const [k, v] of Object.entries(prev)) {
        const n = Number(k);
        if (n < i) next[n] = v;
        else if (n > i) next[n - 1] = v;
      }
      return next;
    });
  };
  const acCommit = (i: number) => {
    const r = acRows()[i];
    const v = r?.draft.trim() ?? "";
    if (!r || v === "") return;
    const p = nsProblem(v);
    if (p) return setAcErr(`namespace "${v}": ${p}`);
    acPatch(i, { namespaces: r.namespaces.includes(v) ? r.namespaces : [...r.namespaces, v], none: false, draft: "" });
  };
  const acLastAdmin = (i: number) => isAdminRow(acRows()[i]!) && acRows().filter(isAdminRow).length === 1;
  const acWide = () => entriesOf(acRows()).filter((e) => e.name !== "" && allNamespacesRow(e));

  const accessDirty = createMemo(() => clusterEditable() && JSON.stringify(entriesOf(acRows())) !== acInitJson());

  function ensureAccessHints() {
    if (acHintsLoaded) return;
    acHintsLoaded = true;
    listUsers({ background: true }).then((r) => setAcUsers(r.users.map((u) => u.username)), () => {});
    listGroups({ background: true }).then((r) => setAcGroups(r.groups.map((g) => g.name)), () => {});
    const c = ceiling();
    if (c?.known) setAcSpaces(c.namespaces.map((n) => n.name));
    else getNamespaces().then(setAcSpaces, () => {});
  }

  // ---- Tab 3: Label & colour ----
  const [lookInit, setLookInit] = createSignal<Look>({ label: props.cluster.label ?? "", color: props.cluster.color ?? "" });
  const [lookLabel, setLookLabel] = createSignal(lookInit().label);
  const [lookColor, setLookColor] = createSignal(lookInit().color);
  const [lookErr, setLookErr] = createSignal("");

  const lookDirty = createMemo(() => clusterEditable() && isDirty(lookInit(), { label: lookLabel(), color: lookColor() }));
  const generalDirty = createMemo(() => genConnDirty() || lookDirty());

  // ---- Tab 4: Metrics source ----
  const [metricsView, setMetricsView] = createSignal<MetricsView | undefined>();
  const [metricsLoaded, setMetricsLoaded] = createSignal(false);
  const [metricsLoadErr, setMetricsLoadErr] = createSignal("");
  const [metricsInit, setMetricsInit] = createSignal<MetricsForm>(emptyMetricsForm());
  const [metricsF, setMetricsF] = createSignal<MetricsForm>(emptyMetricsForm());
  const [metricsRemoving, setMetricsRemoving] = createSignal(false);
  const [metricsErr, setMetricsErr] = createSignal("");
  const [metricsNote, setMetricsNote] = createSignal("");
  const [metricsTesting, setMetricsTesting] = createSignal(false);
  const [metricsTestedKey, setMetricsTestedKey] = createSignal("");
  const [editingMetricsSecret, setEditingMetricsSecret] = createSignal(false);
  let metricsStarted = false;

  const metricsStored = (): MetricsStored | undefined => metricsView()?.override;
  const setMetric = <K extends keyof MetricsForm>(k: K, v: MetricsForm[K]) => {
    setMetricsF({ ...metricsF(), [k]: v });
    if (k === "authType") setEditingMetricsSecret(false);
    setMetricsTestedKey("");
    setMetricsErr("");
    setMetricsNote("");
    setSaveSummary("");
  };

  function ensureMetrics() {
    if (metricsStarted) return;
    metricsStarted = true;
    props.onLoadMetrics().then(
      (v) => {
        setMetricsView(v);
        const form = metricsForm(v.override);
        setMetricsInit(form);
        setMetricsF(form);
        setMetricsTestedKey("");
        setEditingMetricsSecret(false);
        setMetricsLoaded(true);
      },
      (e) => {
        setMetricsLoadErr(e instanceof Error ? e.message.replace(/^\d+ /, "") : "cannot read the source");
      },
    );
  }

  const metricsDirty = createMemo(() => {
    if (restricted() || !writable() || !metricsLoaded()) return false;
    return metricsRemoving() || isDirty(metricsInit(), metricsF());
  });

  // ---- Tab 5: Right-sizing (global, super-admin only) ----
  const [sizingSw, setSizingSw] = createSignal<SizingSwitch | undefined>();
  const [sizingLoaded, setSizingLoaded] = createSignal(false);
  const [sizingLoadErr, setSizingLoadErr] = createSignal("");
  const [sizingInit, setSizingInit] = createSignal(false);
  const [sizingEnabled, setSizingEnabled] = createSignal(false);
  const [sizingErr, setSizingErr] = createSignal("");
  let sizingStarted = false;

  function ensureSizing() {
    if (restricted() || sizingStarted) return;
    sizingStarted = true;
    props.onLoadSizing().then(
      (sw) => {
        setSizingSw(sw);
        setSizingInit(sw.enabled);
        setSizingEnabled(sw.enabled);
        setSizingLoaded(true);
      },
      (e) => {
        setSizingLoadErr(e instanceof Error ? e.message.replace(/^\d+ /, "") : "cannot read right-sizing settings");
      },
    );
  }

  const sizingDirty = createMemo(() => {
    if (restricted() || !sizingLoaded() || sizingSw()?.writable === false) return false;
    return sizingEnabled() !== sizingInit();
  });

  // ---- RBAC YAML inside Access (super-admin only) ----
  const [localStale, setLocalStale] = createSignal<boolean | undefined>(undefined);
  const rbacStale = () => (localStale() !== undefined ? localStale()! : !!props.cluster.rbacStale);
  const [rbacOpen, setRbacOpen] = createSignal((props.initialTab === "rbac" || !!props.cluster.rbacStale) && !restricted());
  createEffect(() => {
    if (rbacStale() && !restricted()) setRbacOpen(true);
  });
  const [rbacReloadKey, setRbacReloadKey] = createSignal(0);
  const [rbacFocus, setRbacFocus] = createSignal(props.initialTab === "rbac" && !restricted());

  // ---- Dirty & error aggregation across all tabs ----
  const extraTab = (id: ClusterEditTabId) => props.extraTabs?.find((t) => t.id === id);

  const isDirtyTab = (id: ClusterEditTabId): boolean => {
    switch (id) {
      case "general":
        return generalDirty();
      case "access":
        return accessDirty();
      case "metrics":
        return metricsDirty();
      case "rightsizing":
        return sizingDirty();
      default:
        return extraTab(id)?.dirty() ?? false;
    }
  };

  const hasTabError = (id: ClusterEditTabId): boolean => {
    switch (id) {
      case "general":
        return (primary() ? primErr() !== "" : genGeneralErr() !== "" || Object.keys(genErrs()).length > 0) || lookErr() !== "";
      case "access":
        return acErr() !== "";
      case "metrics":
        return metricsErr() !== "" || metricsLoadErr() !== "";
      case "rightsizing":
        return sizingErr() !== "" || sizingLoadErr() !== "";
      default:
        return !!(extraErrs()[id] || extraTab(id)?.error?.());
    }
  };

  const dirtyTabs = createMemo(() => tabs().map((t) => t.id).filter(isDirtyTab));
  const anyDirty = () => dirtyTabs().length > 0;

  const guard = useDiscardGuard(() => anyDirty(), () => props.onClose());

  function loadForTab(id: ClusterEditTabId) {
    if (id === "access") ensureAccessHints();
    else if (id === "metrics") ensureMetrics();
    else if (id === "rightsizing") ensureSizing();
  }

  function selectTab(id: ClusterEditTabId, focusTab = false) {
    const resolved = resolveTabId(tabs(), id, restricted());
    setActive(resolved);
    setRbacFocus(id === "rbac" && !restricted() && !focusTab);
    loadForTab(resolved);
    if (focusTab) {
      const idx = tabs().findIndex((t) => t.id === resolved);
      if (idx >= 0) tabBtns[idx]?.focus({ preventScroll: true });
    }
    if (id === "look") {
      queueMicrotask(() => {
        lookSectionEl?.scrollIntoView?.({ block: "nearest" });
        document.getElementById?.("lk-label")?.focus?.({ preventScroll: true });
      });
    } else if (id === "rbac" && !restricted()) {
      setRbacOpen(true);
      queueMicrotask(() => rbacSectionEl?.scrollIntoView?.({ block: "nearest" }));
    }
  }

  onMount(() => {
    loadForTab(active());
    if (props.initialTab === "look") {
      queueMicrotask(() => {
        lookSectionEl?.scrollIntoView?.({ block: "nearest" });
        document.getElementById?.("lk-label")?.focus?.({ preventScroll: true });
      });
    } else if (props.initialTab === "rbac" && !restricted()) {
      setRbacOpen(true);
      queueMicrotask(() => rbacSectionEl?.scrollIntoView?.({ block: "nearest" }));
    } else {
      const idx = tabs().findIndex((t) => t.id === active());
      tabBtns[Math.max(0, idx)]?.focus({ preventScroll: true });
    }
  });

  // ---- Per-tab actions: Test connection & Test metrics ----
  async function runClusterTest() {
    if (busy() || genTesting()) return;
    setGenErrs({});
    setGenGeneralErr("");
    setGenTest(null);
    setGenUnreachable(false);
    if (!primary() && !restricted() && !configManaged()) {
      const p = generalProblems(genForm(), props.cluster);
      delete p.id;
      delete p.displayName;
      delete p.label;
      if (Object.keys(p).length > 0) return setGenErrs(p);
    }
    setGenTesting(true);
    try {
      setGenTest(await props.onTestCluster(primary() || restricted() || configManaged() ? null : genForm()));
    } catch (e) {
      const msg = errorText(e).replace(/^\d+ /, "");
      const s = splitFieldError(msg);
      if (s.field && !primary()) setGenErrs({ [s.field]: s.text });
      else setGenGeneralErr(msg);
    }
    setGenTesting(false);
  }

  async function verifyMetricsConnection(): Promise<boolean> {
    const body = metricsBody(metricsF());
    const key = JSON.stringify(body);
    setMetricsErr("");
    setMetricsNote("testing…");
    try {
      const res = await props.onTestMetrics(body);
      const summary = metricsTestSummary(res);
      if (!res.ok) {
        setMetricsTestedKey("");
        setMetricsNote("");
        setMetricsErr(summary);
        return false;
      }
      setMetricsTestedKey(key);
      setMetricsNote(summary);
      return true;
    } catch (e) {
      setMetricsTestedKey("");
      setMetricsNote("");
      setMetricsErr(e instanceof Error ? e.message.replace(/^\d+ /, "") : "the test failed");
      return false;
    }
  }

  async function runMetricsTest() {
    if (busy() || metricsTesting() || metricsRemoving()) return;
    const problem = metricsProblem(metricsF(), metricsStored());
    if (problem) return setMetricsErr(problem);
    setMetricsTesting(true);
    await verifyMetricsConnection();
    setMetricsTesting(false);
  }

  // ---- Discard all unsaved changes ----
  function discardAll() {
    // General (remote & primary)
    setGenForm(genInit());
    setGenEditCreds({});
    setGenErrs({});
    setGenGeneralErr("");
    setGenUnreachable(false);
    setPrimKc(primInit().kubeconfig);
    setPrimCtx(primInit().context);
    setPrimTouched(false);
    setPrimErr("");
    // Access
    const resetAc = makeInitialAccess(acBase);
    acFixed = resetAc.fixedSet;
    acBefore = resetAc.beforeSet;
    setAcRows(resetAc.initialRows);
    setAcEditing({});
    setAcInitJson(resetAc.json);
    setAcErr("");
    // Label & colour
    setLookLabel(lookInit().label);
    setLookColor(lookInit().color);
    setLookErr("");
    // Metrics
    setMetricsF(metricsInit());
    setEditingMetricsSecret(false);
    setMetricsRemoving(false);
    setMetricsTestedKey("");
    setMetricsErr("");
    setMetricsNote("");
    // Right-sizing
    setSizingEnabled(sizingInit());
    setSizingErr("");
    // Extra tabs
    for (const t of props.extraTabs ?? []) t.discard?.();
    setExtraErrs({});
    setSaveSummary("");
  }

  // ---- Unified Save across all dirty tabs ----
  async function save() {
    setSaveSummary("");
    setGenErrs({});
    setGenGeneralErr("");
    setPrimErr("");
    setAcErr("");
    setLookErr("");
    setMetricsErr("");
    setSizingErr("");
    setExtraErrs({});

    const dirty = dirtyTabs();
    let firstInvalid: ClusterEditTabId | null = null;
    const markInvalid = (id: ClusterEditTabId) => {
      if (firstInvalid === null) firstInvalid = id;
    };

    // 1. Validate every dirty tab before sending any request.
    for (const id of dirty) {
      if (id === "general") {
        if (genConnDirty()) {
          if (primary()) {
            if (!primKc().trim()) {
              setPrimErr("the kubeconfig path is required");
              markInvalid("general");
            }
          } else {
            const p = generalProblems(genForm(), props.cluster);
            if (Object.keys(p).length > 0) {
              setGenErrs(p);
              markInvalid("general");
            }
          }
        }
        if (lookDirty()) {
          const p = labelProblem(lookLabel().trim());
          if (p) {
            setLookErr(p);
            markInvalid("general");
          }
        }
      } else if (id === "access") {
        const all = entriesOf(acRows());
        const p = tableProblem(all);
        if (p) {
          setAcErr(p);
          markInvalid("access");
        } else if (acRefused()) {
          setAcErr(ADMIN_ROWS_ONLY);
          markInvalid("access");
        } else if (shared()) {
          for (const [i, e] of all.entries()) {
            if (acBefore.has(JSON.stringify(e))) continue;
            const why = ceilingProblem(ceiling(), e.role, e.namespaces, e.none);
            if (why) {
              setAcErr(`row ${i + 1} (${e.name}): ${roleName(e.role)} is above what the kubeconfig can back: ${why}`);
              markInvalid("access");
              break;
            }
          }
        }
      } else if (id === "metrics") {
        if (!metricsRemoving()) {
          const p = metricsProblem(metricsF(), metricsStored());
          if (p) {
            setMetricsErr(p);
            markInvalid("metrics");
          }
        }
      } else if (id !== "rightsizing" && id !== "rbac") {
        const msg = extraTab(id)?.validate?.();
        if (msg) {
          setExtraErrs((prev) => ({ ...prev, [id]: msg }));
          markInvalid(id);
        }
      }
    }
    if (firstInvalid !== null) {
      selectTab(firstInvalid);
      return;
    }

    // 1b. Require Metrics source connection test to pass before saving any change there.
    if (dirty.includes("metrics") && !metricsRemoving()) {
      const bodyKey = JSON.stringify(metricsBody(metricsF()));
      if (metricsTestedKey() !== bodyKey) {
        setBusy(true);
        setMetricsTesting(true);
        const ok = await verifyMetricsConnection();
        setMetricsTesting(false);
        if (!ok) {
          setBusy(false);
          setSaveSummary("Metrics source connection test failed — fix the error and save again.");
          selectTab("metrics");
          return;
        }
      }
    }

    // 2. Persist dirty tabs in safe order (Primary General always last because it restarts k9w).
    const isStepupCancel = (msg: string) => msg.includes("two-factor verification");
    const failTab = (tab: ClusterEditTabId, msg: string) => {
      failed.push(tab);
      if (isStepupCancel(msg)) aborted = true;
    };
    setBusy(true);
    const order = saveOrderFor(dirty, primary());
    const saved: ClusterEditTabId[] = [];
    const failed: ClusterEditTabId[] = [];
    let aborted = false;
    let rbacStaleResult: boolean | undefined;
    let promotedResult: PromotedLink[] | undefined;
    let sizingResult: boolean | undefined;
    let metricsClearedResult = false;
    let primaryPending: PrimaryValues | undefined;

    const saveLook = async () => {
      const look: Look = { label: lookLabel().trim(), color: lookColor() };
      const msg = await props.onSaveLook(look);
      if (msg) {
        setLookErr(msg);
        failTab("look", msg);
      } else {
        setLookInit(look);
        setLookLabel(look.label);
        saved.push("look");
      }
    };

    // On primary clusters, Label & colour runs before restarting tabs so a look failure prevents restart.
    if (primary() && lookDirty()) {
      await saveLook();
    }

    for (const id of order) {
      if (aborted) break;
      if (id === "general" && primary()) {
        if (genConnDirty()) {
          if (failed.length > 0) continue;
          primaryPending = { kubeconfig: primKc().trim(), context: primCtx().trim() };
        }
        continue;
      }
      if (id === "general") {
        if (genConnDirty()) {
          const fail = await props.onSaveGeneral(genForm(), false);
          if (fail) {
            if (fail.test) {
              setGenTest(fail.test);
              setGenUnreachable(true);
            }
            if (fail.field) setGenErrs({ [fail.field]: fail.text });
            else setGenGeneralErr(fail.text);
            failTab("general", fail.text);
          } else {
            const nextForm: ClusterForm = {
              ...genForm(),
              displayName: genForm().displayName.trim(),
              kubeconfig: "",
              context: "",
              caData: "",
              token: "",
              clientCert: "",
              clientKey: "",
            };
            setGenInit(nextForm);
            setGenForm(nextForm);
            setGenEditCreds({});
            setGenUnreachable(false);
            setGenTest(null);
            saved.push("general");
          }
        }
        if (!aborted && lookDirty()) {
          await saveLook();
        }
      } else if (id === "access") {
        const all = entriesOf(acRows());
        const res = await props.onSaveAccess(all);
        if (res.error) {
          setAcErr(res.error);
          failTab("access", res.error);
        } else {
          acBase = all;
          const next = makeInitialAccess(acBase);
          acFixed = next.fixedSet;
          acBefore = next.beforeSet;
          setAcRows(next.initialRows);
          setAcEditing({});
          setAcInitJson(next.json);
          if (res.rbacStale !== undefined) {
            setLocalStale(res.rbacStale);
            rbacStaleResult = res.rbacStale;
          }
          if (res.promoted?.length) promotedResult = res.promoted;
          setRbacReloadKey((k) => k + 1);
          saved.push("access");
        }
      } else if (id === "metrics") {
        if (metricsRemoving()) {
          const msg = await props.onClearMetrics();
          if (msg) {
            setMetricsErr(msg);
            failTab("metrics", msg);
          } else {
            metricsClearedResult = true;
            setMetricsView((v) => (v ? { ...v, source: v.default ? "default" : "none", override: undefined } : v));
            const empty = emptyMetricsForm();
            setMetricsInit(empty);
            setMetricsF(empty);
            setEditingMetricsSecret(false);
            setMetricsRemoving(false);
            saved.push("metrics");
          }
        } else {
          const body = metricsBody(metricsF());
          const msg = await props.onSaveMetrics(body);
          if (msg) {
            setMetricsErr(msg);
            failTab("metrics", msg);
          } else {
            const storedNext: MetricsStored = {
              kind: body.kind,
              url: body.url,
              tenant: body.tenant,
              authType: body.authType,
              username: body.username,
              secret: body.authType !== "none" ? "set" : undefined,
              caPEM: body.caPEM,
              insecureSkipTLSVerify: body.insecureSkipTLSVerify,
              timeout: body.timeout,
            };
            setMetricsView((v) => (v ? { ...v, source: "override", override: storedNext } : v));
            const clean = metricsForm(storedNext);
            setMetricsInit(clean);
            setMetricsF(clean);
            setMetricsTestedKey("");
            setEditingMetricsSecret(false);
            saved.push("metrics");
          }
        }
      } else if (id === "rightsizing") {
        const res = await props.onSaveSizing(sizingEnabled());
        if (res.error) {
          setSizingErr(res.error);
          failTab("rightsizing", res.error);
        } else {
          const en = res.enabled ?? sizingEnabled();
          sizingResult = en;
          setSizingEnabled(en);
          setSizingInit(en);
          setSizingSw((prev) => (prev ? { ...prev, enabled: en, enabledSource: "web" } : prev));
          saved.push("rightsizing");
        }
      } else {
        const msg = await extraTab(id)?.save?.();
        if (msg) {
          setExtraErrs((prev) => ({ ...prev, [id]: msg }));
          failTab(id, msg);
        } else {
          saved.push(id);
        }
      }
    }

    setBusy(false);

    if (failed.length > 0) {
      const labelOf = (id: ClusterEditTabId) =>
        id === "look" ? "Label & colour" : id === "rbac" ? "RBAC YAML" : (tabs().find((t) => t.id === id)?.label ?? id);
      setSaveSummary(partialSaveSummary(saved.map(labelOf), failed.map(labelOf)));
      selectTab(failed[0]!);
      if (saved.length > 0 || promotedResult?.length) {
        props.onSaved({
          saved,
          allDone: false,
          rbacStale: rbacStaleResult,
          promoted: promotedResult,
          sizingEnabled: sizingResult,
          metricsCleared: metricsClearedResult,
        });
      }
      return;
    }

    if (primaryPending) {
      props.onSaved({
        saved,
        allDone: true,
        rbacStale: rbacStaleResult,
        promoted: promotedResult,
        sizingEnabled: sizingResult,
        metricsCleared: metricsClearedResult,
        primaryPending,
      });
      props.onSavePrimary(primaryPending);
      return;
    }

    if (promotedResult?.length) {
      props.onClose();
      props.onSaved({
        saved,
        allDone: true,
        rbacStale: rbacStaleResult,
        promoted: promotedResult,
        sizingEnabled: sizingResult,
        metricsCleared: metricsClearedResult,
      });
      return;
    }

    props.onSaved({
      saved,
      allDone: true,
      rbacStale: rbacStaleResult,
      promoted: promotedResult,
      sizingEnabled: sizingResult,
      metricsCleared: metricsClearedResult,
    });

    if (rbacStaleResult && !restricted()) {
      setRbacOpen(true);
      selectTab("rbac");
      return;
    }

    props.onClose();
  }

  // ---- Keyboard navigation inside the modal ----
  function onKeyDown(e: KeyboardEvent) {
    if (e.metaKey || e.altKey) return;
    const typing = isTypingTarget(e.target);

    const targetEl = e.target as HTMLElement | null;
    const onTab = targetEl?.getAttribute?.("role") === "tab";
    if (onTab) {
      if (e.key === "ArrowLeft" || e.key === "ArrowRight") {
        e.preventDefault();
        e.stopPropagation();
        selectTab(stepTab(tabs(), active(), e.key === "ArrowRight" ? 1 : -1), true);
        return;
      }
      if (e.key === "Home" || e.key === "End") {
        e.preventDefault();
        e.stopPropagation();
        const list = tabs();
        selectTab(e.key === "Home" ? list[0]!.id : list[list.length - 1]!.id, true);
        return;
      }
    }

    if (active() === "access" && !restricted() && rbacOpen() && rbacBox && !typing) {
      const inRbac = targetEl === rbacBox || (typeof rbacBox.contains === "function" && rbacBox.contains(targetEl));
      if (inRbac && scrollRbacKey(rbacBox, e)) {
        e.preventDefault();
        e.stopPropagation();
        return;
      }
    }

    if (e.ctrlKey) return;

    if (typing) return;

    const idx = tabIndexFromKey(e.key, tabs().length);
    if (idx >= 0) {
      e.preventDefault();
      e.stopPropagation();
      selectTab(tabs()[idx]!.id, true);
      return;
    }
    if (e.key === "[" || e.key === "]") {
      e.preventDefault();
      e.stopPropagation();
      selectTab(stepTab(tabs(), active(), e.key === "]" ? 1 : -1), true);
      return;
    }
    if (e.key === "?") {
      e.preventDefault();
      e.stopPropagation();
      setShowKeys((x) => !x);
      return;
    }
    if (e.key === "s" && anyDirty() && !busy()) {
      e.preventDefault();
      e.stopPropagation();
      void save();
      return;
    }
    if (e.key === "d" && anyDirty() && !busy()) {
      e.preventDefault();
      e.stopPropagation();
      discardAll();
    }
  }

  const GenErr = (p: { field: FormField }): JSX.Element => (
    <Show when={genErrs()[p.field]}>
      <div class="cl-err" id={`cl-err-${p.field}`} role="alert">
        {genErrs()[p.field]}
      </div>
    </Show>
  );
  const genBad = (field: FormField) => !!genErrs()[field];

  const footHints = createMemo((): readonly (readonly [string, string])[] => {
    const n = tabs().length;
    const hints: [string, string][] = [
      [`1-${n}`, "tab"],
      ["[/]", "switch"],
      ["s", "save"],
      ["d", "discard"],
    ];
    if (active() === "access" && !restricted()) hints.push(["j/k", "yaml"]);
    hints.push(["?", "keys"], ["esc", "close"]);
    return hints;
  });

  const modalShortcutItems = createMemo((): readonly (readonly [string, string])[] => {
    const n = tabs().length;
    const list: [string, string][] = [
      [`1-${n}`, "Switch directly to tab 1.." + n],
      ["[ / ]", "Previous / next tab"],
      ["← / →", "Move between tabs (when a tab is focused)"],
      ["Home / End", "First / last tab (when a tab is focused)"],
      ["s", "Save all changed tabs"],
      ["d", "Discard all unsaved changes"],
    ];
    if (active() === "access" && !restricted()) {
      list.push(["j / k", "Scroll RBAC YAML manifest"], ["PgUp / PgDn", "Page RBAC YAML manifest"], ["g / G", "Top / bottom of RBAC YAML"]);
    }
    list.push(["?", "Toggle keyboard shortcuts"], ["Esc", "Close (asks first when changed)"]);
    return list;
  });

  const titleText = () =>
    primary() ? `Edit cluster ${props.cluster.id} (primary)` : configManaged() ? `Edit cluster ${props.cluster.id} (config)` : `Edit cluster ${props.cluster.id}`;

  const testResultBox = () => (
    <Show when={genTest()}>
      {(t) => (
        <div class="cl-test" classList={{ "cl-test-bad": !t().ok }} role="status" aria-label="Connection test">
          <div>
            <span class={t().ok ? "cl-ok" : "cl-bad"}>{t().ok ? "ok" : "failed"}</span>
            <Show when={t().ok}>
              <span class="cl-test-k"> version </span>
              <span>{t().version ?? "-"}</span>
              <span class="cl-test-k"> · canImpersonate </span>
              <span class={t().canImpersonate ? "cl-ok" : t().mode === "shared" ? "cl-warnc" : "cl-bad"}>{t().canImpersonate ? "yes" : "NO"}</span>
              <Show when={t().mode}>
                <span class="cl-test-k"> · mode </span>
                <span class={t().mode === "shared" ? "cl-warnc" : "cl-ok"}>{t().mode === "shared" ? SHARED_IDENTITY : "impersonation"}</span>
              </Show>
            </Show>
            <Show when={t().ok && t().mode === "shared"}>
              <div class="cl-test-ceil" aria-label="What the kubeconfig can back">
                <span class="cl-test-k">roles k9w can give: </span>
                {ceilingText(t().ceiling)}
                <Show when={t().ceiling?.identity}>
                  <span class="cl-test-k"> · kubeconfig identity </span>
                  {t().ceiling?.identity}
                </Show>
              </div>
            </Show>
            <Show when={!t().ok}>
              <span> {t().error ?? "no answer"}</span>
            </Show>
          </div>
          <For each={t().warnings ?? []}>{(w) => <div class="cl-test-warn">! {w}</div>}</For>
        </div>
      )}
    </Show>
  );

  return (
    <>
      <Modal
        title={titleText()}
        class="dialog-cluster-edit"
        danger={!primary() && genForm().insecure}
        onCancel={guard.request}
        foot={<Hints items={footHints()} />}
      >
        <div ref={rootEl} class="ce-wrap" onKeyDown={onKeyDown}>
          <Show when={!writable()}>
            <div class="cl-readonly ce-readonly" role="alert">
              Read-only: {props.storeProblem || "the clusters cannot be saved here"}. Cluster store changes are disabled.
            </div>
          </Show>
          <Show when={configManaged()}>
            <div class="cl-readonly ce-readonly" role="note" aria-label="Managed by configuration file">
              Managed by <code>--clusters-config</code> (Helm <code>clusters.remote</code>). Name, credentials, label &amp; colour, and access are read-only here; update them in your Helm values. Connection test, RBAC YAML, Metrics source, Right-sizing, and Alerts remain available.
            </div>
          </Show>

          <div class="role-tabs ce-tabs" role="tablist" aria-label="Cluster edit tabs">
            <For each={tabs()}>
              {(t, i) => (
                <button
                  ref={(el) => (tabBtns[i()] = el)}
                  type="button"
                  role="tab"
                  id={`ce-tab-${t.id}`}
                  aria-selected={active() === t.id}
                  aria-controls={`ce-panel-${t.id}`}
                  tabindex={active() === t.id ? 0 : -1}
                  class="btn ce-tab"
                  classList={{
                    "btn-dim": active() !== t.id,
                    "ce-tab-dirty": isDirtyTab(t.id),
                    "ce-tab-err": hasTabError(t.id),
                  }}
                  onClick={() => selectTab(t.id)}
                >
                  <span class="ce-tab-num">{i() + 1}</span> {t.label}
                  <Show when={isDirtyTab(t.id)}>
                    <span class="ce-dirty" aria-label="unsaved changes">
                      *
                    </span>
                  </Show>
                </button>
              )}
            </For>
          </div>

          <form
            class="ce-form"
            onSubmit={(e) => {
              e.preventDefault();
              if (anyDirty() && !busy()) return save();
            }}
          >
            <div
              id={`ce-panel-${active()}`}
              role="tabpanel"
              aria-labelledby={`ce-tab-${active()}`}
              class="ce-body"
            >
              {/* ---- General ---- */}
              <Show when={active() === "general"}>
                <div class="auth-form cl-form">
                  <Show
                    when={!primary()}
                    fallback={
                      <Show
                        when={!restricted()}
                        fallback={
                          <div id="primary-info">
                            <p>
                              The primary cluster (<b>{props.cluster.id}</b>) connects to <b>{props.cluster.server || "in-cluster"}</b>.
                            </p>
                            <div class="cl-hint" role="note" aria-label="Connection for k9w:super-admin only">
                              {CONNECTION_ADMIN_ONLY}
                            </div>
                          </div>
                        }
                      >
                        <Show
                          when={!props.managed}
                          fallback={
                            <div id="primary-info">
                              <p>
                                {props.kubeconfig?.value ? (
                                  <>
                                    Connection: kubeconfig <b>{props.kubeconfig.value}</b>
                                    {props.context?.value ? (
                                      <>
                                        , context <b>{props.context.value}</b>
                                      </>
                                    ) : null}
                                    .
                                  </>
                                ) : (
                                  <>
                                    The primary cluster is the one k9w runs in: it uses its <b>in-cluster service account</b>. There is no kubeconfig to edit.
                                  </>
                                )}
                              </p>
                              <div class="cl-hint">{MANAGED_SETTINGS_TEXT}</div>
                            </div>
                          }
                        >
                          <Show when={!props.settingsLoading} fallback={<div class="cl-hint">Loading the settings…</div>}>
                            <div class="cl-grid">
                              <label for="pc-kubeconfig">Kubeconfig</label>
                              <div class="cl-ctl">
                                <input
                                  id="pc-kubeconfig"
                                  autocomplete="off"
                                  autocapitalize="off"
                                  spellcheck={false}
                                  placeholder="~/.kube/config"
                                  aria-invalid={!!primErr()}
                                  value={primKc()}
                                  onInput={(e) => {
                                    setPrimTouched(true);
                                    setPrimKc(e.currentTarget.value);
                                    setPrimErr("");
                                    setSaveSummary("");
                                  }}
                                />
                                <div class="cl-hint">path on the machine k9w runs on ({fromSource(props.kubeconfig)}); the identity in it impersonates your users</div>
                                <Show when={primErr()}>
                                  <div class="cl-err" role="alert">
                                    {primErr()}
                                  </div>
                                </Show>
                              </div>

                              <label for="pc-context">Context</label>
                              <div class="cl-ctl">
                                <input
                                  id="pc-context"
                                  autocomplete="off"
                                  autocapitalize="off"
                                  spellcheck={false}
                                  placeholder="(current context)"
                                  value={primCtx()}
                                  onInput={(e) => {
                                    setPrimTouched(true);
                                    setPrimCtx(e.currentTarget.value);
                                    setSaveSummary("");
                                  }}
                                />
                                <div class="cl-hint">empty: the kubeconfig's current context ({fromSource(props.context)})</div>
                              </div>
                            </div>
                            <div class="cl-hint">
                              Saving restarts k9w. You then have 60 s to confirm the new connection; if you do not, or k9w cannot reach the cluster, it goes back to the previous one.
                            </div>
                          </Show>
                        </Show>
                      </Show>
                    }
                  >
                    <div class="cl-grid">
                      <label for="cl-id">ID</label>
                      <div class="cl-ctl">
                        <input id="cl-id" disabled value={genForm().id} />
                        <div class="cl-hint">the id cannot be changed</div>
                      </div>

                      <label for="cl-name">Name</label>
                      <div class="cl-ctl">
                        <input
                          id="cl-name"
                          autocomplete="off"
                          spellcheck={false}
                          maxlength="64"
                          disabled={!clusterEditable()}
                          aria-invalid={genBad("displayName")}
                          placeholder={genForm().id || "Production"}
                          value={genForm().displayName}
                          onInput={(e) => setGen("displayName", e.currentTarget.value)}
                        />
                        <GenErr field="displayName" />
                      </div>

                      <fieldset class="cl-conn" disabled={restricted() || !clusterEditable()} title={restricted() ? CONNECTION_ADMIN_ONLY : undefined}>
                        <span class="cl-label" id="cl-auth-label">
                          Credentials
                        </span>
                        <div class="cl-ctl">
                          <div class="cl-modes" role="radiogroup" aria-labelledby="cl-auth-label">
                            <For each={AUTH_MODES}>
                              {(m) => (
                                <label class="check" title={m.note}>
                                  <input
                                    type="radio"
                                    name="cl-mode"
                                    checked={genForm().mode === m.id}
                                    onChange={() => {
                                      setGen("mode", m.id);
                                      setGenEditCreds({});
                                      setGenErrs({});
                                      setGenTest(null);
                                    }}
                                  />
                                  <span class="acct-group">{m.label}</span>
                                </label>
                              )}
                            </For>
                          </div>
                          <div class="cl-hint">{AUTH_MODES.find((m) => m.id === genForm().mode)!.note}</div>
                          <div class="cl-hint">
                            credentials are never shown: leave a field empty to keep the stored one, unless you change the server, the CA or the TLS check: then enter the credential again
                          </div>
                          <GenErr field="auth" />
                        </div>

                        <Show when={genForm().mode === "kubeconfig"}>
                          <label for="cl-kc">Kubeconfig</label>
                          <div class="cl-ctl">
                            <Show
                              when={!genCredStored("kubeconfig") || genEditCreds().kubeconfig || genForm().kubeconfig !== "" || genBad("kubeconfig")}
                              fallback={
                                <div class="sec-masked-row">
                                  <span class="sec-masked" aria-label="kubeconfig is stored">
                                    ••••••••••••
                                  </span>
                                  <button
                                    type="button"
                                    class="btn sec-masked-edit"
                                    aria-label="edit kubeconfig"
                                    onClick={() => setGenEditCreds((p) => ({ ...p, kubeconfig: true }))}
                                  >
                                    &lt;Edit&gt;
                                  </button>
                                </div>
                              }
                            >
                              <div class={genCredStored("kubeconfig") ? "sec-masked-editor" : undefined}>
                                <textarea
                                  id="cl-kc"
                                  class="cl-area cl-area-kc"
                                  rows="6"
                                  spellcheck={false}
                                  autocomplete="off"
                                  aria-invalid={genBad("kubeconfig")}
                                  placeholder={KEEP}
                                  value={genForm().kubeconfig}
                                  onInput={(e) => setGen("kubeconfig", e.currentTarget.value)}
                                />
                                <Show when={genCredStored("kubeconfig")}>
                                  <button
                                    type="button"
                                    class="btn btn-dim sec-masked-cancel"
                                    aria-label="cancel editing kubeconfig"
                                    onClick={() => {
                                      setGen("kubeconfig", "");
                                      setGenEditCreds((p) => ({ ...p, kubeconfig: false }));
                                    }}
                                  >
                                    &lt;Cancel&gt;
                                  </button>
                                </Show>
                              </div>
                            </Show>
                            <GenErr field="kubeconfig" />
                          </div>
                          <label for="cl-ctx">Context</label>
                          <div class="cl-ctl">
                            <Show
                              when={kcContexts().length > 0}
                              fallback={
                                <input
                                  id="cl-ctx"
                                  autocomplete="off"
                                  autocapitalize="off"
                                  spellcheck={false}
                                  aria-invalid={genBad("context")}
                                  placeholder="empty: the file's current-context"
                                  value={genForm().context}
                                  onInput={(e) => setGen("context", e.currentTarget.value.trim())}
                                />
                              }
                            >
                              <Select
                                id="cl-ctx"
                                aria-invalid={genBad("context")}
                                value={genForm().context}
                                options={kcContexts().map((c) => ({ value: c, label: c === kcInfo()?.current ? `${c} (current)` : c }))}
                                onChange={(v) => setGen("context", v)}
                              />
                            </Show>
                            <Show when={!genBad("context")}>
                              <div class="cl-hint">
                                {kcContexts().length > 0
                                  ? `${kcContexts().length} context${kcContexts().length === 1 ? "" : "s"} in the paste; its cluster and user are used`
                                  : genForm().kubeconfig.trim() !== "" && kcInfo() === null
                                    ? "the paste could not be read here; type the context name (the server checks it)"
                                    : "filled from the paste; or type a name"}
                              </div>
                            </Show>
                            <GenErr field="context" />
                          </div>
                        </Show>

                        <Show when={genForm().mode !== "kubeconfig"}>
                          <label for="cl-server">Server</label>
                          <div class="cl-ctl">
                            <input
                              id="cl-server"
                              autocomplete="off"
                              autocapitalize="off"
                              spellcheck={false}
                              aria-invalid={genBad("server")}
                              placeholder="https://k8s.example.com:6443"
                              value={genForm().server}
                              onInput={(e) => setGen("server", e.currentTarget.value.trim())}
                            />
                            <GenErr field="server" />
                          </div>
                          <label for="cl-ca">CA</label>
                          <div class="cl-ctl">
                            <textarea
                              id="cl-ca"
                              class="cl-area"
                              rows="3"
                              spellcheck={false}
                              autocomplete="off"
                              aria-invalid={genBad("caData")}
                              placeholder={KEEP}
                              value={genForm().caData}
                              onInput={(e) => setGen("caData", e.currentTarget.value)}
                            />
                            <GenErr field="caData" />
                          </div>
                        </Show>

                        <Show when={genForm().mode === "token"}>
                          <label for="cl-token">Token</label>
                          <div class="cl-ctl">
                            <Show
                              when={!genCredStored("token") || genEditCreds().token || genForm().token !== "" || genBad("token")}
                              fallback={
                                <div class="sec-masked-row">
                                  <span class="sec-masked" aria-label="token is stored">
                                    ••••••••••••
                                  </span>
                                  <button
                                    type="button"
                                    class="btn sec-masked-edit"
                                    aria-label="edit token"
                                    onClick={() => setGenEditCreds((p) => ({ ...p, token: true }))}
                                  >
                                    &lt;Edit&gt;
                                  </button>
                                </div>
                              }
                            >
                              <div class={genCredStored("token") ? "sec-masked-editor" : undefined}>
                                <input
                                  id="cl-token"
                                  type="password"
                                  autocomplete="new-password"
                                  autocapitalize="off"
                                  spellcheck={false}
                                  aria-invalid={genBad("token")}
                                  placeholder={KEEP}
                                  value={genForm().token}
                                  onInput={(e) => setGen("token", e.currentTarget.value)}
                                />
                                <Show when={genCredStored("token")}>
                                  <button
                                    type="button"
                                    class="btn btn-dim sec-masked-cancel"
                                    aria-label="cancel editing token"
                                    onClick={() => {
                                      setGen("token", "");
                                      setGenEditCreds((p) => ({ ...p, token: false }));
                                    }}
                                  >
                                    &lt;Cancel&gt;
                                  </button>
                                </Show>
                              </div>
                            </Show>
                            <GenErr field="token" />
                          </div>
                        </Show>

                        <Show when={genForm().mode === "clientCert"}>
                          <label for="cl-cert">Certificate</label>
                          <div class="cl-ctl">
                            <Show
                              when={!genCredStored("clientCert") || genEditCreds().clientCert || genForm().clientCert !== "" || genBad("clientCert")}
                              fallback={
                                <div class="sec-masked-row">
                                  <span class="sec-masked" aria-label="certificate is stored">
                                    ••••••••••••
                                  </span>
                                  <button
                                    type="button"
                                    class="btn sec-masked-edit"
                                    aria-label="edit certificate"
                                    onClick={() => setGenEditCreds((p) => ({ ...p, clientCert: true }))}
                                  >
                                    &lt;Edit&gt;
                                  </button>
                                </div>
                              }
                            >
                              <div class={genCredStored("clientCert") ? "sec-masked-editor" : undefined}>
                                <textarea
                                  id="cl-cert"
                                  class="cl-area"
                                  rows="3"
                                  spellcheck={false}
                                  autocomplete="off"
                                  aria-invalid={genBad("clientCert")}
                                  placeholder={KEEP}
                                  value={genForm().clientCert}
                                  onInput={(e) => setGen("clientCert", e.currentTarget.value)}
                                />
                                <Show when={genCredStored("clientCert")}>
                                  <button
                                    type="button"
                                    class="btn btn-dim sec-masked-cancel"
                                    aria-label="cancel editing certificate"
                                    onClick={() => {
                                      setGen("clientCert", "");
                                      setGenEditCreds((p) => ({ ...p, clientCert: false }));
                                    }}
                                  >
                                    &lt;Cancel&gt;
                                  </button>
                                </Show>
                              </div>
                            </Show>
                            <GenErr field="clientCert" />
                          </div>
                          <label for="cl-key">Key</label>
                          <div class="cl-ctl">
                            <Show
                              when={!genCredStored("clientKey") || genEditCreds().clientKey || genForm().clientKey !== "" || genBad("clientKey")}
                              fallback={
                                <div class="sec-masked-row">
                                  <span class="sec-masked" aria-label="key is stored">
                                    ••••••••••••
                                  </span>
                                  <button
                                    type="button"
                                    class="btn sec-masked-edit"
                                    aria-label="edit key"
                                    onClick={() => setGenEditCreds((p) => ({ ...p, clientKey: true }))}
                                  >
                                    &lt;Edit&gt;
                                  </button>
                                </div>
                              }
                            >
                              <div class={genCredStored("clientKey") ? "sec-masked-editor" : undefined}>
                                <textarea
                                  id="cl-key"
                                  class="cl-area"
                                  rows="3"
                                  spellcheck={false}
                                  autocomplete="off"
                                  aria-invalid={genBad("clientKey")}
                                  placeholder={KEEP}
                                  value={genForm().clientKey}
                                  onInput={(e) => setGen("clientKey", e.currentTarget.value)}
                                />
                                <Show when={genCredStored("clientKey")}>
                                  <button
                                    type="button"
                                    class="btn btn-dim sec-masked-cancel"
                                    aria-label="cancel editing key"
                                    onClick={() => {
                                      setGen("clientKey", "");
                                      setGenEditCreds((p) => ({ ...p, clientKey: false }));
                                    }}
                                  >
                                    &lt;Cancel&gt;
                                  </button>
                                </Show>
                              </div>
                            </Show>
                            <GenErr field="clientKey" />
                          </div>
                        </Show>

                        <span class="cl-label">TLS</span>
                        <div class="cl-ctl">
                          <label class="check">
                            <input type="checkbox" checked={genForm().insecure} onChange={(e) => setGen("insecure", e.currentTarget.checked)} />
                            <span class="acct-group">insecure</span>
                            <span class="acct-note">accept an http:// server, or skip TLS verification</span>
                          </label>
                          <Show when={genForm().insecure}>
                            <div class="cl-warn" role="alert">
                              Warning: traffic and the credentials above can be read or changed on the way. Use it for a throwaway test only.
                            </div>
                          </Show>
                          <GenErr field="insecure" />
                        </div>
                      </fieldset>
                    </div>

                    <Show when={restricted()}>
                      <div class="cl-hint" role="note" aria-label="Connection for k9w:super-admin only">
                        {CONNECTION_ADMIN_ONLY}
                      </div>
                    </Show>
                  </Show>

                  {testResultBox()}

                  <Show when={genGeneralErr()}>
                    <div class="cl-err" role="alert">
                      {genGeneralErr()}
                    </div>
                  </Show>
                  <Show when={genUnreachable()}>
                    <div class="cl-hint">The cluster did not answer with these credentials. Fix them and test or save again.</div>
                  </Show>
                  <Show when={primary() && genConnDirty()}>
                    <div class="cl-hint">Saving restarts k9w and tests the new kubeconfig path (auto-reverts after 60 s if unreachable).</div>
                  </Show>

                  <div class="ce-tab-acts">
                    <button
                      type="button"
                      class="btn"
                      disabled={busy() || genTesting() || (primary() && genConnDirty())}
                      title={primary() && genConnDirty() ? "Save & restart to test the new kubeconfig path (60 s auto-rollback if unreachable)" : undefined}
                      onClick={() => runClusterTest()}
                    >
                      &lt;{genTesting() ? "Testing…" : "Test connection"}&gt;
                    </button>
                  </div>

                  {/* ---- Label & colour (folded into General) ---- */}
                  <div class="ce-section ce-look-section" ref={(el) => (lookSectionEl = el)}>
                    <h4 class="ce-section-title">Label &amp; colour</h4>
                    <div class="cl-grid">
                      <label for="lk-label">Label</label>
                      <div class="cl-ctl">
                        <input
                          id="lk-label"
                          autocomplete="off"
                          spellcheck={false}
                          maxlength="16"
                          disabled={!clusterEditable()}
                          placeholder="PROD"
                          value={lookLabel()}
                          onInput={(e) => {
                            setLookLabel(e.currentTarget.value);
                            setLookErr("");
                            setSaveSummary("");
                          }}
                        />
                        <div class="cl-hint">shown next to the cluster name; letters, digits, space, '.', '_' and '-', at most 16</div>
                      </div>
                      <label for="lk-color">Colour</label>
                      <div class="cl-ctl">
                        <Select
                          id="lk-color"
                          disabled={!clusterEditable()}
                          value={lookColor()}
                          options={LOOK_COLORS.map((c) => ({ value: c, label: c || "(none)" }))}
                          onChange={(v) => {
                            setLookColor(v);
                            setLookErr("");
                            setSaveSummary("");
                          }}
                        />
                        <div class="cl-hint">the colour of the label in the header, :ctx and :about</div>
                      </div>
                      <span class="cl-label">Preview</span>
                      <div class="cl-ctl ce-preview">
                        <Show when={lookLabel().trim() || lookColor()} fallback={<span class="cl-hint">(none)</span>}>
                          <ClusterMark cluster={{ label: lookLabel().trim(), color: lookColor() }} />
                        </Show>
                      </div>
                    </div>
                    <Show when={lookErr()}>
                      <div class="cl-err" role="alert">
                        {lookErr()}
                      </div>
                    </Show>
                  </div>
                </div>
              </Show>

              {/* ---- Access ---- */}
              <Show when={active() === "access"}>
                <div class="auth-form ac-form">
                  <p class="cl-hint">
                    Who may use this cluster, with which role. Nobody listed has no access: the cluster is hidden from them; a row with no namespaces ("none") gives nothing yet. {ADMIN_GROUP} is admin on all namespaces unless its row is lowered here.{" "}
                    {shared()
                      ? "This cluster runs with a shared identity: k9w enforces the roles itself, and only what the kubeconfig can back may be given."
                      : "The roles are enforced by the cluster's own RBAC (see the RBAC YAML section), so a change needs the manifest applied there."}
                  </p>
                  <Show when={shared()}>
                    <div class="cl-warn" role="note" aria-label="Shared identity">
                      Shared identity: {SHARED_AUDIT_NOTE}{" "}
                      {ceiling()?.known
                        ? `The kubeconfig${ceiling()!.identity ? ` (${ceiling()!.identity})` : ""} can back ${ceiling()!.wide === "none" ? "no role on all namespaces" : `${ceiling()!.wide} on all namespaces`}${ceiling()!.namespaces.length > 0 ? `; ${ceiling()!.namespaces.map((n) => `${n.max} in ${n.name}`).join(", ")}` : ""}${ceiling()!.hidden > 0 ? `; ${ceiling()!.hidden} namespace(s) it cannot read are hidden` : ""}.`
                        : `The kubeconfig's rights are not known${ceiling()?.error ? ` (${ceiling()!.error})` : ""}: nobody has access until they are.`}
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
                    <Index each={acRows()}>
                      {(r, i) => {
                        const rowEditable = () => clusterEditable() && !acFixed.has(r());
                        const rowEditing = () => rowEditable() && !!acEditing()[i];
                        const roleTitle = () =>
                          acOver(i) ? `${ROLE_NOTE[r().role]} — above the kubeconfig's rights: ${acOver(i)}` : ROLE_NOTE[r().role];
                        const rowDel = () => (
                          <Show
                            when={!acLastAdmin(i)}
                            fallback={<span class="ac-fixed" title={`Without this row ${ADMIN_GROUP} is admin on all namespaces; change its role or namespaces instead`} />}
                          >
                            <button type="button" class="btn btn-danger ac-del" aria-label={`remove row ${i + 1}`} title="Remove this entry" onClick={() => acRemove(i)}>
                              &lt;x&gt;
                            </button>
                          </Show>
                        );
                        return (
                          <fieldset
                            class="ac-row"
                            classList={{ "ac-over": acOver(i) !== "" }}
                            role="row"
                            disabled={!rowEditable()}
                            title={acFixed.has(r()) ? ADMIN_ROWS_ONLY : acOver(i) ? `above the kubeconfig's rights: ${acOver(i)}` : undefined}
                          >
                            <Show
                              when={rowEditing()}
                              fallback={
                                <>
                                  <span class="ac-val">{r().subject}</span>
                                  <span class="ac-val" classList={{ "ac-val-dim": r().name === "" }}>
                                    {r().name || "?"}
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
                                        <For each={r().namespaces}>{(n) => <span class="ac-chip">{n}</span>}</For>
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
                                        onClick={() => setAcEditing((p) => ({ ...p, [i]: true }))}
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
                                disabled={r().role === "custom" || restricted()}
                                onChange={(v) => acPatch(i, { subject: v as AccessRow["subject"] })}
                              />
                              <Combobox
                                class="ac-name"
                                caret
                                aria-label={`row ${i + 1} name`}
                                options={r().subject === "user" ? acUsers() : acGroups()}
                                placeholder={r().subject === "user" ? "username" : "group"}
                                aria-invalid={nameProblem(r().subject, r().name.trim()) !== ""}
                                value={r().name}
                                onInput={(v) => acPatch(i, { name: v })}
                                onPick={(v) => acPatch(i, { name: v })}
                              />
                              <Select
                                aria-label={`row ${i + 1} role`}
                                title={roleTitle()}
                                aria-invalid={acOver(i) !== ""}
                                value={r().role}
                                options={
                                  r().role === "custom"
                                    ? ["custom"]
                                    : acRoleOptions(i, restricted() && !acFixed.has(r()) ? ALL_ROLES.filter((x) => x === "viewer" || x === "editor") : ALL_ROLES)
                                }
                                onChange={(v) => {
                                  const role = v as AccessRow["role"];
                                  acPatch(i, role === "cluster-admin" ? { role, namespaces: [], none: false, draft: "" } : { role });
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
                                        restricted()
                                          ? "No namespace yet: type the namespaces (a k9w cluster admin gives no row on all namespaces)."
                                          : r().none
                                            ? "No namespace yet: the row gives nothing. Click for all namespaces, or type some."
                                            : "All namespaces, kube-system included. Click for none."
                                      }
                                      disabled={restricted() && r().none}
                                      onClick={() => acPatch(i, { none: !r().none })}
                                    >
                                      {r().none ? "none" : "all"}
                                    </button>
                                  </Show>
                                </Show>
                                <For each={r().namespaces}>
                                  {(n) => (
                                    <span class="ac-chip">
                                      {n}
                                      <button type="button" aria-label={`remove namespace ${n}`} title="Remove this namespace" onClick={() => acPatch(i, { namespaces: r().namespaces.filter((x) => x !== n) })}>
                                        ×
                                      </button>
                                    </span>
                                  )}
                                </For>
                                <Show when={!wholeCluster(r().role)}>
                                  <Combobox
                                    class="ac-nsin"
                                    aria-label={`row ${i + 1} add namespace`}
                                    options={acSpaces().filter((n) => !r().namespaces.includes(n))}
                                    placeholder={r().namespaces.length === 0 ? (r().none ? "type to assign" : "type to limit") : "add"}
                                    value={r().draft}
                                    onPick={(v) => {
                                      acPatch(i, { draft: v });
                                      acCommit(i);
                                    }}
                                    onInput={(v) => {
                                      if (v.endsWith(",")) {
                                        acPatch(i, { draft: v.slice(0, -1) });
                                        acCommit(i);
                                      } else acPatch(i, { draft: v });
                                    }}
                                    onKeyDown={(e) => {
                                      if (e.key === "Enter" && r().draft.trim() !== "") {
                                        e.preventDefault();
                                        e.stopPropagation();
                                        acCommit(i);
                                      } else if (e.key === "Backspace" && r().draft === "" && r().namespaces.length > 0) {
                                        acPatch(i, { namespaces: r().namespaces.slice(0, -1) });
                                      }
                                    }}
                                    onChange={() => acCommit(i)}
                                  />
                                </Show>
                              </div>
                              <span class="ac-acts">
                                <button
                                  type="button"
                                  class="btn ac-done"
                                  aria-label={`done editing row ${i + 1}`}
                                  title="Finish editing this entry"
                                  onClick={() => setAcEditing((p) => ({ ...p, [i]: false }))}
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
                    <button type="button" class="btn" disabled={!clusterEditable() || busy()} onClick={acAddRow}>
                      &lt;Add entry&gt;
                    </button>
                  </div>
                  <Show when={acRows().map((_, i) => acOver(i)).some((x) => x !== "")}>
                    <div class="cl-warn" role="note" aria-label="Rows above the kubeconfig's rights">
                      Exceeds the kubeconfig's rights (kept; k9w caps what these rows give to what the kubeconfig can back):
                      <For each={acRows().map((r, i) => ({ r, i, why: acOver(i) })).filter((x) => x.why !== "")}>
                        {(x) => (
                          <div class="ac-over-line">
                            row {x.i + 1} ({x.r.name || "?"}, {roleName(x.r.role)}): {x.why}
                          </div>
                        )}
                      </For>
                    </div>
                  </Show>
                  <Show when={restricted()}>
                    <div class="cl-hint" classList={{ "cl-err": acRefused() }} role="note" aria-label="Rows for k9w:super-admin only">
                      {ADMIN_ROWS_ONLY}
                    </div>
                  </Show>
                  <Show when={acWide().length > 0}>
                    <div class="cl-warn" role="note">
                      On all namespaces, kube-system and the other system namespaces included: {acWide().map((e) => `${e.name} (${e.role})`).join(", ")}. An editor there is close to cluster-admin; list the namespaces instead unless that is meant.
                    </div>
                  </Show>
                  <Show when={acRows().some((r) => r.role === "cluster-admin")}>
                    <div class="cl-hint" role="note">
                      k9w cluster admin: manages this cluster's accounts in k9w and gives them viewer or editor in listed namespaces. On the cluster it is the ClusterRole admin with kube-system and the protected namespaces kept out by k9w. It is not the Kubernetes ClusterRole cluster-admin.
                    </div>
                  </Show>
                  <Show when={acRows().some((r) => r.role === "custom")}>
                    <div class="cl-hint">custom: a group kept from the old allowlist as it is; the cluster's own bindings for that group decide what it may do. Change its role to make it a k9w role.</div>
                  </Show>
                  <Show when={acErr()}>
                    <div class="cl-err" role="alert">
                      {acErr()}
                    </div>
                  </Show>
                  <Show when={!restricted()}>
                    <div class="ce-section ce-rbac-section" ref={(el) => (rbacSectionEl = el)}>
                      <div class="ce-rbac-head">
                        <div class="ce-rbac-title-group">
                          <button
                            type="button"
                            class="ce-rbac-toggle"
                            aria-expanded={rbacOpen()}
                            onClick={() => {
                              const next = !rbacOpen();
                              if (!next) rbacBox = undefined;
                              setRbacOpen(next);
                            }}
                          >
                            <span class="ce-rbac-caret" aria-hidden="true">
                              {rbacOpen() ? "▾" : "▸"}
                            </span>
                            RBAC YAML
                          </button>
                          <Show
                            when={rbacStale()}
                            fallback={<span class="cl-hint">{shared() ? "shared identity" : "in sync"}</span>}
                          >
                            <span class="ce-dirty">stale — apply manifest</span>
                          </Show>
                        </div>
                        <Show when={rbacOpen() && rbacActs()}>
                          {(a) => (
                            <span class="ce-rbac-acts">
                              <button type="button" class="btn" disabled={!a().ready()} title="Copy the manifest" onClick={() => a().copy()}>
                                &lt;Copy&gt;
                              </button>
                              <button type="button" class="btn" disabled={!a().ready()} title="Download the manifest as a file" onClick={() => a().download()}>
                                &lt;Download&gt;
                              </button>
                              <Show when={rbacStale() && !shared() && !configManaged() && props.onMarkRbacApplied}>
                                <button type="button" class="btn" disabled={!a().ready() || a().busy()} title="Record that this manifest is applied on the cluster" onClick={() => a().applied()}>
                                  &lt;Applied&gt;
                                </button>
                              </Show>
                            </span>
                          )}
                        </Show>
                      </div>
                      <Show when={rbacOpen()}>
                        <RbacBody
                          cluster={props.cluster.id}
                          stale={rbacStale()}
                          shared={shared()}
                          reloadKey={rbacReloadKey()}
                          onApplied={props.onMarkRbacApplied}
                          onAppliedDone={() => {
                            setLocalStale(false);
                            if (!anyDirty()) props.onClose();
                          }}
                          onFlash={props.onFlash}
                          focusBox={rbacFocus()}
                          yamlBoxRef={(el) => (rbacBox = el)}
                          barActs={setRbacActs}
                        />
                      </Show>
                    </div>
                  </Show>
                </div>
              </Show>

              {/* ---- Metrics source ---- */}
              <Show when={active() === "metrics"}>
                <div class="auth-form cl-form">
                  <Show when={metricsLoadErr()}>
                    <div class="cl-err" role="alert">
                      {metricsLoadErr()}
                    </div>
                  </Show>
                  <Show when={!metricsLoaded() && !metricsLoadErr()}>
                    <div class="cl-hint">Loading metrics source…</div>
                  </Show>
                  <Show when={metricsLoaded()}>
                    <Show
                      when={!restricted()}
                      fallback={
                        <div class="ce-readonly-tab" role="note" aria-label="Metrics source read-only">
                          <p>
                            Now: <b>{metricsSourceText(metricsView())}</b>.
                          </p>
                          <p class="cl-hint">Only members of k9w:super-admin set or test the metrics source (its address is hidden from cluster admins).</p>
                        </div>
                      }
                    >
                      <div class="cl-hint">
                        Now: {metricsSourceText(metricsView())}.
                        <Show when={metricsView()?.default && metricsView()?.source !== "override"}> Saving here replaces the deployment's Prometheus for this cluster.</Show>
                      </div>
                      <Show when={metricsRemoving()}>
                        <div class="cl-warn" role="status">
                          The metrics source override will be removed when you Save (this cluster will fall back to the deployment's Prometheus, or none).
                        </div>
                      </Show>
                      <div class="cl-grid">
                        <fieldset class="cl-conn" disabled={!writable() || metricsRemoving()}>
                          <label for="ms-kind">Kind</label>
                          <div class="cl-ctl">
                            <Select id="ms-kind" value={metricsF().kind} options={METRICS_KINDS} onChange={(v) => setMetric("kind", v as MetricsForm["kind"])} />
                          </div>
                          <label for="ms-url">Address</label>
                          <div class="cl-ctl">
                            <input
                              id="ms-url"
                              autocomplete="off"
                              spellcheck={false}
                              placeholder="http://prometheus.monitoring:9090"
                              value={metricsF().url}
                              onInput={(e) => setMetric("url", e.currentTarget.value)}
                            />
                            <div class="cl-hint">of the server, or of the vmselect of a VictoriaMetrics cluster (without /select/...)</div>
                          </div>
                          <Show when={metricsF().kind === "victoriametrics-cluster"}>
                            <label for="ms-tenant">Tenant</label>
                            <div class="cl-ctl">
                              <input id="ms-tenant" autocomplete="off" spellcheck={false} placeholder="0" value={metricsF().tenant} onInput={(e) => setMetric("tenant", e.currentTarget.value)} />
                              <div class="cl-hint">accountID or accountID:projectID; 0 when empty</div>
                            </div>
                          </Show>
                          <label for="ms-auth">Authentication</label>
                          <div class="cl-ctl">
                            <Select id="ms-auth" value={metricsF().authType} options={METRICS_AUTHS} onChange={(v) => setMetric("authType", v as MetricsForm["authType"])} />
                          </div>
                          <Show when={metricsF().authType === "basic"}>
                            <label for="ms-user">User</label>
                            <div class="cl-ctl">
                              <input id="ms-user" autocomplete="off" spellcheck={false} value={metricsF().username} onInput={(e) => setMetric("username", e.currentTarget.value)} />
                            </div>
                          </Show>
                          <Show when={metricsF().authType !== "none"}>
                            <label for="ms-secret">{metricsF().authType === "basic" ? "Password" : "Token"}</label>
                            <div class="cl-ctl">
                              {(() => {
                                const canMask = () =>
                                  metricsStored()?.secret === "set" &&
                                  metricsF().authType === metricsStored()?.authType &&
                                  metricsF().url.trim() === (metricsStored()?.url ?? "").trim();
                                return (
                                  <Show
                                    when={!canMask() || editingMetricsSecret() || metricsF().secret !== ""}
                                    fallback={
                                      <div class="sec-masked-row">
                                        <span class="sec-masked" aria-label="metrics secret is set">
                                          ••••••••••••
                                        </span>
                                        <button
                                          type="button"
                                          class="btn sec-masked-edit"
                                          aria-label="edit metrics secret"
                                          onClick={() => setEditingMetricsSecret(true)}
                                        >
                                          &lt;Edit&gt;
                                        </button>
                                      </div>
                                    }
                                  >
                                    <div class={canMask() ? "sec-masked-editor" : undefined}>
                                      <input
                                        id="ms-secret"
                                        type="password"
                                        autocomplete="new-password"
                                        spellcheck={false}
                                        placeholder={metricsStored()?.secret === "set" ? "set: leave empty to keep it" : ""}
                                        value={metricsF().secret}
                                        onInput={(e) => setMetric("secret", e.currentTarget.value)}
                                      />
                                      <Show when={canMask()}>
                                        <button
                                          type="button"
                                          class="btn btn-dim sec-masked-cancel"
                                          aria-label="cancel editing metrics secret"
                                          onClick={() => {
                                            setMetric("secret", "");
                                            setEditingMetricsSecret(false);
                                          }}
                                        >
                                          &lt;Cancel&gt;
                                        </button>
                                      </Show>
                                    </div>
                                  </Show>
                                );
                              })()}
                              <div class="cl-hint">stored sealed and never shown again; changing the address needs it again</div>
                            </div>
                          </Show>
                          <label for="ms-ca">CA</label>
                          <div class="cl-ctl">
                            <textarea
                              id="ms-ca"
                              class="cl-area"
                              rows="3"
                              spellcheck={false}
                              autocomplete="off"
                              placeholder="-----BEGIN CERTIFICATE-----"
                              value={metricsF().caPEM}
                              onInput={(e) => setMetric("caPEM", e.currentTarget.value)}
                            />
                            <div class="cl-hint">root certificates for an https address, when the server's are not public</div>
                          </div>
                          <label for="ms-timeout">Timeout</label>
                          <div class="cl-ctl">
                            <input id="ms-timeout" autocomplete="off" spellcheck={false} placeholder="10s" value={metricsF().timeout} onInput={(e) => setMetric("timeout", e.currentTarget.value)} />
                          </div>
                          <span class="cl-label">TLS</span>
                          <div class="cl-ctl">
                            <label class="check">
                              <input type="checkbox" checked={metricsF().insecure} onChange={(e) => setMetric("insecure", e.currentTarget.checked)} />
                              <span class="acct-group">skip certificate check</span>
                            </label>
                            <Show when={metricsF().insecure}>
                              <div class="cl-warn" role="alert">
                                Warning: the answers and the credential can be read or changed on the way. Use it for a throwaway test only.
                              </div>
                            </Show>
                          </div>
                        </fieldset>
                      </div>
                      <Show when={metricsNote()}>
                        <div class="cl-hint" role="status">
                          {metricsNote()}
                        </div>
                      </Show>
                      <Show when={metricsErr()}>
                        <div class="cl-err" role="alert">
                          {metricsErr()}
                        </div>
                      </Show>
                      <Show when={writable()}>
                        <div class="ce-tab-acts">
                          <button type="button" class="btn btn-dim" disabled={busy() || metricsTesting() || metricsRemoving()} onClick={() => runMetricsTest()}>
                            &lt;{metricsTesting() ? "Testing…" : "Test"}&gt;
                          </button>
                          <Show when={metricsView()?.source === "override" && !metricsRemoving()}>
                            <button
                              type="button"
                              class="btn btn-danger"
                              disabled={busy() || metricsTesting()}
                              title="Go back to the deployment's Prometheus, or to none (applied on Save)"
                              onClick={() => {
                                setMetricsRemoving(true);
                                setMetricsErr("");
                                setSaveSummary("");
                              }}
                            >
                              &lt;Remove&gt;
                            </button>
                          </Show>
                          <Show when={metricsRemoving()}>
                            <button
                              type="button"
                              class="btn btn-dim"
                              disabled={busy()}
                              onClick={() => {
                                setMetricsRemoving(false);
                                setMetricsErr("");
                              }}
                            >
                              &lt;Undo remove&gt;
                            </button>
                          </Show>
                        </div>
                      </Show>
                    </Show>
                  </Show>
                </div>
              </Show>

              {/* ---- Right-sizing (global, super-admin only) ---- */}
              <Show when={active() === "rightsizing" && !restricted()}>
                <div class="auth-form cl-form ce-sizing">
                  <div class="cl-warn" role="note" aria-label="Global right-sizing switch">
                    Global setting — applies to every cluster, every replica, without a restart. Super-admin only.
                  </div>
                  <Show when={sizingLoadErr()}>
                    <div class="cl-err" role="alert">
                      {sizingLoadErr()}
                    </div>
                  </Show>
                  <Show when={!sizingLoaded() && !sizingLoadErr()}>
                    <div class="cl-hint">Loading right-sizing settings…</div>
                  </Show>
                  <Show when={sizingLoaded() && sizingSw()}>
                    {(sw) => (
                      <>
                        <p>
                          Right-sizing is currently <b classList={{ "set-val-on": sw().enabled, "set-val-off": !sw().enabled }}>{sw().enabled ? "on" : "off"}</b> (
                          {sw().enabledSource === "web" ? "set here" : "the default of the deployment"}; the chart value is {sw().deploymentEnabled ? "on" : "off"}).
                        </p>
                        <label class="check">
                          <input
                            id="rs-enabled"
                            type="checkbox"
                            disabled={sw().writable === false}
                            checked={sizingEnabled()}
                            onChange={(e) => {
                              setSizingEnabled(e.currentTarget.checked);
                              setSizingErr("");
                              setSaveSummary("");
                            }}
                          />
                          <span class="acct-group">Enable right-sizing</span>
                          <span class="acct-note">applies to every cluster, every replica</span>
                        </label>
                        <p class="cl-hint">
                          {sizingEnabled()
                            ? "On: k9w samples metrics-server every minute (unless a Prometheus is set) and shows :rightsizing. The sampling needs the ClusterRole of the chart value rightsizing.enabled=true; without it the API server refuses the sampler (a Prometheus source needs none)."
                            : "Off: k9w stops sampling metrics-server and asking Prometheus for it, frees its memory, and hides :rightsizing and the assistant tool. The stored samples stay."}
                        </p>
                        <Show when={sw().writable === false}>
                          <div class="cl-hint" role="note">
                            The clusters store is read-only; right-sizing cannot be switched here.
                          </div>
                        </Show>
                      </>
                    )}
                  </Show>
                  <Show when={sizingErr()}>
                    <div class="cl-err" role="alert">
                      {sizingErr()}
                    </div>
                  </Show>
                </div>
              </Show>

              {/* ---- Extra pluggable tabs (e.g. per-cluster Alerts) ---- */}
              <For each={props.extraTabs ?? []}>
                {(t) => (
                  <Show when={visitedExtra()[t.id]}>
                    <div class="auth-form cl-form" style={{ display: active() === t.id ? undefined : "none" }}>
                      {t.render()}
                      <Show when={extraErrs()[t.id]}>
                        <div class="cl-err" role="alert">
                          {extraErrs()[t.id]}
                        </div>
                      </Show>
                    </div>
                  </Show>
                )}
              </For>
            </div>

            <Show when={saveSummary()}>
              <div class="cl-warn ce-summary" role="alert">
                {saveSummary()}
              </div>
            </Show>

            <div class="set-bar savebar ce-savebar" role="toolbar" aria-label="Save actions">
              <span class="set-count" role="status" data-state={busy() ? "saving" : anyDirty() ? "dirty" : "clean"}>
                {dirtyStatusText(dirtyTabs().length, busy())}
              </span>
              <Show when={dirtyTabs().length > 0}>
                <span class="ce-dirty-list" aria-label="Changed tabs">
                  <For each={dirtyTabs()}>
                    {(id) => {
                      const label = () => tabs().find((t) => t.id === id)?.label ?? id;
                      return (
                        <a
                          href="#"
                          class="ce-dirty-pill"
                          classList={{ "ce-dirty-pill-active": active() === id }}
                          title={`Jump to ${label()} tab`}
                          onClick={(e) => {
                            e.preventDefault();
                            selectTab(id);
                          }}
                        >
                          {label()}
                        </a>
                      );
                    }}
                  </For>
                </span>
              </Show>
              <span class="savebar-btns">
                <button type="button" class="btn btn-save ce-save" disabled={!anyDirty() || busy()} title="Save all changed tabs (s)" onClick={() => save()}>
                  &lt;s&gt; Save
                </button>
                <button type="button" class="btn btn-dim btn-discard ce-discard" disabled={!anyDirty() || busy()} title="Discard all unsaved changes (d)" onClick={discardAll}>
                  &lt;d&gt; Discard
                </button>
              </span>
            </div>
          </form>
        </div>
      </Modal>
      {guard.dialog()}
      <Show when={showKeys()}>
        <ShortcutsModal title="Cluster edit shortcuts" items={modalShortcutItems()} onClose={() => setShowKeys(false)} />
      </Show>
    </>
  );
}
