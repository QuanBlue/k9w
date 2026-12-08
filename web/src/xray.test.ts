import { describe, expect, it } from "vitest";
import { TableData } from "./table/data";
import { xrayCols, xrayRows, xrayRowState, type XNode } from "./xray";

const tree = {
  nodes: [
    {
      kind: "Deployment",
      group: "apps",
      resource: "deployments",
      ns: "shop",
      name: "web",
      status: "1/1 ready",
      children: [
        {
          kind: "Pod",
          resource: "pods",
          ns: "shop",
          name: "web-1",
          status: "Running",
          focus: true,
          children: [
            { kind: "InitContainer", name: "setup", status: "terminated: Completed", image: "busybox:1.36", restarts: 0 },
            { kind: "Container", name: "app", status: "running", image: "nginx:1.27", restarts: 3 },
            { kind: "EphemeralContainer", name: "dbg", status: "running", image: "alpine:3.20", restarts: 0 },
            { kind: "Node", name: "node-denied" },
            { kind: "Service", resource: "services", ns: "shop", name: "web-svc", status: "ClusterIP" },
            { kind: "Secret", resource: "secrets", ns: "shop", name: "db" },
          ],
        },
        { kind: "Note", name: "2 earlier ReplicaSet(s) without pods" },
      ],
    },
    { kind: "Deployment", resource: "deployments", ns: "shop", name: "api", status: "0/0 ready" },
  ],
};

describe("xrayRows", () => {
  it("draws tree lines, formats restarts/image, records focusKey, and attaches pod only to container kinds", () => {
    const { rows, entries, focusKey } = xrayRows(tree, false);
    expect(rows.map((r) => r.cells[0])).toEqual([
      "web",
      "├─ web-1",
      "│\u00a0\u00a0├─ setup",
      "│\u00a0\u00a0├─ app",
      "│\u00a0\u00a0├─ dbg",
      "│\u00a0\u00a0├─ node-denied",
      "│\u00a0\u00a0├─ web-svc",
      "│\u00a0\u00a0└─ db",
      "└─ (2 earlier ReplicaSet(s) without pods)",
      "api",
    ]);
    expect(focusKey).toBe(rows[1]!.uid);
    // Container cells: NAME, KIND, STATUS, RESTARTS, IMAGE
    expect(rows[3]!.cells).toEqual(["│\u00a0\u00a0├─ app", "Container", "running", "3", "nginx:1.27"]);
    expect(entries.get(rows[2]!.uid)!.pod?.name).toBe("web-1");
    expect(entries.get(rows[3]!.uid)!.pod?.name).toBe("web-1");
    expect(entries.get(rows[4]!.uid)!.pod?.name).toBe("web-1");
    // A forbidden Node without resource must NOT be treated as a container.
    expect(entries.get(rows[5]!.uid)!.pod).toBeUndefined();
    expect(entries.get(rows[6]!.uid)!.pod).toBeUndefined();
    expect(entries.get(rows[7]!.uid)!.pod).toBeUndefined();
  });

  it("keeps the tree order whichever column sorts", () => {
    const { rows } = xrayRows(tree, true);
    const data = new TableData();
    data.apply({ id: "", t: "cols", cols: xrayCols(true) });
    data.apply({ id: "", t: "rows", rows });
    const order = () => data.order.map((u) => data.rows.get(u)!.cells[0]);
    const want = rows.map((r) => r.cells[0]);
    expect(order()).toEqual(want);
    for (const col of ["NAME", "NAMESPACE", "KIND", "STATUS", "RESTARTS", "IMAGE"]) {
      data.setSort({ col, desc: false });
      expect(order(), col).toEqual(want);
    }
  });

  it("gives equal siblings their own uid and sets expected columns", () => {
    const { rows, focusKey } = xrayRows({ nodes: [{ kind: "Pod", name: "a" }, { kind: "Pod", name: "a" }] }, false);
    expect(new Set(rows.map((r) => r.uid)).size).toBe(2);
    expect(focusKey).toBeUndefined();
    expect(xrayCols(false).map((c) => c.name)).toEqual(["NAME", "KIND", "STATUS", "RESTARTS", "IMAGE"]);
    expect(xrayCols(true).map((c) => c.name)).toEqual(["NAME", "NAMESPACE", "KIND", "STATUS", "RESTARTS", "IMAGE"]);
  });
});

describe("xrayRowState", () => {
  it.each<[XNode, string]>([
    [{ kind: "Note", name: "info" }, "st-done"],
    [{ kind: "ServiceAccount", name: "default", resource: "serviceaccounts" }, "st-done"],
    [{ kind: "ConfigMap", name: "conf", resource: "configmaps" }, "st-done"],
    [{ kind: "Secret", name: "sec", resource: "secrets" }, "st-done"],
    [{ kind: "PersistentVolumeClaim", name: "data", resource: "persistentvolumeclaims" }, "st-done"],
    [{ kind: "Service", name: "web", resource: "services", status: "ClusterIP" }, "st-ok"],
    [{ kind: "CronJob", name: "nightly", resource: "cronjobs", status: "0 3 * * *" }, "st-ok"],
    [{ kind: "CronJob", name: "paused", resource: "cronjobs", status: "0 3 * * * (suspended)" }, "st-done"],
    [{ kind: "Deployment", name: "web", resource: "deployments", status: "2/2 ready" }, "st-ok"],
    [{ kind: "Deployment", name: "deg", resource: "deployments", status: "1/2 ready" }, "st-warn"],
    [{ kind: "Deployment", name: "idle", resource: "deployments", status: "0/0 ready" }, "st-done"],
    [{ kind: "ReplicaSet", name: "rs", resource: "replicasets", status: "1/1 ready" }, "st-ok"],
    [{ kind: "Job", name: "ok", resource: "jobs", status: "1 succeeded, 0 active, 0 failed" }, "st-done"],
    [{ kind: "Job", name: "run", resource: "jobs", status: "0 succeeded, 1 active, 0 failed" }, "st-ok"],
    [{ kind: "Job", name: "bad", resource: "jobs", status: "0 succeeded, 0 active, 1 failed" }, "st-err"],
    [{ kind: "Pod", name: "p", resource: "pods", status: "Running" }, "st-ok"],
    [{ kind: "Pod", name: "p", resource: "pods", status: "Succeeded" }, "st-done"],
    [{ kind: "Pod", name: "p", resource: "pods", status: "Terminating" }, "st-term"],
    [{ kind: "Pod", name: "p", resource: "pods", status: "Pending" }, "st-warn"],
    [{ kind: "Pod", name: "p", resource: "pods", status: "CrashLoopBackOff" }, "st-err"],
    [{ kind: "Node", name: "n1", resource: "nodes", status: "Ready" }, "st-ok"],
    [{ kind: "Node", name: "n2", resource: "nodes", status: "NotReady" }, "st-err"],
    [{ kind: "Node", name: "n3", resource: "nodes", status: "Ready,SchedulingDisabled" }, "st-warn"],
    [{ kind: "Node", name: "n4" }, "st-done"],
    [{ kind: "Node", name: "n5", resource: "nodes" }, "st-ok"],
    [{ kind: "Container", name: "c" }, "st-done"],
    [{ kind: "Container", name: "c", status: "running" }, "st-ok"],
    [{ kind: "Container", name: "c", status: "running, not ready" }, "st-warn"],
    [{ kind: "Container", name: "c", status: "terminated: Completed" }, "st-done"],
    [{ kind: "Container", name: "c", status: "terminated" }, "st-done"],
    [{ kind: "Container", name: "c", status: "terminated: OOMKilled (exit 137)" }, "st-err"],
    [{ kind: "Container", name: "c", status: "terminated: exit 1" }, "st-err"],
    [{ kind: "Container", name: "c", status: "waiting: CrashLoopBackOff (last: Error, exit 1)" }, "st-err"],
    [{ kind: "Container", name: "c", status: "waiting: ContainerCreating" }, "st-warn"],
    [{ kind: "InitContainer", name: "i", status: "terminated: Completed" }, "st-done"],
    [{ kind: "EphemeralContainer", name: "e", status: "running" }, "st-ok"],
  ])("%j -> %s", (node, want) => {
    expect(xrayRowState(node)).toBe(want);
  });
});
