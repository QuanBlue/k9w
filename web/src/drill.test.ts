import { describe, expect, it } from "vitest";
import { buildContainerRows, containerRefs, humanAge } from "./containers";
import { aggregatesLogs, drillsToPods, enterAction, labelSelectorString, podQueryFor } from "./drill";

const R = (group: string, resource: string) => ({ group, resource });

describe("enterAction", () => {
  it.each([
    ["", "pods", "containers"],
    ["", "namespaces", "switchNs"],
    ["", "services", "pods"],
    ["", "nodes", "pods"],
    ["apps", "deployments", "pods"],
    ["apps", "statefulsets", "pods"],
    ["apps", "daemonsets", "pods"],
    ["apps", "replicasets", "pods"],
    ["batch", "jobs", "pods"],
    ["", "configmaps", "describe"],
    ["cert-manager.io", "certificates", "describe"],
  ])("%s/%s -> %s", (g, r, want) => {
    expect(enterAction(R(g, r))).toBe(want);
  });
});

describe("labelSelectorString", () => {
  it("renders matchLabels sorted and every matchExpressions operator", () => {
    expect(
      labelSelectorString({
        matchLabels: { tier: "web", app: "shop" },
        matchExpressions: [
          { key: "env", operator: "In", values: ["prod", "dev"] },
          { key: "zone", operator: "NotIn", values: ["b"] },
          { key: "canary", operator: "Exists" },
          { key: "legacy", operator: "DoesNotExist" },
        ],
      }),
    ).toBe("app=shop,tier=web,env in (dev,prod),zone notin (b),canary,!legacy");
    expect(labelSelectorString(undefined)).toBe("");
    expect(labelSelectorString({})).toBe("");
  });
});

describe("podQueryFor", () => {
  it("deployment -> labelSelector in its namespace", () => {
    const q = podQueryFor(R("apps", "deployments"), {
      metadata: { name: "web", namespace: "shop" },
      spec: { selector: { matchLabels: { app: "web" } } },
    });
    expect(q).toEqual({ ns: "shop", labelSelector: "app=web", label: "app=web" });
  });
  it("job -> its controller-uid selector", () => {
    const q = podQueryFor(R("batch", "jobs"), {
      metadata: { name: "j", namespace: "d" },
      spec: { selector: { matchLabels: { "batch.kubernetes.io/controller-uid": "u1" } } },
    });
    expect(q).toMatchObject({ labelSelector: "batch.kubernetes.io/controller-uid=u1" });
  });
  it("service -> spec.selector map", () => {
    expect(podQueryFor(R("", "services"), { metadata: { name: "s", namespace: "d" }, spec: { selector: { app: "x", role: "db" } as never } })).toMatchObject({
      ns: "d",
      labelSelector: "app=x,role=db",
    });
  });
  it("service without selector is an error", () => {
    expect(podQueryFor(R("", "services"), { metadata: { name: "ext", namespace: "d" }, spec: {} })).toHaveProperty("error");
  });
  it("node -> fieldSelector across all namespaces", () => {
    expect(podQueryFor(R("", "nodes"), { metadata: { name: "node-3" } })).toEqual({ ns: "", fieldSelector: "spec.nodeName=node-3", label: "node=node-3" });
  });
  it("empty workload selector and other kinds are errors", () => {
    expect(podQueryFor(R("apps", "deployments"), { metadata: { name: "w", namespace: "d" }, spec: { selector: {} } })).toHaveProperty("error");
    expect(podQueryFor(R("", "configmaps"), { metadata: { name: "c" } })).toHaveProperty("error");
  });
});

describe("containers view builder", () => {
  const now = Date.parse("2026-11-27T12:00:00Z");
  const pod = {
    metadata: { name: "web-0", namespace: "shop", creationTimestamp: "2026-11-27T10:00:00Z" },
    spec: {
      initContainers: [{ name: "migrate", image: "shop/migrate:1" }],
      containers: [
        { name: "nginx", image: "nginx:1.27", ports: [{ name: "http", containerPort: 80 }, { containerPort: 9113, protocol: "UDP" }], readinessProbe: {} },
        { name: "sidecar", image: "envoy:1", livenessProbe: {}, readinessProbe: {} },
      ],
    },
    status: {
      initContainerStatuses: [{ name: "migrate", ready: false, restartCount: 0, state: { terminated: { reason: "Completed", exitCode: 0, startedAt: "2026-11-27T10:00:05Z" } } }],
      containerStatuses: [
        { name: "nginx", ready: true, restartCount: 2, state: { running: { startedAt: "2026-11-27T11:59:00Z" } } },
        { name: "sidecar", ready: false, restartCount: 7, state: { waiting: { reason: "CrashLoopBackOff" } } },
      ],
    },
  };

  it("builds k9s columns for init, regular and ephemeral containers", () => {
    const withEph = {
      ...pod,
      spec: {
        ...pod.spec,
        ephemeralContainers: [{ name: "debugger-ab12c", image: "busybox:1.36" }],
      },
      status: {
        ...pod.status,
        ephemeralContainerStatuses: [
          { name: "debugger-ab12c", ready: true, restartCount: 0, state: { running: { startedAt: "2026-11-27T11:59:30Z" } } },
        ],
      },
    };
    const rows = buildContainerRows(withEph, now);
    expect(rows.map((r) => r.uid)).toEqual(["init:migrate", "nginx", "sidecar", "eph:debugger-ab12c"]);
    expect(rows[0]!.cells).toEqual(["migrate", "shop/migrate:1", "false", "Completed", "true", "false", "0", "off:off", "", "119m"]);
    expect(rows[1]!.cells).toEqual(["nginx", "nginx:1.27", "true", "Running", "false", "false", "2", "off:on", "http:80,9113/UDP", "60s"]);
    expect(rows[2]!.cells).toEqual(["sidecar", "envoy:1", "false", "CrashLoopBackOff", "false", "false", "7", "on:on", "", "2h"]);
    expect(rows[3]!.cells).toEqual(["debugger-ab12c", "busybox:1.36", "true", "Running", "false", "true", "0", "off:off", "", "30s"]);
    expect(rows.every((r) => r.ns === "shop")).toBe(true);
  });

  it("handles a pod without status", () => {
    const rows = buildContainerRows({ metadata: { name: "p" }, spec: { containers: [{ name: "c" }] } }, now);
    expect(rows[0]!.cells[3]).toBe("Pending");
    expect(rows[0]!.cells[9]).toBe("<unknown>");
  });

  it("lists container refs for the pickers including ephemeral containers", () => {
    expect(containerRefs(pod)).toEqual([
      { name: "migrate", init: true },
      { name: "nginx", init: false },
      { name: "sidecar", init: false },
    ]);
    expect(
      containerRefs({
        ...pod,
        spec: { ...pod.spec, ephemeralContainers: [{ name: "debugger-ab12c", image: "busybox:1.36" }] },
      }),
    ).toEqual([
      { name: "migrate", init: true },
      { name: "nginx", init: false },
      { name: "sidecar", init: false },
      { name: "debugger-ab12c", init: false, ephemeral: true },
    ]);
  });

  it("formats ages like kubectl", () => {
    expect(humanAge(45_000)).toBe("45s");
    expect(humanAge(5 * 60_000)).toBe("5m");
    expect(humanAge(5 * 3600_000)).toBe("5h");
    expect(humanAge(3 * 86400_000)).toBe("3d");
    expect(humanAge(800 * 86400_000)).toBe("2y");
  });

  it("covers fallback container states, missing port numbers, empty refs, and drill helpers", () => {
    const rows = buildContainerRows(
      {
        spec: {
          containers: [
            { name: "c1", ports: [{}] },
            { name: "c2" },
            { name: "c3" },
            { name: "c4" },
          ],
        },
        status: {
          containerStatuses: [
            { name: "c1", state: { waiting: {} } },
            { name: "c2", state: { terminated: { exitCode: 137 } } },
            { name: "c3", state: { terminated: {} } },
            { name: "c4", state: {} },
          ],
        },
      },
      now,
    );
    expect(rows.map((r) => r.cells[3])).toEqual(["Waiting", "Terminated(137)", "Terminated(?)", "Pending"]);
    expect(rows[0]!.cells[8]).toBe("?");
    expect(containerRefs({})).toEqual([]);

    expect(enterAction({ group: "rbac.authorization.k8s.io", resource: "roles" })).toBe("rules");
    expect(enterAction({ group: "rbac.authorization.k8s.io", resource: "clusterroles" })).toBe("rules");
    expect(aggregatesLogs({ group: "", resource: "services" })).toBe(true);
    expect(aggregatesLogs({ group: "apps", resource: "deployments" })).toBe(true);
    expect(aggregatesLogs({ group: "", resource: "pods" })).toBe(false);
    expect(drillsToPods({ group: "", resource: "nodes" })).toBe(true);
    expect(drillsToPods({ group: "", resource: "pods" })).toBe(false);
    expect(podQueryFor({ group: "", resource: "nodes" }, {})).toEqual({ ns: "", fieldSelector: "spec.nodeName=", label: "node=" });
  });
});
