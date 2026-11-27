// Parser for the ":" command bar.

import { isNamespace } from "./names";
import { lookupResource } from "./resources";

export type Command =
  | { kind: "resource"; resource: string }
  | { kind: "ns"; name?: string }
  | { kind: "help" }
  | { kind: "error"; message: string };

/** Returns null for an empty input (the bar just closes). */
export function parseCommand(input: string): Command | null {
  const parts = input.trim().replace(/^:/, "").trim().split(/\s+/).filter(Boolean);
  if (parts.length === 0) return null;
  const [head, ...args] = parts as [string, ...string[]];
  const cmd = head.toLowerCase();

  if (cmd === "ns" || cmd === "namespace" || cmd === "namespaces") {
    if (args.length === 0) return { kind: "ns" };
    if (args.length > 1) return { kind: "error", message: "usage: :ns [name]" };
    const name = args[0]!;
    if (!isNamespace(name)) return { kind: "error", message: `invalid namespace name: ${name}` };
    return { kind: "ns", name };
  }
  if (cmd === "help" || cmd === "?") return { kind: "help" };

  const res = lookupResource(cmd);
  if (res) {
    if (args.length > 0) return { kind: "error", message: `:${cmd} takes no arguments` };
    return { kind: "resource", resource: res.resource };
  }
  return { kind: "error", message: `unknown command: ${head}` };
}
