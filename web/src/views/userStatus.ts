import type { AdminUser } from "../api";

/** The account has its second factor: an authenticator app, a passkey or both. */
export const hasSecondFactor = (u: AdminUser): boolean => u.totp || (u.passkeys ?? 0) > 0;

/** STATUS: what the account can do now; the row colour follows it (Active green, the rest amber). */
export function userStatus(u: AdminUser): string {
  if (u.disabled) return "Disabled";
  return hasSecondFactor(u) ? "Active" : "Pending 2FA";
}
