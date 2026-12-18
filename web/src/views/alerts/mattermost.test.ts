// Unit tests for Mattermost-compatible validation, URL derivation, and state formatting.
import { describe, expect, it } from "vitest";
import {
  CHANNEL_TYPE_OPTIONS,
  channelDraftToInput,
  channelsDirty,
  channelViewsToDrafts,
  deliveryLabel,
  deriveMattermostWsUrl,
  effectiveDelivery,
  effectiveSavedChannels,
  EMPTY_MATTERMOST,
  firstMattermostError,
  formatMattermostState,
  formatMattermostTestResult,
  mattermostTarget,
  newChannelDraft,
  normalizeMattermost,
  SEND_ONLY_NEEDS_CHAT,
  validateApiUrl,
  validateChannelDraft,
  validateChannelId,
  validateMattermostDraft,
  validateMattermostTest,
  validateSendOnlyChatId,
  validateTelegramChatId,
  validateWsUrl,
} from "./mattermost";

const VALID_CH = "chan000000000000000alerts0";

describe("Mattermost-compatible helpers", () => {
  it("shows the linked group name only for the matching server and channel", () => {
    const draft = { apiUrl: "https://chat.example.com", channelId: VALID_CH };
    const saved = { ...draft, channelName: "Ops Alerts" };
    expect(mattermostTarget(draft, saved)).toBe("Ops Alerts");
    expect(mattermostTarget(draft, draft)).toBe(`${draft.apiUrl} · ${VALID_CH}`);
    expect(mattermostTarget({ ...draft, channelId: "other" }, saved)).toBe(`${draft.apiUrl} · other`);
    expect(mattermostTarget({ ...draft, apiUrl: "https://other.example.com" }, saved)).toBe(`https://other.example.com · ${VALID_CH}`);
    expect(mattermostTarget({ ...draft, channelId: "" }, saved)).toBe(draft.apiUrl);
  });

  it("exposes only Telegram and Mattermost-compatible channel types, converts legacy views, and tracks dirty drafts", () => {
    expect(CHANNEL_TYPE_OPTIONS.map((o) => o.value)).toEqual(["telegram", "mattermost"]);
    expect(effectiveDelivery(undefined)).toBe("");
    expect(effectiveDelivery(null)).toBe("");
    expect(effectiveDelivery({})).toBe("");
    expect(effectiveDelivery({ delivery: "" })).toBe("");
    expect(effectiveDelivery({ delivery: "telegram" })).toBe("telegram");
    expect(effectiveDelivery({ delivery: "mattermost" })).toBe("mattermost");
    expect(effectiveDelivery({ delivery: "both" })).toBe("both");
    expect(deliveryLabel("")).toBe("All configured (auto)");
    expect(deliveryLabel("telegram")).toBe("Telegram");
    expect(deliveryLabel("mattermost")).toBe("Mattermost-compatible");
    expect(deliveryLabel("both")).toBe("Both");

    // Legacy single-channel and both fallback when channels[] is omitted:
    const legacyBoth = effectiveSavedChannels({
      tokenSet: true,
      tokenStorable: true,
      linked: true,
      chatTitle: "Ops",
      status: { botName: "k9w_bot" },
      mattermost: { ...EMPTY_MATTERMOST, configured: true, apiUrl: "https://chat.example.com", storable: true },
    });
    expect(legacyBoth.map((c) => c.type)).toEqual(["telegram", "mattermost"]);
    const drafts = channelViewsToDrafts({ channels: legacyBoth, tokenSet: true, linked: true, tokenStorable: true });
    expect(channelsDirty(drafts, legacyBoth)).toBe(false);
    drafts[0]!.name = "Primary TG";
    expect(channelsDirty(drafts, legacyBoth)).toBe(true);

    const mmDraft = newChannelDraft("mattermost", "k1");
    mmDraft.apiUrl = "https://chat.example.com";
    mmDraft.token = "mm-tok";
    expect(validateChannelDraft(mmDraft)).toBeNull();
    expect(channelDraftToInput(mmDraft)).toEqual({
      type: "mattermost",
      enabled: true,
      token: "mm-tok",
      apiUrl: "https://chat.example.com",
    });
  });

  it("normalizes partial or missing Mattermost status objects", () => {
    expect(normalizeMattermost(undefined)).toEqual(EMPTY_MATTERMOST);
    expect(normalizeMattermost(null)).toEqual(EMPTY_MATTERMOST);
    expect(normalizeMattermost(undefined, true)).toEqual({ ...EMPTY_MATTERMOST, storable: true });
    expect(normalizeMattermost({ configured: true, source: "web", configSource: "web", channelSource: "web", channelName: "Ops Alerts", linkedAt: "2026-12-12T09:00:00Z", storable: true, apiUrl: "https://chat.example.com", lastConnect: "2026-12-12T10:00:00Z" })).toEqual({
      ...EMPTY_MATTERMOST,
      configured: true,
      source: "web",
      configSource: "web",
      channelSource: "web",
      channelName: "Ops Alerts",
      linkedAt: "2026-12-12T09:00:00Z",
      storable: true,
      apiUrl: "https://chat.example.com",
      lastConnect: "2026-12-12T10:00:00Z",
    });
    expect(normalizeMattermost({ configured: true, source: "file", configSource: "file", channelSource: "file", storable: true, state: "ok", botName: "bot_k9w" })).toMatchObject({
      configured: true,
      source: "file",
      configSource: "file",
      channelSource: "file",
      storable: false,
      state: "ok",
      botName: "bot_k9w",
    });
    expect(normalizeMattermost({ configured: true, source: "web", configSource: "file", storable: true }).storable).toBe(false);
    expect(normalizeMattermost({ configured: false }, true).storable).toBe(true);
    expect(normalizeMattermost({ configured: false, source: "other" as any }).source).toBe("");
  });

  it("validates API URL, WebSocket URL, and 26-char lowercase Channel ID", () => {
    expect(validateApiUrl("https://chat.example.com")).toBeNull();
    expect(validateApiUrl("https://bot-gateway.example.com/prefix")).toBeNull();
    expect(validateApiUrl("http://127.0.0.1:8065")).toBeNull();
    expect(validateApiUrl("http://localhost:8065")).toBeNull();
    expect(validateApiUrl("http://[::1]:8065")).toBeNull();
    expect(validateApiUrl("")).toContain("required");
    expect(validateApiUrl("https://chat.example.com /bad")).toContain("spaces");
    expect(validateApiUrl("not-a-url")).toContain("valid");
    expect(validateApiUrl("wss://chat.example.com")).toContain("https://");
    expect(validateApiUrl("ftp://chat.example.com")).toContain("https://");
    expect(validateApiUrl("http://chat.example.com")).toContain("loopback");
    expect(validateApiUrl("http://10.0.0.5:8065")).toContain("loopback");
    expect(validateApiUrl("http://127.0.0.2:8065")).toContain("loopback");
    expect(validateApiUrl("https://user:pass@chat.example.com")).toContain("credentials");
    expect(validateApiUrl("https://chat.example.com?foo=bar")).toContain("query");
    expect(validateApiUrl("https://chat.example.com#frag")).toContain("fragment");

    expect(validateWsUrl("")).toBeNull();
    expect(validateWsUrl("   ")).toBeNull();
    expect(validateWsUrl("wss://chat.example.com/api/v4/websocket")).toBeNull();
    expect(validateWsUrl("ws://127.0.0.1:8065/api/v4/websocket")).toBeNull();
    expect(validateWsUrl("ws://localhost:8065/api/v4/websocket")).toBeNull();
    expect(validateWsUrl("ws://[::1]:8065/api/v4/websocket")).toBeNull();
    expect(validateWsUrl("wss://chat.example.com /ws")).toContain("spaces");
    expect(validateWsUrl("://bad")).toContain("valid");
    expect(validateWsUrl("https://chat.example.com")).toContain("wss://");
    expect(validateWsUrl("ws://chat.example.com/api/v4/websocket")).toContain("loopback");
    expect(validateWsUrl("ws://10.0.0.5:8065/api/v4/websocket")).toContain("loopback");
    expect(validateWsUrl("wss://user:pass@chat.example.com/ws")).toContain("credentials");
    expect(validateWsUrl("wss://chat.example.com/ws?a=1")).toContain("query");
    expect(validateWsUrl("wss://chat.example.com/ws#h")).toContain("fragment");

    expect(validateChannelId(VALID_CH)).toBeNull();
    expect(validateChannelId("")).toBeNull();
    expect(validateChannelId("   ")).toBeNull();
    expect(validateChannelId("TOO_SHORT")).toContain("26 lowercase");
    expect(validateChannelId("CHAN000000000000000ALERTS0")).toContain("26 lowercase");
    expect(validateChannelId("chan000000000000000alert-0")).toContain("26 lowercase");
    expect(validateChannelId("a".repeat(27))).toContain("26 lowercase");

    // Telegram optional numeric chat ID (non-zero signed 64-bit integer; positive allowed for private chats):
    expect(validateTelegramChatId("")).toBeNull();
    expect(validateTelegramChatId("   ")).toBeNull();
    expect(validateTelegramChatId("-1001234567890")).toBeNull();
    expect(validateTelegramChatId("  -1001234567890  ")).toBeNull();
    expect(validateTelegramChatId("123456789")).toBeNull();
    expect(validateTelegramChatId("-9223372036854775808")).toBeNull();
    expect(validateTelegramChatId("9223372036854775807")).toBeNull();
    expect(validateTelegramChatId("0")).toContain("0");
    expect(validateTelegramChatId("-0")).toContain("0");
    expect(validateTelegramChatId("000")).toContain("0");
    expect(validateTelegramChatId("abc")).toContain("integer");
    expect(validateTelegramChatId("-100.5")).toContain("integer");
    expect(validateTelegramChatId("+12345")).toContain("integer");
    expect(validateTelegramChatId("-100 123")).toContain("integer");
    expect(validateTelegramChatId("9223372036854775808")).toContain("64-bit");
    expect(validateTelegramChatId("-9223372036854775809")).toContain("64-bit");
  });

  it("tracks Telegram chatId dirty state, validation, and PUT payload (set, clear, file-managed)", () => {
    const savedWeb = {
      id: "tg-1",
      name: "Ops TG",
      type: "telegram" as const,
      enabled: true,
      source: "web" as const,
      storable: true,
      tokenSet: true,
      tokenSource: "web" as const,
      linked: true,
      linkSource: "web" as const,
      chatId: "-1001234567890",
      chatTitle: "Ops group",
    };
    const drafts = channelViewsToDrafts({ channels: [savedWeb] });
    expect(drafts[0]!.chatId).toBe("-1001234567890");
    expect(channelsDirty(drafts, [savedWeb])).toBe(false);

    // Editing chatId marks dirty and validates.
    drafts[0]!.chatId = "0";
    expect(channelsDirty(drafts, [savedWeb])).toBe(true);
    expect(validateChannelDraft(drafts[0]!, savedWeb)).toContain("0");

    // Valid new chatId passes validation and serializes chatId.
    drafts[0]!.chatId = " -100999 ";
    expect(validateChannelDraft(drafts[0]!, savedWeb)).toBeNull();
    expect(channelDraftToInput(drafts[0]!, savedWeb)).toMatchObject({ id: "tg-1", chatId: "-100999" });

    // Clearing a web-linked channel sends explicit chatId: "" to unlink on Save.
    drafts[0]!.chatId = "";
    expect(validateChannelDraft(drafts[0]!, savedWeb)).toBeNull();
    expect(channelDraftToInput(drafts[0]!, savedWeb)).toMatchObject({ id: "tg-1", chatId: "" });

    // New empty Telegram draft omits chatId; new draft with chatId includes it.
    const fresh = newChannelDraft("telegram", "k-tg");
    expect(channelDraftToInput(fresh)).not.toHaveProperty("chatId");
    fresh.chatId = "123456789";
    expect(channelDraftToInput(fresh)).toMatchObject({ type: "telegram", chatId: "123456789" });

    // File-managed link skips chatId validation and omits chatId on Save.
    const savedFile = { ...savedWeb, id: "telegram", linkSource: "file" as const };
    const fileDraft = channelViewsToDrafts({ channels: [savedFile] })[0]!;
    expect(validateChannelDraft(fileDraft, savedFile)).toBeNull();
    expect(channelDraftToInput(fileDraft, savedFile)).not.toHaveProperty("chatId");

    // File-managed name ignores name edits in dirty checks and omits name on Save.
    const savedFileName = { ...savedFile, name: "Helm TG", nameSource: "file" as const };
    const fileNameDraft = channelViewsToDrafts({ channels: [savedFileName] })[0]!;
    expect(fileNameDraft.name).toBe("Helm TG");
    expect(channelDraftToInput(fileNameDraft, savedFileName)).not.toHaveProperty("name");
    fileNameDraft.name = "Attempted Rename";
    expect(channelsDirty([fileNameDraft], [savedFileName])).toBe(false);
    expect(channelDraftToInput(fileNameDraft, savedFileName)).not.toHaveProperty("name");
  });

  it("validates full drafts and test payloads (token required only when not configured)", () => {
    const base = { apiUrl: "https://chat.example.com", wsUrl: "", channelId: VALID_CH, token: "" };
    const errsUnconfigured = validateMattermostDraft(base, false);
    expect(errsUnconfigured).toEqual({ token: "Bot token is required" });
    expect(firstMattermostError(errsUnconfigured)).toBe("Bot token is required");

    expect(validateMattermostDraft(base, true)).toEqual({});
    expect(firstMattermostError({})).toBeNull();
    expect(validateMattermostDraft({ ...base, token: "tok" }, false)).toEqual({});

    const allBad = validateMattermostDraft({ apiUrl: "bad", wsUrl: "http://nope", channelId: "short", token: "" }, false);
    expect(allBad.apiUrl).toBeTruthy();
    expect(allBad.wsUrl).toBeTruthy();
    expect(allBad.channelId).toBeTruthy();
    expect(allBad.token).toBeTruthy();
    expect(firstMattermostError(allBad)).toBe(allBad.apiUrl);

    expect(validateMattermostTest(base, true)).toBeNull();
    expect(validateMattermostTest({ apiUrl: base.apiUrl, channelId: base.channelId, token: "" }, true)).toBeNull();
    expect(validateMattermostTest(base, false)).toBe("Bot token is required");
    expect(validateMattermostTest({ ...base, apiUrl: "" }, true)).toContain("API URL");
    expect(validateMattermostTest({ ...base, wsUrl: "https://bad" }, true)).toContain("wss://");
    expect(validateMattermostTest({ ...base, apiUrl: "http://chat.example.com" }, true)).toContain("loopback");
    expect(validateMattermostTest({ ...base, wsUrl: "ws://chat.example.com/ws" }, true)).toContain("loopback");
    expect(validateMattermostTest({ ...base, channelId: "bad" }, true)).toContain("Channel ID");
  });

  it("derives the default WebSocket URL from API URL", () => {
    expect(deriveMattermostWsUrl("https://chat.example.com")).toBe("wss://chat.example.com/api/v4/websocket");
    expect(deriveMattermostWsUrl("https://chat.example.com/")).toBe("wss://chat.example.com/api/v4/websocket");
    expect(deriveMattermostWsUrl("https://chat.example.com/api/v4")).toBe("wss://chat.example.com/api/v4/websocket");
    expect(deriveMattermostWsUrl("https://chat.example.com/sub/")).toBe("wss://chat.example.com/sub/api/v4/websocket");
    expect(deriveMattermostWsUrl("http://127.0.0.1:8065")).toBe("ws://127.0.0.1:8065/api/v4/websocket");
    expect(deriveMattermostWsUrl("http://localhost:8065")).toBe("ws://localhost:8065/api/v4/websocket");
    expect(deriveMattermostWsUrl("http://[::1]:8065")).toBe("ws://[::1]:8065/api/v4/websocket");
    expect(deriveMattermostWsUrl("http://chat.example.com")).toBe("");
    expect(deriveMattermostWsUrl("https://chat.example.com/api/v4/websocket")).toBe("wss://chat.example.com/api/v4/websocket");
    expect(deriveMattermostWsUrl("not-a-url")).toBe("");
  });

  it("formats every Mattermost-compatible runtime state and test result", () => {
    const fmt = (s?: string) => (s ? `AT(${s})` : "never");
    expect(formatMattermostState({ ...EMPTY_MATTERMOST, configured: true, state: "ok", botName: "bot_k9w", lastConnect: "2026-12-12T10:00:00Z" }, fmt)).toEqual({
      badge: "ok",
      level: "ok",
      detail: "Connected · @bot_k9w · last connect AT(2026-12-12T10:00:00Z)",
    });
    expect(formatMattermostState({ ...EMPTY_MATTERMOST, configured: true, state: "ok", botName: "bot_k9w" }, fmt)).toEqual({
      badge: "ok",
      level: "ok",
      detail: "Connected · @bot_k9w",
    });
    expect(formatMattermostState({ ...EMPTY_MATTERMOST, configured: true, state: "ok" }, fmt)).toEqual({
      badge: "ok",
      level: "ok",
      detail: "Connected",
    });
    expect(formatMattermostState({ ...EMPTY_MATTERMOST, configured: true, state: "suspended", suspendedUntil: "2026-12-12T12:00:00Z" }, fmt)).toEqual({
      badge: "suspended",
      level: "err",
      detail: "Suspended until AT(2026-12-12T12:00:00Z)",
    });
    expect(formatMattermostState({ ...EMPTY_MATTERMOST, configured: true, state: "suspended" }, fmt)).toEqual({
      badge: "suspended",
      level: "err",
      detail: "Suspended",
    });
    expect(formatMattermostState({ ...EMPTY_MATTERMOST, configured: true, state: "unauthorized" }, fmt)).toEqual({
      badge: "unauthorized",
      level: "err",
      detail: "Unauthorized: token rejected or bot disabled",
    });
    expect(formatMattermostState({ ...EMPTY_MATTERMOST, configured: true, state: "forbidden" }, fmt)).toEqual({
      badge: "forbidden",
      level: "err",
      detail: "Forbidden: missing capability",
    });
    expect(formatMattermostState({ ...EMPTY_MATTERMOST, configured: true, state: "error", lastError: "dial timeout" }, fmt)).toEqual({
      badge: "error",
      level: "err",
      detail: "Error: dial timeout",
    });
    expect(formatMattermostState({ ...EMPTY_MATTERMOST, configured: true, state: "error" }, fmt)).toEqual({
      badge: "error",
      level: "err",
      detail: "Connection error",
    });
    expect(formatMattermostState({ ...EMPTY_MATTERMOST, configured: true, state: "off" }, fmt)).toEqual({
      badge: "off",
      level: "off",
      detail: "Off",
    });
    expect(formatMattermostState({ ...EMPTY_MATTERMOST, configured: false, state: "off" }, fmt)).toEqual({
      badge: "off",
      level: "off",
      detail: "Not configured",
    });

    expect(formatMattermostTestResult({ ok: true, botName: "bot_k9w", channelName: "alerts" })).toEqual({
      state: "ok",
      text: "ok · @bot_k9w · #alerts",
    });
    expect(formatMattermostTestResult({ ok: true, botName: "@bot_k9w", channelName: "#ops" })).toEqual({
      state: "ok",
      text: "ok · @bot_k9w · #ops",
    });
    expect(formatMattermostTestResult({ ok: true })).toEqual({ state: "ok", text: "ok" });
    expect(formatMattermostTestResult({ ok: false, error: "403 missing capability" })).toEqual({
      state: "err",
      error: "403 missing capability",
    });
    expect(formatMattermostTestResult({ ok: false })).toEqual({
      state: "err",
      error: "Mattermost-compatible test failed",
    });
  });
});

describe("Telegram Receive messages (send-only)", () => {
  const saved = {
    id: "tg-1",
    type: "telegram" as const,
    enabled: true,
    storable: true,
    tokenSet: true,
    linked: true,
    linkSource: "web" as const,
    chatId: "-100123",
  };

  it("defaults to on, tracks dirty, and sends receive only when it changed", () => {
    expect(newChannelDraft("telegram", "k").receive).toBe(true);
    const [d] = channelViewsToDrafts({ channels: [saved] });
    expect(d!.receive).toBe(true);
    expect(channelsDirty([d!], [saved])).toBe(false);
    expect(channelDraftToInput(d!, saved)).not.toHaveProperty("receive");

    d!.receive = false;
    expect(channelsDirty([d!], [saved])).toBe(true);
    expect(channelDraftToInput(d!, saved)).toMatchObject({ id: "tg-1", receive: false });

    const sendOnly = { ...saved, receive: false };
    const [s] = channelViewsToDrafts({ channels: [sendOnly] });
    expect(s!.receive).toBe(false);
    expect(channelsDirty([s!], [sendOnly])).toBe(false);
    expect(channelDraftToInput(s!, sendOnly)).not.toHaveProperty("receive");
    s!.receive = true;
    expect(channelDraftToInput(s!, sendOnly)).toMatchObject({ receive: true });

    // A deployment-set switch is never sent.
    const fromFile = { ...sendOnly, receiveSource: "file" as const };
    const [f] = channelViewsToDrafts({ channels: [fromFile] });
    f!.receive = true;
    expect(channelDraftToInput(f!, fromFile)).not.toHaveProperty("receive");

    // A new send-only channel sends receive: false.
    const fresh = newChannelDraft("telegram", "k2");
    fresh.receive = false;
    fresh.chatId = "-100999";
    expect(channelDraftToInput(fresh)).toMatchObject({ type: "telegram", receive: false, chatId: "-100999" });
  });

  it("requires a Chat ID for a send-only channel", () => {
    const d = newChannelDraft("telegram", "k");
    d.receive = false;
    expect(validateSendOnlyChatId(d)).toBe(SEND_ONLY_NEEDS_CHAT);
    expect(validateChannelDraft(d)).toBe(SEND_ONLY_NEEDS_CHAT);
    d.chatId = "-100123";
    expect(validateChannelDraft(d)).toBeNull();
    d.chatId = "0";
    expect(validateChannelDraft(d)).toContain("0");
    // A deployment-set chat satisfies it.
    d.chatId = "";
    expect(validateChannelDraft(d, { ...saved, id: "telegram", linkSource: "file" })).toBeNull();
    // Receiving channels may leave it empty.
    d.receive = true;
    expect(validateChannelDraft(d)).toBeNull();
  });
});
