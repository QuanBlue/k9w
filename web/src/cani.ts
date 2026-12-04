// ":can-i" (kubectl auth can-i): the words of the command. With a verb first it
// asks one question; otherwise it opens the rules of an account in a namespace.

import { isNamespace } from "./names";

/** The route resource of the view: /ns/<namespace>/can-i[/<account>]. */
export const CANI_RES = "can-i";

export const CANI_WORDS = ["can-i", "cani"];

export const CANI_USAGE = "usage: :can-i [namespace] [--as user], or :can-i <verb> <resource> [name] [-n namespace|all] [--as user]";

const VERBS = ["get", "list", "watch", "create", "update", "patch", "delete", "deletecollection", "impersonate", "bind", "escalate", "approve", "use", "*"];

export interface CanICheck {
  verb: string;
  /** As typed: "pods", "deploy", "pods/exec", "widgets.example.com". */
  resource: string;
  name?: string;
}

export interface CanIArgs {
  /** Absent: the namespace in use; "": all namespaces (a check only). */
  ns?: string;
  /** Another account (administrators only). */
  as?: string;
  check?: CanICheck;
}

const ALL = new Set(["all", "_all", "-a", "--all-namespaces", "-A"]);
// Account names have no spaces, ':' or '/'.
const ACCOUNT = /^[^\s:/\\]{1,128}$/;

export function parseCanI(args: readonly string[]): CanIArgs | { error: string } {
  const out: CanIArgs = {};
  const rest: string[] = [];
  const bad = { error: CANI_USAGE };
  for (let i = 0; i < args.length; i++) {
    const a = args[i]!;
    if (a === "--as" || a.startsWith("--as=")) {
      const v = a === "--as" ? args[++i] : a.slice(5);
      if (!v || !ACCOUNT.test(v) || v === "." || v === "..") return bad;
      out.as = v;
    } else if (a === "-n" || a === "--namespace") {
      const v = args[++i];
      if (!v) return bad;
      if (!ALL.has(v) && !isNamespace(v)) return { error: `invalid namespace name: ${v}` };
      out.ns = ALL.has(v) ? "" : v;
    } else if (ALL.has(a)) out.ns = "";
    else rest.push(a);
  }
  const [first, second, third] = rest;
  if (first !== undefined && VERBS.includes(first.toLowerCase())) {
    if (second === undefined || rest.length > 3) return bad;
    out.check = { verb: first.toLowerCase(), resource: second.toLowerCase(), ...(third === undefined ? {} : { name: third }) };
    return out;
  }
  if (rest.length > 1 || (first !== undefined && out.ns !== undefined)) return bad;
  if (first !== undefined) {
    if (!isNamespace(first)) return { error: `invalid namespace name: ${first}` };
    out.ns = first;
  }
  if (out.ns === "") return { error: "rules are listed for one namespace: give its name" };
  return out;
}

/** The resource of a check as the API server names it. known looks an alias up. */
export function checkTarget(typed: string, known: (name: string) => { group: string; resource: string } | undefined): { group: string; resource: string } {
  const slash = typed.indexOf("/");
  const base = slash < 0 ? typed : typed.slice(0, slash);
  const sub = slash < 0 ? "" : typed.slice(slash);
  const hit = known(base);
  if (hit) return { group: hit.group, resource: hit.resource + sub };
  const dot = base.indexOf(".");
  return dot < 0 ? { group: "", resource: base + sub } : { group: base.slice(dot + 1), resource: base.slice(0, dot) + sub };
}
