// Parser and autocomplete for the ":" command bar.

import { SECTIONS, parseSection, type AdminSection } from "./admin";
import { SECTIONS as PROFILE_SECTIONS, parseSection as parseProfileSection, securityBlockFor, type ProfileSection, type SecurityBlock } from "./profile";
import { CANI_WORDS, parseCanI, type CanIArgs } from "./cani";
import { isClusterId } from "./cluster";
import { isNamespace } from "./names";
import { xrayable } from "./nav";
import type { Registry, ResourceInfo } from "./resources";
import { THEMES, themeById, themeId } from "./themes";

/** ns: a namespace name, or "" for all namespaces. */
export type Command =
  | { kind: "resource"; res: ResourceInfo; ns?: string }
  | { kind: "ns"; name?: string }
  | { kind: "help" }
  /** The Pulses dashboard (aliases pulse, pu); ns: a namespace name, or "" for all. */
  | { kind: "pulses"; ns?: string }
  /** The cluster overview, the page k9w opens on (aliases ov, home). */
  | { kind: "overview" }
  /** The bookmarks of this browser (aliases bm, bookmark). */
  | { kind: "bookmarks" }
  /** The terminal area: the tabs of shells and debug sessions (aliases terminals, terms). */
  | { kind: "terminals" }
  /** The xray of every object of a resource; ns as for a resource. */
  | { kind: "xray"; res: ResourceInfo; ns?: string }
  /** The rules of a role: no name opens the ClusterRoles list; ns set means a Role of that namespace. */
  | { kind: "rbac"; name?: string; ns?: string }
  /** What an account may do (can-i): rules of a namespace, or one check. */
  | ({ kind: "cani" } & CanIArgs)
  | { kind: "guide" }
  | { kind: "about" }
  | { kind: "quit" }
  | { kind: "logout"; all: boolean }
  /** The admin console (members of k9w:super-admin or k9w cluster admins), opened at a section. */
  | { kind: "admin"; section: AdminSection }
  /** Personal profile page (:profile [section], :me [section]). */
  | { kind: "profile"; section: ProfileSection; block?: SecurityBlock }
  /** Change the signed-in user's password. */
  | { kind: "passwd" }
  /** "My passkeys": add, rename and delete the signed-in user's passkeys. */
  | { kind: "passkeys" }
  /** "My sessions": where the signed-in account is signed in. */
  | { kind: "sessions" }
  /** "Telegram": pair or unpair the signed-in user's Telegram account. */
  | { kind: "telegram" }
  /** "Activity": recent sign-ins, security events and changes of the signed-in account. */
  | { kind: "activity" }
  /** "My API keys": the person's own keys for the assistant's providers (only parsed when the assistant is on). */
  | { kind: "aikeys" }
  /** The assistant, full screen (only parsed when the server has it on). */
  | { kind: "ai" }
  /** The person's port forwards (aliases pf, portforward; only parsed when the server has them on). */
  | { kind: "portforwards" }
  /** The alerts of the cluster: groups and alerts from Alertmanager API v2 (:alerts). */
  | { kind: "alerts" }
  | { kind: "rightsizing"; ns?: string }
  /** The service traffic map (:traffic [ns|all], alias :tm; only when features.trafficmap === true). */
  | { kind: "traffic"; ns?: string }
  /** The security check (:security; only when features.security === true and user is super-admin or cluster admin). */
  | { kind: "security" }
  /** Switch cluster (k9s contexts): no id opens the picker. */
  | { kind: "ctx"; id?: string }
  /** No id: open the theme picker. auto: themes that Auto uses for their scheme. */
  | { kind: "theme"; id?: string; auto?: string[] }
  | { kind: "error"; message: string };

const ALL_NS = new Set(["all", "_all", "-a", "--all-namespaces"]);
/** The address segment of the bookmarks list (/ns/_/k9w-bookmarks): not a Kubernetes resource. */
export const BOOKMARKS_RES = "k9w-bookmarks";

export const BUILTINS = ["overview", "ov", "home", "help", "guide", "about", "version", "quit", "q", "logout", "logout-all", "theme", "users", "admin", "audit", "settings", "aiadmin", "stats", "statistics", "backup", "profile", "me", "activity", "passwd", "passkeys", "sessions", "chat", "telegram", "ctx", "context", "cluster", "rbac", "pulses", "pulse", "pu", "bookmarks", "bm", "term", "terms", "terminals", "xray", "alerts", "alert", ...CANI_WORDS];
export const PORT_FORWARD_WORDS = ["portforwards", "pf"];
export const RIGHTSIZING_WORDS = ["rightsizing", "rsz"];
export const TRAFFIC_WORDS = ["traffic", "tm"];
export const SECURITY_WORDS = ["security"];
const THEME_NAMES = [...THEMES.map((t) => t.id), "auto"];
const THEME_USAGE = "usage: :theme [name], e.g. :theme dracula, or :theme auto [dark-theme] [light-theme]";

function tokens(input: string): string[] {
  return input.trim().replace(/^:/, "").trim().split(/\s+/).filter(Boolean);
}

function nsArg(arg: string): { ns: string } | { error: string } {
  if (ALL_NS.has(arg.toLowerCase())) return { ns: "" };
  if (!isNamespace(arg)) return { error: `invalid namespace name: ${arg}` };
  return { ns: arg };
}

export interface CommandOpts {
  /** The server has the assistant on: ":ai" exists. Off, it is an ordinary (unknown) word. */
  ai?: boolean;
  /** The server has port forwarding on: ":pf" exists. Off, it is an ordinary (unknown) word. */
  portForward?: boolean;
  /** The server has right-sizing on: ":rightsizing" exists. */
  rightSizing?: boolean;
  /** The server has traffic map on: ":traffic" / ":tm" exists. */
  trafficMap?: boolean;
  /** Security check is enabled for this cluster and the user may read it: ":security" exists. */
  security?: boolean;
  /** Ids of the clusters the user may use, for the completion of ":ctx <id>". */
  clusters?: readonly string[];
}

/** Returns null for an empty input (the bar just closes). */
export function parseCommand(input: string, reg: Registry, opts: CommandOpts = {}): Command | null {
  const parts = tokens(input);
  if (parts.length === 0) return null;
  const [head, ...args] = parts as [string, ...string[]];
  const cmd = head.toLowerCase();

  if (cmd === "ns" || cmd === "namespace" || cmd === "namespaces") {
    if (args.length === 0) return { kind: "ns" };
    if (args.length > 1) return { kind: "error", message: "usage: :ns [name]" };
    const a = nsArg(args[0]!);
    return "error" in a ? { kind: "error", message: a.error } : { kind: "ns", name: a.ns };
  }
  if (cmd === "rbac") {
    const usage = { kind: "error", message: "usage: :rbac [clusterrole | namespace/role]" } as const;
    if (args.length === 0) return { kind: "rbac" };
    if (args.length > 1) return usage;
    const arg = args[0]!;
    const slash = arg.indexOf("/");
    if (slash < 0) return { kind: "rbac", name: arg };
    const ns = arg.slice(0, slash);
    const name = arg.slice(slash + 1);
    if (!name || name.includes("/")) return usage;
    return isNamespace(ns) ? { kind: "rbac", ns, name } : { kind: "error", message: `invalid namespace name: ${ns}` };
  }
  if (CANI_WORDS.includes(cmd)) {
    const a = parseCanI(args);
    return "error" in a ? { kind: "error", message: a.error } : { kind: "cani", ...a };
  }
  if (cmd === "help" || cmd === "?" || cmd === "h") return { kind: "help" };
  if (cmd === "pulses" || cmd === "pulse" || cmd === "pu") {
    if (args.length === 0) return { kind: "pulses" };
    if (args.length > 1) return { kind: "error", message: "usage: :pulses [namespace | all]" };
    const a = nsArg(args[0]!);
    return "error" in a ? { kind: "error", message: a.error } : { kind: "pulses", ns: a.ns };
  }
  if (cmd === "overview" || cmd === "ov" || cmd === "home") return args.length === 0 ? { kind: "overview" } : { kind: "error", message: "usage: :overview" };
  if (cmd === "bm" || cmd === "bookmarks" || cmd === "bookmark") return args.length === 0 ? { kind: "bookmarks" } : { kind: "error", message: "usage: :bm (shift-b on a list adds a bookmark)" };
  if (cmd === "term" || cmd === "terms" || cmd === "terminals") return args.length === 0 ? { kind: "terminals" } : { kind: "error", message: "usage: :term (s on a pod opens a shell, shift-d debugs a pod or node)" };
  if (cmd === "alerts" || cmd === "alert") return args.length === 0 ? { kind: "alerts" } : { kind: "error", message: "usage: :alerts (s on an alert silences it, a asks the assistant)" };
  if (cmd === "guide" || cmd === "manual" || cmd === "tutorial" || cmd === "docs") return { kind: "guide" };
  if (cmd === "about" || cmd === "version") return { kind: "about" };
  if (cmd === "q" || cmd === "quit" || cmd === "q!" || cmd === "exit") return { kind: "quit" };
  if (cmd === "logout") return { kind: "logout", all: false };
  if (cmd === "logout-all") return { kind: "logout", all: true };
  if (cmd === "admin") {
    if (args.length === 0) return { kind: "admin", section: "users" };
    const section = args.length === 1 ? parseSection(args[0]) : null;
    return section ? { kind: "admin", section } : { kind: "error", message: `usage: :admin [${SECTIONS.map((s) => s.id).join("|")}]` };
  }
  if (cmd === "users" || cmd === "accounts") return { kind: "admin", section: "users" };
  if (cmd === "audit") return { kind: "admin", section: "audit" };
  if (cmd === "settings") return { kind: "admin", section: "security" };
  if (cmd === "aiadmin") return { kind: "admin", section: "ai" };
  if (cmd === "stats" || cmd === "statistics") return { kind: "admin", section: "stats" };
  if (cmd === "backup" || cmd === "backups") return args.length === 0 ? { kind: "admin", section: "backup" } : { kind: "error", message: "usage: :backup" };
  if (cmd === "profile" || cmd === "me") {
    if (args.length === 0) return { kind: "profile", section: "overview" };
    const section = args.length === 1 ? parseProfileSection(args[0]) : null;
    if (!section) return { kind: "error", message: `usage: :profile [${PROFILE_SECTIONS.map((s) => s.id).join("|")}]` };
    const block = securityBlockFor(args[0]);
    return block ? { kind: "profile", section, block } : { kind: "profile", section };
  }
  if (opts.ai && cmd === "aikeys") return args.length === 0 ? { kind: "aikeys" } : { kind: "error", message: "usage: :aikeys" };
  if (cmd === "passwd" || cmd === "password") return { kind: "passwd" };
  if (cmd === "passkeys" || cmd === "passkey") return args.length === 0 ? { kind: "passkeys" } : { kind: "error", message: "usage: :passkeys" };
  if (cmd === "sessions" || cmd === "session") return args.length === 0 ? { kind: "sessions" } : { kind: "error", message: "usage: :sessions" };
  if (cmd === "telegram" || cmd === "tg" || cmd === "chat") return args.length === 0 ? { kind: "telegram" } : { kind: "error", message: `usage: :${cmd}` };
  if (cmd === "activity") return args.length === 0 ? { kind: "activity" } : { kind: "error", message: "usage: :activity" };
  if (opts.ai && (cmd === "ai" || cmd === "assistant")) return args.length === 0 ? { kind: "ai" } : { kind: "error", message: "usage: :ai" };
  if (PORT_FORWARD_WORDS.includes(cmd) || cmd === "portforward") {
    if (!opts.portForward) {
      return { kind: "error", message: "port forwarding is disabled; enable feature-port-forward in Admin > Server" };
    }
    return args.length === 0 ? { kind: "portforwards" } : { kind: "error", message: "usage: :pf" };
  }
  if (RIGHTSIZING_WORDS.includes(cmd)) {
    if (!opts.rightSizing) {
      return { kind: "error", message: "right-sizing is disabled; enable it in Admin > Clusters > Edit > General" };
    }
    if (args.length === 0) return { kind: "rightsizing" };
    if (args.length > 1) return { kind: "error", message: "usage: :rightsizing [namespace | all]" };
    const a = nsArg(args[0]!);
    return "error" in a ? { kind: "error", message: a.error } : { kind: "rightsizing", ns: a.ns };
  }
  if (TRAFFIC_WORDS.includes(cmd)) {
    if (!opts.trafficMap) {
      return { kind: "error", message: "traffic map is disabled; enable it in Admin > Clusters > Edit > General" };
    }
    if (args.length === 0) return { kind: "traffic" };
    if (args.length > 1) return { kind: "error", message: "usage: :traffic [namespace | all]" };
    const a = nsArg(args[0]!);
    return "error" in a ? { kind: "error", message: a.error } : { kind: "traffic", ns: a.ns };
  }
  if (SECURITY_WORDS.includes(cmd)) {
    if (!opts.security) {
      return { kind: "error", message: "security check is disabled or not available for your role" };
    }
    return args.length === 0 ? { kind: "security" } : { kind: "error", message: "usage: :security" };
  }
  if (cmd === "theme") {
    if (args.length === 0) return { kind: "theme" };
    const id = themeId(args[0]);
    if (!id) return { kind: "error", message: `unknown theme "${args[0]}"; ${THEME_USAGE}` };
    if (id !== "auto") return args.length > 1 ? { kind: "error", message: THEME_USAGE } : { kind: "theme", id };
    if (args.length === 1) return { kind: "theme", id };
    const auto = args.slice(1).map((a) => themeId(a));
    const schemes = auto.map((a) => (a ? themeById(a)?.scheme : undefined));
    if (args.length > 3 || schemes.some((s) => !s) || new Set(schemes).size < schemes.length) {
      return { kind: "error", message: "usage: :theme auto [dark-theme] [light-theme], e.g. :theme auto dracula solarized-light" };
    }
    return { kind: "theme", id, auto: auto as string[] };
  }
  if (cmd === "ctx" || cmd === "context" || cmd === "contexts" || cmd === "cluster") {
    if (args.length === 0) return { kind: "ctx" };
    if (args.length > 1) return { kind: "error", message: "usage: :ctx [cluster]" };
    const id = args[0]!.toLowerCase();
    return isClusterId(id) ? { kind: "ctx", id } : { kind: "error", message: `invalid cluster id: ${args[0]}` };
  }

  if (cmd === "xray") {
    const usage = { kind: "error", message: "usage: :xray <resource> [namespace | all], e.g. :xray deploy" } as const;
    if (args.length === 0 || args.length > 2) return usage;
    const hit = reg.resolve(args[0]!);
    if (!hit || !("ok" in hit)) return { kind: "error", message: `unknown resource: ${args[0]}` };
    if (!xrayable(hit.ok)) return { kind: "error", message: `no xray for ${hit.ok.resource}: pods, workloads, jobs, cronjobs and services have one` };
    if (args.length === 1) return { kind: "xray", res: hit.ok };
    const a = nsArg(args[1]!);
    return "error" in a ? { kind: "error", message: a.error } : { kind: "xray", res: hit.ok, ns: a.ns };
  }

  const r = reg.resolve(cmd);
  if (r && "ambiguous" in r) {
    const forms = r.ambiguous.map((x) => `${x.resource}.${x.group}`).join(", ");
    return { kind: "error", message: `"${head}" is ambiguous, use one of: ${forms}` };
  }
  if (r) {
    if (args.length === 0) return { kind: "resource", res: r.ok };
    if (args.length > 1) return { kind: "error", message: `usage: :${cmd} [namespace]` };
    if (!r.ok.namespaced) return { kind: "error", message: `${r.ok.resource} are not namespaced` };
    const a = nsArg(args[0]!);
    return "error" in a ? { kind: "error", message: a.error } : { kind: "resource", res: r.ok, ns: a.ns };
  }
  return { kind: "error", message: `unknown command: ${head}` };
}

/** Full-input completions for the text typed so far, best first. */
export function completions(input: string, reg: Registry, namespaces: readonly string[], opts: CommandOpts = {}): string[] {
  const lead = input.match(/^\s*/)?.[0] ?? "";
  const body = input.slice(lead.length);
  if (body === "") return [];
  const sp = body.indexOf(" ");
  if (sp < 0) {
    const p = body.toLowerCase();
    // Full names (resources and commands) before short aliases, and among each the shortest
    // that fits first: "clu" -> cluster, not clusterrolebindings. A resource is offered by its
    // kind, as k9s names it (ingress, ingressclass), when that name leads to it; the plural
    // stays accepted.
    const short = (a: string, b: string) => a.length - b.length || (a < b ? -1 : 1);
    const features = [...(opts.ai ? ["ai", "aikeys"] : []), ...(opts.portForward ? PORT_FORWARD_WORDS : []), ...(opts.rightSizing ? RIGHTSIZING_WORDS : []), ...(opts.trafficMap ? TRAFFIC_WORDS : []), ...(opts.security ? SECURITY_WORDS : [])];
    const kindName = (r: Registry["list"][number]) => {
      const k = r.kind.toLowerCase();
      const hit = reg.resolve(k);
      return hit && "ok" in hit && hit.ok === r ? k : r.urlName;
    };
    const full = [...reg.list.map(kindName), "ns", ...BUILTINS, ...features].sort(short);
    const all = [...new Set([...full, ...reg.names().sort(short)])];
    return all.filter((c) => c.startsWith(p) && c !== p).map((c) => lead + c);
  }
  // Second word: namespaces for ":ns" and for namespaced resources.
  const head = body.slice(0, sp).toLowerCase();
  const rest = body.slice(sp).replace(/^\s+/, "");
  if (head === "xray") {
    const lastSp = rest.lastIndexOf(" ");
    const word = rest.slice(lastSp + 1).toLowerCase();
    const before = lead + body.slice(0, body.length - word.length);
    const words =
      lastSp < 0
        ? reg.list.filter(xrayable).map((r) => r.urlName)
        : ["all", ...namespaces];
    return rest.trim().split(/\s+/).length > 2 ? [] : words.filter((n) => n.startsWith(word) && n !== word).map((n) => before + n);
  }
  if (rest.includes(" ")) return [];
  const prefix = lead + body.slice(0, body.length - rest.length);
  const p = rest.toLowerCase();
  if (head === "theme") return THEME_NAMES.filter((t) => t.startsWith(p) && t !== p).map((t) => prefix + t);
  if (head === "ctx" || head === "context" || head === "contexts" || head === "cluster") return (opts.clusters ?? []).filter((t) => t.startsWith(p) && t !== p).map((t) => prefix + t);
  if (head === "admin") return SECTIONS.map((s) => s.id as string).filter((t) => t.startsWith(p) && t !== p).map((t) => prefix + t);
  if (head === "profile" || head === "me") {
    return PROFILE_SECTIONS.filter((s) => s.id !== "ai" || opts.ai)
      .map((s) => s.id as string)
      .filter((t) => t.startsWith(p) && t !== p)
      .map((t) => prefix + t);
  }
  const isNs = head === "ns" || head === "namespace" || head === "namespaces" || head === "pulses" || head === "pulse" || head === "pu" || RIGHTSIZING_WORDS.includes(head) || TRAFFIC_WORDS.includes(head) || CANI_WORDS.includes(head);
  const r = isNs ? null : reg.resolve(head);
  if (!isNs && !(r && "ok" in r && r.ok.namespaced)) return [];
  return ["all", ...namespaces].filter((n) => n.startsWith(p) && n !== p).map((n) => prefix + n);
}
