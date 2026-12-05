// roles.ts says what the role info dialog and docs/security.md show; here it is held to the docs and to
// the RBAC role the server generates.
import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { accessRolesMarkdown, ACCESS_ROLES, BUILTIN_GROUPS, capabilitiesMarkdown, CAPABILITIES, CLUSTER_ADMIN_INFO, COLUMNS, CUSTOM_GROUP_INFO, EDIT_RESOURCES, EDIT_VERBS, GROUP_INFO, groupInfo } from "./roles";

const read = (p: string) => readFileSync(new URL(p, import.meta.url), "utf8").replace(/\r\n/g, "\n");

describe("roles", () => {
  it("is what docs/security.md shows", () => {
    const doc = read("../../docs/security.md");
    expect(doc).toContain(capabilitiesMarkdown());
    expect(doc).toContain(accessRolesMarkdown());
  });

  it("lists the k9w-edit rules of internal/clusters/rbac.go", () => {
    const go = read("../../internal/clusters/rbac.go");
    const fn = go.slice(go.indexOf("func EditRole()"), go.indexOf("const managedLabel"));
    const resources = [...fn.matchAll(/rule\(\[\]string\{[^}]*\}, (.*)\),/g)].flatMap((m) => [...m[1]!.matchAll(/"([^"]+)"/g)].map((x) => x[1]));
    expect(resources).toEqual([...EDIT_RESOURCES]);
    const verbs = /w := \[\]string\{([^}]*)\}/.exec(fn)![1]!;
    expect([...verbs.matchAll(/"([^"]+)"/g)].map((x) => x[1])).toEqual([...EDIT_VERBS]);
  });

  it("gives a k9w cluster admin no way to wide rights", () => {
    const ca = COLUMNS.indexOf("k9w cluster admin");
    const may = (label: RegExp) => CAPABILITIES.find((c) => label.test(c.label))!.who[ca];
    for (const l of [/Give admin, custom, cluster-admin/, /Change any account/, /Add or delete a cluster/, /Backup/, /Create or delete a group/, /primary kubeconfig/, /AI settings/, /protected namespaces/])
      expect(may(l), String(l)).toBe(false);
    for (const l of [/Create accounts/, /Reset, lock/, /Audit log/, /Test clusters/]) expect(may(l), String(l)).toBe(true);
    expect(CLUSTER_ADMIN_INFO.summary).toContain("Not the Kubernetes ClusterRole cluster-admin");
    expect(ACCESS_ROLES.filter((r) => r.givenBy.includes("cluster admin")).map((r) => r.role)).toEqual(["none", "viewer", "editor"]);
    expect(BUILTIN_GROUPS).not.toContain("k9w:admin");
    expect(Object.keys(GROUP_INFO)).toEqual([...BUILTIN_GROUPS]);
    expect(groupInfo("k9w:viewer")).toBe(GROUP_INFO["k9w:viewer"]);
    expect(groupInfo("team-custom")).toBe(CUSTOM_GROUP_INFO);
  });
});
