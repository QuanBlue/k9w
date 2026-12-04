// Port forwarding (docs/api.md): the ports a pod or Service offers, the rows of
// the :pf list, and the links of the forwards made in this tab.

import type { PortForward } from "./api";
import { humanAge, type PodLike } from "./containers";
import type { ResourceInfo } from "./resources";
import type { Col, Row } from "./ws/protocol";

/** The route resource of the list: /ns/_/portforwards. */
export const PF_RES = "portforwards";

export const isServiceRes = (r: Pick<ResourceInfo, "group" | "resource">) => r.group === "" && r.resource === "services";

export interface PortChoice {
  port: number;
  label: string;
}

export interface ServiceLike {
  spec?: { ports?: { name?: string; port?: number; targetPort?: number | string; protocol?: string }[] };
}

const tcp = (protocol: string | undefined) => !protocol || protocol === "TCP";

/** The TCP ports of a pod's containers, or of one of them. Init containers
 * count only when they keep running (sidecars). */
export function podPorts(pod: PodLike, container?: string): PortChoice[] {
  const containers = [...(pod.spec?.initContainers ?? []).filter((c) => c.restartPolicy === "Always"), ...(pod.spec?.containers ?? [])];
  return containers
    .filter((c) => container === undefined || c.name === container)
    .flatMap((c) =>
      (c.ports ?? []).flatMap((p) =>
        p.containerPort && tcp(p.protocol) ? [{ port: p.containerPort, label: `${c.name}: ${p.containerPort}${p.name ? ` (${p.name})` : ""}` }] : [],
      ),
    );
}

/** The TCP ports of a Service, with where they lead in the pod. */
export function servicePorts(svc: ServiceLike): PortChoice[] {
  return (svc.spec?.ports ?? []).flatMap((p) => {
    if (!p.port || !tcp(p.protocol)) return [];
    const target = p.targetPort !== undefined && p.targetPort !== p.port ? ` → ${p.targetPort}` : "";
    return [{ port: p.port, label: `${p.name ? p.name + ": " : ""}${p.port}${target}` }];
  });
}

/** A port number typed by hand, or null. */
export function parsePort(text: string): number | null {
  const t = text.trim();
  if (!/^\d{1,5}$/.test(t)) return null;
  const n = Number(t);
  return n >= 1 && n <= 65535 ? n : null;
}

export function humanBytes(n: number): string {
  if (n < 1024) return `${n}B`;
  const units = ["Ki", "Mi", "Gi", "Ti"];
  let v = n;
  let i = -1;
  do {
    v /= 1024;
    i++;
  } while (v >= 1024 && i < units.length - 1);
  return `${v >= 100 ? Math.round(v) : v.toFixed(1)}${units[i]}`;
}

/** The columns after NAMESPACE, which the table adds itself. */
export const FORWARD_COLS: Col[] = [
  { name: "POD", priority: 0 },
  { name: "PORT", priority: 0 },
  { name: "SERVICE", priority: 0 },
  { name: "TYPE", priority: 0 },
  { name: "CLUSTER", priority: 0 },
  { name: "IDLE", priority: 0 },
  { name: "IN", priority: 0 },
  { name: "OUT", priority: 0 },
  { name: "AGE", priority: 0 },
];

export function forwardRows(list: readonly PortForward[], now = Date.now()): Row[] {
  const since = (t: string) => {
    const ms = Date.parse(t);
    return Number.isNaN(ms) ? "<unknown>" : humanAge(now - ms);
  };
  return list.map((f) => ({
    uid: f.id,
    ns: f.namespace,
    name: f.pod,
    cells: [f.pod, String(f.port), f.service ?? "", f.tcp ? "tcp" : "http", f.cluster, since(f.lastActiveAt), humanBytes(f.bytesIn), humanBytes(f.bytesOut), since(f.createdAt)],
  }));
}

/** The local port suggested for k9w port-forward: ports below 1024 need rights on most systems. */
export const localPortFor = (port: number): number => (port >= 1024 ? port : port + 8000);

export const tunnelCommand = (port: number): string => `k9w port-forward --local-port ${localPortFor(port)}`;

// The server shows a forward's link once, when it makes it: the link is a key.
// It is kept in memory only, until the page is left or the person signs out.
const links = new Map<string, string>();

export const rememberLink = (id: string, url: string): void => void links.set(id, url);
export const linkOf = (id: string): string | undefined => links.get(id);
export const forgetLinks = (): void => links.clear();

/** The server only ever gives an absolute http(s) URL; anything else is not offered as a link. */
export const safeLink = (url: string): boolean => /^https?:\/\//i.test(url);
