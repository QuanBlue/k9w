// Pure formatting, categorization and client-side filtering for Profile > Activity
// (GET /api/auth/activity). Kept pure so it is easy to test and independent of DOM/Solid.

import type { ActivityPage, AuditEvent } from "./api";
import { shortTime } from "./adminAudit";

export const ACTIVITY_PAGE = 200;

export type ActivityFilter = "all" | "security" | "changes";

export const ACTIVITY_FILTERS: readonly { id: ActivityFilter; label: string }[] = [
  { id: "all", label: "All" },
  { id: "security", label: "Sign-in & security" },
  { id: "changes", label: "Changes" },
];

const SECURITY_ACTIONS = new Set([
  "login",
  "totp_verify",
  "totp_enroll",
  "recovery_code",
  "recovery_codes_renew",
  "stepup",
  "logout",
  "logout_all",
  "lockout",
  "login_refused",
  "login_cap",
  "enroll_link",
  "session_revoke",
  "password_change",
  "webauthn_register",
  "webauthn_login",
  "webauthn_delete",
  "webauthn_rename",
  "telegram_pair",
  "telegram_unpair",
  "telegram_otp",
  "telegram_secret_request",
  "telegram_notices",
  "telegram_notice_test",
  "user_add",
  "user_passwd",
  "user_disable",
  "user_enable",
  "user_reset_2fa",
  "user_delete",
  "user_groups",
  "user_revoke_sessions",
  "user_link",
  "user_unlock",
  "access_check",
  "suspected_attack",
  "security_event",
  "security_read",
  "security_scan",
]);

const CHANGE_ACTIONS = new Set([
  "write_start",
  "apply",
  "delete",
  "scale",
  "restart",
  "restore",
  "node_cordon",
  "node_uncordon",
  "node_drain",
  "rollout_undo",
  "set_image",
  "set_resources",
  "cronjob_trigger",
  "cronjob_suspend",
  "cronjob_resume",
  "exec_start",
  "exec_end",
  "debug_start",
  "debug_end",
  "pod_connect",
  "terminal_file",
  "port_forward",
  "helm_rollback",
  "helm_uninstall",
  "ai_proposal",
  "ai_policy_refused",
  "protected_namespace_denied",
  "ai_key_set",
  "ai_key_delete",
  "ai_conversations_delete",
  "ai_questions_delete",
  "ai_config_change",
  "ai_config_reset",
  "settings_change",
  "settings_confirm",
  "settings_rollback",
  "cluster_add",
  "cluster_update",
  "cluster_remove",
  "cluster_access_update",
  "cluster_rbac_applied",
  "cluster_ai_settings",
  "backup_export",
  "backup_restore",
  "backup_upload",
  "backup_settings",
  "alert_settings",
  "alert_switch",
  "alert_token",
  "telegram_link",
  "telegram_unlink",
  "telegram_link_code",
  "group_create",
  "group_delete",
  "metrics_source",
  "sizing_settings",
  "rightsizing_switch",
  "security_accept",
  "security_unaccept",
  "security_switch",
]);

/** Which tab an event belongs to ("other" events appear under "all"). */
export function activityCategory(ev: AuditEvent, _currentUser = ""): "security" | "changes" | "other" {
  if (SECURITY_ACTIONS.has(ev.action)) return "security";
  if (CHANGE_ACTIONS.has(ev.action)) return "changes";
  return "other";
}

const opOf = (ev: AuditEvent): string => /(?:^| )op=([0-9a-f]{12})(?: |$)/.exec(ev.detail ?? "")?.[1] ?? "";

/**
 * Leaves out each write_start whose write has a line of its own (the same op), so that one
 * change is one row. One that stays means k9w never recorded the answer. Newest first.
 */
function dropAnswered(events: readonly AuditEvent[]): AuditEvent[] {
  const answered = new Set(events.filter((e) => e.action !== "write_start").map(opOf));
  return events.filter((e) => e.action !== "write_start" || !opOf(e) || !answered.has(opOf(e)));
}

/** Client-side filter over loaded events. */
export function filterActivity(loaded: readonly AuditEvent[], filter: ActivityFilter, currentUser = ""): AuditEvent[] {
  const events = dropAnswered(loaded);
  if (filter === "all") return events;
  return events.filter((e) => activityCategory(e, currentUser) === filter);
}

/** True when the event was performed by another actor (such as an admin or the CLI). */
export function isOtherActor(ev: AuditEvent, currentUser: string): boolean {
  if (!currentUser) return false;
  return ev.user !== currentUser;
}

const ACTION_LABELS: Record<string, string> = {
  recovery_codes_renew: "Recovery codes regenerated",
  stepup: "Two-factor verification",
  logout: "Signed out",
  logout_all: "Signed out everywhere",
  lockout: "Account sign-in wait triggered",
  login_refused: "Sign-in refused",
  login_cap: "Sign-in failure limit reached",
  enroll_link: "Enrollment link used",
  session_revoke: "Session ended",
  password_change: "Password changed",
  webauthn_register: "Passkey added",
  webauthn_delete: "Passkey removed",
  webauthn_rename: "Passkey renamed",
  telegram_pair: "Telegram paired",
  telegram_unpair: "Telegram unpaired",
  telegram_otp: "Telegram verification",
  telegram_secret_request: "Telegram Secret link",
  telegram_notices: "Telegram security messages switched",
  telegram_notice_test: "Telegram test message",
  telegram_question: "Telegram question",
  user_add: "Account created",
  user_passwd: "Password reset by admin",
  user_disable: "Account disabled",
  user_enable: "Account enabled",
  user_reset_2fa: "Two-factor reset by admin",
  user_delete: "Account deleted",
  user_groups: "Groups changed",
  user_revoke_sessions: "Sessions ended by admin",
  user_link: "Enrollment link issued",
  user_unlock: "Account unlocked",
  access_check: "Permissions checked",
  suspected_attack: "Unusual activity flagged",
  security_event: "Request refused (security event)",
  write_start: "Change sent, no answer recorded",
  apply: "Applied manifest",
  delete: "Deleted object",
  scale: "Scaled workload",
  restart: "Restarted workload",
  restore: "Restored object",
  node_cordon: "Cordoned node",
  node_uncordon: "Uncordoned node",
  node_drain: "Drained node",
  rollout_undo: "Rolled back rollout",
  set_image: "Updated container image",
  set_resources: "Updated resource requests/limits",
  cronjob_trigger: "Triggered CronJob",
  cronjob_suspend: "Suspended CronJob",
  cronjob_resume: "Resumed CronJob",
  exec_start: "Started pod shell",
  exec_end: "Ended pod shell",
  debug_start: "Started debug session",
  debug_end: "Ended debug session",
  pod_connect: "Tested pod connection",
  terminal_file: "Terminal file transfer",
  port_forward: "Port forward",
  logs: "Viewed logs",
  secret_reveal: "Revealed Secret",
  helm_values: "Viewed Helm values",
  helm_rollback: "Rolled back Helm release",
  helm_uninstall: "Uninstalled Helm release",
  ai_turn: "Assistant turn",
  ai_proposal: "Assistant proposal",
  ai_key_set: "Saved API key",
  ai_key_delete: "Deleted API key",
  ai_conversations_delete: "Deleted assistant conversations",
  ai_questions_read: "Read stored questions",
  ai_questions_delete: "Deleted stored questions",
  ai_config_change: "Updated assistant config",
  ai_config_reset: "Reset assistant config",
  ai_policy_refused: "Assistant proposal refused",
  protected_namespace_denied: "Protected namespace denied",
  settings_change: "Changed server settings",
  settings_confirm: "Confirmed server settings",
  settings_rollback: "Rolled back server settings",
  cluster_add: "Added cluster",
  cluster_update: "Updated cluster",
  cluster_remove: "Removed cluster",
  cluster_access_update: "Updated cluster access",
  cluster_rbac_applied: "Marked cluster RBAC applied",
  cluster_ai_settings: "Updated cluster AI settings",
  backup_export: "Exported backup",
  backup_restore: "Restored backup",
  backup_upload: "Uploaded backup",
  backup_settings: "Updated backup settings",
  alert_settings: "Updated alert settings",
  alert_switch: "Toggled alerts",
  alert_token: "Updated alert bot token",
  telegram_link: "Linked alert Telegram group",
  telegram_unlink: "Unlinked alert Telegram group",
  telegram_link_code: "Created alert link code",
  group_create: "Created group",
  group_delete: "Deleted group",
  metrics_source: "Updated metrics source",
  sizing_settings: "Updated right-sizing defaults",
  rightsizing_switch: "Toggled right-sizing",
  security_read: "Read security check findings",
  security_scan: "Ran a security check",
  security_accept: "Accepted a security finding",
  security_unaccept: "Removed security finding acceptance",
  security_switch: "Toggled the security check",
  feature_denied: "Feature denied",
};

/**
 * Plain-English description of an activity event.
 * For accounts with 2FA (the default in k9w local mode), `login` success is only
 * the password step before 2FA and is NEVER presented as a completed sign-in.
 */
export function activityWhat(ev: AuditEvent, opts: { has2FA?: boolean } = {}): string {
  const has2FA = opts.has2FA ?? true;
  if (ev.action === "login") {
    if (ev.outcome === "success") {
      return has2FA ? "Password check (2FA required)" : "Signed in";
    }
    return "Sign-in (password)";
  }
  if (ev.action === "totp_verify") {
    return ev.outcome === "success" ? "Signed in (authenticator)" : "Authenticator check";
  }
  if (ev.action === "webauthn_login") {
    return ev.outcome === "success" ? "Signed in (passkey)" : "Passkey sign-in";
  }
  if (ev.action === "recovery_code") {
    return ev.outcome === "success" ? "Signed in (recovery code)" : "Recovery code sign-in";
  }
  if (ev.action === "totp_enroll") {
    const d = ev.detail ?? "";
    if (/\bstep=added\b/.test(d)) return "Authenticator app added";
    if (/\bstep=replaced\b/.test(d)) return "Authenticator app moved";
    if (/\bstep=removed\b/.test(d)) return "Authenticator app removed";
    return "Authenticator app set up";
  }
  if (ev.action === "terminal_file") {
    const d = ev.detail ?? "";
    if (/\bdir=up\b/.test(d)) return "Uploaded a file into a terminal";
    if (/\bdir=down\b/.test(d)) return "Downloaded a file from a terminal";
  }
  const known = ACTION_LABELS[ev.action];
  if (known) return known;
  return ev.action ? ev.action.replace(/_/g, " ") : "Unknown event";
}

/** Concise target object text for an event. */
export function activityObject(ev: AuditEvent, currentUser = ""): string {
  if (ev.resource === "users" && currentUser && ev.name === currentUser) return "your account";
  const res = ev.resource && ev.resource !== "auth" ? ev.resource : "";
  if (res && ev.namespace && ev.name) return `${res} ${ev.namespace}/${ev.name}`;
  if (res && ev.name) return `${res}/${ev.name}`;
  if (res && ev.namespace) return `${res} (${ev.namespace})`;
  if (ev.name) return ev.name;
  if (res) return res;
  return "—";
}

/**
 * Where the event came from: for own events, the source IP (or "—"); for events performed by
 * someone else (e.g. an admin or CLI), the actor's name and NEVER an IP address (D5).
 */
export function activityFrom(ev: AuditEvent, currentUser: string): string {
  if (isOtherActor(ev, currentUser)) {
    return ev.user ? `by ${ev.user}` : "by server";
  }
  return ev.sourceIP || "—";
}

/** What administrators can see of the account's reads; null when none is recorded. */
export function readsNote(level: "objects" | "all" | undefined): string | null {
  if (level === "all") return "Administrators can see which lists and objects you open.";
  if (level === "objects") return "Administrators can see which objects you open.";
  return null;
}

/** Note shown when reading from pod memory instead of an audit file. */
export function activitySourceNote(page: Pick<ActivityPage, "source" | "since"> | null | undefined): string | null {
  if (page?.source !== "memory") return null;
  if (page.since) return `Showing only what this k9w pod has kept since ${shortTime(page.since)}.`;
  return "Showing only what this k9w pod has kept since it started.";
}

/** Honest empty-state copy explaining client-side filtering when more older events exist. */
export function activityEmptyMessage(loadedCount: number, filteredCount: number, filter: ActivityFilter, more: boolean): string | null {
  if (filteredCount > 0) return null;
  if (loadedCount === 0) return "No activity recorded yet.";
  if (filter !== "all" && more) {
    return `No matching events in the ${loadedCount} loaded so far. Older events exist — choose Load more to check them.`;
  }
  return `No matching events in the ${loadedCount} loaded.`;
}
