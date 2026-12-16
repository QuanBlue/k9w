import { describe, expect, it, vi } from "vitest";
import type { ResourceInfo } from "../resources";
import type { Route } from "../router";
import { createComponent, createNode, render } from "../test/renderer";
import { EnvCtx, type Env } from "./env";
import { LOG_CAP } from "./LogsView";
import MultiLogsView from "./MultiLogsView";

const h = vi.hoisted(() => ({
  aggOpts: null as any,
  dispose: vi.fn(),
  logsProps: null as any,
  getObjectJson: vi.fn(),
  podQueryFor: vi.fn(),
}));

vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  getObjectJson: (...args: unknown[]) => h.getObjectJson(...args),
}));

vi.mock("../drill", () => ({
  podQueryFor: (...args: unknown[]) => h.podQueryFor(...args),
}));

vi.mock("../logs/aggregate", () => ({
  createAggregate: (opts: unknown) => {
    h.aggOpts = opts;
    return { dispose: h.dispose };
  },
}));

vi.mock("./LogsView", () => ({
  LOG_CAP: 10000,
  LogsView: (props: unknown) => {
    h.logsProps = props;
    return null;
  },
}));

function mount(route: Route, res: ResourceInfo) {
  const ws = { subscribe: vi.fn(), openStream: vi.fn() };
  const env = { ws } as unknown as Env;
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(MultiLogsView as any, { route, res });
        },
      }) as any,
    root,
  );
  return { ws, dispose };
}

describe("MultiLogsView", () => {
  it("builds a single-pod aggregate feed and disposes it on cleanup", async () => {
    h.dispose.mockReset();
    h.getObjectJson.mockReset();
    const route: Route = { ns: "prod", resource: "pods", name: "api-0", view: "logs" };
    const res = { group: "", version: "v1", resource: "pods", kind: "Pod", urlName: "pods", namespaced: true } as ResourceInfo;

    const { ws, dispose } = mount(route, res);

    expect(h.aggOpts.onePod).toBe("api-0");
    expect(h.aggOpts.ws).toBe(ws);
    expect(h.aggOpts.scope).toBe("prod/api-0");
    expect(h.aggOpts.kind).toBe("pod");
    expect(h.aggOpts.fileName).toBe("pod-api-0");
    expect(h.aggOpts.cap).toBe(LOG_CAP);
    expect(h.logsProps.route).toBe(route);

    await expect(h.aggOpts.query()).resolves.toEqual({
      ns: "prod",
      fieldSelector: "metadata.name=api-0",
      label: "api-0",
    });

    const podObj = { metadata: { name: "api-0" }, spec: { containers: [{ name: "app" }] } };
    h.getObjectJson.mockResolvedValueOnce({ object: podObj });
    await expect(h.aggOpts.getPod("prod", "api-0")).resolves.toEqual(podObj);
    expect(h.getObjectJson).toHaveBeenCalledWith("_/v1/pods/prod/api-0", { signal: undefined });

    h.getObjectJson.mockRejectedValueOnce(new Error("boom"));
    await expect(h.aggOpts.getPod("prod", "api-0")).rejects.toThrow("boom");

    dispose();
    expect(h.dispose).toHaveBeenCalledTimes(1);
  });

  it("queries workload objects via getObjectJson and podQueryFor", async () => {
    h.dispose.mockReset();
    h.getObjectJson.mockReset();
    h.podQueryFor.mockReset();
    const route: Route = { ns: "default", resource: "deployments", name: "web", view: "logs" };
    const res = { group: "apps", version: "v1", resource: "deployments", kind: "Deployment", urlName: "deployments", namespaced: true } as ResourceInfo;

    const { dispose } = mount(route, res);

    expect(h.aggOpts.onePod).toBeUndefined();
    expect(h.aggOpts.scope).toBe("default/web");
    expect(h.aggOpts.kind).toBe("deployment");
    expect(h.aggOpts.fileName).toBe("deployment-web");

    const deployObj = { metadata: { name: "web" } };
    const podQuery = { ns: "default", labelSelector: "app=web", label: "web" };
    h.getObjectJson.mockResolvedValueOnce({ object: deployObj });
    h.podQueryFor.mockReturnValueOnce(podQuery);

    await expect(h.aggOpts.query()).resolves.toEqual(podQuery);
    expect(h.podQueryFor).toHaveBeenCalledWith(res, deployObj);

    h.getObjectJson.mockRejectedValueOnce(new Error("forbidden"));
    await expect(h.aggOpts.query()).rejects.toThrow("forbidden");

    dispose();
  });
});
