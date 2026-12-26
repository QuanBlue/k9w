// Shared state controller for ClusterEditModal, created once per modal mount so switching
// tabs preserves all unsaved form input and reactive owners match the modal lifecycle.

import { createEffect, createMemo, createSignal } from "solid-js";
import type { Look } from "../../clusters";
import { isDirty } from "../../dirty";
import { initialTabFor, resolveTabId, visibleTabsFor, type ClusterEditTabId } from "../clusterEdit";
import type { RbacActs } from "../RbacDialog";
import type { SectionNavItem } from "../SectionNav";
import { saveClusterEdit } from "./save";
import { createAccessSlice, createAISlice, createDebugSlice, createGeneralSlice, createMetricsSlice, createSecuritySlice, createSizingSlice, createTrafficSlice } from "./slices";
import type { ClusterEditModalProps } from "./types";

/** Sections of General, each one entry of its sub-sidebar. */
export type GenSection = "connection" | "look" | "rightsizing" | "traffic" | "security" | "ai";

/** Creates the full ClusterEditModal store inside the modal's reactive owner. */
export function createClusterEditStore(props: ClusterEditModalProps) {
  const restricted = () => !!props.restricted;
  const primary = () => !!props.cluster.primary;
  const writable = () => props.writable;
  const configManaged = () => !primary() && !!props.cluster.managed;
  const clusterEditable = () => writable() && !configManaged();
  const inCluster = () => !!props.inCluster || !!props.managed;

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
  let sizingSectionEl: HTMLDivElement | undefined;
  let trafficSectionEl: HTMLDivElement | undefined;
  let securitySectionEl: HTMLDivElement | undefined;
  let aiSectionEl: HTMLDivElement | undefined;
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

  const met = createMetricsSlice(props, primary, restricted, writable, busy, setSaveSummary);
  const dbg = createDebugSlice(props, restricted, writable, busy, setSaveSummary);
  const sz = createSizingSlice(props, restricted, setSaveSummary);
  const tm = createTrafficSlice(props, restricted, setSaveSummary);
  const sec = createSecuritySlice(props, restricted, setSaveSummary);
  const ai = createAISlice(props, restricted, setSaveSummary);
  const generalDirty = createMemo(() => gen.genConnDirty() || lookDirty() || sz.sizingDirty() || tm.trafficDirty() || sec.securityDirty() || ai.aiDirty());

  // ---- General's sub-sidebar: one section at a time, remembered while the modal is open ----
  const initialGenSection = (): GenSection =>
    props.initialTab === "look"
      ? "look"
      : props.initialTab === "rightsizing" && !restricted()
        ? "rightsizing"
        : props.initialTab === "traffic" && !restricted()
          ? "traffic"
          : props.initialTab === "security" && !restricted()
            ? "security"
            : props.initialTab === "ai" && !restricted()
              ? "ai"
              : "connection";
  const [genSectionSel, setGenSection] = createSignal<GenSection>(initialGenSection());
  const genConnErr = () => (primary() ? gen.primErr() !== "" : gen.genGeneralErr() !== "" || Object.keys(gen.genErrs()).length > 0);
  const genSections = createMemo((): (SectionNavItem & { id: GenSection })[] => {
    const out: (SectionNavItem & { id: GenSection })[] = [
      { id: "connection", label: primary() ? "Kubeconfig" : "Connection", dirty: gen.genConnDirty(), err: genConnErr() },
      { id: "look", label: "Label & colour", dirty: lookDirty(), err: lookErr() !== "" },
    ];
    if (!restricted()) {
      out.push({ id: "rightsizing", label: "Right-sizing", dirty: sz.sizingDirty(), err: sz.sizingErr() !== "" || sz.sizingLoadErr() !== "" });
      if (tm.hasTrafficLoader()) {
        out.push({ id: "traffic", label: "Traffic map", dirty: tm.trafficDirty(), err: tm.trafficErr() !== "" || tm.trafficLoadErr() !== "" });
      }
      if (sec.hasSecurityLoader()) {
        out.push({ id: "security", label: "Security check", dirty: sec.securityDirty(), err: sec.securityErr() !== "" || sec.securityLoadErr() !== "" });
      }
      if (ai.hasAILoader()) out.push({ id: "ai", label: "AI Assistant models", dirty: ai.aiDirty(), err: ai.aiErr() !== "" || ai.aiLoadErr() !== "" });
    }
    return out;
  });
  const genSection = () => {
    const cur = genSectionSel();
    return genSections().some((x) => x.id === cur) ? cur : "connection";
  };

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
      case "debug":
        return dbg.debugDirty();
      default:
        return extraTab(id)?.dirty() ?? false;
    }
  };

  const hasTabError = (id: ClusterEditTabId): boolean => {
    switch (id) {
      case "general":
        return (
          (primary() ? gen.primErr() !== "" : gen.genGeneralErr() !== "" || Object.keys(gen.genErrs()).length > 0) ||
          lookErr() !== "" ||
          sz.sizingErr() !== "" ||
          sz.sizingLoadErr() !== "" ||
          tm.trafficErr() !== "" ||
          tm.trafficLoadErr() !== "" ||
          sec.securityErr() !== "" ||
          sec.securityLoadErr() !== "" ||
          ai.aiErr() !== "" ||
          ai.aiLoadErr() !== ""
        );
      case "access":
        return ac.acErr() !== "";
      case "metrics":
        return met.metricsErr() !== "" || met.metricsLoadErr() !== "";
      case "debug":
        return dbg.debugErr() !== "" || dbg.debugLoadErr() !== "";
      default:
        return !!(extraErrs()[id] || extraTab(id)?.error?.());
    }
  };

  const dirtyTabs = createMemo(() => tabs().map((t) => t.id).filter(isDirtyTab));
  const anyDirty = () => dirtyTabs().length > 0;

  function loadForTab(id: ClusterEditTabId) {
    if (id === "general" && !restricted()) {
      sz.ensureSizing();
      tm.ensureTraffic();
      sec.ensureSecurity();
      ai.ensureAI();
    } else if (id === "access") ac.ensureAccessHints();
    else if (id === "metrics") met.ensureMetrics();
    else if (id === "debug") dbg.ensureDebug();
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
    if (id === "look" || id === "rightsizing" || id === "traffic" || id === "security" || id === "ai") setGenSection(id === "look" ? "look" : restricted() ? "connection" : id);
    if (id === "look") {
      queueMicrotask(() => {
        lookSectionEl?.scrollIntoView?.({ block: "nearest" });
        document.getElementById?.("lk-label")?.focus?.({ preventScroll: true });
      });
    } else if (id === "rightsizing" && !restricted()) {
      queueMicrotask(() => {
        sizingSectionEl?.scrollIntoView?.({ block: "nearest" });
        document.getElementById?.("rs-enabled")?.focus?.({ preventScroll: true });
      });
    } else if (id === "traffic" && !restricted()) {
      queueMicrotask(() => {
        trafficSectionEl?.scrollIntoView?.({ block: "nearest" });
        document.getElementById?.("tm-enabled")?.focus?.({ preventScroll: true });
      });
    } else if (id === "security" && !restricted()) {
      queueMicrotask(() => {
        securitySectionEl?.scrollIntoView?.({ block: "nearest" });
        document.getElementById?.("sc-enabled")?.focus?.({ preventScroll: true });
      });
    } else if (id === "ai" && !restricted()) {
      queueMicrotask(() => aiSectionEl?.scrollIntoView?.({ block: "nearest" }));
    } else if (id === "rbac" && !restricted()) {
      setRbacOpen(true);
      queueMicrotask(() => rbacSectionEl?.scrollIntoView?.({ block: "nearest" }));
    }
  }

  function initMount() {
    loadForTab(active());
    if (!restricted()) {
      sz.ensureSizing();
      tm.ensureTraffic();
      sec.ensureSecurity();
      ai.ensureAI();
    }
    if (props.initialTab === "look") {
      queueMicrotask(() => {
        lookSectionEl?.scrollIntoView?.({ block: "nearest" });
        document.getElementById?.("lk-label")?.focus?.({ preventScroll: true });
      });
    } else if (props.initialTab === "rightsizing" && !restricted()) {
      queueMicrotask(() => {
        sizingSectionEl?.scrollIntoView?.({ block: "nearest" });
        document.getElementById?.("rs-enabled")?.focus?.({ preventScroll: true });
      });
    } else if (props.initialTab === "traffic" && !restricted()) {
      queueMicrotask(() => {
        trafficSectionEl?.scrollIntoView?.({ block: "nearest" });
        document.getElementById?.("tm-enabled")?.focus?.({ preventScroll: true });
      });
    } else if (props.initialTab === "security" && !restricted()) {
      queueMicrotask(() => {
        securitySectionEl?.scrollIntoView?.({ block: "nearest" });
        document.getElementById?.("sc-enabled")?.focus?.({ preventScroll: true });
      });
    } else if (props.initialTab === "ai" && !restricted()) {
      queueMicrotask(() => aiSectionEl?.scrollIntoView?.({ block: "nearest" }));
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
    dbg.discardDebug();
    sz.discardSizing();
    tm.discardTraffic();
    sec.discardSecurity();
    ai.discardAI();
    for (const t of props.extraTabs ?? []) t.discard?.();
    setExtraErrs({});
    setSaveSummary("");
  }

  const save = async () => {
    await saveClusterEdit({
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
      dbg,
      sz,
      tm,
      sec,
      ai,
    });
    // A failed Save never hides an error in a section that is not shown.
    if (active() === "general") {
      const bad = genSections().find((x) => x.err);
      if (bad) setGenSection(bad.id);
    }
  };

  return {
    ...gen,
    ...ac,
    ...met,
    ...dbg,
    ...sz,
    ...tm,
    ...sec,
    ...ai,
    openSetting: props.onOpenSetting,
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
    genSections,
    genSection,
    setGenSection,
    setTabBtn: (idx: number, el: HTMLButtonElement | undefined) => {
      tabBtns[idx] = el;
    },
    setLookSectionEl: (el: HTMLDivElement | undefined) => {
      lookSectionEl = el;
    },
    setSizingSectionEl: (el: HTMLDivElement | undefined) => {
      sizingSectionEl = el;
    },
    setTrafficSectionEl: (el: HTMLDivElement | undefined) => {
      trafficSectionEl = el;
    },
    setSecuritySectionEl: (el: HTMLDivElement | undefined) => {
      securitySectionEl = el;
    },
    setAiSectionEl: (el: HTMLDivElement | undefined) => {
      aiSectionEl = el;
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
    openRbacSection: () => {
      if (restricted()) return;
      setRbacOpen(true);
      queueMicrotask(() => {
        rbacSectionEl?.scrollIntoView?.({ block: "nearest" });
        rbacBox?.focus?.({ preventScroll: true });
      });
    },
    inCluster,
    extraTab,
    rbacReloadKey,
    rbacFocus,
    getOnMarkRbacApplied: () => props.onMarkRbacApplied,
    onRbacAppliedDone: () => {
      setLocalStale(false);
      if (!anyDirty()) props.onClose();
      else ac.runAccessCheck(true);
    },
    getOnFlash: () => props.onFlash,
    selectTab,
    initMount,
    discardAll,
    save,
  };
}

export type ClusterEditStore = ReturnType<typeof createClusterEditStore>;
