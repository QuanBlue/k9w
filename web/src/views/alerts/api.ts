// The Alerts section's calls (docs/api.md, "Alerts"). The bot token can be set and cleared but
// never read: a view only says whether a token is there and where it comes from.

import { request } from "../../api";

export const KINDS = ["crashloop", "oomkilled", "podfailed", "nodenotready", "pvcusage", "certexpiry", "security"] as const;
export type Kind = (typeof KINDS)[number];

export interface KindInfo {
  title: string;
  help: string;
  /** What the threshold counts; absent for a rule without one. */
  unit?: string;
}

export const KIND_INFO: Record<Kind, KindInfo> = {
  crashloop: { title: "Crash loop", help: "A container restarts again and again." },
  oomkilled: { title: "OOM killed", help: "A container ran out of memory within the last hour." },
  podfailed: { title: "Pod failed", help: "A pod has been in phase Failed for longer than this.", unit: "minutes" },
  nodenotready: { title: "Node not ready", help: "A node has not been Ready for longer than this.", unit: "minutes" },
  pvcusage: { title: "Volume almost full", help: "A volume claim is used above this share. Needs volumeStats.enabled.", unit: "percent" },
  certexpiry: { title: "Certificate expiring", help: "A TLS Secret's certificate ends within this time. Needs alerts.certificateExpiry in the chart.", unit: "days" },
  security: { title: "Suspected attack", help: "k9w flagged sign-in guessing, probing or a burst of deletions." },
};

export interface Rule {
  enabled: boolean;
  threshold?: number;
  include?: string[];
  exclude?: string[];
}

export type Role = "viewer" | "editor" | "admin";

export interface AlertSettings {
  rules: Record<Kind, Rule>;
  repeatHours: number;
  maxPerHour: number;
  chat: boolean;
  identity: { role: Role; namespaces: string[] };
  model: string;
}

export interface Delivery {
  id: string;
  at: string;
  kind: Kind | "test";
  state: "firing" | "repeat" | "resolved" | "test";
  count: number;
  items?: string[];
  result: "sent" | "failed" | "held";
  error?: string;
}

export interface AlertsView {
  /** Whether the alerts run now. */
  enabled: boolean;
  /** Who decided: "deployment" (--alerts, alerts.enabled) or "web" (the switch of this section). */
  enabledSource: "deployment" | "web";
  /** The default of the deployment, which the switch overrides. */
  deploymentEnabled: boolean;
  settings: AlertSettings;
  tokenSet: boolean;
  tokenProblem?: string;
  /** "file": a Secret of the deployment, which wins and cannot be changed here; "web": set here. */
  tokenSource?: "file" | "web";
  /** The console can store a token (no file of the deployment, and a key to seal it with). */
  tokenStorable: boolean;
  linked: boolean;
  chatTitle?: string;
  linkedAt?: string;
  codeExpires?: string;
  status: { replica?: string; botName?: string; lastPoll?: string; lastError?: string; lastErrorAt?: string; ruleErrors?: Partial<Record<Kind, string>> };
  deliveries: Delivery[];
  open: number;
  ai: boolean;
  models: string[];
  publicURL: string;
  limits: { questionsPerHour: number; questionsPerUserPerMinute: number };
}

export type AlertsAnswer = AlertsView;

export const getAlerts = (o: { background?: boolean } = {}) => request<AlertsAnswer>("/api/admin/alerts", o);
export const setAlertsEnabled = (enabled: boolean) => request<AlertsView>("/api/admin/alerts/enabled", { method: "PUT", body: { enabled } });
export const putAlertToken = (token: string) => request<AlertsView>("/api/admin/alerts/token", { method: "PUT", body: { token } });
export const deleteAlertToken = () => request<AlertsView>("/api/admin/alerts/token", { method: "DELETE" });
export const putAlertSettings = (s: AlertSettings) => request<AlertSettings>("/api/admin/alerts/settings", { method: "PUT", body: s });
export const newLinkCode = () => request<{ code: string; expires: string }>("/api/admin/alerts/link-code", { method: "POST", body: {} });
export const unlinkGroup = () => request<void>("/api/admin/alerts/link", { method: "DELETE" });
export const sendTest = () => request<void>("/api/admin/alerts/test", { method: "POST", body: {} });

/** "a, b c" as ["a","b","c"]. */
export const parseList = (s: string): string[] => [...new Set(s.split(/[\s,]+/).filter(Boolean))];
