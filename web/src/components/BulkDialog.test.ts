import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { BulkRow } from "../bulk";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import BulkDialog, { type BulkDialogProps } from "./BulkDialog";

const apiMocks = vi.hoisted(() => ({
  deleteObject: vi.fn(async () => ({})),
  restartObject: vi.fn(async () => ({})),
  scaleObject: vi.fn(async () => ({})),
  objectAction: vi.fn(async () => ({})),
}));

vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  ...apiMocks,
}));

vi.mock("../auth/stepup", () => ({
  withStepUp: <T,>(fn: () => Promise<T>) => fn(),
}));

vi.mock("./Dialogs", () => ({
  Modal: (p: { title: string; danger?: boolean; onCancel: () => void; foot?: unknown; children: unknown }) => {
    const m = createNode("modal");
    m.props = { title: p.title, danger: p.danger, onCancel: p.onCancel };
    return [m, p.foot, p.children];
  },
}));

vi.mock("./MenuBox", () => ({
  Hints: (p: { items: unknown }) => {
    const h = createNode("hints");
    return [h, () => JSON.stringify(p.items)];
  },
}));

const propFields = vi.hoisted(() => [] as Array<{ value: string; onChange: (v: any) => void }>);
vi.mock("./Propagation", () => ({
  PropagationField: (p: { value: string; onChange: (v: any) => void }) => {
    void p.value;
    propFields.push(p);
    return createNode("propagation");
  },
}));

beforeEach(() => {
  vi.clearAllMocks();
  propFields.length = 0;
});

afterEach(() => vi.restoreAllMocks());

function mount(props: BulkDialogProps): { root: Node; dispose: () => void } {
  const root = createNode("root");
  const dispose = render(() => createComponent(BulkDialog as any, props as any) as any, root);
  return { root, dispose };
}

const baseProps = (over: Partial<BulkDialogProps> = {}): BulkDialogProps => ({
  action: "delete",
  rows: [
    { key: "default/a", ns: "default", name: "a" },
    { key: "kube-system/b", ns: "kube-system", name: "b" },
  ],
  res: { group: "", resource: "pods" },
  what: "pods",
  hidden: 0,
  path: (r) => `/api/v1/namespaces/${r.ns}/pods/${r.name}`,
  onDone: vi.fn(),
  flash: vi.fn(),
  onClose: vi.fn(),
  ...over,
});

describe("BulkDialog", () => {
  it("handles delete with propagation, risky/hidden warnings, >100 truncation, typed confirmation, and mixed results", async () => {
    const rows: BulkRow[] = Array.from({ length: 102 }, (_, i) => ({
      key: `${i === 0 ? "kube-system" : "default"}/p-${i}`,
      ns: i === 0 ? "kube-system" : "default",
      name: `p-${i}`,
    }));
    const onDone = vi.fn();
    const flash = vi.fn();
    const onClose = vi.fn();
    apiMocks.deleteObject.mockResolvedValueOnce({}).mockRejectedValueOnce(new Error("forbidden"));

    const { root, dispose } = mount(
      baseProps({
        action: "delete",
        rows: rows.slice(0, 2),
        hidden: 3,
        onDone,
        flash,
        onClose,
      }),
    );

    const text = textOf(root);
    expect(text).toContain("System or protected namespaces: kube-system");
    expect(text).toContain("3 of the marked rows are not shown by the filter");

    // Change propagation policy
    propFields[0]!.onChange("Foreground");

    const form = findAll(root, "form")[0]!;
    const confirmInput = findAll(root, "input").find((i) => i.props.id === "bulk-confirm")!;
    // Submit before typing confirmation word is ignored
    await form.props.onSubmit({ preventDefault: vi.fn() });
    expect(apiMocks.deleteObject).not.toHaveBeenCalled();

    confirmInput.props.onInput({ currentTarget: { value: "2" } });
    await form.props.onSubmit({ preventDefault: vi.fn() });
    await vi.waitFor(() => expect(flash).toHaveBeenCalledTimes(1));

    expect(apiMocks.deleteObject).toHaveBeenCalledWith("/api/v1/namespaces/kube-system/pods/p-0", false, undefined, "Foreground");
    expect(onDone).toHaveBeenCalledWith(["kube-system/p-0"]);
    expect(flash).toHaveBeenCalledWith(expect.any(String), "err");
    expect(textOf(root)).toContain("Close");

    // Close button in done stage
    findAll(root, "button")[0]!.props.onClick();
    expect(onClose).toHaveBeenCalledTimes(1);
    dispose();

    // >100 rows shows "and 2 more", and mixed cluster-scoped + namespaced formats "cluster-scoped"
    const big = mount(baseProps({ rows: [{ key: "node-1", ns: "", name: "node-1" }, ...rows] }));
    expect(textOf(big.root)).toContain("and 3 more");
    expect(textOf(big.root)).toContain("cluster-scoped (1)");
    findAll(big.root, "button").find((b) => textOf(b).includes("Cancel"))!.props.onClick();
    big.dispose();
  });

  it("handles kill, restart, scale, cordon, and uncordon actions", async () => {
    // Kill
    const killFlash = vi.fn();
    const kill = mount(baseProps({ action: "kill", flash: killFlash }));
    expect(textOf(kill.root)).toContain("force-deletes the pods at once");
    findAll(kill.root, "input").find((i) => i.props.id === "bulk-confirm")!.props.onInput({ currentTarget: { value: "2" } });
    await findAll(kill.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await vi.waitFor(() => expect(killFlash).toHaveBeenCalled());
    expect(apiMocks.deleteObject).toHaveBeenCalledWith("/api/v1/namespaces/default/pods/a", true);
    kill.dispose();

    // Restart (no confirm word for non-risky namespace)
    const restartFlash = vi.fn();
    const restart = mount(
      baseProps({
        action: "restart",
        rows: [{ key: "default/web", ns: "default", name: "web" }],
        res: { group: "apps", resource: "deployments" },
        what: "deployments",
        flash: restartFlash,
      }),
    );
    expect(textOf(restart.root)).toContain("kubectl rollout restart");
    await findAll(restart.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await vi.waitFor(() => expect(restartFlash).toHaveBeenCalled());
    expect(apiMocks.restartObject).toHaveBeenCalledTimes(1);
    restart.dispose();

    // Scale
    const scaleFlash = vi.fn();
    const scale = mount(
      baseProps({
        action: "scale",
        rows: [{ key: "default/web", ns: "default", name: "web" }],
        res: { group: "apps", resource: "deployments" },
        what: "deployments",
        flash: scaleFlash,
      }),
    );
    const repInput = findAll(scale.root, "input").find((i) => i.props.id === "bulk-replicas")!;
    repInput.props.onInput({ currentTarget: { value: "3" } });
    await findAll(scale.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await vi.waitFor(() => expect(scaleFlash).toHaveBeenCalled());
    expect(apiMocks.scaleObject).toHaveBeenCalledWith("/api/v1/namespaces/default/pods/web", 3);
    scale.dispose();

    // Cordon + Uncordon (cluster-scoped nodes)
    const nodeRows: BulkRow[] = [{ key: "node-1", ns: "", name: "node-1" }];
    for (const action of ["cordon", "uncordon"] as const) {
      const f = vi.fn();
      const m = mount(
        baseProps({
          action,
          rows: nodeRows,
          res: { group: "", resource: "nodes" },
          what: "nodes",
          path: (r) => `/api/v1/nodes/${r.name}`,
          flash: f,
        }),
      );
      expect(textOf(m.root)).toContain("in the cluster");
      if (action === "cordon") expect(textOf(m.root)).toContain("No new pods are scheduled");
      const ci = findAll(m.root, "input").find((i) => i.props.id === "bulk-confirm");
      if (ci) ci.props.onInput({ currentTarget: { value: "1" } });
      await findAll(m.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
      await vi.waitFor(() => expect(f).toHaveBeenCalled());
      expect(apiMocks.objectAction).toHaveBeenCalledWith(action, "/api/v1/nodes/node-1");
      m.dispose();
    }
  });

  it("stops an in-flight batch on unmount and flashes warning", async () => {
    let resolveFirst!: () => void;
    apiMocks.restartObject.mockImplementationOnce(
      () =>
        new Promise((r) => {
          resolveFirst = () => r({});
        }),
    );
    const flash = vi.fn();
    const { root, dispose } = mount(
      baseProps({
        action: "restart",
        rows: [
          { key: "default/a", ns: "default", name: "a" },
          { key: "default/b", ns: "default", name: "b" },
        ],
        res: { group: "apps", resource: "deployments" },
        what: "deployments",
        flash,
      }),
    );
    const runPromise = findAll(root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(root)).toContain("Working…");
    expect(textOf(root)).toContain("Stop");

    // Unmount while running
    dispose();
    expect(flash).toHaveBeenCalledWith("restart stopped; check the list for what was done", "warn");
    resolveFirst();
    await runPromise;
    expect(apiMocks.restartObject).toHaveBeenCalledTimes(1);
  });
});
