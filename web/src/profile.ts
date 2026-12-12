// Personal profile page (:profile / :me): its sections, routes (/ns/_/k9w-profile/<section>),
// aliases and cluster role formatting. Pure, so the command bar, crumbs and route parsing share it.

import { reachText, roleName } from "./access";
import type { AccessEntry, AccessRole, ClusterInfo } from "./api";
import { CLUSTER_NS, type Route } from "./router";

/** The route resource of the personal profile page (never collides with a Kubernetes CRD). */
export const PROFILE_RES = "k9w-profile";

export const SECTIONS = [
  { id: "overview", title: "Overview" },
  { id: "security", title: "Security" },
  { id: "telegram", title: "Chat apps" },
  { id: "preferences", title: "Preferences" },
  { id: "ai", title: "AI" },
  { id: "activity", title: "Activity" },
  { id: "stats", title: "Statistics" },
] as const;

export type ProfileSection = (typeof SECTIONS)[number]["id"];
export type ProfileSectionItem = (typeof SECTIONS)[number];
export type SecurityBlock = "authenticator" | "recovery" | "passkeys" | "sessions";

export interface ProfileScope {
  /** Signed in with an account (me.mode === "local"). Dev mode shows Preferences only. */
  local: boolean;
  /** The assistant is on for this account (me.features.ai). */
  ai: boolean;
}

/** The sections shown in the sidebar: Preferences only in dev mode; AI only when enabled for this account. */
export function sectionsFor(scope: ProfileScope): readonly ProfileSectionItem[] {
  if (!scope.local) return SECTIONS.filter((s) => s.id === "preferences");
  return scope.ai ? SECTIONS : SECTIONS.filter((s) => s.id !== "ai");
}

const ALIASES: Record<string, ProfileSection> = {
  account: "overview",
  password: "security",
  passwd: "security",
  authenticator: "security",
  totp: "security",
  "2fa": "security",
  recovery: "security",
  codes: "security",
  passkeys: "security",
  passkey: "security",
  sessions: "security",
  session: "security",
  tg: "telegram",
  chat: "telegram",
  prefs: "preferences",
  pref: "preferences",
  theme: "preferences",
  assistant: "ai",
  log: "activity",
  history: "activity",
  statistics: "stats",
  mystats: "stats",
};

/** A section by id or alias ("prefs" is Preferences, "tg" is Telegram); null for anything else. */
export function parseSection(s: string | undefined): ProfileSection | null {
  if (s === undefined) return null;
  const v = s.toLowerCase();
  const hit = SECTIONS.find((x) => x.id === v);
  return hit ? hit.id : (ALIASES[v] ?? null);
}

/** Which block inside Security a section alias points to, if any. */
export function securityBlockFor(arg: string | undefined): SecurityBlock | undefined {
  if (!arg) return undefined;
  const v = arg.toLowerCase();
  if (v === "authenticator" || v === "totp" || v === "2fa") return "authenticator";
  if (v === "recovery" || v === "codes") return "recovery";
  if (v === "passkeys" || v === "passkey") return "passkeys";
  if (v === "sessions" || v === "session") return "sessions";
  return undefined;
}

export function profileRoute(section: ProfileSection): Route {
  return { ns: CLUSTER_NS, resource: PROFILE_RES, name: section };
}

export type ProfileSpec = { kind: "profile"; section: ProfileSection } | { kind: "redirect"; route: Route } | { kind: "error"; message: string };

/**
 * What a route means for the profile page, or null when it is not one of its routes.
 * /ns/_/k9w-profile leads to defaultSection (Overview in local mode, Preferences in dev mode).
 */
export function profileSpec(r: Route, defaultSection: ProfileSection = "overview"): ProfileSpec | null {
  if (r.ns !== CLUSTER_NS || r.resource !== PROFILE_RES) return null;
  if (r.name === undefined) return { kind: "redirect", route: profileRoute(defaultSection) };
  const section = SECTIONS.find((s) => s.id === r.name)?.id;
  if (!section) return { kind: "error", message: `unknown profile section "${r.name}"; use ${SECTIONS.map((s) => s.id).join(", ")}` };
  if (r.view) return { kind: "error", message: `the profile page has no ${r.view} view` };
  return { kind: "profile", section };
}

/** The section after (delta 1) or before (-1) another in list (all by default), stopping at the ends. */
export function stepSection(from: ProfileSection, delta: number, list: readonly ProfileSectionItem[] = SECTIONS): ProfileSection {
  const i = Math.max(
    list.findIndex((s) => s.id === from),
    0,
  );
  return list[Math.min(Math.max(i + delta, 0), list.length - 1)]!.id;
}

/** Role text for one cluster from GET /api/clusters, reusing access.ts helpers. */
export function clusterRoleText(c: Pick<ClusterInfo, "role" | "all" | "namespaces">): string {
  if (!c.role) return "—";
  const role = c.role as AccessEntry["role"];
  const namespaces = c.namespaces ?? [];
  const all = c.all ?? namespaces.length === 0;
  if (all && namespaces.length === 0) return roleName(role);
  const ns = Object.fromEntries(namespaces.map((n) => [n, role as AccessRole]));
  return reachText({ role, all, ns });
}
