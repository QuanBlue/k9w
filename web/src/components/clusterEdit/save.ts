// Unified Save orchestration for ClusterEditModal: validates all dirty tabs before any request,
// verifies Metrics source connectivity, and persists tabs in a safe order.

import type { Accessor, Setter } from "solid-js";
import { debugNamespaceProblem } from "../../adminSettings";
import { ADMIN_ROWS_ONLY, ceilingProblem, newAccessNamespaceProblem, roleName, tableProblem } from "../../access";
import type { ClusterAIBody, MetricsStored, PromotedLink } from "../../api";
import { labelProblem, type ClusterForm, type Look } from "../../clusters";
import { metricsBody, metricsForm, metricsProblem, metricsViewForm } from "../../metrics";
import {
  generalProblems,
  partialSaveSummary,
  saveOrderFor,
  type ClusterEditExtraTab,
  type ClusterEditTab,
  type ClusterEditTabId,
} from "../clusterEdit";
import type { PrimaryValues } from "../PrimaryDialog";
import type { AccessSlice, AISlice, DebugSlice, GeneralSlice, MetricsSlice, SecuritySlice, SizingSlice, TrafficSlice } from "./slices";
import type { ClusterEditModalProps } from "./types";

export interface ClusterEditSaveCtx {
  props: ClusterEditModalProps;
  restricted: () => boolean;
  primary: () => boolean;
  tabs: Accessor<ClusterEditTab[]>;
  dirtyTabs: Accessor<ClusterEditTabId[]>;
  extraTab: (id: ClusterEditTabId) => ClusterEditExtraTab | undefined;
  setBusy: Setter<boolean>;
  setSaveSummary: Setter<string>;
  setExtraErrs: Setter<Partial<Record<ClusterEditTabId, string>>>;
  selectTab: (id: ClusterEditTabId, focusTab?: boolean) => void;
  lookDirty: Accessor<boolean>;
  lookLabel: Accessor<string>;
  lookColor: Accessor<string>;
  setLookInit: Setter<Look>;
  setLookLabel: Setter<string>;
  setLookErr: Setter<string>;
  setLocalStale: Setter<boolean | undefined>;
  setRbacOpen: Setter<boolean>;
  bumpRbacReloadKey: () => void;
  gen: GeneralSlice;
  ac: AccessSlice;
  met: MetricsSlice;
  dbg: DebugSlice;
  sz: SizingSlice;
  tm: TrafficSlice;
  sec: SecuritySlice;
  ai: AISlice;
}

/** Validates every dirty tab before any API call; returns the first invalid tab or null. */
function validateDirtyTabs(ctx: ClusterEditSaveCtx, dirty: readonly ClusterEditTabId[]): ClusterEditTabId | null {
  let firstInvalid: ClusterEditTabId | null = null;
  const markInvalid = (id: ClusterEditTabId) => {
    if (firstInvalid === null) firstInvalid = id;
  };

  for (const id of dirty) {
    if (id === "general") {
      if (ctx.gen.genConnDirty()) {
        if (ctx.primary()) {
          if (!ctx.gen.primKc().trim()) {
            ctx.gen.setPrimErr("the kubeconfig path is required");
            markInvalid("general");
          }
        } else {
          const p = generalProblems(ctx.gen.genForm(), ctx.props.cluster);
          if (Object.keys(p).length > 0) {
            ctx.gen.setGenErrs(p);
            markInvalid("general");
          }
        }
      }
      if (ctx.lookDirty()) {
        const p = labelProblem(ctx.lookLabel().trim());
        if (p) {
          ctx.setLookErr(p);
          markInvalid("general");
        }
      }
      if (ctx.ai.aiDirty() && ctx.ai.aiMode() === "selected" && ctx.ai.aiModels().length === 0) {
        ctx.ai.setAiErr("select at least one model, or choose All or Off");
        markInvalid("general");
      }
    } else if (id === "access") {
      const all = ctx.ac.acEntries();
      const p = ctx.ac.acDraftProblem() || tableProblem(all);
      const nsErr = !p ? newAccessNamespaceProblem(ctx.ac.acBaseEntries(), all, ctx.ac.acAllowedNs()) : "";
      if (p) {
        ctx.ac.setAcErr(p);
        markInvalid("access");
      } else if (ctx.ac.acRefused()) {
        ctx.ac.setAcErr(ADMIN_ROWS_ONLY);
        markInvalid("access");
      } else if (nsErr) {
        ctx.ac.setAcErr(nsErr);
        markInvalid("access");
      } else if (ctx.ac.shared()) {
        for (const [i, e] of all.entries()) {
          if (ctx.ac.isAcBefore(e)) continue;
          const why = ceilingProblem(ctx.ac.ceiling(), e.role, e.namespaces, e.none);
          if (why) {
            ctx.ac.setAcErr(`row ${i + 1} (${e.name}): ${roleName(e.role)} is above what the kubeconfig can back: ${why}`);
            markInvalid("access");
            break;
          }
        }
      }
    } else if (id === "metrics") {
      if (!ctx.met.metricsRemoving()) {
        const p = metricsProblem(ctx.met.metricsF(), ctx.met.metricsStored(), ctx.props.cluster.id);
        if (p) {
          ctx.met.setMetricsErr(p);
          markInvalid("metrics");
        }
      }
    } else if (id === "debug") {
      if (ctx.dbg.debugEnabled() && ctx.dbg.debugNodeEnabled()) {
        const p = debugNamespaceProblem(ctx.dbg.debugNodeNS());
        if (p) {
          ctx.dbg.setDebugErr(`Node debug namespace: ${p}`);
          markInvalid("debug");
        }
      }
    } else if (id !== "rightsizing" && id !== "traffic" && id !== "security" && id !== "ai" && id !== "rbac") {
      const msg = ctx.extraTab(id)?.validate?.();
      if (msg) {
        ctx.setExtraErrs((prev) => ({ ...prev, [id]: msg }));
        markInvalid(id);
      }
    }
  }
  return firstInvalid;
}

/** Runs validation, metrics pre-check, ordered persistence, and post-save callbacks. */
export async function saveClusterEdit(ctx: ClusterEditSaveCtx): Promise<void> {
  ctx.setSaveSummary("");
  ctx.gen.setGenErrs({});
  ctx.gen.setGenGeneralErr("");
  ctx.gen.setPrimErr("");
  ctx.ac.setAcErr("");
  ctx.setLookErr("");
  ctx.met.setMetricsErr("");
  ctx.dbg.setDebugErr("");
  ctx.sz.setSizingErr("");
  ctx.tm.setTrafficErr("");
  ctx.sec.setSecurityErr("");
  ctx.ai.setAiErr("");
  ctx.setExtraErrs({});

  const dirty = ctx.dirtyTabs();

  // 1. Validate every dirty tab before sending any request.
  const firstInvalid = validateDirtyTabs(ctx, dirty);
  if (firstInvalid !== null) {
    ctx.selectTab(firstInvalid);
    return;
  }

  // 1b. Require Metrics source connection test to pass before saving any change there.
  if (dirty.includes("metrics") && !ctx.met.metricsRemoving()) {
    const bodyKey = JSON.stringify(metricsBody(ctx.met.metricsF()));
    if (ctx.met.metricsTestedKey() !== bodyKey) {
      ctx.setBusy(true);
      ctx.met.setMetricsTesting(true);
      const ok = await ctx.met.verifyMetricsConnection();
      ctx.met.setMetricsTesting(false);
      if (!ok) {
        ctx.setBusy(false);
        ctx.setSaveSummary("Metrics source connection test failed — fix the error and save again.");
        ctx.selectTab("metrics");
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
  ctx.setBusy(true);
  const order = saveOrderFor(dirty, ctx.primary());
  const saved: ClusterEditTabId[] = [];
  const failed: ClusterEditTabId[] = [];
  let aborted = false;
  let rbacStaleResult: boolean | undefined;
  let promotedResult: PromotedLink[] | undefined;
  let sizingResult: boolean | undefined;
  let trafficResult: boolean | undefined;
  let securityResult: boolean | undefined;
  let metricsClearedResult = false;
  let primaryPending: PrimaryValues | undefined;

  const saveLook = async () => {
    const look: Look = { label: ctx.lookLabel().trim(), color: ctx.lookColor() };
    const msg = await ctx.props.onSaveLook(look);
    if (msg) {
      ctx.setLookErr(msg);
      failTab("look", msg);
    } else {
      ctx.setLookInit(look);
      ctx.setLookLabel(look.label);
      saved.push("look");
    }
  };

  const saveSizing = async () => {
    const res = await ctx.props.onSaveSizing(ctx.sz.sizingEnabled());
    if (res.error) {
      ctx.sz.setSizingErr(res.error);
      failTab("rightsizing", res.error);
    } else {
      const en = res.enabled ?? ctx.sz.sizingEnabled();
      sizingResult = en;
      ctx.sz.setSizingEnabled(en);
      ctx.sz.setSizingInit(en);
      ctx.sz.setSizingSw((prev) => (prev ? { ...prev, enabled: en, enabledSource: "web" } : prev));
      saved.push("rightsizing");
    }
  };

  const saveTraffic = async () => {
    if (!ctx.props.onSaveTraffic) return;
    const body: { enabled?: boolean; source?: "auto" | "otel" | "obi" } = {};
    if (!ctx.tm.trafficEnabledHelmSet() && ctx.tm.trafficEnabled() !== ctx.tm.trafficInitEnabled()) {
      body.enabled = ctx.tm.trafficEnabled();
    }
    if (!ctx.tm.trafficSourceHelmSet() && ctx.tm.trafficSource() !== ctx.tm.trafficInitSource()) {
      body.source = ctx.tm.trafficSource();
    }
    const res = await ctx.props.onSaveTraffic(body);
    if (res.error) {
      ctx.tm.setTrafficErr(res.error);
      failTab("traffic", res.error);
    } else {
      if (res.view) {
        ctx.tm.applyTrafficView(res.view);
        trafficResult = res.view.enabled;
      } else {
        const cur = ctx.tm.trafficView();
        const en = body.enabled ?? ctx.tm.trafficEnabled();
        const src = body.source ?? ctx.tm.trafficSource();
        trafficResult = en;
        if (cur) {
          ctx.tm.applyTrafficView({
            ...cur,
            enabled: en,
            enabledSource: body.enabled !== undefined ? "web" : cur.enabledSource,
            source: src,
            sourceSource: body.source !== undefined ? "web" : cur.sourceSource,
          });
        }
      }
      saved.push("traffic");
    }
  };

  const saveSecurity = async () => {
    if (!ctx.props.onSaveSecurity) return;
    const en = ctx.sec.securityEnabled();
    const res = await ctx.props.onSaveSecurity({ enabled: en });
    if (res.error) {
      ctx.sec.setSecurityErr(res.error);
      failTab("security", res.error);
    } else {
      if (res.view) {
        ctx.sec.applySecurityView(res.view);
        securityResult = res.view.enabled;
      } else {
        const cur = ctx.sec.securityView();
        securityResult = en;
        if (cur) {
          ctx.sec.applySecurityView({
            ...cur,
            enabled: en,
            enabledSource: "web",
          });
        }
      }
      saved.push("security");
    }
  };

  const saveAI = async () => {
    if (!ctx.props.onSaveAI) return;
    const body: ClusterAIBody = {
      mode: ctx.ai.aiMode(),
      ...(ctx.ai.aiMode() === "selected" ? { models: ctx.ai.aiModels() } : {}),
    };
    const res = await ctx.props.onSaveAI(body);
    if (res.error) {
      ctx.ai.setAiErr(res.error);
      failTab("ai", res.error);
    } else {
      const nextView = res.view ?? (ctx.ai.aiView() ? { ...ctx.ai.aiView()!, mode: body.mode, models: body.models ?? [] } : undefined);
      if (nextView) ctx.ai.setAiView(nextView);
      const nextMode = nextView?.mode ?? body.mode;
      const nextModels = [...(nextView?.models ?? body.models ?? [])];
      ctx.ai.setAiInitMode(nextMode);
      ctx.ai.setAiInitModels(ctx.ai.normModels(nextModels));
      ctx.ai.setAiMode(nextMode);
      ctx.ai.setAiModels(nextModels);
      saved.push("ai");
    }
  };

  // On primary clusters, folded General sub-sections run before restarting tabs so any failure prevents restart.
  if (ctx.primary() && ctx.lookDirty()) await saveLook();
  if (ctx.primary() && !aborted && ctx.sz.sizingDirty()) await saveSizing();
  if (ctx.primary() && !aborted && ctx.tm.trafficDirty()) await saveTraffic();
  if (ctx.primary() && !aborted && ctx.sec.securityDirty()) await saveSecurity();
  if (ctx.primary() && !aborted && ctx.ai.aiDirty()) await saveAI();

  for (const id of order) {
    if (aborted) break;
    if (id === "general" && ctx.primary()) {
      if (ctx.gen.genConnDirty()) {
        if (failed.length > 0) continue;
        primaryPending = { kubeconfig: ctx.gen.primKc().trim(), context: ctx.gen.primCtx().trim() };
      }
      continue;
    }
    if (id === "general") {
      if (ctx.gen.genConnDirty()) {
        const fail = await ctx.props.onSaveGeneral(ctx.gen.genForm(), false);
        if (fail) {
          if (fail.test) {
            ctx.gen.setGenTest(fail.test);
            ctx.gen.setGenUnreachable(true);
          }
          if (fail.field) ctx.gen.setGenErrs({ [fail.field]: fail.text });
          else ctx.gen.setGenGeneralErr(fail.text);
          failTab("general", fail.text);
        } else {
          const nextForm: ClusterForm = {
            ...ctx.gen.genForm(),
            displayName: ctx.gen.genForm().displayName.trim(),
            kubeconfig: "",
            context: "",
            caData: "",
            token: "",
            clientCert: "",
            clientKey: "",
          };
          ctx.gen.setGenInit(nextForm);
          ctx.gen.setGenForm(nextForm);
          ctx.gen.setGenEditCreds({});
          ctx.gen.setGenUnreachable(false);
          ctx.gen.setGenTest(null);
          saved.push("general");
        }
      }
      if (!aborted && ctx.lookDirty()) await saveLook();
      if (!aborted && ctx.sz.sizingDirty()) await saveSizing();
      if (!aborted && ctx.tm.trafficDirty()) await saveTraffic();
      if (!aborted && ctx.sec.securityDirty()) await saveSecurity();
      if (!aborted && ctx.ai.aiDirty()) await saveAI();
    } else if (id === "access") {
      const all = ctx.ac.acEntries();
      const res = await ctx.props.onSaveAccess(all);
      if (res.error) {
        ctx.ac.setAcErr(res.error);
        failTab("access", res.error);
      } else {
        ctx.ac.applyAccessSaved(all);
        ctx.ac.runAccessCheck(true);
        if (res.rbacStale !== undefined) {
          ctx.setLocalStale(res.rbacStale);
          rbacStaleResult = res.rbacStale;
        }
        if (res.promoted?.length) promotedResult = res.promoted;
        ctx.bumpRbacReloadKey();
        saved.push("access");
      }
    } else if (id === "metrics") {
      if (ctx.met.metricsRemoving()) {
        const msg = await ctx.props.onClearMetrics();
        if (msg) {
          ctx.met.setMetricsErr(msg);
          failTab("metrics", msg);
        } else {
          metricsClearedResult = true;
          ctx.met.setMetricsView((v) => (v ? { ...v, source: v.default ? "default" : "none", override: undefined } : v));
          const back = metricsViewForm(ctx.met.metricsView());
          ctx.met.setMetricsInit(back);
          ctx.met.setMetricsF(back);
          ctx.met.setEditingMetricsSecret(false);
          ctx.met.setMetricsRemoving(false);
          saved.push("metrics");
        }
      } else {
        const body = metricsBody(ctx.met.metricsF());
        const msg = await ctx.props.onSaveMetrics(body);
        if (msg) {
          ctx.met.setMetricsErr(msg);
          failTab("metrics", msg);
        } else {
          const storedNext: MetricsStored = {
            url: body.url,
            direct: body.direct,
            filter: body.filter,
            authType: body.authType,
            username: body.username,
            secret: body.authType !== "none" ? "set" : undefined,
            caPEM: body.caPEM,
            insecureSkipTLSVerify: body.insecureSkipTLSVerify,
            timeout: body.timeout,
          };
          ctx.met.setMetricsView((v) => (v ? { ...v, source: "override", override: storedNext } : v));
          const clean = metricsForm(storedNext);
          ctx.met.setMetricsInit(clean);
          ctx.met.setMetricsF(clean);
          ctx.met.setMetricsTestedKey("");
          ctx.met.setEditingMetricsSecret(false);
          saved.push("metrics");
        }
      }
    } else if (id === "debug") {
      if (ctx.dbg.debugRemoving()) {
        const res = ctx.props.onResetDebug
          ? await ctx.props.onResetDebug()
          : ctx.props.onSaveDebug
            ? await ctx.props.onSaveDebug({ enabled: false, nodeEnabled: false, nodeNamespace: "default" })
            : { error: "cannot reset debug settings" };
        if (res.error) {
          ctx.dbg.setDebugErr(res.error);
          failTab("debug", res.error);
        } else {
          if (res.view) {
            ctx.dbg.applyDebugView(res.view);
          } else {
            const cur = ctx.dbg.debugView();
            ctx.dbg.applyDebugView({
              enabled: false,
              nodeEnabled: false,
              nodeNamespace: "default",
              source: "default",
              globalEnabled: cur?.globalEnabled ?? true,
              execEnabled: cur?.execEnabled ?? true,
              writable: cur?.writable ?? true,
              canEdit: cur?.canEdit ?? true,
            });
          }
          saved.push("debug");
        }
      } else if (ctx.props.onSaveDebug) {
        const visibleNS = ctx.dbg.debugEnabled() && ctx.dbg.debugNodeEnabled();
        const rawNS = ctx.dbg.debugNodeNS().trim() || "default";
        const nodeNamespace =
          visibleNS || !debugNamespaceProblem(rawNS)
            ? rawNS
            : ctx.dbg.debugInit().nodeNamespace || "default";
        const res = await ctx.props.onSaveDebug({
          enabled: ctx.dbg.debugEnabled(),
          nodeEnabled: ctx.dbg.debugNodeEnabled(),
          nodeNamespace,
        });
        if (res.error) {
          ctx.dbg.setDebugErr(res.error);
          failTab("debug", res.error);
        } else {
          if (res.view) {
            ctx.dbg.applyDebugView(res.view);
          } else {
            const cur = ctx.dbg.debugView();
            ctx.dbg.applyDebugView({
              enabled: ctx.dbg.debugEnabled(),
              nodeEnabled: ctx.dbg.debugNodeEnabled(),
              nodeNamespace: ctx.dbg.debugNodeNS().trim() || "default",
              source: "web",
              globalEnabled: cur?.globalEnabled ?? true,
              execEnabled: cur?.execEnabled ?? true,
              writable: cur?.writable ?? true,
              canEdit: cur?.canEdit ?? true,
            });
          }
          saved.push("debug");
        }
      }
    } else {
      const msg = await ctx.extraTab(id)?.save?.();
      if (msg) {
        ctx.setExtraErrs((prev) => ({ ...prev, [id]: msg }));
        failTab(id, msg);
      } else {
        saved.push(id);
      }
    }
  }

  ctx.setBusy(false);

  if (failed.length > 0) {
    const labelOf = (id: ClusterEditTabId) =>
      id === "look"
        ? "Label & colour"
        : id === "rightsizing"
          ? "Right-sizing"
          : id === "traffic"
            ? "Traffic map"
            : id === "security"
              ? "Security check"
              : id === "ai"
            ? "AI Assistant"
            : id === "rbac"
              ? "RBAC YAML"
              : (ctx.tabs().find((t) => t.id === id)?.label ?? id);
    ctx.setSaveSummary(partialSaveSummary(saved.map(labelOf), failed.map(labelOf)));
    ctx.selectTab(failed[0]!);
    if (saved.length > 0 || promotedResult?.length) {
      ctx.props.onSaved({
        saved,
        allDone: false,
        rbacStale: rbacStaleResult,
        promoted: promotedResult,
        sizingEnabled: sizingResult,
        trafficEnabled: trafficResult,
        securityEnabled: securityResult,
        metricsCleared: metricsClearedResult,
      });
    }
    return;
  }

  if (primaryPending) {
    ctx.props.onSaved({
      saved,
      allDone: true,
      rbacStale: rbacStaleResult,
      promoted: promotedResult,
      sizingEnabled: sizingResult,
      trafficEnabled: trafficResult,
      securityEnabled: securityResult,
      metricsCleared: metricsClearedResult,
      primaryPending,
    });
    ctx.props.onSavePrimary(primaryPending);
    return;
  }

  if (promotedResult?.length) {
    ctx.props.onClose();
    ctx.props.onSaved({
      saved,
      allDone: true,
      rbacStale: rbacStaleResult,
      promoted: promotedResult,
      sizingEnabled: sizingResult,
      trafficEnabled: trafficResult,
      securityEnabled: securityResult,
      metricsCleared: metricsClearedResult,
    });
    return;
  }

  ctx.props.onSaved({
    saved,
    allDone: true,
    rbacStale: rbacStaleResult,
    promoted: promotedResult,
    sizingEnabled: sizingResult,
    trafficEnabled: trafficResult,
    securityEnabled: securityResult,
    metricsCleared: metricsClearedResult,
  });

  if (rbacStaleResult && !ctx.restricted()) {
    ctx.setRbacOpen(true);
    ctx.selectTab("rbac");
    return;
  }

  ctx.props.onClose();
}
