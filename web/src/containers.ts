// The containers view has no endpoint: rows are built from the pod object.
// Ephemeral containers (kubectl debug) get their own EPHEMERAL column next to INIT so both
// stay simple booleans matching the k9s containers table layout.

import type { Col, Row } from "./ws/protocol";

export const CONTAINER_COLS: Col[] = [
  { name: "NAME", priority: 0 },
  { name: "IMAGE", priority: 0 },
  { name: "READY", priority: 0 },
  { name: "STATE", priority: 0 },
  { name: "INIT", priority: 0 },
  { name: "EPHEMERAL", priority: 0 },
  { name: "RESTARTS", priority: 0 },
  { name: "PROBES(L:R)", priority: 0 },
  { name: "PORTS", priority: 0 },
  { name: "AGE", priority: 0 },
];

interface Port {
  name?: string;
  containerPort?: number;
  protocol?: string;
}

export interface ContainerSpec {
  name: string;
  image?: string;
  ports?: Port[];
  livenessProbe?: unknown;
  readinessProbe?: unknown;
  restartPolicy?: string;
}

export interface ContainerState {
  running?: { startedAt?: string };
  waiting?: { reason?: string };
  terminated?: { reason?: string; exitCode?: number; startedAt?: string; finishedAt?: string };
}

export interface ContainerStatus {
  name: string;
  ready?: boolean;
  restartCount?: number;
  state?: ContainerState;
  started?: boolean;
}

export interface PodLike {
  metadata?: { name?: string; namespace?: string; uid?: string; creationTimestamp?: string };
  spec?: {
    containers?: ContainerSpec[];
    initContainers?: ContainerSpec[];
    ephemeralContainers?: ContainerSpec[];
  };
  status?: {
    containerStatuses?: ContainerStatus[];
    initContainerStatuses?: ContainerStatus[];
    ephemeralContainerStatuses?: ContainerStatus[];
  };
}

export interface ContainerRef {
  name: string;
  init: boolean;
  ephemeral?: boolean;
}

/** kubectl-style short duration: 45s, 12m, 5h, 3d, 2y. */
export function humanAge(ms: number): string {
  const s = Math.max(0, Math.floor(ms / 1000));
  if (s < 120) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 120) return `${m}m`;
  const h = Math.floor(m / 60);
  if (h < 48) return `${h}h`;
  const d = Math.floor(h / 24);
  if (d < 730) return `${d}d`;
  return `${Math.floor(d / 365)}y`;
}

function stateText(st: ContainerState | undefined): string {
  if (!st) return "Pending";
  if (st.running) return "Running";
  if (st.waiting) return st.waiting.reason || "Waiting";
  if (st.terminated) return st.terminated.reason || `Terminated(${st.terminated.exitCode ?? "?"})`;
  return "Pending";
}

function ports(ps: Port[] | undefined): string {
  if (!ps || ps.length === 0) return "";
  return ps.map((p) => `${p.name ? p.name + ":" : ""}${p.containerPort ?? "?"}${p.protocol && p.protocol !== "TCP" ? "/" + p.protocol : ""}`).join(",");
}

/** Every container of a pod, init first, then regular, then ephemeral, as the logs/shell pickers list them. */
export function containerRefs(pod: PodLike): ContainerRef[] {
  return [
    ...(pod.spec?.initContainers ?? []).map((c) => ({ name: c.name, init: true })),
    ...(pod.spec?.containers ?? []).map((c) => ({ name: c.name, init: false })),
    ...(pod.spec?.ephemeralContainers ?? []).map((c) => ({ name: c.name, init: false, ephemeral: true })),
  ];
}

export function buildContainerRows(pod: PodLike, now = Date.now()): Row[] {
  const ns = pod.metadata?.namespace ?? "";
  const created = Date.parse(pod.metadata?.creationTimestamp ?? "");
  const rows: Row[] = [];
  const add = (specs: ContainerSpec[] | undefined, statuses: ContainerStatus[] | undefined, kind: "init" | "app" | "eph") => {
    for (const c of specs ?? []) {
      const s = statuses?.find((x) => x.name === c.name);
      const started = s?.state?.running?.startedAt ?? s?.state?.terminated?.startedAt;
      const t = Date.parse(started ?? "") || created;
      rows.push({
        uid: (kind === "init" ? "init:" : kind === "eph" ? "eph:" : "") + c.name,
        ns,
        name: c.name,
        cells: [
          c.name,
          c.image ?? "",
          s?.ready ? "true" : "false",
          stateText(s?.state),
          kind === "init" ? "true" : "false",
          kind === "eph" ? "true" : "false",
          String(s?.restartCount ?? 0),
          `${c.livenessProbe ? "on" : "off"}:${c.readinessProbe ? "on" : "off"}`,
          ports(c.ports),
          Number.isNaN(t) ? "<unknown>" : humanAge(now - t),
        ],
      });
    }
  };
  add(pod.spec?.initContainers, pod.status?.initContainerStatuses, "init");
  add(pod.spec?.containers, pod.status?.containerStatuses, "app");
  add(pod.spec?.ephemeralContainers, pod.status?.ephemeralContainerStatuses, "eph");
  return rows;
}
