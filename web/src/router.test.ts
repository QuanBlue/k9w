import { describe, expect, it } from "vitest";
import { createRouter, formatRoute, parseRoute, resolve, type HistoryLike } from "./router";

function fakeHistory() {
  const calls: string[] = [];
  const h: HistoryLike = {
    pushState: (_d, _u, url) => void calls.push("push " + url),
    replaceState: (_d, _u, url) => void calls.push("replace " + url),
  };
  return { h, calls };
}

describe("parseRoute / formatRoute", () => {
  it.each([
    ["/ns/default/pods", { ns: "default", resource: "pods" }],
    ["/ns/kube-system/pods/", { ns: "kube-system", resource: "pods" }],
    ["/ns/a/deployments.apps", { ns: "a", resource: "deployments.apps" }],
  ])("%s", (path, want) => {
    expect(parseRoute(path)).toEqual(want);
  });

  it.each(["/", "/ns", "/ns/default", "/ns/Default/pods", "/ns/default/pods/x/y", "/foo/default/pods", "/ns/%E0%A4%A/pods", "/ns/a_b/pods"])(
    "rejects %s",
    (path) => {
      expect(parseRoute(path)).toBeNull();
    },
  );

  it("round-trips", () => {
    expect(formatRoute({ ns: "team-a", resource: "pods" })).toBe("/ns/team-a/pods");
  });
});

describe("resolve", () => {
  it("redirects / and junk to the default view", () => {
    expect(resolve("/")).toEqual({ route: { ns: "default", resource: "pods" }, redirect: "/ns/default/pods" });
    expect(resolve("/nope")).toMatchObject({ redirect: "/ns/default/pods" });
  });
  it("canonicalises a trailing slash", () => {
    expect(resolve("/ns/x/pods/")).toEqual({ route: { ns: "x", resource: "pods" }, redirect: "/ns/x/pods" });
  });
  it("leaves canonical paths alone", () => {
    expect(resolve("/ns/x/pods")).toEqual({ route: { ns: "x", resource: "pods" } });
  });
});

describe("createRouter", () => {
  it("replaces / on start, pushes on navigate, follows popstate", () => {
    const { h, calls } = fakeHistory();
    const r = createRouter(h, "/");
    expect(calls).toEqual(["replace /ns/default/pods"]);
    expect(r.route()).toEqual({ ns: "default", resource: "pods" });

    r.navigate({ ns: "team-a", resource: "pods" });
    expect(calls.at(-1)).toBe("push /ns/team-a/pods");
    expect(r.route().ns).toBe("team-a");

    // Navigating to the current view does not grow history.
    r.navigate({ ns: "team-a", resource: "pods" });
    expect(calls).toHaveLength(2);

    r.navigate({ ns: "b", resource: "pods" }, { replace: true });
    expect(calls.at(-1)).toBe("replace /ns/b/pods");

    // Back button: the browser already changed the URL; sync only reads it.
    r.sync("/ns/default/pods");
    expect(r.route().ns).toBe("default");
    expect(calls).toHaveLength(3);
  });
});
