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
  const navigate = vi.fn();
  const env = {
    setView: (v: ViewHandle | null) => {
      view = v;
    },
    flash: vi.fn(),
    back: vi.fn(),
    router: { navigate },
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
  return { root, env, navigate, setRoute, view: () => view!, dispose };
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
      cluster: "default",
      user: "alice",
      namespace: "default",
      resourceRules: [{ verbs: ["get", "list"], apiGroups: [""], resources: ["pods"] }],
      nonResourceRules: [{ verbs: ["get"], nonResourceURLs: ["/healthz"] }],
      incomplete: false,
      readOnly: false,
      noAccess: false,
    };
    h.getCanIRules.mockResolvedValueOnce(base);

    const t = setup({ ns: "default", resource: "cani" });
    await flush();

    expect(h.getCanIRules).toHaveBeenCalledWith("default", undefined, { signal: expect.any(AbortSignal) });
    expect(h.focusGrid).toHaveBeenCalled();
    expect(h.frameProps.scope).toBe("default");
    expect(h.frameProps.namespaced).toBe(true);
    expect(t.view().numHints?.some((hint) => hint.key === "0" && hint.label === "all")).toBe(false);
    expect(t.view().numHints?.some((hint) => hint.label === "default" && hint.active)).toBe(true);
    expect(textOf(t.root)).toContain("Rights of alice in namespace default, cluster-wide grants included.");
    expect(textOf(t.root)).toContain("Check one action with :can-i <verb> <resource>.");
    expect(textOf(t.root)).not.toContain("read-only");
    expect(textOf(t.root)).not.toContain("refuses");
    expect(textOf(t.root)).not.toContain("could not list");

    expect(t.view().ctxs).toEqual(["global", "nav", "table", "nsKeys"]);
    expect(t.view().helpTitle).toBe("Can I");
    expect(t.view().hidden).toEqual(["select"]);

    const b = { action: "down" } as Binding;
    t.view().act(b, {} as KeyboardEvent);
    expect(h.tableKeys).toHaveBeenCalledWith(t.env, h.frameProps.m, b);
    // A key the table used does nothing more.
    h.tableKeys.mockReturnValueOnce(true);
    vi.mocked(t.env.flash).mockClear();
    t.view().act({ action: "nsFav" } as Binding, { key: "9" } as KeyboardEvent);
    expect(t.env.flash).not.toHaveBeenCalled();

    // Namespace favourites: 0 warns (per-namespace only), 1 switches to default, unassigned warns.
    t.view().act({ action: "nsFav" } as Binding, { key: "0" } as KeyboardEvent);
    expect(t.env.flash).toHaveBeenLastCalledWith("rules are listed for one namespace", "warn");
    t.view().act({ action: "nsFav" } as Binding, { key: "1" } as KeyboardEvent);
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "can-i" });
    t.view().act({ action: "nsFav" } as Binding, { key: "9" } as KeyboardEvent);
    expect(t.env.flash).toHaveBeenLastCalledWith("no namespace on <9>", "warn");

    // readOnly + incomplete + named subject
    h.getCanIRules.mockResolvedValueOnce({ ...base, user: "sa:bot", readOnly: true, incomplete: true });
    t.setRoute({ ns: "prod", resource: "cani", name: "sa:bot" });
    await flush();
    expect(h.frameProps.scope).toBe("sa:bot@prod");
    expect(h.frameProps.namespaced).toBe(false);
    expect(textOf(t.root)).toContain("This server is read-only");
    expect(textOf(t.root)).toContain("The cluster could not list every rule.");

    // noAccess with explicit reason
    h.getCanIRules.mockResolvedValueOnce({ ...base, noAccess: true, readOnly: true, reason: "namespace denied" });
    t.setRoute({ ns: "kube-system", resource: "cani", name: "bob" });
    await flush();
    expect(textOf(t.root)).toContain("k9w refuses this account here: namespace denied.");
    expect(textOf(t.root)).not.toContain("This server is read-only");

    // noAccess without reason (fallback text)
    h.getCanIRules.mockResolvedValueOnce({ ...base, noAccess: true, reason: undefined });
    t.setRoute({ ns: "ops", resource: "cani" });
    await flush();
    expect(textOf(t.root)).toContain("k9w refuses this account here: no access.");

    t.dispose();
  });

  it("renders error messages for both self and named subjects", async () => {
    h.getCanIRules.mockRejectedValueOnce(new Error("denied"));
    const t = setup({ ns: "default", resource: "cani" });
    await flush();
    expect(h.frameProps.error).toContain("cannot read the rules of your account in default: denied");

    h.getCanIRules.mockRejectedValueOnce(new Error("forbidden"));
    t.setRoute({ ns: "prod", resource: "cani", name: "svc-a" });
    await flush();
    expect(h.frameProps.error).toContain("cannot read the rules of svc-a in prod: forbidden");

    t.dispose();
  });

  it("ignores stale responses after cleanup on both resolve and reject", async () => {
    let resolveFirst!: (v: CanIRules) => void;
    h.getCanIRules.mockImplementationOnce(() => new Promise<CanIRules>((r) => (resolveFirst = r)));
    const t1 = setup({ ns: "default", resource: "cani" });
    t1.dispose();
    resolveFirst({
      cluster: "default",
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
    const t2 = setup({ ns: "default", resource: "cani" });
    t2.dispose();
    rejectSecond(new Error("late error"));
    await flush();
    expect(h.frameProps.error).toBeNull();
  });
});

describe("CanIView: retry", () => {
  it("asks for the rules again from the key and from the problem panel", async () => {
    h.getCanIRules.mockRejectedValue(new Error("boom"));
    const t = setup({ ns: "default", resource: "cani" });
    await flush();
    expect(h.frameProps.retryKey).toBe(true);
    expect(h.frameProps.problem?.title).toContain("boom");
    t.view().act({ action: "retry" } as Binding, {} as KeyboardEvent);
    await flush();
    expect(h.getCanIRules).toHaveBeenCalledTimes(2);
    h.frameProps.onRetry();
    await flush();
    expect(h.getCanIRules).toHaveBeenCalledTimes(3);
    t.dispose();
  });
});

describe("Can I with a name in the address", () => {
  it("keeps the name when the namespace is switched", async () => {
    h.getCanIRules.mockReturnValue(new Promise(() => {}));
    const t = setup({ ns: "default", resource: "cani", name: "bob" });
    t.view().act({ action: "nsFav" } as Binding, { key: "1" } as KeyboardEvent);
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "can-i", name: "bob" });
    t.dispose();
  });
});
