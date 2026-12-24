import { createSignal } from "solid-js";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Me } from "../api";
import type { ViewProblemInfo } from "../apiProblem";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { EnvCtx, type Env } from "../views/env";
import { StaleBanner, ViewProblem, ViewWaiting } from "./ViewStatus";

const admin = { username: "root", mode: "local", superAdmin: true, groups: [], accessNamespaces: ["default"] } as unknown as Me;
const problem: ViewProblemInfo = {
  kind: "error",
  title: "forbidden",
  impersonation: { namespace: "team-a", group: "k9w:ns:team-a:viewer" },
} as ViewProblemInfo;

function mount(comp: unknown, props: Record<string, unknown>, env?: Partial<Env>) {
  const root = createNode("root");
  const dispose = render(
    () =>
      env
        ? (createComponent(EnvCtx.Provider as any, {
            value: env as Env,
            get children() {
              return createComponent(comp as any, props);
            },
          }) as any)
        : (createComponent(comp as any, props) as any),
    root,
  );
  return { root, dispose };
}

afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe("ViewProblem", () => {
  const click = (root: ReturnType<typeof createNode>, attr: string) => {
    const b = findAll(root, "button").find((n) => n.props[attr] !== undefined)!;
    b.props.onMouseDown({ preventDefault() {} });
    b.props.onClick({});
  };

  it("takes the account and the flash line from the app when none are given", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    const flash = vi.fn();
    const t = mount(ViewProblem, { problem }, { me: admin, flash } as unknown as Env);
    expect(textOf(t.root)).toContain("rbac.accessNamespaces");
    click(t.root, "data-vp-copy");
    await Promise.resolve();
    await Promise.resolve();
    expect(writeText).toHaveBeenCalledWith(expect.stringContaining("team-a"));
    expect(flash).toHaveBeenCalledWith("Copied Helm values snippet.", "ok");
    expect(textOf(t.root)).toContain("Copied");
    t.dispose();
  });

  it("copies nothing from a button that outlived the refusal it was about", () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    const [shown, setShown] = createSignal<ViewProblemInfo>(problem);
    const t = mount(ViewProblem, {
      me: admin,
      get problem() {
        return shown();
      },
    });
    const late = findAll(t.root, "button").find((n) => n.props["data-vp-copy"] !== undefined)!.props.onClick;
    setShown({ kind: "error", title: "gone" } as ViewProblemInfo);
    late({});
    expect(writeText).not.toHaveBeenCalled();
    t.dispose();
  });

  it("says when the clipboard refuses, and stays quiet where there is no clipboard", async () => {
    const onFlash = vi.fn();
    vi.stubGlobal("navigator", { clipboard: { writeText: vi.fn().mockRejectedValue(new Error("no")) } });
    const t = mount(ViewProblem, { problem, me: admin, onFlash });
    click(t.root, "data-vp-copy");
    await Promise.resolve();
    await Promise.resolve();
    expect(onFlash).toHaveBeenCalledWith(expect.stringContaining("Ctrl-C"), "warn");
    onFlash.mockClear();
    vi.stubGlobal("navigator", {});
    click(t.root, "data-vp-copy");
    await Promise.resolve();
    expect(onFlash).not.toHaveBeenCalled();
    t.dispose();
  });

  it("asks an admin's help when the account cannot change the cluster, naming the remote case", () => {
    const viewer = { ...admin, superAdmin: false, adminClusters: [] } as unknown as Me;
    const local = mount(ViewProblem, { problem, me: viewer });
    expect(textOf(local.root)).toContain("Ask a k9w admin to allow namespace team-a");
    local.dispose();
    const remote = mount(ViewProblem, { problem, me: { ...viewer, clusterId: "prod" } });
    expect(textOf(remote.root)).toContain("RBAC manifest to allow namespace team-a");
    remote.dispose();
    const remoteAdmin = mount(ViewProblem, { problem, me: { ...admin, clusterId: "prod" } });
    expect(textOf(remoteAdmin.root)).toContain("k9w can impersonate k9w:ns:team-a:viewer");
    remoteAdmin.dispose();
  });

  it("writes the snippet from the person's own namespaces when the server lists none", () => {
    const me = { username: "root", mode: "local", superAdmin: true, access: { namespaces: ["team-b"] } } as unknown as Me;
    const t = mount(ViewProblem, { problem, me });
    expect(textOf(t.root)).toContain("accessNamespaces: [team-a, team-b]");
    t.dispose();
  });

  it("offers retry with its key and the way back, and says it is retrying", () => {
    const onRetry = vi.fn();
    const t = mount(ViewProblem, {
      problem: { kind: "timeout", title: "slow", detail: "no answer", retrying: true } as ViewProblemInfo,
      onRetry,
      retryKey: true,
      backHint: true,
    });
    const text = textOf(t.root);
    expect(text).toContain("no answer");
    expect(text).toContain("Retrying automatically");
    expect(text).toContain("(r)");
    expect(text).toContain("to go back");
    click(t.root, "title");
    expect(onRetry).toHaveBeenCalledTimes(1);
    t.dispose();
  });
});

describe("ViewWaiting and StaleBanner", () => {
  it("counts the seconds once the wait is slow, and keeps still for reduced motion", () => {
    vi.stubGlobal("matchMedia", () => ({ matches: true }));
    const t = mount(ViewWaiting, { slow: true, elapsed: 7, skeleton: true });
    expect(textOf(t.root)).toContain("Waiting for the API server… (7s)");
    expect(textOf(t.root)).toContain("…");
    t.dispose();
    const u = mount(ViewWaiting, { slow: false, elapsed: 0 });
    expect(textOf(u.root)).toContain("loading");
    u.dispose();
  });

  it("turns the spinner while it waits", async () => {
    vi.useFakeTimers();
    vi.stubGlobal("matchMedia", () => ({ matches: false }));
    const t = mount(ViewWaiting, { slow: false, elapsed: 0, label: "Loading…" });
    const before = textOf(t.root);
    await vi.advanceTimersByTimeAsync(130);
    expect(textOf(t.root)).not.toBe(before);
    t.dispose();
  });

  it("shows the age of stale data and retries on demand", () => {
    const onRetry = vi.fn();
    const t = mount(StaleBanner, { message: "watch lost", ageSec: 12, onRetry, retryKey: false });
    expect(textOf(t.root)).toContain("stale · retrying");
    expect(textOf(t.root)).toContain("12s");
    const b = findAll(t.root, "button")[0]!;
    b.props.onMouseDown({ preventDefault() {} });
    b.props.onClick({});
    expect(onRetry).toHaveBeenCalledTimes(1);
    t.dispose();
    const u = mount(StaleBanner, { message: "read failed", retrying: false, ageSec: 0 });
    expect(textOf(u.root)).not.toContain("retrying");
    expect(textOf(u.root)).not.toContain("0s");
    expect(findAll(u.root, "button")).toHaveLength(0);
    u.dispose();
  });
});
