import { describe, expect, it } from "vitest";
import { appHost, readBase, stripBase, withBase } from "./base";

const doc = (baseURI: string, hasBase = true) => ({ baseURI, querySelector: () => (hasBase ? {} : null) });

describe("base path", () => {
  it("reads <base href>", () => {
    expect(readBase(doc("http://h/"))).toBe("");
    expect(readBase(doc("http://h/k9w/"))).toBe("/k9w");
    expect(readBase(doc("https://h:8443/a/k9w/"))).toBe("/a/k9w");
    // No <base> (Vite dev server): the document URL is not a base.
    expect(readBase(doc("http://localhost:5173/ns/default/pods", false))).toBe("");
    expect(readBase(undefined)).toBe("");
  });
  it("prefixes and strips on segment boundaries", () => {
    expect(withBase("/api/me", "")).toBe("/api/me");
    expect(withBase("/api/me", "/a/k9w")).toBe("/a/k9w/api/me");
    expect(stripBase("/ns/x/pods", "")).toBe("/ns/x/pods");
    expect(stripBase("/a/k9w/ns/x/pods", "/a/k9w")).toBe("/ns/x/pods");
    expect(stripBase("/a/k9w/", "/a/k9w")).toBe("/");
    expect(stripBase("/a/k9w", "/a/k9w")).toBe("/");
    expect(stripBase("/a/k9wX/ns", "/a/k9w")).toBeNull();
    expect(stripBase("/ns/x/pods", "/a/k9w")).toBeNull();
  });
  it("appends base path to host display", () => {
    expect(appHost("k9w.example.com", "")).toBe("k9w.example.com");
    expect(appHost("monitoring.example.com", "/k9w")).toBe("monitoring.example.com/k9w");
    expect(appHost("monitoring.example.com:8443", "/a/k9w")).toBe("monitoring.example.com:8443/a/k9w");
  });
});
