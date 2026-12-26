// Per-tab reactive state slices for ClusterEditModal, composed by createClusterEditStore.

import { createEffect, createMemo, createSignal, on, onCleanup, type Accessor, type Setter } from "solid-js";
import {
  accessNamespacesSnippet,
  adminRows,
  allNamespacesRow,
  ceilingProblem,
  effective,
  grantsClusterAdmin,
  missingAccessNamespaces,
  namespacePickerDecision,
  namespacePickerOptions,
  roleName,
  rowMissingAccessNamespaces,
  typedWantedNamespace,
} from "../../access";
import {
  errorText,
  getNamespaces,
  listGroups,
  listUsers,
  resetClusterDebug,
  type AccessCheckItem,
  type AccessEntry,
  type ClusterAIMode,
  type ClusterAIView,
  type ClusterDebugTestResult,
  type ClusterDebugView,
  type ClusterTest,
  type MetricsStored,
  type MetricsView,
  type SizingSwitch,
} from "../../api";
import { debugNamespaceProblem } from "../../adminSettings";
import type { TrafficAdmin, TrafficAdminSource } from "../../traffic";
import type { SecurityAdmin } from "../../security";
import { withStepUp } from "../../auth/stepup";
import { splitFieldError, type ClusterForm, type FormField } from "../../clusters";
import { isDirty } from "../../dirty";
import { parseKubeconfig } from "../../kubeconfig";
import {
  emptyMetricsForm,
  isInClusterSvcUrl,
  metricsBody,
  metricsViewForm,
  metricsProblem,
  metricsTestLevel,
  metricsTestSummary,
  type MetricsForm,
} from "../../metrics";
import { generalFormOf, generalProblems } from "../clusterEdit";
import type { PrimaryValues } from "../PrimaryDialog";
import { entriesOf, isAdminRow, rowOf, type AccessRow, type ClusterEditModalProps } from "./types";

/** Creates the General (remote + primary) state slice. */
export function createGeneralSlice(
  props: ClusterEditModalProps,
  primary: () => boolean,
  restricted: () => boolean,
  configManaged: () => boolean,
  clusterEditable: () => boolean,
  busy: Accessor<boolean>,
  setSaveSummary: Setter<string>,
) {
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

  const genConnDirty = createMemo(() => {
    if (primary()) {
      if (props.managed || restricted() || props.settingsLoading) return false;
      return primKc().trim() !== primInit().kubeconfig.trim() || primCtx().trim() !== primInit().context.trim();
    }
    if (!clusterEditable()) return false;
    return isDirty(genInit(), genForm());
  });

  async function runClusterTest(): Promise<void> {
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
      if (Object.keys(p).length > 0) {
        setGenErrs(p);
        return;
      }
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

  return {
    genInit,
    setGenInit,
    genForm,
    setGenForm,
    genErrs,
    setGenErrs,
    genGeneralErr,
    setGenGeneralErr,
    genTest,
    setGenTest,
    genUnreachable,
    setGenUnreachable,
    genTesting,
    genEditCreds,
    setGenEditCreds,
    genCredStored,
    setGen,
    setGenMode: (mode: ClusterForm["mode"]) => {
      setGen("mode", mode);
      setGenEditCreds({});
      setGenErrs({});
      setGenTest(null);
    },
    kcInfo,
    kcContexts,
    primKc,
    primCtx,
    primErr,
    setPrimErr,
    onPrimKcInput: (v: string) => {
      setPrimTouched(true);
      setPrimKc(v);
      setPrimErr("");
      setSaveSummary("");
    },
    onPrimCtxInput: (v: string) => {
      setPrimTouched(true);
      setPrimCtx(v);
      setSaveSummary("");
    },
    genConnDirty,
    runClusterTest,
    discardGeneral: () => {
      setGenForm(genInit());
      setGenEditCreds({});
      setGenErrs({});
      setGenGeneralErr("");
      setGenUnreachable(false);
      setPrimKc(primInit().kubeconfig);
      setPrimCtx(primInit().context);
      setPrimTouched(false);
      setPrimErr("");
    },
  };
}

/** Creates the Access tab state slice. */
export function createAccessSlice(
  props: ClusterEditModalProps,
  restricted: () => boolean,
  clusterEditable: () => boolean,
  setSaveSummary: Setter<string>,
) {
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
  const [acSpacesLoaded, setAcSpacesLoaded] = createSignal(false);
  const [acBlockedNs, setAcBlockedNs] = createSignal<{ row: number; ns: string; kind: "not_in_helm" | "does_not_exist" } | null>(null);
  const [acErr, setAcErr] = createSignal("");
  const [acChecks, setAcChecks] = createSignal<Record<string, AccessCheckItem>>({});
  const [acChecking, setAcChecking] = createSignal(false);
  const [acCheckErr, setAcCheckErr] = createSignal("");
  let acHintsLoaded = false;
  let acCheckStarted = false;
  let acCheckSeq = 0;
  let acDisposed = false;
  onCleanup(() => {
    acDisposed = true;
  });

  const shared = () => props.cluster.mode === "shared";
  const ceiling = () => (shared() ? props.cluster.ceiling : undefined);
  // Known in-cluster Helm rbac.accessNamespaces (primary cluster, impersonation mode only; undefined = unknown).
  const acAllowedNs = () => (props.cluster.primary && !shared() ? props.cluster.accessNamespaces : undefined);
  const acNsEmpty = () => {
    const a = acAllowedNs();
    return a !== undefined && a.length === 0;
  };
  const acCanAcceptDraft = (draft: string) =>
    namespacePickerDecision(draft, acAllowedNs(), acSpaces(), acSpacesLoaded()).kind === "ok";
  const acDraftProblem = (): string => {
    for (const [i, r] of acRows().entries()) {
      const d = r.draft.trim();
      if (!d) continue;
      const decision = namespacePickerDecision(d, acAllowedNs(), acSpaces(), acSpacesLoaded());
      if (decision.kind === "invalid") return `row ${i + 1}: ${decision.message}`;
    }
    return "";
  };
  const acEntries = () => entriesOf(acRows(), acCanAcceptDraft);
  const acBaseEntries = () => effective(acBase);
  const acRefused = () => restricted() && adminRows(acEntries()) !== adminRows(acBase);

  const acOver = (i: number): string => {
    if (!shared()) return "";
    const e = entriesOf([acRows()[i]!], acCanAcceptDraft)[0]!;
    return ceilingProblem(ceiling(), e.role, e.namespaces, e.none);
  };

  const acRoleOptions = (i: number, list: readonly AccessEntry["role"][]) =>
    list.map((x) => {
      const r = acRows()[i]!;
      const d = r.draft.trim();
      const ns = d && acCanAcceptDraft(d) ? [...r.namespaces, d] : r.namespaces;
      const why = shared() ? ceilingProblem(ceiling(), x, x === "cluster-admin" ? [] : ns, x !== "cluster-admin" && r.none && ns.length === 0) : "";
      return { value: x, label: roleName(x), disabled: why !== "", note: why || undefined };
    });

  const acNsOptions = (i: number) => {
    const r = acRows()[i];
    return r ? namespacePickerOptions(r.namespaces, acSpaces(), acSpacesLoaded(), acAllowedNs()) : [];
  };

  const acPatch = (i: number, p: Partial<AccessRow>) => {
    setAcErr("");
    setSaveSummary("");
    if ("draft" in p) {
      const b = acBlockedNs();
      if (b && b.row === i && (p.draft ?? "").trim() !== b.ns) setAcBlockedNs(null);
    }
    setAcRows((rs) => rs.map((r, j) => (j === i ? { ...r, ...p } : r)));
  };
  const acAddRow = () => {
    if (restricted() && acNsEmpty()) return;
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
    setAcBlockedNs(null);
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
    const decision = namespacePickerDecision(v, acAllowedNs(), acSpaces(), acSpacesLoaded());
    if (decision.kind === "invalid") {
      setAcBlockedNs(null);
      return setAcErr(decision.message);
    }
    if (decision.kind === "not_in_helm") {
      setAcErr("");
      setAcBlockedNs({ row: i, ns: decision.namespace, kind: "not_in_helm" });
      return;
    }
    if (decision.kind === "does_not_exist") {
      setAcErr("");
      setAcBlockedNs({ row: i, ns: decision.namespace, kind: "does_not_exist" });
      return;
    }
    if (decision.kind === "ok") {
      setAcBlockedNs(null);
      acPatch(i, {
        namespaces: r.namespaces.includes(decision.namespace) ? r.namespaces : [...r.namespaces, decision.namespace],
        none: false,
        draft: "",
      });
    }
  };
  const acDoneEditing = (i: number) => {
    const r = acRows()[i];
    if (r && r.draft.trim() !== "") {
      if (acCanAcceptDraft(r.draft)) acCommit(i);
      else {
        const decision = namespacePickerDecision(r.draft, acAllowedNs(), acSpaces(), acSpacesLoaded());
        if (decision.kind === "not_in_helm" || decision.kind === "does_not_exist") {
          setAcBlockedNs({ row: i, ns: decision.namespace, kind: decision.kind });
        }
        setAcRows((rs) => rs.map((row, j) => (j === i ? { ...row, draft: "" } : row)));
      }
    }
    setAcEditing((p) => ({ ...p, [i]: false }));
  };
  const acLastAdmin = (i: number) => isAdminRow(acRows()[i]!) && acRows().filter(isAdminRow).length === 1;
  const acWide = () => acEntries().filter((e) => e.name !== "" && allNamespacesRow(e));
  const acWantedNs = createMemo(() => {
    const allowed = acAllowedNs();
    if (allowed === undefined) return "";
    for (const r of acRows()) {
      const w = typedWantedNamespace(r.draft, allowed, r.namespaces);
      if (w) return w;
    }
    const b = acBlockedNs();
    return b?.kind === "not_in_helm" ? b.ns : "";
  });
  const acNonExistentNs = createMemo(() => {
    const allowed = acAllowedNs();
    if (allowed === undefined || !acSpacesLoaded()) return "";
    const allowSet = new Set(allowed.map((n) => n.trim()).filter(Boolean));
    for (const r of acRows()) {
      const d = r.draft.trim();
      if (d && allowSet.has(d) && !acSpaces().includes(d)) return d;
    }
    const b = acBlockedNs();
    return b?.kind === "does_not_exist" ? b.ns : "";
  });
  const acShowPickerNote = createMemo(() => acAllowedNs() !== undefined && (acNsEmpty() || acWantedNs() !== ""));
  const acPickerSnippet = createMemo(() => {
    const allowed = acAllowedNs();
    if (allowed === undefined) return "";
    const wanted = acWantedNs();
    return accessNamespacesSnippet(allowed, wanted ? [wanted] : []);
  });
  const acCheckKey = (ns: string, role: string) => `${ns}\0${role}`;
  const acCheckOf = (ns: string, role: AccessEntry["role"]): AccessCheckItem | undefined => acChecks()[acCheckKey(ns, role)];
  const sortCheckItems = (list: AccessCheckItem[]) =>
    list.sort((a, b) => (a.namespace === b.namespace ? a.role.localeCompare(b.role) : a.namespace.localeCompare(b.namespace)));
  const acImpersonationDeniedItems = createMemo(() =>
    sortCheckItems(Object.values(acChecks()).filter((x) => x.status === "impersonation_not_allowed")),
  );
  const acRemoteImpersonationDenied = createMemo(() => (acAllowedNs() === undefined ? acImpersonationDeniedItems() : []));
  const acNoBindingItems = createMemo(() =>
    sortCheckItems(Object.values(acChecks()).filter((x) => x.status === "no_binding")),
  );
  const acUnknownItems = createMemo(() =>
    sortCheckItems(Object.values(acChecks()).filter((x) => x.status === "unknown")),
  );
  const hasNsScopedEntries = (list: readonly AccessEntry[] | undefined): boolean =>
    effective(list).some(
      (e) => !e.none && e.namespaces.length > 0 && (e.role === "viewer" || e.role === "editor" || e.role === "admin"),
    );
  const acHasNsRows = createMemo(() => hasNsScopedEntries(acEntries()));
  const acRowMissingNs = (i: number): string[] => rowMissingAccessNamespaces(entriesOf([acRows()[i]!], acCanAcceptDraft)[0]!, acAllowedNs());
  const acMissingNs = createMemo(() => {
    const allowed = acAllowedNs();
    if (allowed === undefined) return [];
    const miss = new Set(missingAccessNamespaces(acEntries(), allowed));
    for (const it of acImpersonationDeniedItems()) miss.add(it.namespace);
    return [...miss].sort();
  });
  const acMissingSnippet = createMemo(() => {
    const miss = acMissingNs();
    return miss.length > 0 ? accessNamespacesSnippet(acAllowedNs() ?? [], miss) : "";
  });
  const acIsMissingNs = (ns: string): boolean => {
    const allowed = acAllowedNs();
    return allowed !== undefined && !allowed.includes(ns);
  };

  function runAccessCheck(refresh = false) {
    if (shared() || !props.onCheckAccess) return;
    if (!hasNsScopedEntries(acBase)) {
      acCheckSeq++;
      setAcChecks({});
      setAcCheckErr("");
      setAcChecking(false);
      return;
    }
    const seq = ++acCheckSeq;
    setAcChecking(true);
    setAcCheckErr("");
    props.onCheckAccess(refresh).then(
      (res) => {
        if (acDisposed || seq !== acCheckSeq) return;
        const map: Record<string, AccessCheckItem> = {};
        for (const item of res.items ?? []) {
          map[acCheckKey(item.namespace, item.role)] = item;
        }
        setAcChecks(map);
        setAcChecking(false);
      },
      (e) => {
        if (acDisposed || seq !== acCheckSeq) return;
        setAcCheckErr(errorText(e).replace(/^\d+ /, "") || "could not check namespace access");
        setAcChecking(false);
      },
    );
  }

  function ensureAccessCheck() {
    if (acCheckStarted) return;
    acCheckStarted = true;
    runAccessCheck(false);
  }

  function recheckAccess() {
    acCheckStarted = true;
    runAccessCheck(true);
  }

  const accessDirty = createMemo(() => clusterEditable() && (JSON.stringify(acEntries()) !== acInitJson() || acDraftProblem() !== ""));

  function ensureAccessHints() {
    ensureAccessCheck();
    if (acHintsLoaded) return;
    acHintsLoaded = true;
    listUsers({ background: true }).then((r) => setAcUsers(r.users.map((u) => u.username)), () => {});
    listGroups({ background: true }).then((r) => setAcGroups(r.groups.map((g) => g.name)), () => {});
    const c = ceiling();
    if (c?.known) {
      setAcSpaces(c.namespaces.map((n) => n.name));
      setAcSpacesLoaded(true);
    } else {
      getNamespaces({ cluster: props.cluster.id, background: true }).then(
        (list) => {
          setAcSpaces(list);
          setAcSpacesLoaded(true);
        },
        () => {},
      );
    }
  }

  function resetAccess(list: readonly AccessEntry[] | undefined) {
    const next = makeInitialAccess(list);
    acFixed = next.fixedSet;
    acBefore = next.beforeSet;
    setAcRows(next.initialRows);
    setAcEditing({});
    setAcBlockedNs(null);
    setAcInitJson(next.json);
  }

  return {
    shared,
    ceiling,
    acRows,
    acEntries,
    acDraftProblem,
    acBaseEntries,
    acEditing,
    setAcEditing,
    acUsers,
    acGroups,
    acSpaces,
    acNsOptions,
    acNsEmpty,
    acWantedNs,
    acNonExistentNs,
    acShowPickerNote,
    acPickerSnippet,
    acDoneEditing,
    acErr,
    setAcErr,
    acRefused,
    isAcFixed: (r: AccessRow) => acFixed.has(r),
    isAcBefore: (e: AccessEntry) => acBefore.has(JSON.stringify(e)),
    acOver,
    acRoleOptions,
    acPatch,
    acAddRow,
    acRemove,
    acCommit,
    acLastAdmin,
    acWide,
    acAllowedNs,
    acRowMissingNs,
    acMissingNs,
    acMissingSnippet,
    acIsMissingNs,
    acIsStaleGroup: (name: string) => (props.cluster.staleGroups ?? []).includes(name),
    hasAccessCheck: () => !!props.onCheckAccess,
    acChecking,
    acCheckErr,
    acCheckOf,
    acHasNsRows,
    acRemoteImpersonationDenied,
    acNoBindingItems,
    acUnknownItems,
    ensureAccessCheck,
    runAccessCheck,
    recheckAccess,
    accessDirty,
    ensureAccessHints,
    applyAccessSaved: (all: AccessEntry[]) => {
      acBase = all;
      resetAccess(acBase);
    },
    discardAccess: () => {
      resetAccess(acBase);
      setAcErr("");
    },
  };
}

/** Creates the Metrics source tab state slice. */
export function createMetricsSlice(
  props: ClusterEditModalProps,
  primary: () => boolean,
  restricted: () => boolean,
  writable: () => boolean,
  busy: Accessor<boolean>,
  setSaveSummary: Setter<string>,
) {
  const [metricsView, setMetricsView] = createSignal<MetricsView | undefined>();
  const [metricsLoaded, setMetricsLoaded] = createSignal(false);
  const [metricsLoadErr, setMetricsLoadErr] = createSignal("");
  const [metricsInit, setMetricsInit] = createSignal<MetricsForm>(emptyMetricsForm());
  const [metricsF, setMetricsF] = createSignal<MetricsForm>(emptyMetricsForm());
  const [metricsRemoving, setMetricsRemoving] = createSignal(false);
  const [metricsErr, setMetricsErr] = createSignal("");
  const [metricsTesting, setMetricsTesting] = createSignal(false);
  const [metricsTestedKey, setMetricsTestedKey] = createSignal("");
  const [editingMetricsSecret, setEditingMetricsSecret] = createSignal(false);
  let metricsStarted = false;

  const isRemoteSvc = () => !primary() && !metricsF().direct && isInClusterSvcUrl(metricsF().url);
  const metricsStored = (): MetricsStored | undefined => metricsView()?.override;
  const setMetric = <K extends keyof MetricsForm>(k: K, v: MetricsForm[K]) => {
    const prevAuth = metricsF().authType;
    let next: MetricsForm = { ...metricsF(), [k]: v };
    if (!primary() && !next.direct && isInClusterSvcUrl(next.url)) {
      next = { ...next, authType: "none", username: "", secret: "" };
    }
    setMetricsF(next);
    if (k === "authType" || next.authType !== prevAuth) setEditingMetricsSecret(false);
    setMetricsTestedKey("");
    setMetricsErr("");
    setSaveSummary("");
  };

  function ensureMetrics() {
    if (metricsStarted) return;
    metricsStarted = true;
    props.onLoadMetrics().then(
      (v) => {
        setMetricsView(v);
        const form = metricsViewForm(v);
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

  /** The deployment sets this cluster's source (Helm metrics.clusters.<id> / --metrics-config): the fields are shown, not changed here. */
  const metricsHelmSet = () => (metricsView()?.helmFields?.length ?? 0) > 0;
  const discardMetrics = () => {
    setMetricsF(metricsInit());
    setEditingMetricsSecret(false);
    setMetricsRemoving(false);
    setMetricsTestedKey("");
    setMetricsErr("");
  };

  /** The form shows the deployment's source as it is: nothing typed, nothing set here. */
  const isDeploymentSource = () => metricsView()?.source === "default" && !!metricsInit().url && !isDirty(metricsInit(), metricsF());

  async function verifyMetricsConnection(): Promise<boolean> {
    const body = isDeploymentSource() ? null : metricsBody(metricsF());
    const key = JSON.stringify(body);
    setMetricsErr("");
    // The result is a one-shot message: it goes to the toast, not into the form.
    try {
      const res = await props.onTestMetrics(body);
      props.onFlash?.(`metrics source ${metricsTestSummary(res)}`, metricsTestLevel(res));
      if (!res.ok) {
        setMetricsTestedKey("");
        return false;
      }
      setMetricsTestedKey(key);
      return true;
    } catch (e) {
      setMetricsTestedKey("");
      props.onFlash?.(`metrics source test failed: ${e instanceof Error ? e.message.replace(/^\d+ /, "") : "no answer"}`, "err");
      return false;
    }
  }

  async function runMetricsTest(): Promise<void> {
    if (busy() || metricsTesting() || metricsRemoving()) return;
    const problem = isDeploymentSource() ? "" : metricsProblem(metricsF(), metricsStored(), props.cluster.id);
    if (problem) {
      setMetricsErr(problem);
      return;
    }
    setMetricsTesting(true);
    await verifyMetricsConnection();
    setMetricsTesting(false);
  }

  return {
    metricsView,
    setMetricsView,
    metricsLoaded,
    metricsLoadErr,
    setMetricsInit,
    metricsF,
    setMetricsF,
    metricsRemoving,
    setMetricsRemoving,
    metricsErr,
    setMetricsErr,
    metricsTesting,
    setMetricsTesting,
    metricsTestedKey,
    setMetricsTestedKey,
    editingMetricsSecret,
    setEditingMetricsSecret,
    isRemoteSvc,
    metricsStored,
    setMetric,
    ensureMetrics,
    metricsDirty,
    verifyMetricsConnection,
    runMetricsTest,
    stageMetricsRemove: () => {
      setMetricsRemoving(true);
      setMetricsErr("");
      setSaveSummary("");
    },
    undoMetricsRemove: () => {
      setMetricsRemoving(false);
      setMetricsErr("");
    },
    metricsHelmSet,
    discardMetrics,
  };
}

/** Creates the Right-sizing state slice (General tab). */
export function createSizingSlice(
  props: ClusterEditModalProps,
  restricted: () => boolean,
  setSaveSummary: Setter<string>,
) {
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

  /** Helm turns right-sizing on (rightsizing.enabled / --rightsizing): the switch is shown, not changed here. Off is the chart default, not a Helm choice. */
  const sizingHelmSet = () => !!sizingSw()?.deploymentEnabled;

  return {
    sizingSw,
    setSizingSw,
    sizingLoaded,
    sizingLoadErr,
    setSizingInit,
    sizingEnabled,
    setSizingEnabled,
    sizingErr,
    setSizingErr,
    ensureSizing,
    sizingDirty,
    onSizingChange: (checked: boolean) => {
      setSizingEnabled(checked);
      setSizingErr("");
      setSaveSummary("");
    },
    sizingHelmSet,
    discardSizing: () => {
      setSizingEnabled(sizingInit());
      setSizingErr("");
    },
  };
}

/** Creates the per-cluster AI Assistant policy state slice (folded into General, super-admin only). */
export function createAISlice(
  props: ClusterEditModalProps,
  restricted: () => boolean,
  setSaveSummary: Setter<string>,
) {
  const [aiView, setAiView] = createSignal<ClusterAIView | undefined>();
  const [aiLoaded, setAiLoaded] = createSignal(false);
  const [aiLoadErr, setAiLoadErr] = createSignal("");
  const [aiInitMode, setAiInitMode] = createSignal<ClusterAIMode>("all");
  const [aiInitModels, setAiInitModels] = createSignal<string[]>([]);
  const [aiMode, setAiMode] = createSignal<ClusterAIMode>("all");
  const [aiModels, setAiModels] = createSignal<string[]>([]);
  const [aiErr, setAiErr] = createSignal("");
  let aiStarted = false;

  const normModels = (ms: readonly string[]) => [...new Set(ms)].sort();

  function ensureAI() {
    if (restricted() || aiStarted || !props.onLoadAI) return;
    aiStarted = true;
    props.onLoadAI().then(
      (v) => {
        setAiView(v);
        const m = [...(v.models ?? [])];
        setAiInitMode(v.mode);
        setAiInitModels(normModels(m));
        setAiMode(v.mode);
        setAiModels(m);
        setAiLoaded(true);
      },
      (e) => {
        setAiLoadErr(e instanceof Error ? e.message.replace(/^\d+ /, "") : "cannot read AI model settings");
      },
    );
  }

  const aiDirty = createMemo(() => {
    if (restricted() || !aiLoaded() || aiView()?.writable === false) return false;
    if (aiMode() !== aiInitMode()) return true;
    if (aiMode() !== "selected") return false;
    return JSON.stringify(normModels(aiModels())) !== JSON.stringify(aiInitModels());
  });

  return {
    aiView,
    setAiView,
    aiLoaded,
    aiLoadErr,
    setAiInitMode,
    setAiInitModels,
    aiMode,
    setAiMode,
    aiModels,
    setAiModels,
    aiErr,
    setAiErr,
    normModels,
    ensureAI,
    aiDirty,
    hasAILoader: () => !!props.onLoadAI,
    onAIModeChange: (mode: ClusterAIMode) => {
      setAiMode(mode);
      setAiErr("");
      setSaveSummary("");
    },
    onAIModelToggle: (ref: string, checked: boolean) => {
      setAiModels((prev) => (checked ? (prev.includes(ref) ? prev : [...prev, ref]) : prev.filter((x) => x !== ref)));
      setAiErr("");
      setSaveSummary("");
    },
    onAIAll: () => {
      setAiModels((aiView()?.availableModels ?? []).map((m) => m.ref));
      setAiErr("");
      setSaveSummary("");
    },
    onAINone: () => {
      setAiModels([]);
      setAiErr("");
      setSaveSummary("");
    },
    discardAI: () => {
      setAiMode(aiInitMode());
      setAiModels([...aiInitModels()]);
      setAiErr("");
    },
  };
}

/** Creates the per-cluster Debug tab state slice (settings + read-only readiness Test). */
export function createDebugSlice(
  props: ClusterEditModalProps,
  restricted: () => boolean,
  writable: () => boolean,
  busy: Accessor<boolean>,
  setSaveSummary: Setter<string>,
) {
  const [debugView, setDebugView] = createSignal<ClusterDebugView | undefined>();
  const [debugLoaded, setDebugLoaded] = createSignal(false);
  const [debugLoadErr, setDebugLoadErr] = createSignal("");
  const [debugInit, setDebugInit] = createSignal({ enabled: false, nodeEnabled: false, nodeNamespace: "default" });
  const [debugEnabled, setDebugEnabled] = createSignal(false);
  const [debugNodeEnabled, setDebugNodeEnabled] = createSignal(false);
  const [debugNodeNS, setDebugNodeNS] = createSignal("default");
  const [debugErr, setDebugErr] = createSignal("");
  const [debugRemoving, setDebugRemoving] = createSignal(false);
  const [debugTesting, setDebugTesting] = createSignal(false);
  const [debugResetting, setDebugResetting] = createSignal(false);
  const [debugTest, setDebugTest] = createSignal<ClusterDebugTestResult | null>(null);
  // The cluster's namespaces, for the node debug namespace picker (free text stays allowed).
  const [debugSpaces, setDebugSpaces] = createSignal<string[]>([]);
  let debugStarted = false;

  function applyDebugView(v: ClusterDebugView) {
    const ns = v.nodeNamespace || "default";
    setDebugView(v);
    setDebugInit({ enabled: v.enabled, nodeEnabled: v.nodeEnabled, nodeNamespace: ns });
    setDebugEnabled(v.enabled);
    setDebugNodeEnabled(v.nodeEnabled);
    setDebugNodeNS(ns);
    setDebugRemoving(false);
    setDebugLoaded(true);
  }

  function ensureDebug() {
    if (debugStarted || !props.onLoadDebug) return;
    debugStarted = true;
    getNamespaces({ cluster: props.cluster.id, background: true }).then(setDebugSpaces, () => {});
    props.onLoadDebug().then(
      (v) => applyDebugView(v),
      (e) => {
        setDebugLoadErr(e instanceof Error ? e.message.replace(/^\d+ /, "") : "cannot read debug settings");
      },
    );
  }

  const debugCanEdit = () => !restricted() && writable() && (debugView()?.canEdit ?? true);
  /** A field the deployment sets (debug.clusters.<id> / --debug-clusters): shown, not changed here. */
  const debugHelmField = (f: "enabled" | "nodeEnabled" | "nodeNamespace") => !!debugView()?.helmFields?.includes(f);

  const debugDirty = createMemo(() => {
    if (!debugCanEdit() || !debugLoaded()) return false;
    if (debugRemoving()) return true;
    const init = debugInit();
    return (
      debugEnabled() !== init.enabled ||
      debugNodeEnabled() !== init.nodeEnabled ||
      debugNodeNS().trim() !== init.nodeNamespace
    );
  });

  async function runDebugTest(): Promise<void> {
    if (busy() || debugTesting() || !props.onTestDebug) return;
    const ns = debugCanEdit() && debugNodeEnabled() ? debugNodeNS().trim() : (debugView()?.nodeNamespace || "default");
    const prob = debugNamespaceProblem(ns);
    if (prob) {
      setDebugErr(`Node debug namespace: ${prob}`);
      return;
    }
    setDebugErr("");
    setDebugTest(null);
    setDebugTesting(true);
    try {
      setDebugTest(await props.onTestDebug(ns));
    } catch (e) {
      setDebugErr(errorText(e).replace(/^\d+ /, ""));
    }
    setDebugTesting(false);
  }

  async function resetDebugToDeployment(): Promise<void> {
    if (busy() || debugResetting() || !debugCanEdit()) return;
    setDebugErr("");
    setDebugResetting(true);
    try {
      const next = await withStepUp(() => resetClusterDebug(props.cluster.id));
      applyDebugView(next);
      setDebugTest(null);
      props.onFlash?.("Cluster debug settings reset to deployment defaults.", "ok");
    } catch (e) {
      setDebugErr(errorText(e).replace(/^\d+ /, ""));
    } finally {
      setDebugResetting(false);
    }
  }

  return {
    debugView,
    debugInit,
    applyDebugView,
    debugLoaded,
    debugLoadErr,
    debugEnabled,
    debugNodeEnabled,
    debugNodeNS,
    debugSpaces,
    debugErr,
    setDebugErr,
    debugRemoving,
    setDebugRemoving,
    debugTesting,
    debugResetting,
    debugTest,
    debugCanEdit,
    hasDebugLoader: () => !!props.onLoadDebug,
    ensureDebug,
    debugDirty,
    onDebugEnabledChange: (checked: boolean) => {
      setDebugRemoving(false);
      setDebugEnabled(checked);
      setDebugErr("");
      setSaveSummary("");
    },
    onDebugNodeEnabledChange: (checked: boolean) => {
      setDebugRemoving(false);
      setDebugNodeEnabled(checked);
      setDebugErr("");
      setSaveSummary("");
    },
    onDebugNodeNSInput: (v: string) => {
      setDebugRemoving(false);
      setDebugNodeNS(v);
      setDebugErr("");
      setSaveSummary("");
    },
    stageDebugRemove: () => {
      setDebugRemoving(true);
      setDebugErr("");
      setSaveSummary("");
    },
    undoDebugRemove: () => {
      setDebugRemoving(false);
      setDebugErr("");
      setSaveSummary("");
    },
    runDebugTest,
    resetDebugToDeployment,
    debugHelmField,
    discardDebug: () => {
      const init = debugInit();
      setDebugEnabled(init.enabled);
      setDebugNodeEnabled(init.nodeEnabled);
      setDebugNodeNS(init.nodeNamespace);
      setDebugRemoving(false);
      setDebugErr("");
    },
  };
}

/** Creates the Traffic map state slice (General tab, super-admin only). */
export function createTrafficSlice(
  props: ClusterEditModalProps,
  restricted: () => boolean,
  setSaveSummary: Setter<string>,
) {
  const [trafficView, setTrafficView] = createSignal<TrafficAdmin | undefined>();
  const [trafficLoaded, setTrafficLoaded] = createSignal(false);
  const [trafficLoadErr, setTrafficLoadErr] = createSignal("");
  const [trafficInitEnabled, setTrafficInitEnabled] = createSignal(false);
  const [trafficEnabled, setTrafficEnabled] = createSignal(false);
  const [trafficInitSource, setTrafficInitSource] = createSignal<TrafficAdminSource>("auto");
  const [trafficSource, setTrafficSource] = createSignal<TrafficAdminSource>("auto");
  const [trafficErr, setTrafficErr] = createSignal("");
  let trafficStarted = false;

  function applyTrafficView(v: TrafficAdmin) {
    setTrafficView(v);
    setTrafficInitEnabled(v.enabled);
    setTrafficEnabled(v.enabled);
    const src: TrafficAdminSource = v.source === "otel" || v.source === "obi" ? v.source : "auto";
    setTrafficInitSource(src);
    setTrafficSource(src);
    setTrafficLoaded(true);
  }

  function ensureTraffic() {
    if (restricted() || trafficStarted || !props.onLoadTraffic) return;
    trafficStarted = true;
    props.onLoadTraffic().then(
      (v) => applyTrafficView(v),
      (e) => {
        setTrafficLoadErr(e instanceof Error ? e.message.replace(/^\d+ /, "") : "cannot read traffic map settings");
      },
    );
  }

  const trafficEnabledHelmSet = () => !!trafficView()?.deploymentEnabled;
  const trafficSourceHelmSet = () => !!trafficView()?.helmSource;

  const trafficDirty = createMemo(() => {
    if (restricted() || !trafficLoaded() || trafficView()?.writable === false) return false;
    const enChanged = !trafficEnabledHelmSet() && trafficEnabled() !== trafficInitEnabled();
    const srcChanged = !trafficSourceHelmSet() && trafficSource() !== trafficInitSource();
    return enChanged || srcChanged;
  });

  return {
    trafficView,
    setTrafficView,
    applyTrafficView,
    trafficLoaded,
    trafficLoadErr,
    trafficInitEnabled,
    trafficEnabled,
    setTrafficEnabled,
    trafficInitSource,
    trafficSource,
    setTrafficSource,
    trafficErr,
    setTrafficErr,
    hasTrafficLoader: () => !!props.onLoadTraffic,
    ensureTraffic,
    trafficDirty,
    trafficEnabledHelmSet,
    trafficSourceHelmSet,
    onTrafficEnabledChange: (checked: boolean) => {
      setTrafficEnabled(checked);
      setTrafficErr("");
      setSaveSummary("");
    },
    onTrafficSourceChange: (src: TrafficAdminSource) => {
      setTrafficSource(src);
      setTrafficErr("");
      setSaveSummary("");
    },
    discardTraffic: () => {
      setTrafficEnabled(trafficInitEnabled());
      setTrafficSource(trafficInitSource());
      setTrafficErr("");
    },
  };
}

export function createSecuritySlice(
  props: ClusterEditModalProps,
  restricted: () => boolean,
  setSaveSummary: Setter<string>,
) {
  const [securityView, setSecurityView] = createSignal<SecurityAdmin | undefined>();
  const [securityLoaded, setSecurityLoaded] = createSignal(false);
  const [securityLoadErr, setSecurityLoadErr] = createSignal("");
  const [securityInitEnabled, setSecurityInitEnabled] = createSignal(false);
  const [securityEnabled, setSecurityEnabled] = createSignal(false);
  const [securityErr, setSecurityErr] = createSignal("");
  let securityStarted = false;

  function applySecurityView(v: SecurityAdmin) {
    setSecurityView(v);
    setSecurityInitEnabled(v.enabled);
    setSecurityEnabled(v.enabled);
    setSecurityLoaded(true);
  }

  function ensureSecurity() {
    if (restricted() || securityStarted || !props.onLoadSecurity) return;
    securityStarted = true;
    props.onLoadSecurity().then(
      (v) => applySecurityView(v),
      (e) => {
        setSecurityLoadErr(e instanceof Error ? e.message.replace(/^\d+ /, "") : "cannot read security check settings");
      },
    );
  }

  const securityEnabledHelmSet = () => !!securityView()?.deploymentEnabled;

  const securityDirty = createMemo(() => {
    if (restricted() || !securityLoaded() || securityView()?.writable === false) return false;
    return !securityEnabledHelmSet() && securityEnabled() !== securityInitEnabled();
  });

  return {
    securityView,
    setSecurityView,
    applySecurityView,
    securityLoaded,
    securityLoadErr,
    securityInitEnabled,
    securityEnabled,
    setSecurityEnabled,
    securityErr,
    setSecurityErr,
    hasSecurityLoader: () => !!props.onLoadSecurity,
    ensureSecurity,
    securityDirty,
    securityEnabledHelmSet,
    onSecurityEnabledChange: (checked: boolean) => {
      setSecurityEnabled(checked);
      setSecurityErr("");
      setSaveSummary("");
    },
    discardSecurity: () => {
      setSecurityEnabled(securityInitEnabled());
      setSecurityErr("");
    },
  };
}

export type GeneralSlice = ReturnType<typeof createGeneralSlice>;
export type AccessSlice = ReturnType<typeof createAccessSlice>;
export type MetricsSlice = ReturnType<typeof createMetricsSlice>;
export type SizingSlice = ReturnType<typeof createSizingSlice>;
export type TrafficSlice = ReturnType<typeof createTrafficSlice>;
export type SecuritySlice = ReturnType<typeof createSecuritySlice>;
export type AISlice = ReturnType<typeof createAISlice>;
export type DebugSlice = ReturnType<typeof createDebugSlice>;
