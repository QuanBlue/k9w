import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { clearReturnTo, rememberReturnTo, safeReturnTo, takeReturnTo } from "./returnTo";

describe("safeReturnTo: open-redirect table", () => {
  const ok: [string, string, string][] = [
    // [base, input, output]
    ["", "/", "/"],
    ["", "/ns/default/pods", "/ns/default/pods"],
    ["", "/ns/default/pods/web-1/logs?c=app&prev=1", "/ns/default/pods/web-1/logs?c=app&prev=1"],
    ["", "/c/prod/ns/_all/deployments", "/c/prod/ns/_all/deployments"],
    ["", "/admin/users", "/admin/users"],
    ["", "/ns/default/pods#frag", "/ns/default/pods"],
    ["/a/k9w", "/a/k9w", "/a/k9w"],
    ["/a/k9w", "/a/k9w/", "/a/k9w/"],
    ["/a/k9w", "/a/k9w/ns/default/pods", "/a/k9w/ns/default/pods"],
  ];
  it.each(ok)("base %j accepts %j", (base, input, want) => {
    expect(safeReturnTo(input, base)).toBe(want);
  });

  const bad: [string, string][] = [
    ["", ""],
    ["", "ns/default/pods"],
    ["", "//evil.example"],
    ["", "//evil.example/ns/default/pods"],
    ["", "///evil.example"],
    ["", "/\\evil.example"],
    ["", "\\\\evil.example"],
    ["", "/\\/evil.example"],
    ["", "/ns\\default"],
    ["", "http://evil.example/"],
    ["", "https://evil.example/ns"],
    ["", "javascript:alert(1)"],
    ["", "data:text/html,x"],
    ["", "/javascript:alert(1)"],
    ["", "/redirect:evil"],
    ["", "/a/../ns/default/pods"],
    ["", "/ns/./default/pods"],
    ["", "/%2e%2e/evil"],
    ["", "/ns/%2E%2E/%2E%2E/evil"],
    ["", "/%5Cevil.example"],
    ["", "/%5cevil.example"],
    ["", "/%2F%2Fevil.example"],
    ["", "/%2fevil.example"],
    ["", "/\t/evil.example"],
    ["", "/\n/evil.example"],
    ["", "/\r\n/evil.example"],
    ["", "/ ns"],
    ["", "/%09/evil.example"],
    ["", "/%00"],
    ["", "/ns/\u0000"],
    ["", "/../../evil"],
    ["/a/k9w", "/a/k9w/ns/x/../default/pods"],
    ["", "/api/me"],
    ["", "/api/auth/logout"],
    ["", "/ws"],
    ["/a/k9w", "/ns/default/pods"],
    ["/a/k9w", "/a/other/ns/default/pods"],
    ["/a/k9w", "/a/k9wx/ns/default/pods"],
    ["/a/k9w", "/a/k9w/../other"],
    ["/a/k9w", "/a/k9w/../../"],
    ["/a/k9w", "/a/k9w/api/me"],
    ["/a/k9w", "//a/k9w/ns/default/pods"],
    ["", "/" + "a".repeat(3000)],
  ];
  it.each(bad)("base %j refuses %j", (base, input) => {
    expect(safeReturnTo(input, base)).toBeNull();
  });

  it("refuses values that are not strings", () => {
    for (const v of [undefined, null, 5, {}, ["/ns"]]) expect(safeReturnTo(v, "")).toBeNull();
  });

  afterEach(() => vi.unstubAllGlobals());

  it("refuses when URL parsing throws or resolves to another origin", () => {
    vi.stubGlobal(
      "URL",
      class {
        constructor() {
          throw new TypeError("bad url");
        }
      },
    );
    expect(safeReturnTo("/ns/default", "")).toBeNull();

    vi.stubGlobal(
      "URL",
      class {
        origin = "http://evil.example";
        pathname = "/ns/default";
        search = "";
      },
    );
    expect(safeReturnTo("/ns/default", "")).toBeNull();
  });
});

describe("remembering the address", () => {
  beforeEach(() => clearReturnTo());

  it("keeps a safe path once", () => {
    rememberReturnTo({ pathname: "/ns/default/pods/web-1", search: "?c=app" }, "");
    expect(takeReturnTo()).toBe("/ns/default/pods/web-1?c=app");
    expect(takeReturnTo()).toBeNull();
  });

  it("keeps nothing for an unsafe or foreign path, and forgets on request", () => {
    rememberReturnTo({ pathname: "//evil.example", search: "" }, "");
    expect(takeReturnTo()).toBeNull();
    rememberReturnTo({ pathname: "/other/ns/default/pods", search: "" }, "/a/k9w");
    expect(takeReturnTo()).toBeNull();
    rememberReturnTo({ pathname: "/ns/default/pods", search: "" }, "");
    clearReturnTo();
    expect(takeReturnTo()).toBeNull();
  });
});
