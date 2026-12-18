// Pure validation, URL derivation, and status formatting helpers for the
// Mattermost-compatible alert channel (ADR 0026).

import type {
  AlertChannelInput,
  AlertChannelType,
  AlertChannelView,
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

const TG_CHAT_ID_RE = /^-?[0-9]+$/;
const INT64_MIN = -(1n << 63n);
const INT64_MAX = (1n << 63n) - 1n;

export type ChannelType = AlertChannelType;

export const CHANNEL_TYPE_OPTIONS: readonly { value: ChannelType; label: string }[] = [
  { value: "telegram", label: "Telegram" },
  { value: "mattermost", label: "Mattermost-compatible" },
];

export const DELIVERY_OPTIONS: readonly { value: DeliveryChannel; label: string }[] = [
  { value: "", label: "All configured (auto)" },
  ...CHANNEL_TYPE_OPTIONS,
  { value: "both", label: "Both" },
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
  chatId?: string;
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

/** Client-side editable draft for one cluster alert channel row. */
export interface ChannelDraft {
  /** Stable client key for Solid `<For>` identity and DOM ids. */
  key: string;
  /** Server channel ID (empty for newly added rows before first save). */
  id: string;
  name: string;
  type: ChannelType;
  enabled: boolean;
  /** Write-only token typed by admin (never prefilled from server). */
  token: string;
  clearToken: boolean;
  /** Telegram fields: */
  chatId: string;
  /** "Receive messages"; false = send-only (k9w never reads the bot; needs a Chat ID). */
  receive: boolean;
  /** Mattermost-compatible fields: */
  apiUrl: string;
  wsUrl: string;
  channelId: string;
}

export function newChannelDraft(type: ChannelType = "telegram", key = ""): ChannelDraft {
  const k = key || `new-${Math.random().toString(36).slice(2, 10)}`;
  return {
    key: k,
    id: "",
    name: "",
    type,
    enabled: true,
    token: "",
    clearToken: false,
    chatId: "",
    receive: true,
    apiUrl: "",
    wsUrl: "",
    channelId: "",
  };
}

/** Resolve server channel list from AlertsView (synthesizing legacy top-level fields if channels is omitted). */
export function effectiveSavedChannels(
  v?: Partial<
    Pick<
      AlertsView,
      | "channels"
      | "tokenSet"
      | "tokenProblem"
      | "tokenSource"
      | "tokenStorable"
      | "linked"
      | "linkSource"
      | "chatId"
      | "chatTitle"
      | "linkedAt"
      | "codeExpires"
      | "status"
      | "mattermost"
    >
  > | null,
): AlertChannelView[] {
  if (!v) return [];
  if (v.channels !== undefined) return v.channels;
  const out: AlertChannelView[] = [];
  const hasTg = Boolean(v.tokenSet || v.linked || v.tokenSource === "file" || v.linkSource === "file");
  if (hasTg) {
    out.push({
      id: "telegram",
      type: "telegram",
      enabled: true,
      source: v.tokenSource === "file" || v.linkSource === "file" ? "file" : "web",
      storable: Boolean(v.tokenStorable),
      tokenSet: Boolean(v.tokenSet),
      tokenProblem: v.tokenProblem,
      tokenSource: v.tokenSource,
      linked: Boolean(v.linked),
      linkSource: v.linkSource,
      chatId: v.chatId,
      chatTitle: v.chatTitle,
      linkedAt: v.linkedAt,
      codeExpires: v.codeExpires,
      botName: v.status?.botName,
      canReadAllGroupMessages: v.status?.canReadAllGroupMessages,
      lastPoll: v.status?.lastPoll,
      lastError: v.status?.lastError,
      lastErrorAt: v.status?.lastErrorAt,
    });
  }
  const mm = v.mattermost;
  const hasMm = Boolean(mm && (mm.configured || mm.source === "file" || mm.configSource === "file" || mm.channelSource === "file"));
  if (hasMm && mm) {
    out.push({
      id: "mattermost",
      type: "mattermost",
      enabled: true,
      source: mm.source,
      storable: mm.storable,
      configured: mm.configured,
      configSource: mm.configSource,
      channelSource: mm.channelSource,
      tokenSet: mm.configured,
      apiUrl: mm.apiUrl,
      wsUrl: mm.wsUrl,
      channelId: mm.channelId,
      channelName: mm.channelName,
      linkedAt: mm.linkedAt,
      botName: mm.botName,
      state: mm.state,
      lastConnect: mm.lastConnect,
      lastError: mm.lastError,
      lastErrorAt: mm.lastErrorAt,
      suspendedUntil: mm.suspendedUntil,
    });
  }
  return out;
}

export function mattermostTarget(
  draft: Pick<ChannelDraft, "apiUrl" | "channelId">,
  saved?: Pick<AlertChannelView, "apiUrl" | "channelId" | "channelName">,
): string {
  const url = draft.apiUrl.trim();
  const id = draft.channelId.trim();
  const name = saved?.channelName?.trim();
  if (name && id && id === saved?.channelId?.trim() && url === saved?.apiUrl?.trim()) return name;
  return url && id ? `${url} · ${id}` : url || id || "not configured";
}

/** Convert AlertChannelView list from GET .../alerts into editable ChannelDraft rows. */
export function channelViewsToDrafts(
  v?: Parameters<typeof effectiveSavedChannels>[0],
): ChannelDraft[] {
  return effectiveSavedChannels(v).map((c) => ({
    key: c.id,
    id: c.id,
    name: c.name ?? "",
    type: c.type,
    enabled: c.enabled,
    token: "",
    clearToken: false,
    chatId: c.chatId ?? "",
    receive: c.receive !== false,
    apiUrl: c.apiUrl ?? "",
    wsUrl: c.wsUrl ?? "",
    channelId: c.channelId ?? "",
  }));
}

/** Compare local draft list against server channel list to check if channels changed. */
export function channelsDirty(drafts: readonly ChannelDraft[], saved: readonly AlertChannelView[] = []): boolean {
  if (drafts.length !== saved.length) return true;
  for (let i = 0; i < drafts.length; i++) {
    const d = drafts[i]!;
    const s = saved[i]!;
    if (d.id !== s.id || d.type !== s.type || d.enabled !== s.enabled) return true;
    if (s.nameSource !== "file" && d.name.trim() !== (s.name ?? "").trim()) return true;
    if (d.clearToken || d.token.trim() !== "") return true;
    if (d.type === "telegram") {
      if (d.chatId.trim() !== (s.chatId ?? "").trim() || d.receive !== (s.receive !== false)) {
        return true;
      }
    }
    if (d.type === "mattermost") {
      if (
        d.apiUrl.trim() !== (s.apiUrl ?? "").trim() ||
        d.wsUrl.trim() !== (s.wsUrl ?? "").trim() ||
        d.channelId.trim() !== (s.channelId ?? "").trim()
      ) {
        return true;
      }
    }
  }
  return false;
}

/** Validate one channel draft row before saving PUT .../alerts/channels. */
export function validateChannelDraft(d: ChannelDraft, existing?: AlertChannelView): string | null {
  if (d.type === "telegram") {
    if (existing?.linkSource === "file") return null;
    return validateTelegramChatId(d.chatId) ?? validateSendOnlyChatId(d);
  }
  if (d.type === "mattermost") {
    const isFileCfg = Boolean(existing?.configSource === "file" || existing?.source === "file");
    if (!isFileCfg) {
      const apiErr = validateApiUrl(d.apiUrl);
      if (apiErr) return apiErr;
      const wsErr = validateWsUrl(d.wsUrl);
      if (wsErr) return wsErr;
    }
    const chErr = validateChannelId(d.channelId);
    if (chErr) return chErr;
    const hasToken = Boolean(existing?.tokenSet) && !d.clearToken;
    if (!hasToken && !d.token.trim()) return "Bot token is required";
    return null;
  }
  return null;
}

export function channelDraftToInput(d: ChannelDraft, existing?: AlertChannelView): AlertChannelInput {
  const isNameFromFile = existing?.nameSource === "file";
  const isTgFileLink = d.type === "telegram" && existing?.linkSource === "file";
  const tgChatId = d.chatId.trim();
  const clearTgChatId = d.type === "telegram" && !isTgFileLink && tgChatId === "" && Boolean(existing?.chatId?.trim());
  return {
    ...(d.id ? { id: d.id } : {}),
    ...(!isNameFromFile && d.name.trim() ? { name: d.name.trim() } : {}),
    type: d.type,
    enabled: d.enabled,
    ...(d.token.trim() ? { token: d.token.trim() } : {}),
    ...(d.clearToken ? { clearToken: true } : {}),
    ...(d.type === "telegram" && !isTgFileLink && (tgChatId !== "" || clearTgChatId) ? { chatId: tgChatId } : {}),
    // Receive messages: sent only when changed (omitted keeps the stored value; new channels default to on).
    ...(d.type === "telegram" && existing?.receiveSource !== "file" && d.receive !== (existing ? existing.receive !== false : true)
      ? { receive: d.receive }
      : {}),
    ...(d.type === "mattermost"
      ? {
          apiUrl: d.apiUrl.trim(),
          ...(d.wsUrl.trim() ? { wsUrl: d.wsUrl.trim() } : {}),
          ...(d.channelId.trim() ? { channelId: d.channelId.trim() } : {}),
        }
      : {}),
  };
}

/** Format a ChannelView row as a compact MattermostView for status display helpers. */
export function channelViewAsMattermost(ch?: AlertChannelView | null, fallbackStorable = false): MattermostView {
  if (!ch || ch.type !== "mattermost") return { ...EMPTY_MATTERMOST, storable: fallbackStorable };
  return normalizeMattermost(
    {
      configured: ch.configured,
      source: ch.source,
      configSource: ch.configSource,
      channelSource: ch.channelSource,
      storable: ch.storable,
      apiUrl: ch.apiUrl,
      wsUrl: ch.wsUrl,
      channelId: ch.channelId,
      channelName: ch.channelName,
      linkedAt: ch.linkedAt,
      botName: ch.botName,
      state: ch.state,
      lastConnect: ch.lastConnect,
      lastError: ch.lastError,
      lastErrorAt: ch.lastErrorAt,
      suspendedUntil: ch.suspendedUntil,
    },
    fallbackStorable,
  );
}

/** Checks whether any part of a saved channel comes from deployment files (Helm / ConfigMap). */
export function isChannelFileManaged(
  ch?: Pick<AlertChannelView, "source" | "tokenSource" | "configSource" | "channelSource" | "linkSource"> | null,
): boolean {
  return Boolean(
    ch &&
      (ch.source === "file" ||
        ch.tokenSource === "file" ||
        ch.configSource === "file" ||
        ch.channelSource === "file" ||
        ch.linkSource === "file"),
  );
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

/** Validate optional Telegram numeric chat ID (non-zero signed 64-bit integer; positive allowed for private chats). */
export function validateTelegramChatId(raw: string): string | null {
  const s = raw.trim();
  if (!s) return null;
  if (!TG_CHAT_ID_RE.test(s)) return "Chat ID must be a non-zero integer (e.g. -1001234567890)";
  const n = BigInt(s);
  if (n === 0n) return "Chat ID must not be 0";
  if (n < INT64_MIN || n > INT64_MAX) return "Chat ID must fit a 64-bit integer";
  return null;
}

/** A send-only Telegram channel (Receive messages off) must name its chat: k9w cannot link a group by code without reading messages. */
export const SEND_ONLY_NEEDS_CHAT = "Receive messages is off: a send-only channel needs a Chat ID";

export function validateSendOnlyChatId(d: Pick<ChannelDraft, "type" | "receive" | "chatId">): string | null {
  return d.type === "telegram" && !d.receive && d.chatId.trim() === "" ? SEND_ONLY_NEEDS_CHAT : null;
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
