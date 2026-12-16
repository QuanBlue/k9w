import { describe, expect, it } from "vitest";
import type { AlertChannelView, TelegramChatsView } from "./api";
import { helmChatIdCommand, memberText, startGroupUrl, telegramChecklist, TELEGRAM_ADMIN_RIGHTS } from "./telegram";

const when = (s?: string) => (s ? `at ${s}` : "never");

const chats = (over: Partial<TelegramChatsView> = {}): TelegramChatsView => ({
  botName: "k9w_bot",
  tokenOk: true,
  canReadAllGroupMessages: false,
  receive: true,
  chats: [{ id: "-1001", title: "Ops", type: "supergroup", lastSeen: "2026-12-16T10:00:00Z", member: "administrator" }],
  linked: { chatId: "-1001", member: "administrator", seen: true, lastSeen: "2026-12-16T10:00:00Z" },
  ...over,
});

const saved = { id: "telegram", type: "telegram", enabled: true, storable: true, linked: true, chatId: "-1001" } as AlertChannelView;

describe("Telegram channel helpers", () => {
  it("builds the Add to Telegram group link only from a valid bot name and start payload", () => {
    expect(TELEGRAM_ADMIN_RIGHTS).toBe("delete_messages");
    expect(startGroupUrl("k9w_bot", "ABCD2345")).toBe("https://t.me/k9w_bot?startgroup=ABCD2345&admin=delete_messages");
    expect(startGroupUrl("@k9w_bot", "ABCD2345")).toBe("https://t.me/k9w_bot?startgroup=ABCD2345&admin=delete_messages");
    expect(startGroupUrl(undefined, "ABCD2345")).toBe("");
    expect(startGroupUrl("bad name", "ABCD2345")).toBe("");
    expect(startGroupUrl("k9w_bot", "has space")).toBe("");
    expect(startGroupUrl("k9w_bot", "x".repeat(65))).toBe("");
  });

  it("writes the helm upgrade line with placeholders only for release, chart and namespace", () => {
    expect(helmChatIdCommand("default", "-1005533424406")).toBe(
      "helm upgrade <release> <chart> -n <namespace> --reuse-values --set alerts.telegram.clusters.default.chatId=-1005533424406",
    );
  });

  it("names the bot's status in a group", () => {
    expect(memberText("administrator")).toBe("bot is admin");
    expect(memberText("member")).toBe("bot is member");
    expect(memberText("kicked")).toBe("bot removed");
    expect(memberText("not_found")).toBe("chat not found");
    expect(memberText(undefined)).toBe("bot status ?");
  });

  it("checks token, membership, admin, seen chat and last message, with ? for anything unknown", () => {
    const ok = telegramChecklist(saved, chats(), when);
    expect(ok.map((i) => [i.key, i.state])).toEqual([
      ["token", "ok"],
      ["member", "ok"],
      ["admin", "ok"],
      ["seen", "ok"],
      ["last", "ok"],
    ]);
    expect(ok.at(-1)!.text).toBe("last message at 2026-12-16T10:00:00Z");

    // Nothing known yet: every item is "?", never ✗.
    expect(telegramChecklist(saved, undefined, when).every((i) => i.state === "unknown")).toBe(true);

    // Member without admin and privacy mode on is a warning; privacy mode off is fine.
    const member = chats({ linked: { chatId: "-1001", member: "member", seen: true } });
    expect(telegramChecklist(saved, member, when).find((i) => i.key === "admin")).toMatchObject({ state: "warn", text: "not admin, privacy mode on" });
    expect(telegramChecklist(saved, { ...member, canReadAllGroupMessages: true }, when).find((i) => i.key === "admin")).toMatchObject({ state: "ok", text: "privacy mode off" });

    // Refused token, bot gone, moved group.
    const bad = telegramChecklist(saved, chats({ tokenOk: false, linked: { chatId: "-1001", member: "kicked", seen: false, migratedTo: "-1009" } }), when);
    expect(bad.find((i) => i.key === "token")!.state).toBe("bad");
    expect(bad.find((i) => i.key === "member")).toMatchObject({ state: "bad", text: "bot removed from group" });
    expect(bad.find((i) => i.key === "seen")).toMatchObject({ state: "bad", text: "group moved to -1009" });
    expect(bad.find((i) => i.key === "last")!.state).toBe("unknown");

    // A chat never seen stays unknown (a quiet group), and send-only says why.
    const quiet = telegramChecklist(saved, chats({ receive: false, linked: { chatId: "-1001", seen: false } }), when);
    expect(quiet.find((i) => i.key === "seen")).toMatchObject({ state: "unknown", text: "chat ID seen (send-only: not read)" });
    expect(quiet.find((i) => i.key === "member")!.state).toBe("unknown");
  });
});
