// What the app shell hands to every view, and what a view hands back.

import { createContext, useContext } from "solid-js";
import type { Me } from "../api";
import type { Hint, Usage } from "../components/Header";
import type { Action, Binding, KeyCtx } from "../keys";
import type { Registry } from "../resources";
import type { Router } from "../router";
import type { WsClient } from "../ws/client";

/** "ok": an action succeeded (green, ✓); "info": neutral news; "warn" and "err" stay longer. */
export type FlashLevel = "info" | "ok" | "warn" | "err";

export interface FilterTarget {
  value(): string;
  set(v: string): void;
  label: string;
  /** The filter is final (Enter, a click elsewhere, Esc): a list writes it into the address. */
  commit?(v: string): void;
  /** The view can apply "-l" label filters (resource lists). */
  labels?: boolean;
}

/** Registered by the active view; drives key dispatch, hints and help. */
import type { Panes } from "../panes";

export interface ViewHandle {
  ctxs: readonly KeyCtx[];
  /** Overrides for binding labels, e.g. Enter -> "Containers". */
  labels?: Partial<Record<string, string>>;
  /** Overrides for action info descriptions shown in row menu tooltips. */
  infos?: Partial<Record<string, string>>;
  helpTitle: string;
  act(b: Binding, e: KeyboardEvent): void;
  filter?: FilterTarget;
  /** Replaces the namespace keys in the header (the log range presets). */
  numHints?: Hint[];
  /** Bound but disabled on this server: left out of the hints, marked in the help. */
  hidden?: readonly Action[];
  /**
   * What the right-click menu of the row under the cursor leaves out and names differently, on top of
   * `hidden` and `labels` (a list with two kinds of rows). Read when the menu opens; the hints and the help do not use it.
   */
  rowMenu?(): {
    hidden: readonly Action[];
    labels: Partial<Record<Action, string>>;
    title?: string;
    disabled?: readonly Action[];
    extra?: readonly { label: string; key?: string; press: string; divider?: boolean }[];
  };
  /** The row under the cursor of a list, for the assistant's context chip. */
  selection?(): { ns: string; name: string } | undefined;
  /** The areas Tab moves between inside the view (panes.ts); with the assistant open it joins the cycle. */
  panes?: Panes;
}

export interface Env {
  /** The view is shown in a panel of another view (the side panel of the traffic graph), not as the page. */
  pane?: boolean;
  ws: WsClient;
  reg: Registry;
  router: Router;
  me: Me;
  /** Last real namespace the user looked at (for cluster-scoped -> namespaced moves). */
  currentNs(): string;
  flash(text: string, level?: FlashLevel): void;
  /** Esc: pop one level of the navigation stack; at the top it says so instead. */
  back(): void;
  setView(v: ViewHandle | null): void;
  /** Hides the header and the crumbs so the view takes the page (logs full screen). */
  setFullScreen(on: boolean): void;
  /** Cursor memory: the row to reselect when returning to a list. */
  rememberCursor(path: string, ns: string, name: string): void;
  recallCursor(path: string): { ns: string; name: string } | undefined;
  /** Cluster CPU/MEM samples, oldest first (the header's history); the Pulses tiles draw it. */
  usageHistory(): readonly Usage[];
  /** The namespace of the view, when the cluster's list of namespaces does not have it. */
  missingNs?(): string | undefined;
  /** Opens the namespace picker modal for the active cluster. */
  openNsPicker?(): void;
  /** Puts a question in the assistant's input and opens or focuses it (the person reads it and presses Enter). */
  askAi?(text: string): void;
  /** Asks the assistant to explain a security finding, by its id, in a new conversation. */
  askFinding?(id: string, ref?: string): void;
}

export const EnvCtx = createContext<Env>();

export function useEnv(): Env {
  const e = useContext(EnvCtx);
  if (!e) throw new Error("EnvCtx missing");
  return e;
}

/** Namespace for the wire: "" for all namespaces and for cluster-scoped. */
export function wireNs(seg: string): string {
  return seg === "_all" || seg === "_" ? "" : seg;
}

/** Title scope text for a namespace segment. */
export function scopeOf(seg: string): string | undefined {
  if (seg === "_all") return "all";
  if (seg === "_") return undefined;
  return seg;
}
