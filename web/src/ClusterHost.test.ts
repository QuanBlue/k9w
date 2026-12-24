import { createSignal } from "solid-js";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { TIMEOUT_TITLE } from "./apiProblem";
import { reportClusterGone, type Me } from "./api";
import { setCurrentCluster } from "./cluster";
import { createComponent, createNode, createTextNode, findAll, render, textOf } from "./test/renderer";

vi.mock("./App", () => ({
  App: (props: { me: Me; router: unknown; ws: unknown; onLoggedOut: unknown; onDenied?: unknown }) => {
    void props.router;
    void props.ws;
    void props.onLoggedOut;
    void props.onDenied;
    const el = createNode("div");
    el.props.class = "mock-app";
    el.kids.push(createTextNode(`APP:${props.me.username}:${props.me.clusterId ?? "default"}`));
    return el;
  },
}));

import { ClusterHost, ClusterMissing } from "./ClusterHost";

const ME: Me = {
  username: "alice",
  groups: [],
  features: { readOnly: false, exec: true, secretReveal: true, portForward: true },
  csrfToken: "tok",
  clusterId: "default",
};

function makeRouter(initial = "default") {
  setCurrentCluster(initial);
  const [cluster, setClusterSignal] = createSignal(initial);
  const setCluster = (id: string) => {
    setCurrentCluster(id);
    setClusterSignal(id);
  };
  const navigate = vi.fn((to: { cluster?: string }) => {
    if (to.cluster) setCluster(to.cluster);
  });
  return {
    router: { cluster, navigate } as any,
    setCluster,
    navigate,
  };
}

function makeWs() {
  return { rebind: vi.fn() } as any;
}

describe("ClusterHost", () => {
  beforeEach(() => {
    vi.stubGlobal("window", { location: { protocol: "http:", host: "localhost:8080", pathname: "/", search: "" } });
  });
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("renders App for known cluster, swaps to ClusterMissing on reportClusterGone, and returns to default", async () => {
    const { router, navigate } = makeRouter("default");
    const ws = makeWs();
    const root = createNode("root");
    const dispose = render(
      () => createComponent(ClusterHost as any, { router, ws, me: ME, onLoggedOut: vi.fn() }) as any,
      root,
    );

    await vi.waitFor(() => expect(textOf(root)).toContain("APP:alice:default"));
    expect(ws.rebind).toHaveBeenCalledTimes(1);

    reportClusterGone("default");
    await vi.waitFor(() => expect(textOf(root)).toContain('Unknown cluster "default"'));
    const backBtn = findAll(root, "button").find((b) => textOf(b).includes("Back to the default cluster"))!;
    backBtn.props.onClick();
    expect(navigate).toHaveBeenCalledWith(expect.objectContaining({ cluster: "default" }), { replace: true });
    dispose();
  });

  it("switches clusters: shows loading, handles generic & unknown_cluster errors with retry/default, and renders NoAccess", async () => {
    let meMode: "err" | "down" | "checking" | "unknown" | "noAccess" | "ok" = "err";
    let listFail = false;
    let logoutFail = false;
    vi.stubGlobal("fetch", async (url: string) => {
      const u = String(url);
      if (u.includes("/api/me")) {
        if (meMode === "err") return new Response(JSON.stringify({ error: { code: "err", message: "timeout" } }), { status: 500 });
        if (meMode === "down") return new Response(JSON.stringify({ error: { code: "apiserver_timeout", message: "slow" } }), { status: 504 });
        if (meMode === "checking") return new Response(JSON.stringify({ error: { code: "cluster_checking", message: "reading its credentials" } }), { status: 503 });
        if (meMode === "unknown") return new Response(JSON.stringify({ error: { code: "unknown_cluster", message: "gone" } }), { status: 400 });
        if (meMode === "noAccess") return new Response(JSON.stringify({ ...ME, clusterId: "prod", noAccess: true }), { status: 200 });
        return new Response(JSON.stringify({ ...ME, clusterId: "prod" }), { status: 200 });
      }
      if (u.includes("/api/clusters")) {
        if (listFail) return new Response("{}", { status: 500 });
        return new Response(JSON.stringify({ clusters: [{ id: "prod", name: "Prod" }, { id: "staging", name: "Staging" }] }), { status: 200 });
      }
      if (u.includes("/api/auth/logout")) {
        if (logoutFail) return new Response("{}", { status: 500 });
        return new Response("{}", { status: 200 });
      }
      return new Response("{}", { status: 200 });
    });

    const { router, setCluster, navigate } = makeRouter("prod");
    const onLoggedOut = vi.fn();
    const root = createNode("root");
    const dispose = render(
      () => createComponent(ClusterHost as any, { router, ws: makeWs(), me: { ...ME, clusterId: undefined }, onLoggedOut }) as any,
      root,
    );

    // 1) Initial switching banner -> generic error -> Retry & Default cluster
    (window.location as any).pathname = "/c/prod/ns/_/overview";
    await vi.waitFor(() => expect(textOf(root)).toContain('cannot reach cluster "prod"'));
    // the API server is not answering: the title says so, without "cannot reach"
    meMode = "down";
    findAll(root, "button").find((b) => textOf(b).includes("Retry"))!.props.onClick();
    await vi.waitFor(() => expect(textOf(root)).toContain(`cluster "prod": ${TIMEOUT_TITLE}`));
    expect(textOf(root)).not.toContain("cannot reach cluster");
    // just started: its credentials are being read, the cluster is not unreachable
    meMode = "checking";
    findAll(root, "button").find((b) => textOf(b).includes("Retry"))!.props.onClick();
    await vi.waitFor(() => expect(textOf(root)).toContain('cluster "prod": 503 reading its credentials'));
    expect(textOf(root)).not.toContain("cannot reach");
    meMode = "unknown";
    // Test unknown_cluster error message in Failed directly (use 404 without triggering unknown_cluster on default)
    findAll(root, "button").find((b) => textOf(b).includes("Retry"))!.props.onClick();
    await vi.waitFor(() => expect(textOf(root)).toContain("does not exist, or you may not use it"));

    // Default cluster button
    (window.location as any).pathname = "/ns/_/overview";
    findAll(root, "button").find((b) => textOf(b).includes("Default cluster"))!.props.onClick();
    expect(navigate).toHaveBeenCalledWith(expect.objectContaining({ cluster: "default" }), { replace: true });
    await vi.waitFor(() => expect(textOf(root)).toContain("APP:alice:default"));

    // 2) Switch back to prod with noAccess: true -> shows other clusters & Sign out
    meMode = "noAccess";
    setCluster("prod");
    await vi.waitFor(() => expect(textOf(root)).toContain('you have no access to cluster "prod"'));
    await vi.waitFor(() => expect(textOf(root)).toContain("Open staging"));

    // Click Sign out (both ok and failing logout still call onLoggedOut)
    const signOutBtn = () => findAll(root, "button").find((b) => textOf(b).includes("Sign out"))!;
    signOutBtn().props.onClick();
    await vi.waitFor(() => expect(onLoggedOut).toHaveBeenCalledTimes(1));
    logoutFail = true;
    signOutBtn().props.onClick();
    await vi.waitFor(() => expect(onLoggedOut).toHaveBeenCalledTimes(2));

    // Click Open staging -> navigates to staging
    findAll(root, "button").find((b) => textOf(b).includes("Open staging"))!.props.onClick();
    expect(navigate).toHaveBeenCalledWith(expect.objectContaining({ cluster: "staging" }));

    // Also test listClusters error silently ignored in NoAccess
    listFail = true;
    setCluster("staging");
    setCluster("prod");
    await vi.waitFor(() => expect(textOf(root)).toContain('you have no access to cluster "prod"'));
    for (let i = 0; i < 8; i++) await Promise.resolve();

    dispose();
  });

  it("ClusterMissing refocuses button when id changes", () => {
    const [id, setId] = createSignal("c1");
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(ClusterMissing as any, {
          get id() {
            return id();
          },
          onDefault: vi.fn(),
        }) as any,
      root,
    );
    const btn = findAll(root, "button")[0]! as any;
    btn.focus = vi.fn();
    setId("c2");
    expect(btn.focus).toHaveBeenCalled();
    dispose();
  });
});

describe("ClusterHost: a cluster that is slow to answer", () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("counts the wait and lets the person go back to the default cluster", async () => {
    vi.useFakeTimers();
    vi.stubGlobal("window", { location: { protocol: "http:", host: "localhost:8080", pathname: "/c/prod/ns/_/overview", search: "" } });
    vi.stubGlobal("fetch", () => new Promise<Response>(() => {}));
    const { router, navigate } = makeRouter("prod");
    const root = createNode("root");
    const dispose = render(() => createComponent(ClusterHost as any, { router, ws: makeWs(), me: ME, onLoggedOut: vi.fn() }) as any, root);
    await vi.advanceTimersByTimeAsync(10_000);
    expect(textOf(root)).toMatch(/Waiting for the API server… \(\d+s\)/);
    findAll(root, "button").find((b) => textOf(b).includes("Default cluster"))!.props.onClick();
    expect(navigate).toHaveBeenCalledWith(expect.objectContaining({ cluster: "default" }), { replace: true });
    dispose();
  });
});
