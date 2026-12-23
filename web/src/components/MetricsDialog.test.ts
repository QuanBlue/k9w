import { beforeEach, describe, expect, it, vi } from "vitest";
import type { AdminCluster, MetricsBody, MetricsTest, MetricsView } from "../api";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { MetricsDialog } from "./MetricsDialog";

const guardState = vi.hoisted(() => ({ dirtyFn: null as (() => boolean) | null, cancel: null as (() => void) | null }));
vi.mock("./Dialogs", () => ({
  Modal: (p: { title: string; onCancel: () => void; children: unknown }) => {
    const m = createNode("modal");
    m.props = { title: p.title, onCancel: p.onCancel };
    return [m, p.children];
  },
  useDiscardGuard: (dirty: () => boolean, cancel: () => void) => {
    guardState.dirtyFn = dirty;
    guardState.cancel = cancel;
    return { request: cancel, dialog: () => null };
  },
}));

const selects = vi.hoisted(() => [] as Array<{ id?: string; value: string; disabled?: boolean; options: unknown[]; onChange: (v: string) => void }>);
vi.mock("./Select", () => ({
  Select: (p: any) => {
    void p.value;
    void p.options;
    void p.disabled;
    selects.push(p);
    return createNode("select");
  },
}));

beforeEach(() => {
  selects.length = 0;
  guardState.dirtyFn = null;
  guardState.cancel = null;
});

function cluster(id = "prod"): AdminCluster {
  return {
    id,
    displayName: id,
    primary: id === "default",
    server: "https://k8s.example.com:6443",
    status: "ok",
    mode: "impersonation",
    access: [],
  };
}

function mount(props: Parameters<typeof MetricsDialog>[0]): { root: Node; dispose: () => void } {
  const root = createNode("root");
  const dispose = render(() => createComponent(MetricsDialog as any, props as any) as any, root);
  return { root, dispose };
}

const flush = () => new Promise<void>((r) => setTimeout(r, 0));

describe("MetricsDialog", () => {
  it("loads a default view, edits every field, validates, tests, saves, guards busy, and cancels", async () => {
    const load = vi.fn<() => Promise<MetricsView>>().mockResolvedValue({
      cluster: "default",
      source: "default",
      default: { url: "http://prom.monitoring:9090", authType: "none" },
      writable: true,
    });
    const onSave = vi.fn<(body: MetricsBody) => Promise<string | null>>();
    const onTest = vi.fn<(body: MetricsBody) => Promise<MetricsTest>>().mockResolvedValue({
      ok: true,
      tookMs: 5,
      version: "1.99.0",
      targets: 4,
      has: { volumes: true, nodeExporter: true, containers: true },
      source: "override",
    });
    const onClear = vi.fn<() => Promise<string | null>>();
    const onCancel = vi.fn();
    const onFlash = vi.fn();

    const { root, dispose } = mount({ cluster: cluster("default"), load, onSave, onTest, onClear, onCancel, onFlash });
    await flush();

    const byId = (id: string) => [...findAll(root, "input"), ...findAll(root, "textarea")].find((n) => n.props.id === id)!;
    const btn = (label: string) => findAll(root, "button").find((b) => textOf(b).includes(label))!;
    const form = findAll(root, "form")[0]!;

    expect(textOf(root)).toContain("Saving here replaces the deployment's metrics source for this cluster.");
    expect(findAll(root, "button").some((b) => textOf(b).includes("Remove"))).toBe(false);
    expect(guardState.dirtyFn!()).toBe(false);

    // Save and test with empty address -> local validation errors.
    await form.props.onSubmit({ preventDefault: vi.fn() });
    expect(onSave).not.toHaveBeenCalled();
    expect(textOf(root)).toContain("address");

    await btn("Test").props.onClick();
    expect(onTest).not.toHaveBeenCalled();

    // Fill Grafana-style URL and optional PromQL label filter.
    expect(selects.find((s) => s.id === "ms-kind")).toBeUndefined();
    expect(byId("ms-tenant")).toBeUndefined();
    byId("ms-url").props.onInput({ currentTarget: { value: "https://vmselect.internal:8481/select/42:1/prometheus" } });
    byId("ms-filter").props.onInput({ currentTarget: { value: 'cluster="prod"' } });

    // Switch auth to basic -> username + Password secret inputs appear.
    selects.find((s) => s.id === "ms-auth")!.onChange("basic");
    expect(textOf(root)).toContain("Password");
    byId("ms-user").props.onInput({ currentTarget: { value: "metrics" } });
    byId("ms-secret").props.onInput({ currentTarget: { value: "s3cr3t" } });
    expect(byId("ms-secret").props.placeholder).toBe("");

    // Switch auth to bearer -> Token label appears.
    selects.find((s) => s.id === "ms-auth")!.onChange("bearer");
    expect(textOf(root)).toContain("Token");

    // Fill CA, timeout, and toggle skip certificate check warning on & off.
    byId("ms-ca").props.onInput({ currentTarget: { value: "-----BEGIN CERTIFICATE-----\nAA==\n-----END CERTIFICATE-----" } });
    byId("ms-timeout").props.onInput({ currentTarget: { value: "15s" } });
    const checkbox = byId("ms-insecure");
    checkbox.props.onChange({ currentTarget: { checked: true } });
    expect(textOf(root)).toContain("Warning: the answers and the credential can be read");
    checkbox.props.onChange({ currentTarget: { checked: false } });
    expect(textOf(root)).not.toContain("Warning: the answers and the credential can be read");
    expect(guardState.dirtyFn!()).toBe(true);

    // Test: succeeds, and concurrent test/save while busy are ignored.
    let resolveTest!: (v: MetricsTest) => void;
    onTest.mockImplementationOnce(() => new Promise<MetricsTest>((r) => (resolveTest = r)));
    const testPromise = btn("Test").props.onClick();
    expect(textOf(btn("Test"))).toContain("Testing…");
    await btn("Test").props.onClick();
    await form.props.onSubmit({ preventDefault: vi.fn() });
    expect(onTest).toHaveBeenCalledTimes(1);
    expect(onSave).not.toHaveBeenCalled();
    resolveTest({ ok: true, tookMs: 12, version: "1.99.0", targets: 4, has: { volumes: true, nodeExporter: true, containers: true }, source: "override" });
    await testPromise;
    expect(onFlash).toHaveBeenLastCalledWith(expect.stringContaining("metrics source ok (version 1.99.0"), "ok");
    expect(textOf(root)).not.toContain("1.99.0");
    expect(textOf(btn("Test"))).not.toContain("Testing…");

    // Test: Error rejection strips HTTP status prefix; non-Error uses fallback.
    onTest.mockRejectedValueOnce(new Error("429 too many tests"));
    await btn("Test").props.onClick();
    expect(onFlash).toHaveBeenLastCalledWith("metrics source test failed: too many tests", "err");
    onTest.mockRejectedValueOnce("boom");
    await btn("Test").props.onClick();
    expect(onFlash).toHaveBeenLastCalledWith("metrics source test failed: no answer", "err");

    // Save: server returns an error message, then succeeds with null.
    onSave.mockResolvedValueOnce("bad upstream");
    await form.props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(root)).toContain("bad upstream");

    onSave.mockResolvedValueOnce(null);
    await form.props.onSubmit({ preventDefault: vi.fn() });
    expect(onSave).toHaveBeenCalledTimes(2);
    expect(onSave.mock.calls[1]![0]).toMatchObject({
      url: "https://vmselect.internal:8481/select/42:1/prometheus",
      filter: 'cluster="prod"',
      authType: "bearer",
      secret: "s3cr3t",
      timeout: "15s",
    });

    // Save without prior successful Test: auto-tests and blocks Save when unreachable, then succeeds when ok.
    byId("ms-url").props.onInput({ currentTarget: { value: "https://vmselect2.internal:8481" } });
    onTest.mockResolvedValueOnce({ ok: false, error: "dial tcp: refused", tookMs: 2, targets: 0, has: { volumes: false, nodeExporter: false, containers: false }, source: "override" });
    await form.props.onSubmit({ preventDefault: vi.fn() });
    expect(onFlash).toHaveBeenLastCalledWith("metrics source failed: dial tcp: refused", "err");
    expect(textOf(root)).not.toContain("refused");
    expect(onSave).toHaveBeenCalledTimes(2);
    onSave.mockResolvedValueOnce(null);
    await form.props.onSubmit({ preventDefault: vi.fn() });
    expect(onSave).toHaveBeenCalledTimes(3);

    // Cancel button triggers discard guard request -> onCancel.
    btn("Cancel").props.onClick();
    expect(onCancel).toHaveBeenCalledTimes(1);
    dispose();
  });

  it("loads an override with a stored secret, shows Remove, handles clear error/busy/success, and load errors", async () => {
    const load = vi.fn<() => Promise<MetricsView>>().mockResolvedValue({
      cluster: "prod",
      source: "override",
      override: {
        kind: "prometheus",
        url: "http://prom:9090",
        authType: "bearer",
        secret: "set",
        insecureSkipTLSVerify: false,
        timeout: "10s",
      },
      writable: true,
    });
    const onSave = vi.fn<() => Promise<string | null>>().mockResolvedValue(null);
    const onTest = vi.fn<() => Promise<MetricsTest>>();
    const onClear = vi.fn<() => Promise<string | null>>();
    const onCancel = vi.fn();

    const { root, dispose } = mount({ cluster: cluster("prod"), load, onSave, onTest, onClear, onCancel, onFlash: vi.fn() });
    await flush();

    expect(textOf(root)).toContain("••••••••••••");
    expect(findAll(root, "input").some((n) => n.props.id === "ms-secret")).toBe(false);
    findAll(root, "button").find((b) => b.props["aria-label"] === "edit metrics secret")!.props.onClick();
    const secretInput = findAll(root, "input").find((n) => n.props.id === "ms-secret")!;
    expect(secretInput.props.placeholder).toBe("set: leave empty to keep it");
    findAll(root, "button").find((b) => b.props["aria-label"] === "cancel editing metrics secret")!.props.onClick();
    expect(findAll(root, "input").some((n) => n.props.id === "ms-secret")).toBe(false);

    const removeBtn = findAll(root, "button").find((b) => textOf(b).includes("Remove"))!;
    // Clear error path + busy guard during pending clear.
    let resolveClear!: (v: string | null) => void;
    onClear.mockImplementationOnce(() => new Promise<string | null>((r) => (resolveClear = r)));
    const clearPromise = removeBtn.props.onClick();
    await removeBtn.props.onClick();
    expect(onClear).toHaveBeenCalledTimes(1);
    resolveClear("store read-only");
    await clearPromise;
    expect(textOf(root)).toContain("store read-only");

    // Clear success path (returns null).
    onClear.mockResolvedValueOnce(null);
    await removeBtn.props.onClick();
    expect(onClear).toHaveBeenCalledTimes(2);
    dispose();

    // Load failure with Error instance (strips numeric prefix).
    const mErr = mount({
      cluster: cluster("prod"),
      load: vi.fn().mockRejectedValue(new Error("503 unavailable")),
      onSave,
      onTest,
      onClear,
      onCancel,
      onFlash: vi.fn(),
    });
    await flush();
    expect(textOf(mErr.root)).toContain("unavailable");
    mErr.dispose();

    // Load failure with non-Error value (fallback text).
    const mRaw = mount({
      cluster: cluster("prod"),
      load: vi.fn().mockRejectedValue("broken"),
      onSave,
      onTest,
      onClear,
      onCancel,
      onFlash: vi.fn(),
    });
    await flush();
    expect(textOf(mRaw.root)).toContain("cannot read the source");
    mRaw.dispose();
  });

  it("locks remote in-cluster .svc URLs to auth none unless direct connection is checked", async () => {
    const load = vi.fn<() => Promise<MetricsView>>().mockResolvedValue({
      cluster: "prod",
      source: "none",
      writable: true,
    });
    const onSave = vi.fn<(body: MetricsBody) => Promise<string | null>>().mockResolvedValue(null);
    const onTest = vi.fn<(body: MetricsBody) => Promise<MetricsTest>>().mockResolvedValue({
      ok: true,
      tookMs: 4,
      targets: 2,
      has: { volumes: false, nodeExporter: true, containers: true },
      source: "override",
    });
    const onFlash = vi.fn();
    const { root, dispose } = mount({ cluster: cluster("prod"), load, onSave, onTest, onClear: vi.fn(), onCancel: vi.fn(), onFlash });
    await flush();

    const byId = (id: string) => findAll(root, "input").find((n) => n.props.id === id)!;
    selects.findLast((s) => s.id === "ms-auth")!.onChange("bearer");
    byId("ms-url").props.onInput({ currentTarget: { value: "http://prometheus.monitoring.svc:9090" } });

    expect(textOf(root)).toContain("proxy through the Kubernetes API server");
    expect(selects.findLast((s) => s.id === "ms-auth")!.value).toBe("none");
    expect(selects.findLast((s) => s.id === "ms-auth")!.disabled).toBe(true);

    byId("ms-direct").props.onChange({ currentTarget: { checked: true } });
    expect(textOf(root)).not.toContain("proxy through the Kubernetes API server");
    expect(selects.findLast((s) => s.id === "ms-auth")!.disabled).toBe(false);
    selects.findLast((s) => s.id === "ms-auth")!.onChange("bearer");
    byId("ms-secret").props.onInput({ currentTarget: { value: "tok" } });
    await findAll(root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    // Volumes missing: the test passes with a warning toast.
    expect(onFlash).toHaveBeenLastCalledWith(expect.stringContaining("Missing volumes (kubelet): PVC usage stays empty"), "warn");
    expect(onSave).toHaveBeenCalledWith(expect.objectContaining({ url: "http://prometheus.monitoring.svc:9090", direct: true, authType: "bearer", secret: "tok" }));
    dispose();
  });
});
