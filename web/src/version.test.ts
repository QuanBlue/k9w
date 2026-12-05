import { describe, expect, it } from "vitest";
import { BUNDLE_VERSION, noteServerVersion, resolveBundleVersion, updateAvailable, versionStale } from "./version";

describe("versionStale", () => {
  it("is true when two real versions differ", () => {
    expect(versionStale("v0.3.0", "v0.4.0")).toBe(true);
    expect(versionStale("v0.3.0-5-gabc123", "v0.3.0-6-gdef456-dirty")).toBe(true);
  });
  it("is false for the same version, also with stray spaces", () => {
    expect(versionStale("v0.3.0", "v0.3.0")).toBe(false);
    expect(versionStale(" v0.3.0 ", "v0.3.0")).toBe(false);
  });
  it("never counts a version that says nothing: dev builds, old or empty answers", () => {
    expect(versionStale("dev", "v0.4.0")).toBe(false);
    expect(versionStale("v0.4.0", "dev")).toBe(false);
    expect(versionStale("dev", "dev")).toBe(false);
    expect(versionStale("v0.4.0", "")).toBe(false);
    expect(versionStale("v0.4.0", undefined)).toBe(false);
    expect(versionStale(undefined, "v0.4.0")).toBe(false);
    expect(versionStale(null, "v0.4.0")).toBe(false);
    expect(versionStale("", "v0.4.0")).toBe(false);
    expect(versionStale("v0.4.0", "unknown")).toBe(false);
  });
});

describe("noteServerVersion", () => {
  it("is dev under test, so nothing is raised until a real bundle version is given", () => {
    expect(BUNDLE_VERSION).toBe("dev");
    expect(resolveBundleVersion("v1.2.3")).toBe("v1.2.3");
    expect(resolveBundleVersion("")).toBe("dev");
    expect(resolveBundleVersion(undefined)).toBe("dev");
    noteServerVersion("v9.9.9");
    expect(updateAvailable()).toBe(false);
  });
  it("raises the notice for a different version, and keeps it", () => {
    noteServerVersion("v2", "v1");
    expect(updateAvailable()).toBe(true);
    noteServerVersion("v1", "v1");
    expect(updateAvailable()).toBe(true);
  });
});
