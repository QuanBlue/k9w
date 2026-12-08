import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { DrainPlan } from "../workload";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import ActionDialogs, { type ActionDialogProps } from "./ActionDialogs";

const apiMocks = vi.hoisted(() => ({
  getObjectJson: vi.fn(),
}));

const workloadMocks = vi.hoisted(() => ({
  setImages: vi.fn(),
  planDrain: vi.fn(),
  runDrain: vi.fn(),
}));

vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  getObjectJson: (...args: any[]) => apiMocks.getObjectJson(...args),
}));

vi.mock("../workload", async (orig) => ({
  ...(await orig<typeof import("../workload")>()),
  setImages: (...args: any[]) => workloadMocks.setImages(...args),
  planDrain: (...args: any[]) => workloadMocks.planDrain(...args),
  runDrain: (...args: any[]) => workloadMocks.runDrain(...args),
}));

vi.mock("../auth/stepup", () => ({
  withStepUp: <T,>(fn: () => Promise<T>) => fn(),
}));

vi.mock("./Dialogs", () => ({
  Modal: (p: { title: string; onCancel: () => void; foot?: unknown; children: unknown }) => {
    const m = createNode("modal");
    m.props = { title: p.title, onCancel: p.onCancel };
    return [m, p.foot, p.children];
  },
  LeaveDialog: (p: { title: string; message: string; onSave: () => void; onDiscard: () => void; onCancel: () => void }) => {
    const d = createNode("leavedialog");
    d.props = { title: p.title, message: p.message, onSave: p.onSave, onDiscard: p.onDiscard, onCancel: p.onCancel };
    return d;
  },
}));

vi.mock("./MenuBox", () => ({
  Hints: (p: { items: unknown }) => {
    const h = createNode("hints");
    h.props = { get items() { return p.items; } };
    return [h, () => JSON.stringify(p.items)];
  },
}));

beforeEach(() => vi.clearAllMocks());
afterEach(() => vi.restoreAllMocks());

function mount(props: ActionDialogProps): { root: Node; dispose: () => void } {
  const root = createNode("root");
  const dispose = render(() => createComponent(ActionDialogs as any, props as any) as any, root);
  return { root, dispose };
}

describe("SetImageDialog (kind='image')", () => {
  const imageProps = (over: Partial<ActionDialogProps> = {}): ActionDialogProps => ({
    kind: "image",
    res: { group: "apps", resource: "deployments" },
    path: "/apis/apps/v1/namespaces/default/deployments/web",
    name: "web",
    title: "default/web",
    flash: vi.fn(),
    onClose: vi.fn(),
    ...over,
  });

  it("loads containers, handles validation, dirty LeaveDialog (save/cancel/discard), and applies images", async () => {
    apiMocks.getObjectJson.mockResolvedValueOnce({
      object: {
        spec: {
          template: {
            spec: {
              initContainers: [{ name: "init", image: "busybox:1" }],
              containers: [{ name: "app", image: "nginx:1.25" }],
            },
          },
        },
      },
    });
    workloadMocks.setImages.mockResolvedValueOnce({});
    const flash = vi.fn();
    const onClose = vi.fn();
    const { root, dispose } = mount(imageProps({ flash, onClose }));

    // Initially loading
    expect(textOf(root)).toContain("Reading the containers");

    // Clean cancel closes immediately
    const cancelBtn = findAll(root, "button").find((b) => textOf(b).includes("Cancel"))!;
    cancelBtn.props.onClick();
    expect(onClose).toHaveBeenCalledTimes(1);

    await Promise.resolve();
    await Promise.resolve();
    expect(textOf(root)).toContain("init (init):");
    expect(textOf(root)).toContain("app:");

    const form = findAll(root, "form")[0]!;
    const focusSpy = vi.fn();
    (form as any).querySelector = () => ({ focus: focusSpy });
    const inputs = findAll(root, "input");
    expect(inputs).toHaveLength(2);

    // Invalid image shows error and disables submit
    inputs[0]!.props.onInput({ currentTarget: { value: "bad image with spaces" } });
    expect(textOf(root)).toContain("init:");
    await form.props.onSubmit({ preventDefault: vi.fn() });
    expect(workloadMocks.setImages).not.toHaveBeenCalled();

    // Dirty cancel opens LeaveDialog; Save when invalid closes LeaveDialog and focuses form
    cancelBtn.props.onClick();
    const leave1 = findAll(root, "leavedialog")[0]!;
    expect(leave1).toBeDefined();
    leave1.props.onSave();
    await Promise.resolve();
    await Promise.resolve();
    expect(focusSpy).toHaveBeenCalledTimes(1);

    // Cancel LeaveDialog focuses form
    cancelBtn.props.onClick();
    findAll(root, "leavedialog")[0]!.props.onCancel();
    await Promise.resolve();
    await Promise.resolve();
    expect(focusSpy).toHaveBeenCalledTimes(2);

    // Discard LeaveDialog calls onClose
    cancelBtn.props.onClick();
    findAll(root, "leavedialog")[0]!.props.onDiscard();
    expect(onClose).toHaveBeenCalledTimes(2);

    // Fix image to valid, then Save from LeaveDialog applies!
    inputs[0]!.props.onInput({ currentTarget: { value: "busybox:2" } });
    cancelBtn.props.onClick();
    findAll(root, "leavedialog")[0]!.props.onSave();
    await vi.waitFor(() => expect(flash).toHaveBeenCalledTimes(1));
    expect(workloadMocks.setImages).toHaveBeenCalledWith(
      "/apis/apps/v1/namespaces/default/deployments/web",
      [{ name: "init", image: "busybox:2", init: true }],
    );
    expect(flash).toHaveBeenCalledWith("set the image of init on default/web");
    dispose();
  });

  it("shows read error and flashes write error", async () => {
    apiMocks.getObjectJson.mockRejectedValueOnce(new Error("403 forbidden"));
    const readErr = mount(imageProps());
    await Promise.resolve();
    await Promise.resolve();
    expect(textOf(readErr.root)).toContain("Cannot read default/web: 403 forbidden");
    readErr.dispose();

    apiMocks.getObjectJson.mockResolvedValueOnce({
      object: { spec: { template: { spec: { containers: [{ name: "app", image: "nginx:1" }] } } } },
    });
    workloadMocks.setImages.mockRejectedValueOnce(new Error("conflict"));
    const flash = vi.fn();
    const writeErr = mount(imageProps({ flash }));
    await Promise.resolve();
    await Promise.resolve();
    findAll(writeErr.root, "input")[0]!.props.onInput({ currentTarget: { value: "nginx:2" } });
    await findAll(writeErr.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await vi.waitFor(() => expect(flash).toHaveBeenCalled());
    expect(flash).toHaveBeenCalledWith(expect.stringContaining("conflict"), "err");
    writeErr.dispose();
  });
});

describe("DrainDialog (kind='drain')", () => {
  const drainProps = (over: Partial<ActionDialogProps> = {}): ActionDialogProps => ({
    kind: "drain",
    res: { group: "", resource: "nodes" },
    path: "/api/v1/nodes/node-1",
    name: "node-1",
    title: "node-1",
    flash: vi.fn(),
    onClose: vi.fn(),
    ...over,
  });

  it("handles options, validation, plan error, refused plan, back, and full drain run", async () => {
    const onClose = vi.fn();
    const { root, dispose } = mount(drainProps({ onClose }));
    await Promise.resolve();

    const inputs = findAll(root, "input");
    const graceInput = inputs.find((i) => i.props.id === "drain-grace")!;
    const timeoutInput = inputs.find((i) => i.props.id === "drain-timeout")!;
    const checkboxes = inputs.filter((i) => i.props.type === "checkbox");
    expect(checkboxes).toHaveLength(3);

    // Toggle checkboxes & invalid form value blocks preview
    checkboxes[0]!.props.onChange({ currentTarget: { checked: false } });
    checkboxes[1]!.props.onChange({ currentTarget: { checked: true } });
    checkboxes[2]!.props.onChange({ currentTarget: { checked: true } });
    graceInput.props.onInput({ currentTarget: { value: "-5" } });
    await findAll(root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    expect(workloadMocks.planDrain).not.toHaveBeenCalled();

    // Valid values, plan fails -> shows error & returns to options
    graceInput.props.onInput({ currentTarget: { value: "30" } });
    timeoutInput.props.onInput({ currentTarget: { value: "120" } });
    workloadMocks.planDrain.mockRejectedValueOnce(new Error("plan failed"));
    await findAll(root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await vi.waitFor(() => expect(textOf(root)).toContain("plan failed"));

    // Plan succeeds with refused + evict + skip pods
    const refusedPlan: DrainPlan = {
      unschedulable: false,
      pods: [
        { namespace: "default", name: "standalone", owner: "", action: "refuse", reason: "no controller" },
        { namespace: "default", name: "web-0", action: "evict", owner: "Deployment/web" },
        { namespace: "kube-system", name: "ds-1", owner: "DaemonSet/ds", action: "skip" },
      ],
    };
    workloadMocks.planDrain.mockResolvedValueOnce(refusedPlan);
    await findAll(root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await vi.waitFor(() => expect(textOf(root)).toContain("1 pod(s) stop this drain"));
    expect(textOf(root)).toContain("Stops the drain (1)");
    expect(textOf(root)).toContain("Evict (1)");
    expect(textOf(root)).toContain("Left in place (1)");
    expect(findAll(root, "button").find((b) => textOf(b).includes("Drain"))!.props.disabled).toBe(true);

    // Back to options (and test Cancel from plan stage)
    findAll(root, "button").find((b) => textOf(b).includes("Cancel"))!.props.onClick();
    expect(onClose).toHaveBeenCalledTimes(1);
    findAll(root, "button").find((b) => textOf(b).includes("Back"))!.props.onClick();
    expect(findAll(root, "form")).toHaveLength(1);

    // Plan succeeds with cordoned node & evictable pods -> Drain!
    const cleanPlan: DrainPlan = {
      unschedulable: true,
      pods: [{ namespace: "default", name: "web-0", action: "evict", owner: "Deployment/web" }],
    };
    workloadMocks.planDrain.mockResolvedValueOnce(cleanPlan);
    await findAll(root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await vi.waitFor(() => expect(textOf(root)).toContain("The node is cordoned already."));

    workloadMocks.runDrain.mockImplementationOnce(async (_path, _form, _signal, onLine) => {
      onLine({ pod: { namespace: "default", name: "web-0", status: "evicting" } });
      onLine({});
      return {
        ok: true,
        message: "node-1 drained",
        results: [{ namespace: "default", name: "web-0", status: "evicted", message: "gone" }],
      };
    });
    findAll(root, "button").find((b) => textOf(b).includes("Drain"))!.props.onClick();
    await vi.waitFor(() => expect(textOf(root)).toContain("node-1 drained"));
    expect(textOf(root)).toContain("gone");
    expect(textOf(root)).toContain("Close");

    findAll(root, "button").find((b) => textOf(b).includes("Close"))!.props.onClick();
    expect(onClose).toHaveBeenCalledTimes(2);
    dispose();
  });

  it("handles drain run failure, cancel in options/plan, and unmount abort during running", async () => {
    // Cancel in options
    const onClose = vi.fn();
    const opt = mount(drainProps({ onClose }));
    findAll(opt.root, "button").find((b) => textOf(b).includes("Cancel"))!.props.onClick();
    expect(onClose).toHaveBeenCalledTimes(1);
    opt.dispose();

    // Run throws error
    const errPlan: DrainPlan = { unschedulable: false, pods: [{ namespace: "default", name: "p1", owner: "Deployment/p1", action: "evict" }] };
    workloadMocks.planDrain.mockResolvedValueOnce(errPlan);
    workloadMocks.runDrain.mockRejectedValueOnce(new Error("timeout"));
    const failRun = mount(drainProps());
    await findAll(failRun.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await vi.waitFor(() => expect(textOf(failRun.root)).toContain("The node will be cordoned."));
    findAll(failRun.root, "button").find((b) => textOf(b).includes("Drain"))!.props.onClick();
    await vi.waitFor(() => expect(textOf(failRun.root)).toContain("timeout"));
    failRun.dispose();

    // Unmount during running aborts and flashes warning
    let resolveDrain!: (v: any) => void;
    let rejectDrain!: (e: any) => void;
    let capturedSignal: AbortSignal | undefined;
    workloadMocks.planDrain.mockResolvedValueOnce(errPlan);
    workloadMocks.runDrain.mockImplementationOnce((_p, _f, sig) => {
      capturedSignal = sig;
      return new Promise((r) => {
        resolveDrain = r;
      });
    });
    const flash = vi.fn();
    const running = mount(drainProps({ flash }));
    await findAll(running.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await vi.waitFor(() => expect(findAll(running.root, "button").some((b) => textOf(b).includes("Drain"))).toBe(true));
    findAll(running.root, "button").find((b) => textOf(b).includes("Drain"))!.props.onClick();
    expect(textOf(running.root)).toContain("Draining…");
    expect(textOf(running.root)).toContain("Stop");

    running.dispose();
    expect(capturedSignal?.aborted).toBe(true);
    expect(flash).toHaveBeenCalledWith("drain of node-1 stopped: the node stays cordoned", "warn");
    resolveDrain({ ok: false, message: "stopped" });
    await Promise.resolve();

    // Unmount during planning (resolve & reject) + submit while planning + run reject after unmount
    let resPlan1!: (v: any) => void;
    workloadMocks.planDrain.mockImplementationOnce(() => new Promise((r) => (resPlan1 = r)));
    const pUnm1 = mount(drainProps());
    const f1 = findAll(pUnm1.root, "form")[0]!;
    void f1.props.onSubmit({ preventDefault: vi.fn() });
    void f1.props.onSubmit({ preventDefault: vi.fn() }); // ignored while planning
    pUnm1.dispose();
    resPlan1(errPlan);
    await Promise.resolve();

    let rejPlan2!: (e: any) => void;
    workloadMocks.planDrain.mockImplementationOnce(() => new Promise((_, rej) => (rejPlan2 = rej)));
    const pUnm2 = mount(drainProps());
    void findAll(pUnm2.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    pUnm2.dispose();
    rejPlan2(new Error("late fail"));
    await Promise.resolve();

    workloadMocks.planDrain.mockResolvedValueOnce(errPlan);
    workloadMocks.runDrain.mockImplementationOnce(() => new Promise((_, rej) => (rejectDrain = rej)));
    const rUnm = mount(drainProps());
    await findAll(rUnm.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await vi.waitFor(() => expect(findAll(rUnm.root, "button").some((b) => textOf(b).includes("Drain"))).toBe(true));
    findAll(rUnm.root, "button").find((b) => textOf(b).includes("Drain"))!.props.onClick();
    rUnm.dispose();
    rejectDrain(new Error("aborted"));
    await Promise.resolve();

    // Drain plan with a pod having neither reason nor owner, and runDrain returning minimal payload
    workloadMocks.planDrain.mockResolvedValueOnce({
      node: "node-1",
      pods: [{ namespace: "default", name: "bare-pod", action: "evict" }],
    });
    workloadMocks.runDrain.mockResolvedValueOnce({ ok: true });
    const bare = mount(drainProps());
    await findAll(bare.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await vi.waitFor(() => expect(textOf(bare.root)).toContain("bare-pod"));
    findAll(bare.root, "button").find((b) => textOf(b).includes("Drain"))!.props.onClick();
    await vi.waitFor(() => expect(findAll(bare.root, "button").some((b) => textOf(b).includes("Close"))).toBe(true));
    bare.dispose();
  });
});
