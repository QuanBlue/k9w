// Shared types and row helpers for the tabbed ClusterEditModal.

import type {
  AccessCheckResult,
  AccessEntry,
  AdminCluster,
  ClusterAIBody,
  ClusterAIView,
  ClusterDebugBody,
  ClusterDebugTestResult,
  ClusterDebugView,
  ClusterTest,
  MetricsBody,
  MetricsTest,
  MetricsView,
  PromotedLink,
  SettingInfo,
  SizingSwitch,
} from "../../api";
import { ADMIN_GROUP, cleanTable } from "../../access";
import type { TrafficAdmin, TrafficAdminSource } from "../../traffic";
import type { SecurityAdmin } from "../../security";
import type { FlashLevel } from "../../views/env";
import type { AuthMode, ClusterForm } from "../../clusters";
import type { Look } from "../../clusters";
import type { SaveFailure } from "../ClusterDialog";
import type { ClusterEditExtraTab, ClusterEditTabId } from "../clusterEdit";
import type { PrimaryValues } from "../PrimaryDialog";

export interface AccessRow {
  subject: "user" | "group";
  name: string;
  role: AccessEntry["role"];
  namespaces: string[];
  none: boolean;
  draft: string;
}

export const rowOf = (e: AccessEntry): AccessRow => ({
  subject: e.subject,
  name: e.name,
  role: e.role as AccessRow["role"],
  namespaces: [...e.namespaces],
  none: !!e.none,
  draft: "",
});

export const entriesOf = (rows: readonly AccessRow[], acceptDraft?: (draft: string) => boolean): AccessEntry[] =>
  cleanTable(
    rows.map((r) => {
      const d = r.draft.trim();
      const useDraft = d !== "" && (acceptDraft ? acceptDraft(d) : true);
      return {
        subject: r.subject,
        name: r.name,
        role: r.role,
        namespaces: useDraft ? [...r.namespaces, d] : r.namespaces,
        none: r.none && !useDraft,
      };
    }),
  );

export const SUBJECTS = ["user", "group"];
export const isAdminRow = (r: AccessRow) => r.subject === "group" && r.name.trim() === ADMIN_GROUP;
export const wholeCluster = (role: AccessRow["role"]) => role === "custom" || role === "cluster-admin";

export const AUTH_MODES: { id: AuthMode; label: string; note: string }[] = [
  { id: "kubeconfig", label: "kubeconfig", note: "paste a kubeconfig; its chosen context is used" },
  { id: "token", label: "token", note: "API server URL, CA and a bearer token" },
  { id: "clientCert", label: "client certificate", note: "API server URL, CA, certificate and key" },
];

export const KEEP = "unchanged, leave empty to keep";

export interface ClusterEditSavedEvent {
  saved: ClusterEditTabId[];
  allDone: boolean;
  rbacStale?: boolean;
  promoted?: PromotedLink[];
  sizingEnabled?: boolean;
  trafficEnabled?: boolean;
  securityEnabled?: boolean;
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
  /** True when k9w runs in a Kubernetes cluster (Helm deployment). */
  inCluster?: boolean;
  /** Optional pluggable extra tabs (e.g. per-cluster Alerts). */
  extraTabs?: readonly ClusterEditExtraTab[];

  onTestCluster: (f: ClusterForm | null) => Promise<ClusterTest>;
  onSaveGeneral: (f: ClusterForm, force: boolean) => Promise<SaveFailure | null>;
  onSavePrimary: (v: PrimaryValues) => void;
  onSaveAccess: (access: AccessEntry[]) => Promise<{ error?: string; rbacStale?: boolean; promoted?: PromotedLink[] }>;
  onCheckAccess?: (refresh?: boolean) => Promise<AccessCheckResult>;
  onSaveLook: (look: Look) => Promise<string | null>;
  onLoadMetrics: () => Promise<MetricsView>;
  onSaveMetrics: (body: MetricsBody) => Promise<string | null>;
  /** null tests the source in use (the deployment's, whose secret the form does not have). */
  onTestMetrics: (body: MetricsBody | null) => Promise<MetricsTest>;
  onClearMetrics: () => Promise<string | null>;
  onLoadSizing: () => Promise<SizingSwitch>;
  onSaveSizing: (enabled: boolean) => Promise<{ enabled?: boolean; error?: string }>;
  onLoadTraffic?: () => Promise<TrafficAdmin>;
  onSaveTraffic?: (body: { enabled?: boolean; source?: TrafficAdminSource }) => Promise<{ view?: TrafficAdmin; error?: string }>;
  onLoadSecurity?: () => Promise<SecurityAdmin>;
  onSaveSecurity?: (body: { enabled: boolean }) => Promise<{ view?: SecurityAdmin; error?: string }>;
  onLoadAI?: () => Promise<ClusterAIView>;
  onSaveAI?: (body: ClusterAIBody) => Promise<{ view?: ClusterAIView; error?: string }>;
  onLoadDebug?: () => Promise<ClusterDebugView>;
  onSaveDebug?: (body: ClusterDebugBody) => Promise<{ view?: ClusterDebugView; error?: string }>;
  onResetDebug?: () => Promise<{ view?: ClusterDebugView; error?: string }>;
  onTestDebug?: (nodeNamespace?: string) => Promise<ClusterDebugTestResult>;
  onOpenSetting?: (key: string) => void;
  onMarkRbacApplied: () => Promise<boolean>;
  onSaved: (ev: ClusterEditSavedEvent) => void;
  onFlash?: (text: string, kind?: FlashLevel) => void;
  onClose: () => void;
}
