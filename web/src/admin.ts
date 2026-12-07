// The admin console (members of k9w:super-admin, and k9w cluster admins for their clusters): its
// sections and its routes, /ns/_/admin/<section>. Pure, so the command bar and the route parsing share it.

import { CLUSTER_NS, type Route } from "./router";

/** The route resource of the console. */
export const ADMIN_RES = "admin";

export const SECTIONS = [
  { id: "users", title: "Users" },
  { id: "clusters", title: "Clusters" },
  { id: "security", title: "Security" },
  { id: "server", title: "Server" },
  { id: "ai", title: "AI" },
  { id: "backup", title: "Backup" },
  { id: "stats", title: "Statistics" },
  { id: "audit", title: "Audit log" },
  // Last, so that the sections before it keep the keys they had before alerts existed.
  { id: "alerts", title: "Alerts" },
] as const;

export type AdminSection = (typeof SECTIONS)[number]["id"];

/** The sections of a k9w cluster admin: the accounts, events and statistics of its clusters, and their names. */
export const CLUSTER_ADMIN_SECTIONS: readonly AdminSection[] = ["users", "clusters", "stats", "audit"];

/** The sections an administrator sees: all for a super-admin. */
export function sectionsFor(superAdmin: boolean): readonly (typeof SECTIONS)[number][] {
  return superAdmin ? SECTIONS : SECTIONS.filter((s) => CLUSTER_ADMIN_SECTIONS.includes(s.id));
}

const ALIASES: Record<string, AdminSection> = { accounts: "users", settings: "security", aiadmin: "ai", statistics: "stats", telegram: "alerts", backups: "backup", restore: "backup" };

/** A section by id or alias ("settings" is Security); null for anything else. */
export function parseSection(s: string | undefined): AdminSection | null {
  if (s === undefined) return null;
  const v = s.toLowerCase();
  const hit = SECTIONS.find((x) => x.id === v);
  return hit ? hit.id : (ALIASES[v] ?? null);
}

export function adminRoute(section: AdminSection): Route {
  return { ns: CLUSTER_NS, resource: ADMIN_RES, name: section };
}

export type AdminSpec = { kind: "admin"; section: AdminSection } | { kind: "redirect"; route: Route } | { kind: "error"; message: string };

/**
 * What a route means for the console, or null when it is not one of its routes.
 * /ns/_/users (the old address) and /ns/_/admin lead to the Users section.
 */
export function adminSpec(r: Route): AdminSpec | null {
  if (r.ns !== CLUSTER_NS) return null;
  if (r.resource === "users" && r.name === undefined) return { kind: "redirect", route: adminRoute("users") };
  if (r.resource !== ADMIN_RES) return null;
  if (r.name === undefined) return { kind: "redirect", route: adminRoute("users") };
  const section = SECTIONS.find((s) => s.id === r.name)?.id;
  if (!section) return { kind: "error", message: `unknown admin section "${r.name}"; use ${SECTIONS.map((s) => s.id).join(", ")}` };
  if (r.view) return { kind: "error", message: `the admin console has no ${r.view} view` };
  return { kind: "admin", section };
}

/** The section after (delta 1) or before (-1) another in list (all by default), stopping at the ends. */
export function stepSection(from: AdminSection, delta: number, list: readonly (typeof SECTIONS)[number][] = SECTIONS): AdminSection {
  const i = Math.max(
    list.findIndex((s) => s.id === from),
    0,
  );
  return list[Math.min(Math.max(i + delta, 0), list.length - 1)]!.id;
}
