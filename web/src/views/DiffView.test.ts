import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api";
import { clearCompare } from "../compare";
import type { Binding } from "../keys";
import { formatRoute, parseRoute, type Route } from "../router";
import type { ResourceInfo } from "../resources";
import { createComponent, createNode, render, textOf } from "../test/renderer";
import DiffView from "./DiffView";
import { EnvCtx, type Env, type ViewHandle } from "./env";

const h = vi.hoisted(() => ({
  getObjectYaml: vi.fn(),
  tableKeys: vi.fn(() => false),
  frameProps: null as any,
}));

vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  getObjectYaml: (...a: unknown[]) => h.getObjectYaml(...a),
}));
vi.mock("./TableView", () => ({
  focusGrid: () => {},
  tableKeys: () => h.tableKeys(),
  TableFrame: (props: any) => {
    h.frameProps = props;
    return createNode("table-frame");
  },
}));

const cm = { group: "", version: "v1", resource: "configmaps", kind: "ConfigMap", urlName: "configmaps", namespaced: true } as ResourceInfo;

const YAML_A = "apiVersion: v1\ndata:\n  mode: green\n";
const YAML_B = "apiVersion: v1\ndata:\n  mode: blue\n";

const route: Route = { ns: "default", resource: "configmaps", name: "cm", view: "diff", with: "_/v1/configmaps/other/cm2" };

function setup(r: Route = route) {
  let view: ViewHandle | null = null;
  const flash = vi.fn();
  const env = { me: { features: { readOnly: false } }, setView: (v: ViewHandle) => (view = v), flash } as unknown as Env;
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(DiffView as any, { route: r, res: cm });
        },
      }) as any,
    createNode("root"),
  );
  const press = (action: string) => view!.act({ action } as Binding, {} as KeyboardEvent);
  return { flash, press, view: () => view!, dispose };
}

/** The text of a piece of JSX handed to a mocked component. */
function text(read: () => unknown): string {
  const root = createNode("msg");
  const dispose = render(read as () => any, root);
  const out = textOf(root);
  dispose();
  return out;
}

beforeEach(() => {
  h.getObjectYaml.mockReset();
  h.frameProps = null;
  clearCompare();
});
afterEach(() => {
  vi.useRealTimers();
});

describe("DiffView", () => {
  it("reads both objects and shows the diff with labels and counts", async () => {
    h.getObjectYaml.mockResolvedValueOnce({ yaml: YAML_A }).mockResolvedValueOnce({ yaml: YAML_B });
    const t = setup();
    await vi.waitFor(() => expect(h.frameProps).not.toBeNull());
    await vi.waitFor(() => expect(text(() => h.frameProps.foot)).toContain("-  mode: green"));
    expect(h.getObjectYaml).toHaveBeenCalledWith("_/v1/configmaps/other/cm2", expect.anything());
    expect(h.getObjectYaml).toHaveBeenCalledWith("_/v1/configmaps/default/cm", expect.anything());
    expect(text(() => h.frameProps.bar)).toContain("configmaps other/cm2 → ConfigMap default/cm");
    expect(text(() => h.frameProps.bar)).toContain("+1 −1");
    expect(h.frameProps.error).toBeNull();
    t.dispose();
  });

  it("the same YAML: no diff lines, the labels stay", async () => {
    h.getObjectYaml.mockResolvedValue({ yaml: YAML_A });
    const t = setup();
    await vi.waitFor(() => expect(h.frameProps).not.toBeNull());
    await vi.waitFor(() => expect(text(() => h.frameProps.bar)).toContain("→"));
    expect(text(() => h.frameProps.foot)).toBe("");
    t.dispose();
  });

  it("a read that fails says why, and r reads again", async () => {
    h.getObjectYaml.mockRejectedValue(new ApiError(403, "forbidden", "forbidden"));
    const t = setup();
    await vi.waitFor(() => expect(h.frameProps?.error).toContain("cannot read one of the objects"));
    expect(t.view().ctxs).toContain("retry");
    h.getObjectYaml.mockResolvedValue({ yaml: YAML_A });
    t.press("retry");
    await vi.waitFor(() => expect(h.frameProps.error).toBeNull());
    t.dispose();
  });

  it("a route without the object to compare with is refused by the router and the spec", () => {
    const no = parseRoute("/ns/default/configmaps/cm/diff", "");
    expect(no).toBeNull();
    const ok = parseRoute("/ns/default/configmaps/cm/diff", "?with=_%2Fv1%2Fconfigmaps%2Fother%2Fcm2");
    expect(ok?.with).toBe("_/v1/configmaps/other/cm2");
    expect(formatRoute(ok!)).toBe("/ns/default/configmaps/cm/diff?with=_%2Fv1%2Fconfigmaps%2Fother%2Fcm2");
    const bad = parseRoute("/ns/default/configmaps/cm/diff", "?with=not-a-path");
    expect(bad).toBeNull();
  });
});
