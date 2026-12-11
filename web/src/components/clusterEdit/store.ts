// Shared state controller for ClusterEditModal, created once per modal mount so switching
// tabs preserves all unsaved form input and reactive owners match the modal lifecycle.

import { createEffect, createMemo, createSignal } from "solid-js";
import type { Look } from "../../clusters";
import { isDirty } from "../../dirty";
import { initialTabFor, resolveTabId, visibleTabsFor, type ClusterEditTabId } from "../clusterEdit";
import type { RbacActs } from "../RbacDialog";
import { saveClusterEdit } from "./save";
import { createAccessSlice, createGeneralSlice, createMetricsSlice, createSizingSlice } from "./slices";
import type { ClusterEditModalProps } from "./types";

/** Creates the full ClusterEditModal store inside the modal's reactive owner. */
export function createClusterEditStore(props: ClusterEditModalProps) {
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

  const gen = createGeneralSlice(props, primary, restricted, configManaged, clusterEditable, busy, setSaveSummary);
  const ac = createAccessSlice(props, restricted, clusterEditable, setSaveSummary);

  // ---- Tab 3: Label & colour ----
  const [lookInit, setLookInit] = createSignal<Look>({ label: props.cluster.label ?? "", color: props.cluster.color ?? "" });
  const [lookLabel, setLookLabel] = createSignal(lookInit().label);
  const [lookColor, setLookColor] = createSignal(lookInit().color);
  const [lookErr, setLookErr] = createSignal("");

  const lookDirty = createMemo(() => clusterEditable() && isDirty(lookInit(), { label: lookLabel(), color: lookColor() }));
  const generalDirty = createMemo(() => gen.genConnDirty() || lookDirty());

  const met = createMetricsSlice(props, restricted, writable, busy, setSaveSummary);
  const sz = createSizingSlice(props, restricted, setSaveSummary);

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
        return ac.accessDirty();
      case "metrics":
        return met.metricsDirty();
      case "rightsizing":
        return sz.sizingDirty();
      default:
        return extraTab(id)?.dirty() ?? false;
    }
  };

  const hasTabError = (id: ClusterEditTabId): boolean => {
    switch (id) {
      case "general":
        return (primary() ? gen.primErr() !== "" : gen.genGeneralErr() !== "" || Object.keys(gen.genErrs()).length > 0) || lookErr() !== "";
      case "access":
        return ac.acErr() !== "";
      case "metrics":
        return met.metricsErr() !== "" || met.metricsLoadErr() !== "";
      case "rightsizing":
        return sz.sizingErr() !== "" || sz.sizingLoadErr() !== "";
      default:
        return !!(extraErrs()[id] || extraTab(id)?.error?.());
    }
  };

  const dirtyTabs = createMemo(() => tabs().map((t) => t.id).filter(isDirtyTab));
  const anyDirty = () => dirtyTabs().length > 0;

  function loadForTab(id: ClusterEditTabId) {
    if (id === "access") ac.ensureAccessHints();
    else if (id === "metrics") met.ensureMetrics();
    else if (id === "rightsizing") sz.ensureSizing();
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

  function initMount() {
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
  }

  function discardAll() {
    gen.discardGeneral();
    ac.discardAccess();
    setLookLabel(lookInit().label);
    setLookColor(lookInit().color);
    setLookErr("");
    met.discardMetrics();
    sz.discardSizing();
    for (const t of props.extraTabs ?? []) t.discard?.();
    setExtraErrs({});
    setSaveSummary("");
  }

  const save = () =>
    saveClusterEdit({
      props,
      restricted,
      primary,
      tabs,
      dirtyTabs,
      extraTab,
      setBusy,
      setSaveSummary,
      setExtraErrs,
      selectTab,
      lookDirty,
      lookLabel,
      lookColor,
      setLookInit,
      setLookLabel,
      setLookErr,
      setLocalStale,
      setRbacOpen,
      bumpRbacReloadKey: () => setRbacReloadKey((k) => k + 1),
      gen,
      ac,
      met,
      sz,
    });

  return {
    ...gen,
    ...ac,
    ...met,
    ...sz,
    cluster: () => props.cluster,
    restricted,
    primary,
    writable,
    configManaged,
    clusterEditable,
    managed: () => !!props.managed,
    settingsLoading: () => !!props.settingsLoading,
    kubeconfigInfo: () => props.kubeconfig,
    contextInfo: () => props.context,
    tabs,
    active,
    busy,
    showKeys,
    setShowKeys,
    saveSummary,
    extraErrs,
    visitedExtra,
    dirtyTabs,
    anyDirty,
    isDirtyTab,
    hasTabError,
    setTabBtn: (idx: number, el: HTMLButtonElement | undefined) => {
      tabBtns[idx] = el;
    },
    setLookSectionEl: (el: HTMLDivElement | undefined) => {
      lookSectionEl = el;
    },
    setRbacSectionEl: (el: HTMLDivElement | undefined) => {
      rbacSectionEl = el;
    },
    setRbacBox: (el: HTMLDivElement | undefined) => {
      rbacBox = el;
    },
    getRbacBox: () => rbacBox,
    rbacActs,
    setRbacActs,
    lookLabel,
    lookColor,
    lookErr,
    onLookLabelInput: (v: string) => {
      setLookLabel(v);
      setLookErr("");
      setSaveSummary("");
    },
    onLookColorChange: (v: string) => {
      setLookColor(v);
      setLookErr("");
      setSaveSummary("");
    },
    rbacStale,
    rbacOpen,
    toggleRbacOpen: () => {
      const next = !rbacOpen();
      if (!next) rbacBox = undefined;
      setRbacOpen(next);
    },
    rbacReloadKey,
    rbacFocus,
    getOnMarkRbacApplied: () => props.onMarkRbacApplied,
    onRbacAppliedDone: () => {
      setLocalStale(false);
      if (!anyDirty()) props.onClose();
    },
    getOnFlash: () => props.onFlash,
    selectTab,
    initMount,
    discardAll,
    save,
  };
}

export type ClusterEditStore = ReturnType<typeof createClusterEditStore>;
