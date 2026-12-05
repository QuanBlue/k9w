import { describe, expect, it } from "vitest";
import { TableData } from "./table/data";
import { xrayCols, xrayRows } from "./xray";

const tree = {
  nodes: [
    {
      kind: "Deployment",
      group: "apps",
      resource: "deployments",
      ns: "shop",
      name: "web",
      children: [
        {
          kind: "Pod",
          resource: "pods",
          ns: "shop",
          name: "web-1",
          status: "Running",
          children: [
            { kind: "Container", name: "app", status: "running" },
            { kind: "Secret", resource: "secrets", ns: "shop", name: "db" },
          ],
        },
        { kind: "Note", name: "2 earlier ReplicaSet(s) without pods" },
      ],
    },
    { kind: "Deployment", resource: "deployments", ns: "shop", name: "api" },
  ],
};

describe("xrayRows", () => {
  it("draws tree lines and keeps the pod of a container", () => {
    const { rows, entries } = xrayRows(tree, false);
    expect(rows.map((r) => r.cells[0])).toEqual(["web", "├─ web-1", "│\u00a0\u00a0├─ app", "│\u00a0\u00a0└─ db", "└─ (2 earlier ReplicaSet(s) without pods)", "api"]);
    const container = entries.get(rows[2]!.uid)!;
    expect(container.pod?.name).toBe("web-1");
    expect(entries.get(rows[3]!.uid)!.pod).toBeUndefined();
  });

  it("keeps the tree order whichever column sorts", () => {
    const { rows } = xrayRows(tree, true);
    const data = new TableData();
    data.apply({ id: "", t: "cols", cols: xrayCols(true) });
    data.apply({ id: "", t: "rows", rows });
    const order = () => data.order.map((u) => data.rows.get(u)!.cells[0]);
    const want = rows.map((r) => r.cells[0]);
    expect(order()).toEqual(want);
    for (const col of ["NAME", "KIND", "STATUS", "NAMESPACE"]) {
      data.setSort({ col, desc: false });
      expect(order(), col).toEqual(want);
    }
  });

  it("gives equal siblings their own uid", () => {
    const { rows } = xrayRows({ nodes: [{ kind: "Pod", name: "a" }, { kind: "Pod", name: "a" }] }, false);
    expect(new Set(rows.map((r) => r.uid)).size).toBe(2);
    expect(xrayCols(false).map((c) => c.name)).toEqual(["NAME", "KIND", "STATUS"]);
  });
});
