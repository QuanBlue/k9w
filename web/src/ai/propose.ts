// Carrying out a proposal: the browser calls the write endpoint the UI already uses for
// that action, with the header that tells the server which proposal this request claims
// to carry out. The server compares the request with the proposal it stored; nothing here
// is trusted for what really happened.

import { ApiError, applyYaml, connectPod, deleteObject, objectPath, restartObject, rollbackHelm, scaleObject, serverMessage, type ConnectResult } from "../api";
import { withStepUp } from "../auth/stepup";
import { writeErrorText } from "../writes";
import { visible } from "./safe";
import type { Card, Outcome } from "./wire";

export const PROPOSAL_HEADER = "X-K9w-AI-Proposal";

/** The server caps the detail it takes (internal/ai/wire.go MaxDetailRunes). */
export const MAX_DETAIL = 500;

export const cut = (s: string, max = MAX_DETAIL): string => {
  const runes = Array.from(s);
  return runes.length <= max ? s : runes.slice(0, max - 1).join("") + "…";
};

/** "v1/pods" or "apps/v1/deployments" as the parts objectPath wants. */
export function parseGvr(gvr: string): { group: string; version: string; resource: string } | null {
  const p = gvr.split("/");
  if (p.length === 2 && p[0] && p[1]) return { group: "", version: p[0], resource: p[1] };
  if (p.length === 3 && p[0] && p[1] && p[2]) return { group: p[0] === "_" ? "" : p[0], version: p[1], resource: p[2] };
  return null;
}

/** What a card is about, for the one-line title: kind/namespace/name. */
export function targetOf(c: Pick<Card, "kind" | "namespace" | "name" | "gvr">): string {
  const res = c.kind === "helm_rollback" ? "helm" : (c.gvr.split("/").pop() ?? c.gvr);
  return visible([res, c.namespace, c.name].filter(Boolean).join("/"));
}

export const ACTION_TITLES: Record<Card["kind"], string> = {
  scale: "Scale",
  restart: "Restart",
  delete: "Delete",
  apply: "Apply",
  helm_rollback: "Helm rollback",
  connect: "Test connection",
};

/** The write request for a card, ready to run. Throws for a card that cannot be carried out. */
export function writeCall(c: Card, force = false): () => Promise<unknown> {
  const hdr = { [PROPOSAL_HEADER]: c.id };
  if (c.kind === "helm_rollback") {
    if (!c.revisionTo) throw new Error("the proposal names no revision");
    return () => rollbackHelm(c.namespace, c.name, c.revisionTo!, hdr);
  }
  if (c.kind === "connect") {
    if (!c.container || !c.host || !c.port) throw new Error("the proposal is missing connection target details");
    return () => connectPod(c.namespace, c.name, { container: c.container!, host: c.host!, port: c.port!, tls: !!c.tls }, hdr);
  }
  const g = parseGvr(c.gvr);
  if (!g) throw new Error("the proposal names no resource");
  const path = objectPath(g, c.namespace, c.name);
  switch (c.kind) {
    case "scale":
      if (c.replicasTo === undefined) throw new Error("the proposal names no replica count");
      return () => scaleObject(path, c.replicasTo!, hdr);
    case "restart":
      return () => restartObject(path, hdr);
    case "delete":
      return () => deleteObject(path, false, hdr);
    case "apply":
      // Byte for byte: the server compares a hash of this text with the proposal's.
      if (c.after === undefined) throw new Error("the proposal carries no YAML");
      return () => applyYaml(path, c.after!, force, hdr);
  }
}

/** How a finished request is reported to the assistant. */
export interface Result {
  outcome: Outcome;
  detail: string;
  /**
   * Set when an apply was refused because another field manager owns a field it changes
   * (409 apply_conflict): the server's message. The proposal is not decided then; the card
   * offers a second, explicit "force apply".
   */
  conflict?: string;
  /** True when the user cancelled 2FA step-up: caller keeps the proposal pending. */
  cancelled?: boolean;
}

export const MISMATCH_TEXT = "this proposal is no longer valid";
export const STALE_TEXT = "the object changed after this proposal was made; ask the assistant to look again";
export const UNAVAILABLE_TEXT = "the proposal could not be recorded as used (it may have been); nothing was changed. Ask the assistant again";

/**
 * Runs the write (asking for a step-up when the server wants one) and says how it went.
 * force is the second confirmation of an apply that conflicted with another field manager.
 */
export async function execute(c: Card, force = false): Promise<Result> {
  const what = ACTION_TITLES[c.kind].toLowerCase();
  try {
    const call = writeCall(c, force);
    const res = await withStepUp(call, `${ACTION_TITLES[c.kind]} ${targetOf(c)}`);
    if (c.kind === "connect" && res && typeof res === "object" && "summary" in res && typeof (res as ConnectResult).summary === "string") {
      return { outcome: "done", detail: cut((res as ConnectResult).summary) };
    }
    return { outcome: "done", detail: "" };
  } catch (e) {
    if (e instanceof ApiError) {
      if (e.status === 401 && e.code === "stepup_required") {
        return { outcome: "failed", detail: "", cancelled: true };
      }
      if (e.code === "apply_conflict" && c.kind === "apply" && !force) return { outcome: "failed", detail: cut(e.message), conflict: e.message };
      // The card is no longer usable: the object changed since it was made, or the server does not know it.
      if (e.code === "proposal_stale") return { outcome: "failed", detail: cut(serverMessage(e) || STALE_TEXT) };
      if (e.code === "proposal_mismatch") return { outcome: "failed", detail: MISMATCH_TEXT };
      // The server could not store that the card was used, so it ran nothing (the card may count as used now).
      if (e.code === "proposal_unavailable") return { outcome: "failed", detail: UNAVAILABLE_TEXT };
    }
    return { outcome: "failed", detail: cut(writeErrorText(what, e)) };
  }
}

// ---- expiry ----

/** Milliseconds left on a card; 0 when expired or when the time is unreadable (fail closed). */
export function msLeft(c: Pick<Card, "expires">, now = Date.now()): number {
  const t = Date.parse(c.expires);
  return Number.isNaN(t) ? 0 : Math.max(0, t - now);
}

export const isExpired = (c: Pick<Card, "expires">, now = Date.now()) => msLeft(c, now) <= 0;

/** "9:41" for 9 minutes 41 seconds. */
export function countdown(ms: number): string {
  const s = Math.ceil(ms / 1000);
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
}

/** Whether the confirm action is available now, and why not. */
export function confirmBlock(c: Card, typed: string, now = Date.now()): string | null {
  if (!c.executable) return c.blocked || "this server cannot carry out this action";
  if (isExpired(c, now)) return "expired";
  if (c.typeName && typed !== c.name) return `type ${c.name} to confirm`;
  return null;
}
