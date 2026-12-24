// Pure helpers of the Alerts panel: channel views and validation, the Telegram checklist, token
// problem texts, rule comparison and the channel calls.
import { describe, expect, it, vi } from "vitest";
import { clearShadowedAlertChannel, getTelegramChats, type AlertChannelView, type TelegramChatsView } from "./api";
import { channelViewAsMattermost, channelsDirty, channelViewsToDrafts, effectiveSavedChannels, validateChannelDraft, type ChannelDraft } from "./mattermost";
import { formatTokenProblem, ruleNsSummary, sameList, sameRule } from "./shared";
import { memberText, telegramChecklist } from "./telegram";

const h = vi.hoisted(() => ({ urls: [] as string[] }));
vi.mock("../../api", async (orig) => ({
  ...(await orig<typeof import("../../api")>()),
  request: async (url: string, o: { method?: string }) => (h.urls.push(`${o.method ?? "GET"} ${url}`), {}),
}));

const draft = (over: Partial<ChannelDraft> = {}): ChannelDraft => ({ key: "k", id: "k", name: "", type: "mattermost", enabled: true, token: "t", clearToken: false, chatId: "", receive: true, apiUrl: "https://chat.example.com", wsUrl: "", channelId: "", ...over });

describe("channel calls", () => {
  it("encodes the channel id and a typed chat id", async () => {
    await clearShadowedAlertChannel("c", "a/b");
    await getTelegramChats("c", "a/b");
    await getTelegramChats("c", "x", { chatId: "-1 2" });
    expect(h.urls).toEqual([
      "DELETE /api/admin/clusters/c/alerts/channels/a%2Fb/shadowed",
      "GET /api/admin/clusters/c/alerts/channels/a%2Fb/telegram-chats",
      "GET /api/admin/clusters/c/alerts/channels/x/telegram-chats?chatId=-1%202",
    ]);
  });
});

describe("channels of an older server answer", () => {
  it("builds a Telegram row from a token, a link or the deployment file", () => {
    for (const v of [{ tokenSet: true }, { linked: true }, { tokenSource: "file" }, { linkSource: "file" }]) {
      const [c] = effectiveSavedChannels(v as never);
      expect(c).toMatchObject({ id: "telegram", type: "telegram", source: "tokenSource" in v || "linkSource" in v ? "file" : "web" });
    }
    expect(effectiveSavedChannels({} as never)).toEqual([]);
    expect(channelViewsToDrafts(null as never)).toEqual([]);
  });

  it("builds a Mattermost-compatible row only when something is set", () => {
    for (const mm of [{ configured: true }, { source: "file" }, { configSource: "file" }, { channelSource: "file" }]) expect(effectiveSavedChannels({ mattermost: mm } as never)).toHaveLength(1);
    expect(effectiveSavedChannels({ mattermost: {} } as never)).toEqual([]);
  });

  it("sees a change of the WebSocket URL, and a name from the file is no change", () => {
    const saved = { id: "k", type: "mattermost", enabled: true, apiUrl: "https://chat.example.com", nameSource: "file", name: "F" } as AlertChannelView;
    expect(channelsDirty([draft({ token: "", wsUrl: "" })], [saved])).toBe(false);
    expect(channelsDirty([draft({ token: "", wsUrl: "wss://x" })], [saved])).toBe(true);
    expect(channelsDirty([draft()], undefined as never)).toBe(true);
  });

  it("says which field of a draft is wrong", () => {
    expect(validateChannelDraft(draft({ apiUrl: "" }))).toBeTruthy();
    expect(validateChannelDraft(draft({ wsUrl: "http://remote" }))).toContain("WebSocket");
    expect(validateChannelDraft(draft({ channelId: "short" }))).toBeTruthy();
    expect(validateChannelDraft(draft({ token: " " }))).toBe("Bot token is required");
    expect(validateChannelDraft(draft())).toBeNull();
    expect(validateChannelDraft(draft({ type: "other" as never }))).toBeNull();
    expect(validateChannelDraft(draft({ apiUrl: "", token: "" }), { source: "file", tokenSet: true } as AlertChannelView)).toBeNull();
  });

  it("gives an empty status for a channel of another type", () => {
    expect(channelViewAsMattermost({ type: "telegram" } as AlertChannelView, true)).toMatchObject({ storable: true, configured: false });
    expect(channelViewAsMattermost(undefined)).toMatchObject({ storable: false });
  });
});

describe("Telegram status", () => {
  it("names every membership", () => {
    expect(["creator", "administrator", "member", "restricted", "left", "kicked", "not_found", undefined].map((m) => memberText(m as never))).toEqual([
      "bot is admin",
      "bot is admin",
      "bot is member",
      "bot is member",
      "bot not in group",
      "bot removed",
      "chat not found",
      "bot status ?",
    ]);
  });

  it("marks what is wrong with the chat", () => {
    const of = (linked: unknown, over: Record<string, unknown> = {}) => telegramChecklist(undefined, { tokenOk: false, receive: true, chats: [], linked, ...over } as TelegramChatsView, (s) => s ?? "").map((i) => `${i.state} ${i.text}`);
    expect(of({ member: "not_found" })).toEqual(expect.arrayContaining(["bad token refused", "bad chat not found"]));
    expect(of({ member: "kicked" })).toContain("bad bot removed from group");
    expect(of({ member: "left" })).toContain("bad bot not in group");
    expect(of({ member: "member", migratedTo: "-2" }, { canReadAllGroupMessages: false })).toEqual(expect.arrayContaining(["warn not admin, privacy mode on", "bad group moved to -2"]));
    expect(of({ member: "member", lastSeen: "now" }, { canReadAllGroupMessages: true })).toEqual(expect.arrayContaining(["ok privacy mode off", "ok last message now"]));
  });
});

describe("texts and comparisons", () => {
  it("hides the server's 'no bot token' and rewrites the hint about Admin", () => {
    expect(formatTokenProblem("no bot token: set it in Admin > Clusters (Alerts), or in alerts.telegram.*")).toBe("");
    expect(formatTokenProblem(undefined)).toBe("");
    expect(formatTokenProblem("cannot read; set it in Admin > Clusters (Alerts), or in Helm")).toBe("cannot read; in Helm");
  });

  it("summarises namespace filters and treats missing lists and thresholds as empty", () => {
    expect(ruleNsSummary({})).toBe("all namespaces");
    expect(ruleNsSummary({ include: ["a"] })).toBe("only: a");
    expect(ruleNsSummary({ exclude: ["b"] })).toBe("except: b");
    expect(sameList(undefined, [])).toBe(true);
    expect(sameList(["a"], undefined)).toBe(false);
    expect(sameRule({ enabled: true }, { enabled: true, threshold: 0 }, "podfailed")).toBe(true);
    expect(sameRule({ enabled: true, threshold: 0 }, { enabled: true }, "podfailed")).toBe(true);
  });
});
