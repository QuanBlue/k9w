// Navigation between related objects: jump to the owner (shift-j), a CRD's
// instances, the Jobs of a CronJob, and which resources have an xray.

import type { Registry, ResourceInfo } from "./resources";
import type { TableFrame, Row } from "./ws/protocol";

const XRAYABLE = new Set([
  "/pods",
  "/services",
  "apps/deployments",
  "apps/statefulsets",
  "apps/daemonsets",
  "apps/replicasets",
  "batch/jobs",
  "batch/cronjobs",
]);

export function xrayable(r: Pick<ResourceInfo, "group" | "resource">): boolean {
  return XRAYABLE.has(`${r.group}/${r.resource}`);
}

const TRAFFICABLE = new Set(["/services", "apps/deployments", "apps/statefulsets", "apps/daemonsets"]);

/** Services, Deployments, StatefulSets and DaemonSets have a focus traffic map (Shift-V) and caller checks. */
export function trafficable(r: Pick<ResourceInfo, "group" | "resource">): boolean {
  return TRAFFICABLE.has(`${r.group}/${r.resource}`);
}

export interface OwnerRef {
  apiVersion: string;
  kind: string;
  name: string;
  controller?: boolean;
}

interface Owned {
  metadata?: { ownerReferences?: OwnerRef[] };
}

/** The controlling owner of an object, or else its first one. */
export function ownerOf(obj: Owned | undefined): OwnerRef | undefined {
  const refs = obj?.metadata?.ownerReferences ?? [];
  return refs.find((o) => o.controller) ?? refs[0];
}

/** The resource that serves an owner reference; undefined when discovery has none. */
export function resourceOfKind(reg: Registry, ref: Pick<OwnerRef, "apiVersion" | "kind">): ResourceInfo | undefined {
  const slash = ref.apiVersion.indexOf("/");
  const group = slash < 0 ? "" : ref.apiVersion.slice(0, slash);
  return reg.list.find((r) => r.group === group && r.kind === ref.kind);
}

/** The resource a CustomResourceDefinition defines: its name is "<plural>.<group>". */
export function resourceOfCrd(reg: Registry, crd: string): ResourceInfo | undefined {
  const dot = crd.indexOf(".");
  return dot > 0 ? reg.byGroupResource(crd.slice(dot + 1), crd.slice(0, dot)) : undefined;
}

/**
 * The frame of a Job watch, reduced to the rows the owner uid controls. A row
 * that stopped being one (an update) is removed.
 */
export function ownedFrame(f: TableFrame, uid: string): TableFrame {
  const mine = (r: Row) => r.ctl === uid;
  if (f.t === "rows") return { ...f, rows: f.rows.filter(mine) };
  if (f.t !== "diff") return f;
  const upd = f.upd ?? [];
  return {
    ...f,
    add: (f.add ?? []).filter(mine),
    upd: upd.filter(mine),
    del: [...(f.del ?? []), ...upd.filter((r) => !mine(r)).map((r) => r.uid)],
  };
}
