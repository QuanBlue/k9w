// A view that shows one object learns when it is deleted: a table watch of that
// name only. "replaced": another object of the same name took its place.

import { createSignal, onCleanup, onMount } from "solid-js";
import type { ResourceInfo } from "../resources";
import { fieldEquals } from "../selector";
import type { TableFrame } from "../ws/protocol";
import type { Env } from "./env";

export type Gone = "" | "deleted" | "replaced";

/** Folds the frames of a one-object watch. */
export function goneTracker(): (f: TableFrame) => Gone {
  const present = new Set<string>();
  let listed = false;
  let first = "";
  let state: Gone = "";
  return (f) => {
    switch (f.t) {
      case "cols": // a new snapshot (also after a reconnect)
        present.clear();
        listed = false;
        return state;
      case "rows":
        for (const r of f.rows) present.add(r.uid);
        listed = !f.more;
        break;
      case "diff":
        for (const uid of f.del ?? []) present.delete(uid);
        for (const r of [...(f.add ?? []), ...(f.upd ?? [])]) present.add(r.uid);
        break;
      default:
        return state; // an error says nothing about the object
    }
    if (!listed) return state;
    // Only an object seen here can be reported as gone: a watch that never
    // showed it (a server ignoring the selector) says nothing.
    if (!first) first = [...present][0] ?? "";
    else state = present.has(first) ? "" : present.size > 0 ? "replaced" : "deleted";
    return state;
  };
}

export function useGone(env: Env, res: ResourceInfo, ns: string, name: string, enabled: boolean): () => Gone {
  const [gone, setGone] = createSignal<Gone>("");
  onMount(() => {
    if (!enabled) return;
    const track = goneTracker();
    onCleanup(env.ws.subscribe(res.gvr, ns, (f) => setGone(track(f)), { fieldSelector: fieldEquals("metadata.name", name) }));
  });
  return gone;
}

export function goneText(g: Gone, what: string): string {
  return g === "replaced" ? `${what} was deleted and created again: this view is of the old one.` : `${what} was deleted.`;
}
