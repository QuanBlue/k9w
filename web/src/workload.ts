// The logic of the D.3 actions (set image, drain, rollout history), kept out of
// the initial bundle: only their lazy dialogs and views import it.

import { ApiError, objectAction, request } from "./api";
import { humanDuration } from "./table/age";
import type { Col, Row } from "./ws/protocol";

// ---- set image ----

export interface Container {
  name: string;
  image: string;
  init: boolean;
}

interface PodSpecLike {
  containers?: { name?: string; image?: string }[];
  initContainers?: { name?: string; image?: string }[];
}

/** The containers of a pod, a workload or a CronJob, init containers first. */
export function containersOf(res: { group: string; resource: string }, obj: unknown): Container[] {
  const spec = (obj as { spec?: Record<string, unknown> } | null | undefined)?.spec as
    | (PodSpecLike & { template?: { spec?: PodSpecLike }; jobTemplate?: { spec?: { template?: { spec?: PodSpecLike } } } })
    | undefined;
  const pod: PodSpecLike | undefined =
    res.group === "" && res.resource === "pods" ? spec : res.resource === "cronjobs" ? spec?.jobTemplate?.spec?.template?.spec : spec?.template?.spec;
  const of = (list: PodSpecLike["containers"], init: boolean) => (list ?? []).map((c) => ({ name: c.name ?? "", image: c.image ?? "", init }));
  return [...of(pod?.initContainers, true), ...of(pod?.containers, false)];
}

/** Why image cannot be sent, or null: the rule of the server (printable ASCII, no spaces, 512 at most). */
export function imageError(image: string): string | null {
  if (image === "") return "an image is required";
  if (/\s/.test(image)) return "an image has no spaces";
  if (!/^[!-~]+$/.test(image)) return "only plain printable characters are allowed";
  if (image.length > 512) return "at most 512 characters";
  return null;
}

/** The containers whose image the form changed, as the API takes them. */
export function changedImages(containers: readonly Container[], images: readonly string[]): Container[] {
  return containers.flatMap((c, i) => (images[i] !== undefined && images[i] !== c.image ? [{ ...c, image: images[i]! }] : []));
}

export const setImages = (path: string, containers: Container[]) => objectAction("image", path, { containers });

// ---- drain ----

export interface DrainForm {
  /** Seconds; empty: each pod's own. */
  grace: string;
  /** Seconds, 1 to 600. */
  timeout: string;
  ignoreDaemonSets: boolean;
  deleteEmptyDirData: boolean;
  force: boolean;
}

export const DRAIN_DEFAULTS: DrainForm = { grace: "", timeout: "120", ignoreDaemonSets: true, deleteEmptyDirData: false, force: false };

const whole = (s: string, min: number, max: number) => /^\d{1,6}$/.test(s) && Number(s) >= min && Number(s) <= max;

export function drainFormError(f: DrainForm): string | null {
  if (f.grace !== "" && !whole(f.grace, 1, 86400)) return "grace period: empty, or 1 to 86400 seconds";
  if (!whole(f.timeout, 1, 600)) return "timeout: 1 to 600 seconds";
  return null;
}

export function drainBody(f: DrainForm, dryRun: boolean) {
  return {
    dryRun,
    ...(f.grace === "" ? {} : { gracePeriodSeconds: Number(f.grace) }),
    timeoutSeconds: Number(f.timeout),
    ignoreDaemonSets: f.ignoreDaemonSets,
    deleteEmptyDirData: f.deleteEmptyDirData,
    force: f.force,
  };
}

export interface PlanPod {
  namespace: string;
  name: string;
  owner: string;
  action: "evict" | "skip" | "refuse";
  reason?: string;
}

export interface DrainPlan {
  pods: PlanPod[];
  unschedulable: boolean;
}

export interface DrainResult {
  namespace: string;
  name: string;
  status: "evicting" | "evicted" | "blocked" | "failed" | "terminating" | "pending" | "unknown";
  message?: string;
}

export interface DrainLine {
  type: "start" | "pod" | "alive" | "done";
  pod?: DrainResult;
  ok?: boolean;
  message?: string;
  results?: DrainResult[];
}

/** Splits the text read so far into whole lines of JSON and what is left over. */
export function ndjson<T>(buffer: string): { lines: T[]; rest: string } {
  const parts = buffer.split("\n");
  const rest = parts.pop() ?? "";
  return { lines: parts.filter((p) => p.trim() !== "").map((p) => JSON.parse(p) as T), rest };
}

export const planDrain = (path: string, f: DrainForm) => objectAction<DrainPlan>("drain", path, drainBody(f, true));

/** Runs a drain and reports each line of its stream. Aborting signal stops the drain on
 * the server. Resolves with the last line ("done"); a stream that ends without it fails. */
export async function runDrain(path: string, f: DrainForm, signal: AbortSignal, onLine: (l: DrainLine) => void): Promise<DrainLine> {
  const res = await objectAction<Response>("drain", path, drainBody(f, false), { signal, raw: true });
  const reader = res.body!.getReader();
  const decoder = new TextDecoder();
  let buffer = "";
  let done: DrainLine | undefined;
  for (;;) {
    const chunk = await reader.read().catch(() => ({ done: true, value: undefined }));
    if (chunk.value) {
      const r = ndjson<DrainLine>(buffer + decoder.decode(chunk.value, { stream: true }));
      buffer = r.rest;
      for (const l of r.lines) {
        if (l.type === "done") done = l;
        onLine(l);
      }
    }
    if (chunk.done) break;
  }
  if (!done) throw new ApiError(0, "outcome_unknown", "the connection ended before the drain did; check the node");
  return done;
}

// ---- rollout history ----

export interface Revision {
  revision: number;
  name: string;
  created: string;
  images: { name: string; image: string; init?: boolean }[];
  changeCause: string;
  current: boolean;
}

export const getRollout = (path: string, o: { background?: boolean; signal?: AbortSignal } = {}) =>
  request<{ revisions: Revision[] }>(`/api/rollout/${path}`, o);
export const undoRollout = (path: string, revision: number) => objectAction<{ revision: number }>("undo", path, { revision });

export const ROLLOUT_COLS: Col[] = ["REVISION", "CURRENT", "AGE", "IMAGES", "CHANGE-CAUSE"].map((name) => ({ name, priority: 0 }));

export const imagesText = (r: Revision) => r.images.map((i) => i.image).join(",");

export function rolloutRows(ns: string, revs: readonly Revision[], now = Date.now()): Row[] {
  return revs.map((r) => {
    const created = Date.parse(r.created);
    return {
      uid: String(r.revision),
      ns,
      name: String(r.revision),
      cells: [r.revision, r.current ? "yes" : "", Number.isNaN(created) ? "<unknown>" : humanDuration((now - created) / 1000), imagesText(r), r.changeCause || "<none>"],
    };
  });
}

/** What rolling back from the current revision to target changes, one line per container. */
export function imageChanges(current: Revision | undefined, target: Revision): string[] {
  const now = new Map((current?.images ?? []).map((i) => [i.name, i.image]));
  const out = target.images.map((i) => {
    const was = now.get(i.name);
    now.delete(i.name);
    if (was === undefined) return `${i.name}: added with ${i.image}`;
    return was === i.image ? `${i.name}: ${i.image} (unchanged)` : `${i.name}: ${was} → ${i.image}`;
  });
  return [...out, ...[...now.keys()].map((n) => `${n}: removed`)];
}
