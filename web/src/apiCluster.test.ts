// The cluster selector of the API client and the socket (docs/api.md G.1).
import { afterEach, describe, expect, it, vi } from "vitest";
import { addCluster, ApiError, failedTest, getMe, getNamespaces, listAdminClusters, listClusters, setClusterGoneHandler, setCsrfToken } from "./api";
import { setCurrentCluster } from "./cluster";
import { wsURL } from "./ws/client";

type Seen = { path: string; cluster?: string };

function server(answer: (path: string) => Response) {
  const seen: Seen[] = [];
  vi.stubGlobal("fetch", async (path: string, init: RequestInit) => {
    seen.push({ path, cluster: (init.headers as Record<string, string>)["X-K9w-Cluster"] });
    return answer(path);
  });
  return seen;
}
const ok = (o: unknown = {}) => new Response(JSON.stringify(o), { status: 200 });

afterEach(() => {
  setCurrentCluster(undefined);
  setClusterGoneHandler(undefined);
  setCsrfToken("");
  vi.unstubAllGlobals();
});

describe("the cluster header", () => {
  it("is absent for the primary cluster, so nothing changes for one-cluster setups", async () => {
    const seen = server(() => ok({ namespaces: [] }));
    await getNamespaces();
    expect(seen).toEqual([{ path: "/api/namespaces", cluster: undefined }]);
  });

  it("names the cluster of the URL on every cluster-scoped call", async () => {
    setCurrentCluster("prod");
    const seen = server(() => ok({ username: "a", csrfToken: "t", namespaces: [] }));
    await getNamespaces();
    await getMe();
    expect(seen.map((s) => s.cluster)).toEqual(["prod", "prod"]);
  });

  it("follows a switch at once", async () => {
    const seen = server(() => ok({ namespaces: [] }));
    setCurrentCluster("a");
    await getNamespaces();
    setCurrentCluster("b");
    await getNamespaces();
    setCurrentCluster(undefined);
    await getNamespaces();
    expect(seen.map((s) => s.cluster)).toEqual(["a", "b", undefined]);
  });

  it("is left off the calls that do not name a cluster", async () => {
    setCurrentCluster("prod");
    const seen = server(() => ok({ clusters: [] }));
    await listClusters();
    await listAdminClusters();
    await addCluster({ id: "x" });
    expect(seen.map((s) => s.cluster)).toEqual([undefined, undefined, undefined]);
  });

  it("can ask for the primary cluster while the URL has another", async () => {
    setCurrentCluster("gone");
    const seen = server(() => ok({ username: "a", csrfToken: "t" }));
    await getMe({ cluster: "default" });
    expect(seen[0]!.cluster).toBeUndefined();
  });
});

describe("a cluster that is gone", () => {
  const unknown = () => new Response(JSON.stringify({ error: { code: "unknown_cluster", message: "unknown cluster" } }), { status: 404 });

  it("calls the handler with the cluster of the URL", async () => {
    setCurrentCluster("prod");
    server(unknown);
    const gone: string[] = [];
    setClusterGoneHandler((id) => gone.push(id));
    await expect(getNamespaces()).rejects.toMatchObject({ status: 404, code: "unknown_cluster" });
    expect(gone).toEqual(["prod"]);
  });

  it("is not a notice when an admin call answers it (that is a cluster id in the path, not the one in use)", async () => {
    setCurrentCluster("prod");
    server(unknown);
    const gone: string[] = [];
    setClusterGoneHandler((id) => gone.push(id));
    await expect(addCluster({ id: "x" })).rejects.toBeInstanceOf(ApiError);
    expect(gone).toEqual([]);
  });
});

describe("a failed connection test", () => {
  it("is carried by the cluster_unreachable error", async () => {
    const test = { ok: false, canImpersonate: false, warnings: [], error: "connection refused" };
    server(() => new Response(JSON.stringify({ error: { code: "cluster_unreachable", message: "no answer" }, test }), { status: 502 }));
    const e = await addCluster({ id: "x" }).catch((x: unknown) => x);
    expect(failedTest(e)).toEqual(test);
    expect(failedTest(new ApiError(400, "invalid_cluster", "x"))).toBeUndefined();
    expect(failedTest(new Error("x"))).toBeUndefined();
  });
});

describe("the socket URL", () => {
  it("has the cluster in the query, none for the primary one", () => {
    const loc = { protocol: "https:", host: "k9w.example" };
    expect(wsURL(loc, "", "default")).toBe("wss://k9w.example/ws");
    expect(wsURL(loc, "/a/k9w", "prod")).toBe("wss://k9w.example/a/k9w/ws?cluster=prod");
    expect(wsURL(loc)).toBe("wss://k9w.example/ws");
  });
});
