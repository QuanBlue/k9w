import type { AdminUser } from "../api";

/** STATUS: what the account can do now; the row colour follows it (Active green, the rest amber). */
export function userStatus(u: AdminUser): string {
  if (u.disabled) return "Disabled";
  return u.totp ? "Active" : "Pending 2FA";
}
