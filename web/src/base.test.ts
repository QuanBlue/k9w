import { describe, expect, it } from "vitest";
import { readBase, stripBase, withBase } from "./base";

const doc = (baseURI: string, hasBase = true) => ({ baseURI, querySelector: () => (hasBase ? {} : null) });

describe("base path", () => {
  it("reads <base href>", () => {
    expect(readBase(doc("http://h/"))).toBe("");
    expect(readBase(doc("http://h/w9s/"))).toBe("/w9s");
    expect(readBase(doc("https://h:8443/a/w9s/"))).toBe("/a/w9s");
    // No <base> (Vite dev server): the document URL is not a base.
    expect(readBase(doc("http://localhost:5173/ns/default/pods", false))).toBe("");
    expect(readBase(undefined)).toBe("");
  });
  it("prefixes and strips on segment boundaries", () => {
    expect(withBase("/api/me", "")).toBe("/api/me");
    expect(withBase("/api/me", "/a/w9s")).toBe("/a/w9s/api/me");
    expect(stripBase("/ns/x/pods", "")).toBe("/ns/x/pods");
    expect(stripBase("/a/w9s/ns/x/pods", "/a/w9s")).toBe("/ns/x/pods");
    expect(stripBase("/a/w9s/", "/a/w9s")).toBe("/");
    expect(stripBase("/a/w9s", "/a/w9s")).toBe("/");
    expect(stripBase("/a/w9sX/ns", "/a/w9s")).toBeNull();
    expect(stripBase("/ns/x/pods", "/a/w9s")).toBeNull();
  });
});
