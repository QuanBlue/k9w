import { describe, expect, it } from "vitest";
import { crumbsFor } from "./crumbs";
import { createRouter, DEFAULT_ROUTE, deriveStack, formatRoute, parseRoute, resolve, type HistoryLike } from "./router";

function fakeHistory() {
  // A tiny in-memory history with back() that fires the router's sync like popstate.
  const entries: { url: string; state: unknown }[] = [{ url: "", state: null }];
  let i = 0;
  const calls: string[] = [];
  let onPop: ((url: string, state: unknown) => void) | undefined;
  const h: HistoryLike = {
    get state() {
      return entries[i]!.state;
    },
    pushState: (s, _u, url) => {
      entries.splice(i + 1);
      entries.push({ url, state: s });
      i++;
      calls.push("push " + url);
    },
    replaceState: (s, _u, url) => {
      entries[i] = { url, state: s };
      calls.push("replace " + url);
    },
    back: () => h.go(-1),
    go: (d) => {
      i = Math.max(0, Math.min(entries.length - 1, i + d));
      const e = entries[i]!;
      onPop?.(e.url, e.state);
    },
  };
  return { h, calls, setPop: (f: typeof onPop) => (onPop = f), url: () => entries[i]!.url };
}

describe("parseRoute / formatRoute", () => {
  it.each([
    ["/ns/default/pods", "", { ns: "default", resource: "pods" }],
    ["/ns/kube-system/pods/", "", { ns: "kube-system", resource: "pods" }],
    ["/ns/a/deployments.apps", "", { ns: "a", resource: "deployments.apps" }],
    ["/ns/_all/pods", "", { ns: "_all", resource: "pods" }],
    ["/ns/_/nodes", "", { ns: "_", resource: "nodes" }],
    ["/ns/_/nodes/node-1/pods", "", { ns: "_", resource: "nodes", name: "node-1", view: "pods" }],
    ["/ns/default/pods/web-0/describe", "", { ns: "default", resource: "pods", name: "web-0", view: "describe" }],
    ["/ns/default/secrets/db/yaml", "", { ns: "default", resource: "secrets", name: "db", view: "yaml" }],
    ["/ns/default/pods/web-0", "", { ns: "default", resource: "pods", name: "web-0" }],
    ["/ns/default/pods/web-0/logs", "?c=nginx&prev=1", { ns: "default", resource: "pods", name: "web-0", view: "logs", container: "nginx", previous: true }],
    ["/ns/default/pods/web-0/shell", "?c=nginx&prev=1", { ns: "default", resource: "pods", name: "web-0", view: "shell", container: "nginx" }],
    ["/ns/_/clusterroles/system%3Acontroller%3Ax/describe", "", { ns: "_", resource: "clusterroles", name: "system:controller:x", view: "describe" }],
  ])("%s%s", (path, search, want) => {
    expect(parseRoute(path, search)).toEqual(want);
  });

  it.each([
    "/",
    "/ns",
    "/ns/default",
    "/ns/Default/pods",
    "/ns/default/pods/x/y",
    "/ns/default/pods/x/logs/extra",
    "/foo/default/pods",
    "/ns/%E0%A4%A/pods",
    "/ns/a_b/pods",
    "/ns/__/pods",
    "/ns/default/pods/a%2Fb/describe",
  ])("rejects %s", (path) => {
    expect(parseRoute(path)).toBeNull();
  });

  it("keeps the preset of an overview detail, and only there", () => {
    expect(parseRoute("/ns/_/overview/attention", "?only=CrashLoopBackOff")).toEqual({ ns: "_", resource: "overview", name: "attention", only: "CrashLoopBackOff" });
    expect(formatRoute({ ns: "_", resource: "overview", name: "attention", only: "failing" })).toBe("/ns/_/overview/attention?only=failing");
    expect(parseRoute("/ns/_/overview/attention", "?only=%3Cscript%3E")).toEqual({ ns: "_", resource: "overview", name: "attention" });
    expect(parseRoute("/ns/default/pods/web", "?only=failing")).toEqual({ ns: "default", resource: "pods", name: "web" });
    expect(formatRoute({ ns: "_", resource: "overview", only: "failing" })).toBe("/ns/_/overview");
  });

  it("rejects a bad container", () => {
    expect(parseRoute("/ns/d/pods/p/logs", "?c=Bad_Name")).toBeNull();
  });

  it("formats every form canonically", () => {
    expect(formatRoute({ ns: "team-a", resource: "pods" })).toBe("/ns/team-a/pods");
    expect(formatRoute({ ns: "_all", resource: "services" })).toBe("/ns/_all/services");
    expect(formatRoute({ ns: "d", resource: "pods", name: "p", view: "logs", container: "c", previous: true })).toBe("/ns/d/pods/p/logs?c=c&prev=1");
    expect(formatRoute({ ns: "d", resource: "pods", name: "p", view: "describe", container: "c" })).toBe("/ns/d/pods/p/describe");
    expect(formatRoute({ ns: "_", resource: "clusterroles", name: "system:x", view: "yaml" })).toBe("/ns/_/clusterroles/system%3Ax/yaml");
  });
});

describe("resolve", () => {
  it("redirects / and junk to the default view", () => {
    expect(resolve("/")).toEqual({ route: { ns: "_", resource: "overview" }, redirect: "/ns/_/overview" });
    expect(resolve("/nope")).toMatchObject({ redirect: "/ns/_/overview" });
  });
  it("canonicalises a trailing slash and stray query parameters", () => {
    expect(resolve("/ns/x/pods/")).toEqual({ route: { ns: "x", resource: "pods" }, redirect: "/ns/x/pods" });
    expect(resolve("/ns/x/pods/p/describe", "?c=a")).toMatchObject({ redirect: "/ns/x/pods/p/describe" });
  });
  it("leaves canonical paths alone", () => {
    expect(resolve("/ns/x/pods")).toEqual({ route: { ns: "x", resource: "pods" } });
    expect(resolve("/ns/x/pods/p/logs", "?c=a")).toEqual({ route: { ns: "x", resource: "pods", name: "p", view: "logs", container: "a" } });
  });
});

describe("deriveStack (deep links)", () => {
  it("puts the list under object views and the containers view under container logs", () => {
    expect(deriveStack({ ns: "d", resource: "pods" })).toEqual([]);
    expect(deriveStack({ ns: "d", resource: "deployments", name: "web", view: "pods" })).toEqual(["/ns/d/deployments"]);
    expect(deriveStack({ ns: "d", resource: "pods", name: "p", view: "logs", container: "c" })).toEqual(["/ns/d/pods", "/ns/d/pods/p/containers"]);
  });
});

describe("createRouter", () => {
  it("replaces / on start, pushes on navigate, follows popstate", () => {
    const { h, calls } = fakeHistory();
    const r = createRouter(h, "/");
    expect(calls).toEqual(["replace /ns/_/overview"]);
    expect(r.route()).toEqual({ ns: "_", resource: "overview" });

    r.navigate({ ns: "team-a", resource: "pods" });
    expect(calls.at(-1)).toBe("push /ns/team-a/pods");
    expect(r.route().ns).toBe("team-a");

    // Navigating to the current view does not grow history.
    r.navigate({ ns: "team-a", resource: "pods" });
    expect(calls).toHaveLength(2);

    r.navigate({ ns: "b", resource: "pods" }, { replace: true });
    expect(calls.at(-1)).toBe("replace /ns/b/pods");

    // Back button: the browser already changed the URL; sync only reads it.
    r.sync("/ns/default/pods", "", { k9w: 1, stack: [], child: false });
    expect(r.route().ns).toBe("default");
    expect(calls).toHaveLength(3);
  });

  it("keeps a navigation stack: drill-down pushes, Esc pops with history.back()", () => {
    const fh = fakeHistory();
    const r = createRouter(fh.h, "/ns/default/deployments");
    fh.setPop((url, state) => {
      const [p, q] = url.split("?");
      r.sync(p!, q ? "?" + q : "", state);
    });
    r.navigate({ ns: "default", resource: "deployments", name: "web", view: "pods" }, { child: true });
    r.navigate({ ns: "default", resource: "pods", name: "web-1", view: "containers" }, { child: true });
    r.navigate({ ns: "default", resource: "pods", name: "web-1", view: "logs", container: "nginx" }, { child: true });
    expect(r.loc().stack).toEqual(["/ns/default/deployments", "/ns/default/deployments/web/pods", "/ns/default/pods/web-1/containers"]);
    expect(crumbsFor(r.loc()).map((c) => c.label)).toEqual(["deployments", "web", "pods", "web-1", "containers", "nginx", "logs"]);

    expect(r.back()).toBe(true);
    expect(fh.url()).toBe("/ns/default/pods/web-1/containers");
    expect(r.route().view).toBe("containers");
    r.back();
    r.back();
    expect(r.route()).toEqual({ ns: "default", resource: "deployments" });
    expect(r.back()).toBe(false);
  });

  it("a top-level navigation resets the stack; Esc on a deep link replaces with the parent", () => {
    const fh = fakeHistory();
    const r = createRouter(fh.h, "/ns/default/pods/web-0/describe");
    expect(r.loc().stack).toEqual(["/ns/default/pods"]);
    expect(r.back()).toBe(true);
    expect(fh.calls.at(-1)).toBe("replace /ns/default/pods");
    expect(r.route()).toEqual({ ns: "default", resource: "pods" });
    r.navigate({ ns: "default", resource: "pods", name: "x", view: "yaml" }, { child: true });
    r.navigate({ ns: "_", resource: "nodes" });
    expect(r.loc().stack).toEqual([]);
  });

  it("restores the stack from history.state on reload", () => {
    const fh = fakeHistory();
    fh.h.replaceState({ k9w: 1, stack: ["/ns/a/deployments", "/ns/a/deployments/w/pods"], child: true }, "", "/ns/a/pods/p/containers");
    const r = createRouter(fh.h, "/ns/a/pods/p/containers");
    expect(r.loc().stack).toEqual(["/ns/a/deployments", "/ns/a/deployments/w/pods"]);
  });
});

describe.each(["", "/k9w", "/a/k9w"])("createRouter under base %j", (base) => {
  it("prefixes history URLs and strips incoming paths", () => {
    const fh = fakeHistory();
    const r = createRouter(fh.h, base + "/", "", base);
    expect(fh.calls).toEqual([`replace ${base}/ns/_/overview`]);
    fh.setPop((url, state) => {
      const [p, q] = url.split("?");
      r.sync(p!, q ? "?" + q : "", state);
    });

    r.navigate({ ns: "d", resource: "deployments" });
    expect(fh.calls.at(-1)).toBe(`push ${base}/ns/d/deployments`);
    r.navigate({ ns: "d", resource: "pods", name: "p", view: "logs", container: "c" }, { child: true });
    expect(fh.url()).toBe(`${base}/ns/d/pods/p/logs?c=c`);
    // Stacks hold paths without the base.
    expect(r.loc().stack).toEqual(["/ns/d/deployments"]);
    expect(r.back()).toBe(true);
    expect(fh.url()).toBe(`${base}/ns/d/deployments`);
    expect(r.route()).toEqual({ ns: "d", resource: "deployments" });
  });

  it("opens deep links and canonicalises them under the base", () => {
    const fh = fakeHistory();
    const r = createRouter(fh.h, `${base}/ns/x/pods/p/describe`, "", base);
    expect(r.route()).toEqual({ ns: "x", resource: "pods", name: "p", view: "describe" });
    expect(fh.calls).toEqual([`replace ${base}/ns/x/pods/p/describe`]);
    expect(r.back()).toBe(true);
    expect(fh.calls.at(-1)).toBe(`replace ${base}/ns/x/pods`);

    const g = fakeHistory();
    createRouter(g.h, `${base}/ns/x/pods/`, "", base);
    expect(g.calls).toEqual([`replace ${base}/ns/x/pods`]);
  });

  it("popTo and sync keep the base", () => {
    const fh = fakeHistory();
    const r = createRouter(fh.h, `${base}/ns/d/deployments`, "", base);
    r.navigate({ ns: "d", resource: "deployments", name: "w", view: "pods" }, { child: true });
    r.navigate({ ns: "d", resource: "pods", name: "p", view: "containers" }, { child: true });
    r.popTo(0);
    expect(fh.calls.at(-1)).toBe(`push ${base}/ns/d/deployments`);
    r.sync(`${base}/nope`, "", null);
    expect(fh.calls.at(-1)).toBe(`replace ${base}/ns/_/overview`);
  });
});

describe("createRouter outside the base", () => {
  it("treats a path outside the base as / (no prefix match without a segment boundary)", () => {
    const fh = fakeHistory();
    const r = createRouter(fh.h, "/a/k9wX/ns/x/pods", "", "/a/k9w");
    expect(r.route()).toEqual({ ns: "_", resource: "overview" });
    expect(fh.calls).toEqual(["replace /a/k9w/ns/_/overview"]);
    const g = fakeHistory();
    createRouter(g.h, "/a/k9w", "", "/a/k9w");
    expect(g.calls).toEqual(["replace /a/k9w/ns/_/overview"]);
  });
});

describe("logs of all containers", () => {
  it("takes c=* for logs only, never of a previous instance", () => {
    expect(parseRoute("/ns/d/pods/p/logs", "?c=*")).toMatchObject({ view: "logs", container: "*" });
    expect(parseRoute("/ns/d/pods/p/logs", "?c=*&prev=1")!.previous).toBeUndefined();
    expect(parseRoute("/ns/d/pods/p/shell", "?c=*")).toBeNull();
    expect(formatRoute({ ns: "d", resource: "pods", name: "p", view: "logs", container: "*" })).toBe("/ns/d/pods/p/logs?c=*");
  });

  it("covers takeUnknownPath, /c/default, and popTo/back edge cases", () => {
    expect(parseRoute("/c/default")).toBeNull();
    const h = { state: null as unknown, pushState(s: unknown) { this.state = s; }, replaceState(s: unknown) { this.state = s; }, back() {}, go() {} };
    const r = createRouter(h, "/not-a-valid-route", "");
    expect(r.takeUnknownPath()).toBe("/not-a-valid-route");
    expect(r.takeUnknownPath()).toBeUndefined();

    // stack with query string and invalid entry
    r.sync("/ns/default/pods/p1/yaml", "", { k9w: 1, stack: ["/invalid-path", "/ns/default/pods?sort=NAME"], child: false });
    r.popTo(-1);
    r.popTo(99);
    // popTo last stack entry delegates to back()
    r.popTo(1);
    expect(r.route()).toEqual({ ns: "default", resource: "pods", sort: "NAME" });
    // popTo earlier entry with query string and invalid entry
    r.sync("/ns/default/pods/p1/yaml", "", { k9w: 1, stack: ["/ns/default/pods?sort=NAME", "/ns/default/pods"], child: false });
    r.popTo(0);
    expect(r.route()).toEqual({ ns: "default", resource: "pods", sort: "NAME" });
    r.sync("/ns/default/pods/p1/yaml", "", { k9w: 1, stack: ["/invalid-path", "/ns/default/pods"], child: false });
    r.popTo(0);
    expect(r.route()).toEqual(DEFAULT_ROUTE);
    // back() with invalid parent falls back to DEFAULT_ROUTE
    r.sync("/ns/default/pods/p1/yaml", "", { k9w: 1, stack: ["/invalid-path"], child: false });
    expect(r.back()).toBe(true);
    expect(r.route()).toEqual(DEFAULT_ROUTE);

    // parseRoute rejects container name > 63 chars and ignores empty ?c=
    expect(parseRoute("/ns/default/pods/p1/logs", `?c=${"a".repeat(64)}`)).toBeNull();
    expect(parseRoute("/ns/default/pods/p1/logs", "?c=")!.container).toBeUndefined();

    // setGuard: disposing an overwritten guard does not clear the newer guard;
    // sync with guard allows same route and allows when guard returns true
    const g1 = () => false;
    const g2 = () => true;
    const off1 = r.setGuard(g1);
    const off2 = r.setGuard(g2);
    off1(); // g1 is no longer active -> leaves g2 intact
    r.sync("/ns/_/overview", "", null); // same route -> guard not blocking
    r.sync("/ns/default/pods", "", null); // different route, g2 returns true -> moves
    expect(r.route()).toEqual({ ns: "default", resource: "pods" });
    off2();
  });
});
