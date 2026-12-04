// roles.ts says what the role info dialog and docs/security.md show; here it is held to the docs and to
// the RBAC role the server generates.
import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { accessRolesMarkdown, ACCESS_ROLES, BUILTIN_GROUPS, capabilitiesMarkdown, CAPABILITIES, EDIT_RESOURCES, EDIT_VERBS, GROUP_INFO } from "./roles";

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

  it("gives a k9w:app-admin no way to cluster rights", () => {
    const app = BUILTIN_GROUPS.indexOf("k9w:app-admin");
    const may = (label: RegExp) => CAPABILITIES.find((c) => label.test(c.label))!.who[app];
    for (const l of [/editor, admin or custom access/, /editor, admin or custom rights/, /Add a cluster/, /Export, check or restore/, /Create a group/, /primary kubeconfig/]) expect(may(l), String(l)).toBe(false);
    expect(may(/Give viewer access/)).toBe(true);
    expect(GROUP_INFO["k9w:app-admin"].cannot.join(" ")).toContain("Give editor, admin or custom access");
    expect(ACCESS_ROLES.filter((r) => r.givenBy.includes("app-admin")).map((r) => r.role)).toEqual(["none", "viewer"]);
  });
});
