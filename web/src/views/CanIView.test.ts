import { createSignal } from "solid-js";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { CanIRules } from "../api";
import type { Binding } from "../keys";
import type { Route } from "../router";
import { createComponent, createNode, render, textOf } from "../test/renderer";
import CanIView from "./CanIView";
import { EnvCtx, type Env, type ViewHandle } from "./env";

const h = vi.hoisted(() => ({
  getCanIRules: vi.fn(),
  focusGrid: vi.fn(),
  tableKeys: vi.fn(),
  frameProps: null as any,
}));

vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  getCanIRules: (...args: unknown[]) => h.getCanIRules(...args),
}));

vi.mock("./TableView", () => ({
  focusGrid: () => h.focusGrid(),
  tableKeys: (...args: unknown[]) => h.tableKeys(...args),
  TableFrame: (props: any) => {
    h.frameProps = props;
    const el = createNode("div");
    el.kids.push(createNode("#text", props.error ?? ""));
    return [el, props.bar];
  },
}));

const flush = () => Promise.resolve().then(() => Promise.resolve());

function setup(initialRoute: Route) {
  const [route, setRoute] = createSignal(initialRoute);
  let view: ViewHandle | null = null;
  const env = {
    setView: (v: ViewHandle | null) => {
      view = v;
    },
    flash: vi.fn(),
    back: vi.fn(),
  } as unknown as Env;
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(CanIView as any, {
            get route() {
              return route();
            },
          });
        },
      }) as any,
    root,
  );
  return { root, env, setRoute, view: () => view!, dispose };
}

beforeEach(() => {
  h.getCanIRules.mockReset();
  h.focusGrid.mockReset();
  h.tableKeys.mockReset();
  h.frameProps = null;
});

afterEach(() => {
  vi.restoreAllMocks();
});

describe("CanIView", () => {
  it("loads rules, renders status notes for all flag combinations, and wires table keys", async () => {
    const base: CanIRules = {
      user: "alice",
      namespace: "default",
      resourceRules: [{ verbs: ["get", "list"], apiGroups: [""], resources: ["pods"] }],
      nonResourceRules: [{ verbs: ["get"], nonResourceURLs: ["/healthz"] }],
      incomplete: false,
      readOnly: false,
      noAccess: false,
    };
    h.getCanIRules.mockResolvedValueOnce(base);

    const t = setup({ ns: "default", resource: "cani", view: "cani" });
    await flush();

    expect(h.getCanIRules).toHaveBeenCalledWith("default", undefined);
    expect(h.focusGrid).toHaveBeenCalled();
    expect(h.frameProps.scope).toBe("default");
    expect(textOf(t.root)).toContain("Rights of alice in namespace default, cluster-wide grants included.");
    expect(textOf(t.root)).toContain("Check one action with :can-i <verb> <resource>.");
    expect(textOf(t.root)).not.toContain("read-only");
    expect(textOf(t.root)).not.toContain("refuses");
    expect(textOf(t.root)).not.toContain("could not list");

    expect(t.view().ctxs).toEqual(["global", "nav", "table"]);
    expect(t.view().helpTitle).toBe("Can I");
    expect(t.view().hidden).toEqual(["select"]);

    const b = { action: "down" } as Binding;
    t.view().act(b, {} as KeyboardEvent);
    expect(h.tableKeys).toHaveBeenCalledWith(t.env, h.frameProps.m, b);

    // readOnly + incomplete + named subject
    h.getCanIRules.mockResolvedValueOnce({ ...base, user: "sa:bot", readOnly: true, incomplete: true });
    t.setRoute({ ns: "prod", resource: "cani", name: "sa:bot", view: "cani" });
    await flush();
    expect(h.frameProps.scope).toBe("sa:bot@prod");
    expect(textOf(t.root)).toContain("This server is read-only");
    expect(textOf(t.root)).toContain("The cluster could not list every rule.");

    // noAccess with explicit reason
    h.getCanIRules.mockResolvedValueOnce({ ...base, noAccess: true, readOnly: true, reason: "namespace denied" });
    t.setRoute({ ns: "kube-system", resource: "cani", name: "bob", view: "cani" });
    await flush();
    expect(textOf(t.root)).toContain("k9w refuses this account here: namespace denied.");
    expect(textOf(t.root)).not.toContain("This server is read-only");

    // noAccess without reason (fallback text)
    h.getCanIRules.mockResolvedValueOnce({ ...base, noAccess: true, reason: undefined });
    t.setRoute({ ns: "ops", resource: "cani", view: "cani" });
    await flush();
    expect(textOf(t.root)).toContain("k9w refuses this account here: no access.");

    t.dispose();
  });

  it("renders error messages for both self and named subjects", async () => {
    h.getCanIRules.mockRejectedValueOnce(new Error("denied"));
    const t = setup({ ns: "default", resource: "cani", view: "cani" });
    await flush();
    expect(h.frameProps.error).toContain("cannot read the rules of your account in default: denied");

    h.getCanIRules.mockRejectedValueOnce(new Error("forbidden"));
    t.setRoute({ ns: "prod", resource: "cani", name: "svc-a", view: "cani" });
    await flush();
    expect(h.frameProps.error).toContain("cannot read the rules of svc-a in prod: forbidden");

    t.dispose();
  });

  it("ignores stale responses after cleanup on both resolve and reject", async () => {
    let resolveFirst!: (v: CanIRules) => void;
    h.getCanIRules.mockImplementationOnce(() => new Promise<CanIRules>((r) => (resolveFirst = r)));
    const t1 = setup({ ns: "default", resource: "cani", view: "cani" });
    t1.dispose();
    resolveFirst({
      user: "late",
      namespace: "default",
      resourceRules: [],
      nonResourceRules: [],
      incomplete: false,
      readOnly: false,
      noAccess: false,
    });
    await flush();
    expect(textOf(t1.root)).not.toContain("late");

    let rejectSecond!: (e: unknown) => void;
    h.getCanIRules.mockImplementationOnce(() => new Promise<CanIRules>((_, rej) => (rejectSecond = rej)));
    const t2 = setup({ ns: "default", resource: "cani", view: "cani" });
    t2.dispose();
    rejectSecond(new Error("late error"));
    await flush();
    expect(h.frameProps.error).toBeNull();
  });
});
