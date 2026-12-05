// The optional /c/<cluster> prefix of the router (docs/api.md Appendix G on the server side).
import { describe, expect, it } from "vitest";
import { currentCluster } from "./cluster";
import { crumbsFor } from "./crumbs";
import { createRouter, deriveStack, formatRoute, parseRoute, resolve, type HistoryLike } from "./router";

function fakeHistory() {
  const entries: { url: string; state: unknown }[] = [{ url: "", state: null }];
  let i = 0;
  const h: HistoryLike = {
    get state() {
      return entries[i]!.state;
    },
    pushState: (s, _u, url) => {
      entries.splice(i + 1);
      entries.push({ url, state: s });
      i++;
    },
    replaceState: (s, _u, url) => {
      entries[i] = { url, state: s };
    },
    back: () => h.go(-1),
    go: (d) => {
      i = Math.max(0, Math.min(entries.length - 1, i + d));
    },
  };
  return { h, url: () => entries[i]!.url };
}

const split = (u: string): [string, string] => {
  const [p, q] = u.split("?") as [string, string?];
  return [p, q ? `?${q}` : ""];
};

describe("the /c/<cluster> prefix", () => {
  it.each([
    ["/c/prod/ns/default/pods", "", { cluster: "prod", ns: "default", resource: "pods" }],
    ["/c/prod/ns/_all/pods/web-0/describe", "", { cluster: "prod", ns: "_all", resource: "pods", name: "web-0", view: "describe" }],
    ["/c/a1-b/ns/x/pods/p/logs", "?c=app&prev=1", { cluster: "a1-b", ns: "x", resource: "pods", name: "p", view: "logs", container: "app", previous: true }],
    ["/c/prod/ns/_/admin/clusters", "", { cluster: "prod", ns: "_", resource: "admin", name: "clusters" }],
    ["/ns/default/pods", "", { ns: "default", resource: "pods" }],
  ])("parses %s", (path, search, want) => {
    expect(parseRoute(path, search)).toEqual(want);
  });

  it("reads /c/default/ as no prefix, and redirects to the short form", () => {
    expect(parseRoute("/c/default/ns/x/pods")).toEqual({ ns: "x", resource: "pods" });
    expect(resolve("/c/default/ns/x/pods")).toEqual({ route: { ns: "x", resource: "pods" }, redirect: "/ns/x/pods" });
  });

  it.each(["/c", "/c/", "/c/prod/ns/x", "/c/Prod/ns/x/pods", "/c/-a/ns/x/pods", "/c/a_b/ns/x/pods", "/c/" + "a".repeat(41) + "/ns/x/pods", "/c/prod/c/prod/ns/x/pods", "/c/prod/pods"])(
    "rejects %s",
    (p) => {
      expect(parseRoute(p)).toBeNull();
    },
  );

  it("opens the overview of a cluster named alone", () => {
    expect(parseRoute("/c/prod")).toEqual({ cluster: "prod", ns: "_", resource: "overview" });
    expect(resolve("/c/prod/")).toMatchObject({ redirect: "/c/prod/ns/_/overview" });
  });

  it("redirects an invalid prefix to the default route", () => {
    expect(resolve("/c/BAD/ns/x/pods")).toMatchObject({ redirect: "/ns/_/overview" });
  });

  it("formats the prefix only for a remote cluster, and parses what it formats", () => {
    expect(formatRoute({ cluster: "prod", ns: "x", resource: "pods" })).toBe("/c/prod/ns/x/pods");
    expect(formatRoute({ cluster: "default", ns: "x", resource: "pods" })).toBe("/ns/x/pods");
    expect(formatRoute({ ns: "x", resource: "pods" })).toBe("/ns/x/pods");
    const r = { cluster: "prod", ns: "x", resource: "pods", name: "p", view: "logs", container: "app" } as const;
    expect(parseRoute(...split(formatRoute(r)))).toEqual(r);
  });

  it("keeps the cluster in the derived stack", () => {
    const r = parseRoute("/c/prod/ns/x/pods/p/logs", "?c=app")!;
    expect(deriveStack(r)).toEqual(["/c/prod/ns/x/pods", "/c/prod/ns/x/pods/p/containers"]);
    expect(deriveStack(parseRoute("/c/prod/ns/x/pods/p/describe")!)).toEqual(["/c/prod/ns/x/pods"]);
  });

  it("has crumbs without the prefix", () => {
    const loc = { route: parseRoute("/c/prod/ns/x/pods/p/describe")!, stack: ["/c/prod/ns/x/pods"] };
    expect(crumbsFor(loc).map((c) => c.label)).toEqual(["pods", "p", "describe"]);
  });

  it("opens a deep link, also under a base path", () => {
    const r = createRouter(fakeHistory().h, "/a/k9w/c/prod/ns/x/pods", "", "/a/k9w");
    expect(r.route()).toEqual({ cluster: "prod", ns: "x", resource: "pods" });
    expect(r.cluster()).toBe("prod");
  });

  it("keeps the cluster on navigation, and leaves it only when told", () => {
    const fh = fakeHistory();
    const r = createRouter(fh.h, "/c/prod/ns/x/pods");
    r.navigate({ ns: "y", resource: "deployments" });
    expect(fh.url()).toBe("/c/prod/ns/y/deployments");
    r.navigate({ ns: "y", resource: "pods", name: "p", view: "describe" }, { child: true });
    expect(fh.url()).toBe("/c/prod/ns/y/pods/p/describe");
    expect(r.loc().stack).toEqual(["/c/prod/ns/y/deployments"]);
    r.navigate({ cluster: "staging", ns: "default", resource: "pods" });
    expect(fh.url()).toBe("/c/staging/ns/default/pods");
    expect(r.loc().stack).toEqual([]);
    r.navigate({ cluster: "default", ns: "default", resource: "pods" });
    expect(fh.url()).toBe("/ns/default/pods");
    expect(r.cluster()).toBe("default");
    r.navigate({ ns: "z", resource: "pods" });
    expect(fh.url()).toBe("/ns/z/pods");
  });

  it("keeps the cluster for the admin console too", () => {
    const fh = fakeHistory();
    const r = createRouter(fh.h, "/c/prod/ns/x/pods");
    r.navigate({ ns: "_", resource: "admin", name: "clusters" }, { child: true });
    expect(fh.url()).toBe("/c/prod/ns/_/admin/clusters");
    expect(r.route().cluster).toBe("prod");
  });

  it("tells the API client and the socket which cluster the URL has", () => {
    const r = createRouter(fakeHistory().h, "/c/prod/ns/x/pods");
    expect(currentCluster()).toBe("prod");
    r.navigate({ cluster: "default", ns: "x", resource: "pods" });
    expect(currentCluster()).toBe("default");
    createRouter(fakeHistory().h, "/ns/x/pods");
    expect(currentCluster()).toBe("default");
  });
});
