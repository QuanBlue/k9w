// Telegram helpers of the Alerts channel editor: the "Add to Telegram group"
// link, the Helm line for a group that moved to a supergroup, and the status
// checklist under Group / chat.

import type { AlertChannelView, TelegramChatsView, TelegramMember } from "./api";

/**
 * Administrator rights the "Add to Telegram group" link asks for (Telegram deep link
 * ?startgroup=<payload>&admin=<rights joined by "+">). Any admin right makes the bot a group admin,
 * which lifts privacy mode there (Telegram then sends the bot every message, so "/ask @bot …" works
 * with several bots). delete_messages is the one right k9w uses (removing a sign-in code posted in
 * the group), so it is the smallest set that covers what k9w does in a group; manage_chat alone would
 * also make the bot an admin but break that clean-up. The server side of the link is the
 * "/start@bot CODE" handling in internal/alerts/bot.go (onMessage).
 */
export const TELEGRAM_ADMIN_RIGHTS = "delete_messages";

const BOT_NAME_RE = /^[A-Za-z0-9_]{1,64}$/;
/** Telegram's rule for a deep-link start payload. */
const START_PAYLOAD_RE = /^[A-Za-z0-9_-]{1,64}$/;

/** https://t.me/<bot>?startgroup=<code>&admin=<rights>, or "" when the bot name or code cannot be used. */
export function startGroupUrl(botName: string | undefined, code: string): string {
  const bot = (botName ?? "").trim().replace(/^@/, "");
  if (!BOT_NAME_RE.test(bot) || !START_PAYLOAD_RE.test(code)) return "";
  return `https://t.me/${bot}?startgroup=${code}&admin=${TELEGRAM_ADMIN_RIGHTS}`;
}

/** The Helm value of a cluster's primary Telegram chat ID. */
export const helmChatIdKey = (cluster: string) => `alerts.telegram.clusters.${cluster}.chatId`;

/** helm upgrade line that sets a cluster's chat ID (release, chart and namespace stay placeholders). */
export const helmChatIdCommand = (cluster: string, chatId: string) =>
  `helm upgrade <release> <chart> -n <namespace> --reuse-values --set ${helmChatIdKey(cluster)}=${chatId}`;

const IN_GROUP: readonly TelegramMember[] = ["creator", "administrator", "member", "restricted"];
const ADMIN: readonly TelegramMember[] = ["creator", "administrator"];

/** Short text of the bot's status in a group, for the seen-groups list. */
export function memberText(m?: TelegramMember): string {
  switch (m) {
    case "creator":
    case "administrator":
      return "bot is admin";
    case "member":
    case "restricted":
      return "bot is member";
    case "left":
      return "bot not in group";
    case "kicked":
      return "bot removed";
    case "not_found":
      return "chat not found";
    default:
      return "bot status ?";
  }
}

export type CheckState = "ok" | "bad" | "warn" | "unknown";
export interface CheckItem {
  key: "token" | "member" | "admin" | "seen" | "last";
  state: CheckState;
  text: string;
}

export const CHECK_MARK: Record<CheckState, string> = { ok: "✓", bad: "✗", warn: "!", unknown: "?" };

/**
 * The status checklist of a Telegram channel's chat: token valid · bot is in the group · bot is admin
 * (or privacy mode off) · chat ID matches a seen chat · last message received. Anything the console
 * cannot tell is "?" (unknown), never ✗.
 */
export function telegramChecklist(saved: AlertChannelView | undefined, chats: TelegramChatsView | undefined, when: (s?: string) => string): CheckItem[] {
  const linked = chats?.linked;
  const member = linked?.member;
  const items: CheckItem[] = [];

  if (chats?.tokenOk === true) items.push({ key: "token", state: "ok", text: "token valid" });
  else if (chats?.tokenOk === false) items.push({ key: "token", state: "bad", text: "token refused" });
  else items.push({ key: "token", state: "unknown", text: "token" });

  if (member && IN_GROUP.includes(member)) items.push({ key: "member", state: "ok", text: "bot in group" });
  else if (member === "not_found") items.push({ key: "member", state: "bad", text: "chat not found" });
  else if (member) items.push({ key: "member", state: "bad", text: member === "kicked" ? "bot removed from group" : "bot not in group" });
  else items.push({ key: "member", state: "unknown", text: "bot in group" });

  const canReadAll = chats?.canReadAllGroupMessages ?? saved?.canReadAllGroupMessages;
  if (member && ADMIN.includes(member)) items.push({ key: "admin", state: "ok", text: "bot is admin" });
  else if (canReadAll === true) items.push({ key: "admin", state: "ok", text: "privacy mode off" });
  else if (member && IN_GROUP.includes(member) && canReadAll === false) items.push({ key: "admin", state: "warn", text: "not admin, privacy mode on" });
  else items.push({ key: "admin", state: "unknown", text: "bot is admin" });

  if (linked?.migratedTo) items.push({ key: "seen", state: "bad", text: `group moved to ${linked.migratedTo}` });
  else if (linked?.seen) items.push({ key: "seen", state: "ok", text: "chat ID seen" });
  else items.push({ key: "seen", state: "unknown", text: chats && !chats.receive ? "chat ID seen (send-only: not read)" : "chat ID seen" });

  if (linked?.lastSeen) items.push({ key: "last", state: "ok", text: `last message ${when(linked.lastSeen)}` });
  else items.push({ key: "last", state: "unknown", text: "last message" });
  return items;
}
