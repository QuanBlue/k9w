// Pure validation, URL derivation, and status formatting helpers for the
// Mattermost-compatible alert channel (ADR 0026).

import type {
  AlertSettings,
  AlertsView,
  DeliveryChannel,
  MattermostConfigInput,
  MattermostSource,
  MattermostTestResult,
  MattermostView,
} from "./api";

/** 26 lowercase letters or digits (Mattermost API v4 channel ID format). */
export const CHANNEL_ID_RE = /^[a-z0-9]{26}$/;

export type ChannelType = "telegram" | "mattermost" | "both";

export const CHANNEL_TYPE_OPTIONS: readonly { value: ChannelType; label: string }[] = [
  { value: "telegram", label: "Telegram" },
  { value: "mattermost", label: "Mattermost-compatible" },
  { value: "both", label: "Both" },
];

export const DELIVERY_OPTIONS: readonly { value: DeliveryChannel; label: string }[] = [
  { value: "", label: "All configured (auto)" },
  ...CHANNEL_TYPE_OPTIONS,
];

export const EMPTY_MATTERMOST: MattermostView = {
  configured: false,
  source: "",
  configSource: "",
  channelSource: "",
  storable: false,
  apiUrl: "",
  wsUrl: "",
  channelId: "",
  channelName: "",
  linkedAt: "",
  botName: "",
  state: "off",
  lastConnect: "",
  lastError: "",
  lastErrorAt: "",
  suspendedUntil: "",
};

export interface MattermostFieldErrors {
  apiUrl?: string;
  wsUrl?: string;
  channelId?: string;
  token?: string;
}

export interface MattermostStateDisplay {
  badge: string;
  level: "ok" | "off" | "err";
  detail: string;
}

export type MattermostTestState =
  | { state: "running" }
  | { state: "ok"; text: string }
  | { state: "err"; error: string };

/** Effective alert delivery channel; absent defaults to "" (all configured channels automatically). */
export function effectiveDelivery(s?: Pick<AlertSettings, "delivery"> | null): DeliveryChannel {
  const d = s?.delivery;
  return d === "telegram" || d === "mattermost" || d === "both" ? d : "";
}

export function deliveryLabel(d: DeliveryChannel): string {
  if (d === "telegram") return "Telegram";
  if (d === "mattermost") return "Mattermost-compatible";
  if (d === "both") return "Both";
  return "All configured (auto)";
}

/** Infer which channel type(s) to display when delivery is automatic (""). */
export function inferredChannelType(
  v: Pick<AlertsView, "tokenSet" | "linked" | "tokenSource" | "linkSource" | "mattermost">,
): ChannelType {
  const hasTg = Boolean(v.tokenSet || v.linked || v.tokenSource === "file" || v.linkSource === "file");
  const mm = v.mattermost;
  const hasMm = Boolean(mm && (mm.configured || mm.source === "file" || mm.configSource === "file" || mm.channelSource === "file"));
  if (hasTg && hasMm) return "both";
  if (hasMm) return "mattermost";
  return "telegram";
}

/** Effective UI channel type: explicit delivery choice, or inferred from configured channels. */
export function effectiveChannelType(
  v: Pick<AlertsView, "tokenSet" | "linked" | "tokenSource" | "linkSource" | "mattermost"> & {
    settings?: Pick<AlertSettings, "delivery"> | null;
  },
  s?: Pick<AlertSettings, "delivery"> | null,
): ChannelType {
  const d = effectiveDelivery(s ?? v.settings);
  if (d === "telegram" || d === "mattermost" || d === "both") return d;
  return inferredChannelType(v);
}

/** Normalise an optional MattermostView from the API so every string field is safe to read. */
export function normalizeMattermost(mm?: Partial<MattermostView> | null, fallbackStorable = false): MattermostView {
  if (!mm) return { ...EMPTY_MATTERMOST, storable: fallbackStorable };
  const source: MattermostSource = mm.source === "web" || mm.source === "file" ? mm.source : "";
  const configSource: MattermostSource = mm.configSource === "web" || mm.configSource === "file" ? mm.configSource : "";
  const channelSource: MattermostSource = mm.channelSource === "web" || mm.channelSource === "file" ? mm.channelSource : "";
  const storable = source === "file" || configSource === "file" ? false : mm.storable !== undefined ? Boolean(mm.storable) : fallbackStorable;
  return {
    configured: Boolean(mm.configured),
    source,
    configSource,
    channelSource,
    storable,
    apiUrl: mm.apiUrl ?? "",
    wsUrl: mm.wsUrl ?? "",
    channelId: mm.channelId ?? "",
    channelName: mm.channelName ?? "",
    linkedAt: mm.linkedAt ?? "",
    botName: mm.botName ?? "",
    state: mm.state ?? "off",
    lastConnect: mm.lastConnect ?? "",
    lastError: mm.lastError ?? "",
    lastErrorAt: mm.lastErrorAt ?? "",
    suspendedUntil: mm.suspendedUntil ?? "",
  };
}

function isLoopbackHost(hostname: string): boolean {
  const h = hostname.toLowerCase().replace(/^\[|\]$/g, "");
  return h === "127.0.0.1" || h === "localhost" || h === "::1";
}

/** Validate REST base URL (https://, or http:// for loopback hosts only, without credentials/query/fragment). */
export function validateApiUrl(raw: string): string | null {
  const s = raw.trim();
  if (!s) return "API URL is required";
  if (/\s/.test(s)) return "API URL must not contain spaces";
  let u: URL;
  try {
    u = new URL(s);
  } catch {
    return "API URL must be a valid https:// URL";
  }
  if (!u.hostname || u.username || u.password || u.search || u.hash) {
    return "API URL must be a valid https:// URL without credentials, query, or fragment";
  }
  if (u.protocol !== "https:" && u.protocol !== "http:") {
    return "API URL must use https://";
  }
  if (u.protocol === "http:" && !isLoopbackHost(u.hostname)) {
    return "API URL must use https:// (http:// is allowed only for loopback hosts)";
  }
  return null;
}

/** Validate optional WebSocket URL (empty, or wss://, or ws:// for loopback hosts only, without credentials/query/fragment). */
export function validateWsUrl(raw: string): string | null {
  const s = raw.trim();
  if (!s) return null;
  if (/\s/.test(s)) return "WebSocket URL must not contain spaces";
  let u: URL;
  try {
    u = new URL(s);
  } catch {
    return "WebSocket URL must be a valid wss:// URL";
  }
  if (!u.hostname || u.username || u.password || u.search || u.hash) {
    return "WebSocket URL must be a valid wss:// URL without credentials, query, or fragment";
  }
  if (u.protocol !== "wss:" && u.protocol !== "ws:") {
    return "WebSocket URL must use wss://";
  }
  if (u.protocol === "ws:" && !isLoopbackHost(u.hostname)) {
    return "WebSocket URL must use wss:// (ws:// is allowed only for loopback hosts)";
  }
  return null;
}

/** Validate optional 26-char lowercase alphanumeric Channel ID (empty = direct messages only). */
export function validateChannelId(raw: string): string | null {
  const s = raw.trim();
  if (!s) return null;
  if (!CHANNEL_ID_RE.test(s)) return "Channel ID must be 26 lowercase letters or digits";
  return null;
}

/** Validate Mattermost-compatible configuration fields before PUT .../mattermost. */
export function validateMattermostDraft(draft: MattermostConfigInput, configured: boolean): MattermostFieldErrors {
  const errs: MattermostFieldErrors = {};
  const apiErr = validateApiUrl(draft.apiUrl);
  if (apiErr) errs.apiUrl = apiErr;
  const wsErr = validateWsUrl(draft.wsUrl);
  if (wsErr) errs.wsUrl = wsErr;
  const chErr = validateChannelId(draft.channelId);
  if (chErr) errs.channelId = chErr;
  if (!configured && !draft.token.trim()) {
    errs.token = "Bot token is required";
  }
  return errs;
}

/** Return the first validation error message, or null when all fields are valid. */
export function firstMattermostError(errs: MattermostFieldErrors): string | null {
  return errs.apiUrl ?? errs.wsUrl ?? errs.channelId ?? errs.token ?? null;
}

/** Validate inputs before POST .../mattermost/test. */
export function validateMattermostTest(
  draft: Pick<MattermostConfigInput, "apiUrl" | "channelId" | "token"> & { wsUrl?: string },
  hasToken: boolean,
): string | null {
  return (
    validateApiUrl(draft.apiUrl) ??
    (draft.wsUrl !== undefined ? validateWsUrl(draft.wsUrl) : null) ??
    validateChannelId(draft.channelId) ??
    (!hasToken && !draft.token.trim() ? "Bot token is required" : null)
  );
}

/** Derive default WebSocket URL from REST API URL: http(s) -> ws(s) + /api/v4/websocket. */
export function deriveMattermostWsUrl(apiUrl: string): string {
  if (validateApiUrl(apiUrl) !== null) return "";
  const u = new URL(apiUrl.trim());
  u.protocol = u.protocol === "https:" ? "wss:" : "ws:";
  u.search = "";
  u.hash = "";
  const cleanPath = u.pathname.replace(/\/+$/, "").replace(/\/api\/v4$/, "");
  u.pathname = cleanPath.endsWith("/api/v4/websocket") ? cleanPath : `${cleanPath}/api/v4/websocket`;
  return u.toString();
}

/** Format runtime Mattermost-compatible state into a badge, severity level, and status line. */
export function formatMattermostState(mm: MattermostView, formatTime: (s?: string) => string): MattermostStateDisplay {
  switch (mm.state) {
    case "ok": {
      const parts = ["Connected"];
      if (mm.botName) parts.push(`@${mm.botName}`);
      if (mm.lastConnect) parts.push(`last connect ${formatTime(mm.lastConnect)}`);
      return {
        badge: "ok",
        level: "ok",
        detail: parts.join(" · "),
      };
    }
    case "suspended":
      return {
        badge: "suspended",
        level: "err",
        detail: mm.suspendedUntil ? `Suspended until ${formatTime(mm.suspendedUntil)}` : "Suspended",
      };
    case "unauthorized":
      return {
        badge: "unauthorized",
        level: "err",
        detail: "Unauthorized: token rejected or bot disabled",
      };
    case "forbidden":
      return {
        badge: "forbidden",
        level: "err",
        detail: "Forbidden: missing capability",
      };
    case "error":
      return {
        badge: "error",
        level: "err",
        detail: mm.lastError ? `Error: ${mm.lastError}` : "Connection error",
      };
    case "off":
    default:
      return {
        badge: "off",
        level: "off",
        detail: mm.configured ? "Off" : "Not configured",
      };
  }
}

/** Format the response of POST .../alerts/mattermost/test for display. */
export function formatMattermostTestResult(res: MattermostTestResult): { state: "ok"; text: string } | { state: "err"; error: string } {
  if (!res.ok) {
    return { state: "err", error: res.error || "Mattermost-compatible test failed" };
  }
  const parts = ["ok"];
  if (res.botName) parts.push(`@${res.botName.replace(/^@/, "")}`);
  if (res.channelName) parts.push(`#${res.channelName.replace(/^#/, "")}`);
  return { state: "ok", text: parts.join(" · ") };
}
