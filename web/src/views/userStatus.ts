import type { AdminUser } from "../api";

/** The account has its second factor: an authenticator app, a passkey or both. */
export const hasSecondFactor = (u: AdminUser): boolean => u.totp || (u.passkeys ?? 0) > 0;

/** STATUS: what the account can do now; the row colour follows it (Active green, the rest amber). */
export function userStatus(u: AdminUser, now = Date.now()): string {
  if (u.disabled) return "Disabled";
  if (u.linkExpiresAt) return Date.parse(u.linkExpiresAt) > now ? "Link pending" : "Link expired";
  const status = hasSecondFactor(u) ? "Active" : "Pending 2FA";
  return u.suspectPasskeys ? `${status}, passkey disabled` : status;
}

/** The colour of a STATUS text, as the table colours the row: Active green, the rest amber. */
export const userStatusClass = (status: string): string => (status === "Active" ? "cl-ok" : "cl-warnc");
