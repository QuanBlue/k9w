// Which section of the guide belongs to the view whose key help was open ("?" then "g").

const BY_TITLE: Record<string, string> = {
  Logs: "logs",
  Shell: "shell",
  Debug: "debug",
  Edit: "editor",
  "Port Forwards": "portforward",
  Overview: "health",
  Pulses: "health",
  "Right-sizing": "rightsizing",
  "Traffic map": "traffic",
  "Security check": "secscan",
  Alerts: "alerts",
  Bookmarks: "filters",
  "Can I": "related",
  Rules: "related",
  XRay: "related",
  Containers: "related",
  "Rollout history": "operate",
  History: "helm",
  Assistant: "assistant",
  Users: "users",
  "Audit log": "audit",
  Security: "server",
  Server: "server",
  AI: "ai",
  Clusters: "clusters",
  Statistics: "stats",
  Backup: "backup",
  Admin: "admin",
  Profile: "profile",
  Preferences: "profile",
  Telegram: "profile",
  "Chat apps": "profile",
  Activity: "profile",
};

export interface GuideFrom {
  /** The title of the key help. */
  title: string;
  ctxs: readonly string[];
}

export function sectionFor(from: GuideFrom): string {
  if (from.ctxs.includes("profile")) return "profile";
  const byTitle = BY_TITLE[from.title];
  if (byTitle) return byTitle;
  if (from.ctxs.includes("helm")) return "helm";
  if (from.ctxs.includes("text")) return "text";
  if (from.ctxs.includes("table")) return "lists";
  return "start";
}
