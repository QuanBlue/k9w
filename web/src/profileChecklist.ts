// Security checklist for Profile > Overview, computed purely from existing APIs
// (listPasskeys, listSessions, getTelegramPairing).

import type { SessionList, TelegramPairingStatus } from "./api";
import type { PasskeyList } from "./auth/webauthn";
import type { ProfileSection, SecurityBlock } from "./profile";

export type ChecklistStatus = "ok" | "warn" | "tip" | "info";

export interface ChecklistItem {
  id: "factors" | "recovery" | "passkeys" | "telegram" | "sessions";
  status: ChecklistStatus;
  title: string;
  detail: string;
  actionLabel: string;
  section: ProfileSection;
  block?: SecurityBlock;
}

export interface ChecklistInput {
  factors?: PasskeyList | null;
  sessions?: SessionList | null;
  telegram?: TelegramPairingStatus | null;
}

const TOTAL_RECOVERY_CODES = 10;

export function buildSecurityChecklist(input: ChecklistInput): ChecklistItem[] {
  const items: ChecklistItem[] = [];
  const f = input.factors;

  if (f) {
    const goodPasskeys = f.credentials.filter((c) => c.usable && !c.suspect).length;
    const factorCount = (f.totp ? 1 : 0) + goodPasskeys;

    // 1. At least two usable factors (authenticator + passkey, or 2+ usable passkeys)
    if (factorCount >= 2) {
      const detail =
        f.totp && goodPasskeys > 0
          ? `Authenticator app and ${goodPasskeys} ${goodPasskeys === 1 ? "passkey" : "passkeys"} ready at this address.`
          : `${goodPasskeys} passkeys ready at this address.`;
      items.push({
        id: "factors",
        status: "ok",
        title: "Backup second factor",
        detail,
        actionLabel: "Manage",
        section: "security",
        block: f.totp ? "passkeys" : "authenticator",
      });
    } else if (f.totp && goodPasskeys === 0) {
      items.push({
        id: "factors",
        status: "warn",
        title: "Only one second factor",
        detail: "Add a passkey as a backup in case you lose your authenticator app.",
        actionLabel: "Add passkey",
        section: "security",
        block: "passkeys",
      });
    } else if (!f.totp && goodPasskeys === 1) {
      items.push({
        id: "factors",
        status: "warn",
        title: "Only one second factor",
        detail: "Set up an authenticator app or add a second passkey as a backup.",
        actionLabel: "Set up authenticator",
        section: "security",
        block: "authenticator",
      });
    } else {
      items.push({
        id: "factors",
        status: "warn",
        title: "No usable second factor at this address",
        detail: "Set up an authenticator app or add a passkey that works at this address.",
        actionLabel: "Open Security",
        section: "security",
        block: "authenticator",
      });
    }

    // 2. At least 3 recovery codes left
    const left = f.recoveryCodes;
    if (left >= 3) {
      items.push({
        id: "recovery",
        status: "ok",
        title: "Recovery codes",
        detail: `${left} of ${TOTAL_RECOVERY_CODES} left.`,
        actionLabel: "Manage",
        section: "security",
        block: "recovery",
      });
    } else {
      items.push({
        id: "recovery",
        status: "warn",
        title: left === 0 ? "No recovery codes left" : "Running low on recovery codes",
        detail: `${left} of ${TOTAL_RECOVERY_CODES} left. Make new codes so you have a backup if you lose a factor.`,
        actionLabel: "Make new codes",
        section: "security",
        block: "recovery",
      });
    }

    // 3. No passkey flagged suspect or unusable at this address
    const suspect = f.credentials.filter((c) => c.suspect).length;
    const unusable = f.credentials.filter((c) => !c.usable && !c.suspect).length;
    if (suspect > 0 || unusable > 0) {
      const parts: string[] = [];
      if (suspect > 0) {
        parts.push(`${suspect} ${suspect === 1 ? "passkey is" : "passkeys are"} flagged as possibly copied — remove and replace ${suspect === 1 ? "it" : "them"}`);
      }
      if (unusable > 0) {
        parts.push(`${unusable} ${unusable === 1 ? "passkey was" : "passkeys were"} registered for another address and cannot be used here`);
      }
      items.push({
        id: "passkeys",
        status: "warn",
        title: "Passkey needs attention",
        detail: `${parts.join("; ")}.`,
        actionLabel: "Review passkeys",
        section: "security",
        block: "passkeys",
      });
    } else {
      items.push({
        id: "passkeys",
        status: "ok",
        title: "Passkey health",
        detail:
          f.credentials.length > 0
            ? f.credentials.length === 1
              ? "Your passkey works at this address."
              : `All ${f.credentials.length} passkeys work at this address.`
            : "No flagged or mismatched passkeys.",
        actionLabel: "Passkeys",
        section: "security",
        block: "passkeys",
      });
    }
  }

  // 4. Chat app paired (suggestion, NOT a warning, and ONLY where available)
  if (input.telegram?.available) {
    const mmPaired = Boolean(input.telegram.mattermost?.paired);
    if (input.telegram.paired) {
      const who = input.telegram.pairing?.tgUsername ? `@${input.telegram.pairing.tgUsername}` : input.telegram.pairing?.tgName || "your personal Telegram account";
      const mmWho = input.telegram.mattermost?.username ? `@${input.telegram.mattermost.username}` : "Mattermost-compatible";
      items.push({
        id: "telegram",
        status: "ok",
        title: "Telegram paired",
        detail: mmPaired ? `Paired with ${who} and ${mmWho}.` : `Paired with ${who}.`,
        actionLabel: "Manage",
        section: "telegram",
      });
    } else if (mmPaired) {
      const mmWho = input.telegram.mattermost?.username ? `@${input.telegram.mattermost.username}` : "your Mattermost-compatible account";
      items.push({
        id: "telegram",
        status: "ok",
        title: "Chat app paired",
        detail: `Paired with ${mmWho} (Mattermost-compatible).`,
        actionLabel: "Manage",
        section: "telegram",
      });
    } else {
      items.push({
        id: "telegram",
        status: "tip",
        title: "Telegram not paired",
        detail: "Pair your personal Telegram account to get security messages about your account, one-time Secret links and private-chat questions.",
        actionLabel: "Pair Telegram",
        section: "telegram",
      });
    }
  }

  // 5. More than one session open (information, NOT a warning)
  if (input.sessions) {
    const count = input.sessions.sessions.length;
    if (count > 1) {
      items.push({
        id: "sessions",
        status: "info",
        title: `${count} active sessions`,
        detail: `You are signed in on ${count} browsers or devices. Review them if you do not recognise one.`,
        actionLabel: "Review sessions",
        section: "security",
        block: "sessions",
      });
    } else {
      items.push({
        id: "sessions",
        status: "ok",
        title: count === 1 ? "1 active session" : "Active sessions",
        detail: count === 1 ? "Signed in only in this browser." : "No active sessions reported.",
        actionLabel: "Sessions",
        section: "security",
        block: "sessions",
      });
    }
  }

  return items;
}
