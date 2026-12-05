import { describe, expect, it } from "vitest";
import { isBindingRes, isRoleRes, NO, RBAC_GROUP, rbacRows, roleRefTarget, ruleRows, shortName, verbClass, YES } from "./rbac";

const cells = (r: ReturnType<typeof rbacRows>[number]) => r.cells.map(String);

describe("ruleRows", () => {
  it("marks the verbs a rule grants", () => {
    const [r] = rbacRows([{ apiGroups: [""], resources: ["pods"], verbs: ["get", "list", "watch"] }]);
    expect(cells(r!)).toEqual(["pods", "", YES, YES, YES, NO, NO, NO, NO, NO, "", ""]);
  });

  it("maps deletecollection to DEL-LIST", () => {
    const [r] = ruleRows([{ apiGroups: [""], resources: ["pods"], verbs: ["deletecollection"] }]);
    expect(r!.verbs).toEqual([false, false, false, false, false, false, false, true]);
  });

  it("marks every column for the wildcard verb and keeps it in EXTRAS", () => {
    const [r] = rbacRows([{ apiGroups: ["*"], resources: ["*"], verbs: ["*"] }]);
    expect(cells(r!)).toEqual(["*", "*", YES, YES, YES, YES, YES, YES, YES, YES, "*", ""]);
  });

  it("lists other verbs as extras, sorted", () => {
    const [r] = ruleRows([{ apiGroups: ["rbac.authorization.k8s.io"], resources: ["clusterroles"], verbs: ["get", "escalate", "bind", "impersonate"] }]);
    expect(r!.extras).toEqual(["bind", "escalate", "impersonate"]);
    expect(r!.verbs[0]).toBe(true);
  });

  it("shows a subresource by its own name", () => {
    expect(shortName("pods/exec")).toBe("exec");
    expect(shortName("*/scale")).toBe("*/scale");
    const [r] = ruleRows([{ apiGroups: [""], resources: ["pods/exec"], verbs: ["create"] }]);
    expect(r).toMatchObject({ name: "exec", resource: "pods/exec", group: "" });
  });

  it("gives one row per group and resource pair", () => {
    const rows = ruleRows([{ apiGroups: ["apps", "extensions"], resources: ["deployments", "replicasets"], verbs: ["get"] }]);
    expect(rows.map((r) => `${r.group}:${r.name}`)).toEqual(["apps:deployments", "apps:replicasets", "extensions:deployments", "extensions:replicasets"]);
  });

  it("merges duplicates and unites their verbs", () => {
    const rows = ruleRows([
      { apiGroups: [""], resources: ["pods"], verbs: ["get"] },
      { apiGroups: [""], resources: ["pods", "pods"], verbs: ["list", "get", "use"] },
    ]);
    expect(rows).toHaveLength(1);
    expect(rows[0]!.verbs.slice(0, 3)).toEqual([true, true, false]);
    expect(rows[0]!.extras).toEqual(["use"]);
  });

  it("keeps rules limited by resourceNames apart and shows the names", () => {
    const rows = rbacRows([
      { apiGroups: [""], resources: ["configmaps"], verbs: ["get"] },
      { apiGroups: [""], resources: ["configmaps"], resourceNames: ["b", "a"], verbs: ["update"] },
    ]);
    expect(rows).toHaveLength(2);
    expect(rows.map((r) => r.cells[11])).toEqual(["", "a,b"]);
    expect(rows[1]!.cells[7]).toBe(YES);
  });

  it("lists non-resource URLs after the resources", () => {
    const rows = ruleRows([
      { nonResourceURLs: ["/healthz", "/version"], verbs: ["get"] },
      { apiGroups: ["zzz"], resources: ["things"], verbs: ["get"] },
    ]);
    expect(rows.map((r) => r.name)).toEqual(["things", "/healthz", "/version"]);
    expect(rows[1]).toMatchObject({ nonResource: true, group: "" });
  });

  it("sorts the core group first, then by group and resource", () => {
    const rows = ruleRows([
      { apiGroups: ["batch"], resources: ["jobs"], verbs: ["get"] },
      { apiGroups: ["apps"], resources: ["deployments"], verbs: ["get"] },
      { apiGroups: [""], resources: ["services", "pods", "pods/exec"], verbs: ["get"] },
    ]);
    expect(rows.map((r) => r.resource)).toEqual(["pods", "pods/exec", "services", "deployments", "jobs"]);
  });

  it("treats a rule without groups as the core group and tolerates no rules", () => {
    expect(ruleRows([{ resources: ["pods"], verbs: ["get"] }])[0]!.group).toBe("");
    expect(ruleRows(undefined)).toEqual([]);
    expect(ruleRows([{ verbs: ["get"] }])).toEqual([]);
  });

  it("gives every row a unique key", () => {
    const rows = rbacRows([
      { apiGroups: [""], resources: ["pods"], verbs: ["get"] },
      { apiGroups: [""], resources: ["pods"], resourceNames: ["x"], verbs: ["get"] },
      { nonResourceURLs: ["/x"], verbs: ["get"] },
    ]);
    expect(new Set(rows.map((r) => r.uid)).size).toBe(3);
  });
});

describe("verbClass", () => {
  it("colours the verb columns only", () => {
    expect(verbClass("GET", YES)).toBe("rb-yes");
    expect(verbClass("DEL-LIST", NO)).toBe("rb-no");
    expect(verbClass("EXTRAS", "bind")).toBeUndefined();
    expect(verbClass("NAME", "pods")).toBeUndefined();
  });
});

describe("roleRefTarget", () => {
  it("follows a ClusterRole ref", () => {
    expect(roleRefTarget({ metadata: { namespace: "ns1" }, roleRef: { kind: "ClusterRole", name: "view" } })).toEqual({ clusterScoped: true, ns: "", name: "view" });
  });
  it("follows a Role ref in the binding's namespace", () => {
    expect(roleRefTarget({ metadata: { namespace: "ns1" }, roleRef: { kind: "Role", name: "r" } })).toEqual({ clusterScoped: false, ns: "ns1", name: "r" });
  });
  it("gives null for a missing or unusable ref", () => {
    expect(roleRefTarget({})).toBeNull();
    expect(roleRefTarget(null)).toBeNull();
    expect(roleRefTarget({ roleRef: { kind: "Role", name: "r" } })).toBeNull();
    expect(roleRefTarget({ roleRef: { kind: "Other", name: "r" } })).toBeNull();
  });

  it("handles missing verbs and identifies RBAC role and binding resources", () => {
    const rows = ruleRows([{ apiGroups: [""], resources: ["pods"] }, { apiGroups: [""], resources: ["configmaps"], verbs: ["get"] }]);
    expect(rows.map((r) => r.resource)).toEqual(["configmaps", "pods"]);
    expect(isRoleRes({ group: RBAC_GROUP, resource: "roles" })).toBe(true);
    expect(isRoleRes({ group: RBAC_GROUP, resource: "clusterroles" })).toBe(true);
    expect(isRoleRes({ group: "", resource: "roles" })).toBe(false);
    expect(isRoleRes({ group: RBAC_GROUP, resource: "rolebindings" })).toBe(false);
    expect(isBindingRes({ group: RBAC_GROUP, resource: "rolebindings" })).toBe(true);
    expect(isBindingRes({ group: RBAC_GROUP, resource: "clusterrolebindings" })).toBe(true);
    expect(isBindingRes({ group: RBAC_GROUP, resource: "roles" })).toBe(false);
  });
});
