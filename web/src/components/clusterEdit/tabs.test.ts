// The tabs of the Edit cluster modal, each rendered over a real store.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Component } from "solid-js";
import type { AccessCheckResult, AdminCluster, ClusterAIView, ClusterDebugView, MetricsView, SizingSwitch } from "../../api";
import type { TrafficAdmin } from "../../traffic";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../../test/renderer";
import { AccessTab, removedGroupFromHelmTitle } from "./AccessTab";
import { DebugTab } from "./DebugTab";
import { GeneralTab } from "./GeneralTab";
import { MetricsTab } from "./MetricsTab";
import { createClusterEditStore, type ClusterEditStore } from "./store";
import type { ClusterEditModalProps } from "./types";

const h = vi.hoisted(() => ({
  clearShadowed: vi.fn(async (_c: string) => {}),
  selects: [] as any[],
  combos: [] as any[],
}));
vi.mock("../../api", async (orig) => ({
  ...(await orig<typeof import("../../api")>()),
  listUsers: async () => ({ users: [{ username: "alice" }] }),
  listGroups: async () => ({ groups: [{ name: "team-a" }] }),
  getNamespaces: async () => ["dev", "ops"],
  clearClusterShadowed: (c: string) => h.clearShadowed(c),
}));
vi.mock("../../auth/stepup", () => ({ withStepUp: <T>(fn: () => Promise<T>) => fn() }));
vi.mock("../Select", () => ({
  usePopup: () => () => {},
  Select: (p: any) => {
    void [p.value, p.options, p.disabled, p.title, p["aria-invalid"]];
    h.selects.push(p);
    return createNode("select");
  },
  Combobox: (p: any) => {
    void [p.value, p.options, p.placeholder, p.disabled, p.title, p["aria-invalid"]];
    h.combos.push(p);
    return createNode("combobox");
  },
}));
vi.mock("../RbacDialog", () => ({ RbacBody: () => createNode("rbac-body") }));

const remote: AdminCluster = {
  id: "prod",
  displayName: "Production",
  server: "https://prod:6443",
  authKind: "token",
  primary: false,
  status: "ok",
  mode: "impersonation",
  access: [{ subject: "group", name: "k9w:super-admin", role: "admin", namespaces: [] }],
};
const primary: AdminCluster = { ...remote, id: "default", primary: true };

const flush = () => new Promise<void>((r) => setTimeout(r, 0));
const disposers: (() => void)[] = [];
const byId = new Map<string, any>();

beforeEach(() => {
  vi.clearAllMocks();
  h.selects.length = 0;
  h.combos.length = 0;
  byId.clear();
  vi.stubGlobal("document", { querySelectorAll: () => [], getElementById: (id: string) => byId.get(id) ?? null });
});
afterEach(() => {
  disposers.splice(0).forEach((d) => d());
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

function mount(Tab: Component<{ store: ClusterEditStore }>, over: Partial<ClusterEditModalProps> = {}) {
  const props: ClusterEditModalProps = {
    cluster: remote,
    writable: true,
    onTestCluster: vi.fn(async () => ({ ok: true }) as never),
    onSaveGeneral: vi.fn(async () => null),
    onSavePrimary: vi.fn(),
    onSaveAccess: vi.fn(async () => ({})),
    onSaveLook: vi.fn(async () => null),
    onLoadMetrics: vi.fn(async () => ({ cluster: "prod", source: "none", writable: true }) as MetricsView),
    onSaveMetrics: vi.fn(async () => null),
    onTestMetrics: vi.fn(async () => ({ ok: true, tookMs: 1 }) as never),
    onClearMetrics: vi.fn(async () => null),
    onLoadSizing: vi.fn(async () => ({ enabled: false, enabledSource: "deployment" as const, deploymentEnabled: false, writable: true })),
    onSaveSizing: vi.fn(async (enabled: boolean) => ({ enabled })),
    onMarkRbacApplied: vi.fn(async () => true),
    onSaved: vi.fn(),
    onFlash: vi.fn(),
    onClose: vi.fn(),
    ...over,
  };
  const root = createNode("root");
  let store!: ClusterEditStore;
  disposers.push(
    render(
      () => {
        store = createClusterEditStore(props);
        return createComponent(Tab as any, { store }) as any;
      },
      root,
    ),
  );
  const all = (tag: string) => findAll(root, tag);
  const nodes = (n: Node = root): Node[] => [n, ...n.kids.flatMap(nodes)];
  const where = (key: string, value?: unknown) => nodes().filter((n) => key in n.props && (value === undefined || n.props[key] === value));
  const button = (label: string) => all("button").find((b) => textOf(b).includes(label));
  return { root, props, store, all, where, button, text: () => textOf(root) };
}

const key = (k: string, extra: Record<string, unknown> = {}) => ({
  key: k,
  ctrlKey: false,
  metaKey: false,
  altKey: false,
  target: { tagName: "DIV" },
  preventDefault: vi.fn(),
  stopPropagation: vi.fn(),
  ...extra,
});

describe("Access tab", () => {
  const rows: AdminCluster["access"] = [{ subject: "user", name: "bo", role: "viewer", namespaces: ["dev", "gone"] }];

  async function checked(cluster: AdminCluster, items: unknown[], over: Partial<ClusterEditModalProps> = {}) {
    const m = mount(AccessTab, { cluster, onCheckAccess: vi.fn(async () => ({ items }) as AccessCheckResult), ...over });
    m.store.ensureAccessHints();
    await flush();
    return m;
  }
  const item = (namespace: string, status: string, role = "viewer", message?: string) => ({ namespace, role, status, message });
  const chipTitles = (m: ReturnType<typeof mount>) => m.where("data-ac-status").map((n) => n.props.title);

  it("explains a namespace that cannot be impersonated, per kind of cluster", async () => {
    const access = [{ subject: "user" as const, name: "bo", role: "viewer" as const, namespaces: ["dev"] }];
    const items = [item("dev", "impersonation_not_allowed")];
    const far = await checked({ ...remote, access }, items);
    expect(chipTitles(far)).toEqual(["dev: impersonation not allowed — apply the RBAC YAML below"]);
    const near = await checked({ ...primary, access, accessNamespaces: ["dev"] }, items);
    expect(chipTitles(near)).toEqual(["dev: not allowed by Helm (rbac.accessNamespaces)"]);
    expect(near.where("aria-label", "not allowed by Helm (rbac.accessNamespaces)")).toHaveLength(1);
  });

  it("shows an unverified namespace with and without the server's reason", async () => {
    const access = [{ subject: "user" as const, name: "bo", role: "viewer" as const, namespaces: ["dev", "ops"] }];
    const m = await checked({ ...remote, access }, [item("dev", "unknown", "viewer", "timed out"), item("ops", "unknown")]);
    expect(chipTitles(m)).toEqual(["dev (viewer): unknown — timed out", "ops (viewer): unknown"]);
    expect(textOf(m.where("data-ac-check-unknown")[0]!)).toContain("dev (viewer): timed out; ops (viewer).");
  });

  it("opens the RBAC YAML from the impersonation warning", async () => {
    const access = [{ subject: "user" as const, name: "bo", role: "viewer" as const, namespaces: ["dev"] }];
    const m = await checked({ ...remote, access }, [item("dev", "impersonation_not_allowed")]);
    expect(m.store.rbacOpen()).toBe(false);
    m.button("Open RBAC YAML")!.props.onClick();
    expect(m.store.rbacOpen()).toBe(true);
  });

  it("warns that admin bindings are applied by hand even where Helm can bind the others", async () => {
    const access = [
      { subject: "user" as const, name: "bo", role: "viewer" as const, namespaces: ["dev"] },
      { subject: "user" as const, name: "al", role: "admin" as const, namespaces: ["ops"] },
    ];
    const m = await checked({ ...primary, access, accessNamespaces: ["dev", "ops"] }, [
      item("dev", "no_binding", "viewer"),
      item("ops", "no_binding", "admin"),
    ]);
    const note = textOf(m.where("data-ac-no-binding")[0]!);
    expect(note).toContain("Set rbac.accessBindings: true in Helm");
    expect(note).toContain("Admin RoleBindings must be applied manually");
  });

  it("marks a row for a group Helm no longer allows and leaves it delete-only", () => {
    const m = mount(AccessTab, {
      cluster: { ...primary, staleGroups: ["old"], access: [{ subject: "group", name: "old", role: "viewer", namespaces: ["dev"] }] },
    });
    const mark = m.where("data-ac-group-status", "removed_from_helm")[0]!;
    expect(mark.props.title).toBe(removedGroupFromHelmTitle("old"));
    expect(m.where("aria-label", "edit row 2")).toHaveLength(0);
    expect(m.all("fieldset")[1]!.props.title).toContain("no longer in auth.groups");
  });

  it("flags a saved namespace outside the Helm list", () => {
    const m = mount(AccessTab, { cluster: { ...primary, accessNamespaces: ["dev"], access: rows } });
    const gone = m.where("data-ac-status", "removed_from_helm");
    expect(gone.map((n) => n.props.title)[0]).toContain("gone is not (or no longer) in rbac.accessNamespaces");
  });

  it("flags a namespace typed into a row when Helm does not list it", () => {
    const m = mount(AccessTab, { cluster: { ...primary, accessNamespaces: ["dev"] } });
    m.store.acAddRow();
    m.store.acPatch(1, { name: "bo", namespaces: ["zzz"], none: false });
    const chip = m.where("title", "zzz is not (or no longer) in rbac.accessNamespaces in Helm, so the users of this row cannot see namespace zzz. Add it in Helm and run helm upgrade, or remove it here.");
    expect(chip).toHaveLength(1);
  });

  it("removes the last namespace with Backspace on an empty input only", () => {
    const m = mount(AccessTab);
    m.store.acAddRow();
    m.store.acPatch(1, { name: "bo", namespaces: ["a", "b"], none: false });
    const input = h.combos.filter((c) => c["aria-label"] === "row 2 add namespace").at(-1)!;
    input.onKeyDown(key("Backspace"));
    expect(m.store.acRows()[1]!.namespaces).toEqual(["a"]);
    input.onKeyDown(key("x"));
    input.onKeyDown(key("Enter"));
    m.store.acPatch(1, { draft: "c" });
    input.onKeyDown(key("Backspace"));
    expect(m.store.acRows()[1]!.namespaces).toEqual(["a"]);
  });

  it("says what a shared identity's kubeconfig can back", () => {
    const ceiling = { known: true, wide: "none", identity: "robot", namespaces: [{ name: "dev", max: "editor" }], hidden: 2 };
    const m = mount(AccessTab, { cluster: { ...remote, mode: "shared", ceiling: ceiling as never } });
    expect(m.text()).toContain("The kubeconfig (robot) can back no role on all namespaces; editor in dev; 2 namespace(s) it cannot read are hidden.");
    const unknown = mount(AccessTab, { cluster: { ...remote, mode: "shared", ceiling: { known: false, error: "denied" } as never } });
    expect(unknown.text()).toContain("rights are not known (denied)");
    const bare = mount(AccessTab, { cluster: { ...remote, mode: "shared", ceiling: { known: true, wide: "editor", namespaces: [], hidden: 0 } as never } });
    expect(bare.text()).toContain("The kubeconfig can back editor on all namespaces.");
  });

  describe("copying Helm snippets", () => {
    const cluster: AdminCluster = { ...primary, accessNamespaces: ["dev"], access: rows };
    const picker = (m: ReturnType<typeof mount>) => m.where("data-ac-picker-copy")[0]!;
    const missing = (m: ReturnType<typeof mount>) => m.where("data-ac-ns-copy")[0]!;
    function both() {
      const m = mount(AccessTab, { cluster });
      m.store.acAddRow();
      m.store.acPatch(1, { name: "al", draft: "zzz" });
      return m;
    }

    it("confirms a copy for two seconds", async () => {
      vi.useFakeTimers();
      const writeText = vi.fn(async () => {});
      vi.stubGlobal("navigator", { clipboard: { writeText } });
      const m = both();
      for (const b of [picker(m), missing(m)]) {
        b.props.onClick();
        await vi.advanceTimersByTimeAsync(0);
        expect(textOf(b)).toContain("Copied");
        await vi.advanceTimersByTimeAsync(2000);
        expect(textOf(b)).not.toContain("Copied");
      }
      expect(writeText).toHaveBeenNthCalledWith(1, m.store.acPickerSnippet());
      expect(writeText).toHaveBeenNthCalledWith(2, m.store.acMissingSnippet());
      expect(m.props.onFlash).toHaveBeenCalledWith("Copied Helm values snippet.", "ok");
    });

    it("tells the reader to copy by hand when the clipboard refuses", async () => {
      vi.stubGlobal("navigator", { clipboard: { writeText: () => Promise.reject(new Error("denied")) } });
      const m = both();
      picker(m).props.onClick();
      missing(m).props.onClick();
      await flush();
      expect(vi.mocked(m.props.onFlash!).mock.calls.filter((c) => c[1] === "warn")).toHaveLength(2);
    });

    it("does nothing without a clipboard", async () => {
      vi.stubGlobal("navigator", {});
      const m = both();
      picker(m).props.onClick();
      missing(m).props.onClick();
      await flush();
      expect(m.props.onFlash).not.toHaveBeenCalled();
      vi.stubGlobal("navigator", undefined);
      picker(m).props.onClick();
      missing(m).props.onClick();
      expect(m.props.onFlash).not.toHaveBeenCalled();
    });

    it("copies nothing once no namespace is missing any more", () => {
      const writeText = vi.fn(async () => {});
      vi.stubGlobal("navigator", { clipboard: { writeText } });
      const m = mount(AccessTab, { cluster });
      const copy = missing(m).props.onClick;
      m.store.acRemove(1);
      expect(m.store.acMissingSnippet()).toBe("");
      copy();
      expect(writeText).not.toHaveBeenCalled();
    });
  });
});

describe("Debug tab", () => {
  const view = (over: Partial<ClusterDebugView> = {}): ClusterDebugView => ({
    enabled: true,
    nodeEnabled: true,
    nodeNamespace: "ops",
    source: "default",
    execEnabled: true,
    globalEnabled: true,
    writable: true,
    canEdit: true,
    ...over,
  });
  async function debug(v: ClusterDebugView, over: Partial<ClusterEditModalProps> = {}) {
    const m = mount(DebugTab, { onLoadDebug: vi.fn(async () => v), ...over });
    m.store.ensureDebug();
    await flush();
    const list = () => m.where("aria-label", "Debug settings")[0]!;
    const press = (k: string, extra: Record<string, unknown> = {}) => {
      const e = key(k, extra);
      list().props.onKeyDown(e);
      return e;
    };
    const selected = () => String(list().props["aria-activedescendant"]).replace("cdbg-row-", "");
    const rowOf = (id: string) => m.where("id", `cdbg-row-${id}`)[0]!;
    return { ...m, list, press, selected, rowOf };
  }

  it("moves with j and k, stopping at both ends and scrolling the row into view", async () => {
    const scrollIntoView = vi.fn();
    for (const id of ["enabled", "node", "ns"]) byId.set(`cdbg-row-${id}`, { scrollIntoView });
    const m = await debug(view());
    m.press("j");
    m.press("ArrowDown");
    m.press("j");
    expect(m.selected()).toBe("ns");
    expect(textOf(m.rowOf("ns"))).toContain("▶");
    m.press("k");
    expect(m.selected()).toBe("node");
    m.press("ArrowUp");
    m.press("k");
    expect(m.selected()).toBe("enabled");
    expect(scrollIntoView).toHaveBeenCalledTimes(6);
  });

  it("leaves modified keys alone and Escape returns from a field to the list", async () => {
    const m = await debug(view());
    expect(m.press("j", { ctrlKey: true }).preventDefault).not.toHaveBeenCalled();
    const focus = vi.spyOn(m.list(), "focus");
    const input = { tagName: "INPUT", type: "text" };
    m.press("j", { target: input });
    expect(m.selected()).toBe("enabled");
    expect(focus).not.toHaveBeenCalled();
    expect(m.press("Escape", { target: input }).preventDefault).toHaveBeenCalled();
    expect(focus).toHaveBeenCalled();
    expect(m.press("x").preventDefault).not.toHaveBeenCalled();
  });

  it("toggles the selected row with Enter and Space, and focuses the namespace field", async () => {
    const focus = vi.fn();
    byId.set("cdbg-node-ns", { focus });
    const m = await debug(view());
    m.rowOf("ns").props.onClick();
    m.press("Enter");
    expect(focus).toHaveBeenCalled();
    m.rowOf("node").props.onClick();
    m.press(" ");
    expect(m.store.debugNodeEnabled()).toBe(false);
    m.rowOf("enabled").props.onClick();
    expect(m.press("Enter", { target: { tagName: "SPAN", closest: (s: string) => (s === "button" ? {} : null) } }).preventDefault).not.toHaveBeenCalled();
    m.press("Enter");
    expect(m.store.debugEnabled()).toBe(false);
  });

  it("changes nothing with Enter while a reset is staged", async () => {
    const m = await debug(view({ source: "web" }));
    m.button("Reset to file")!.props.onClick();
    expect(m.text()).toContain("will revert to default on Save");
    expect(m.press("Enter").preventDefault).not.toHaveBeenCalled();
    m.button("Undo reset")!.props.onClick();
    expect(m.text()).not.toContain("will revert");
  });

  it("says which flag or Helm value sets a locked row, and where the values come from", async () => {
    const helm = view({ source: "deployment", helmFields: ["enabled"] });
    const local = await debug(helm);
    expect(local.text()).toContain("Source: from deployment flags (--debug-clusters).");
    local.press("Enter");
    expect(local.props.onFlash).toHaveBeenCalledWith("set by --debug-clusters: change the flag and restart k9w", "warn");
    const chart = await debug(helm, { inCluster: true });
    expect(chart.text()).toContain("from Helm values (debug.clusters.prod)");
    chart.press("Enter");
    expect(chart.props.onFlash).toHaveBeenCalledWith("set by Helm: change it with helm upgrade --set debug.clusters.prod.enabled", "warn");
    expect(chart.store.debugEnabled()).toBe(true);
  });

  it("badges a console value over a Helm one as an override", async () => {
    const m = await debug(view({ source: "web", helmFields: ["enabled"] }), { inCluster: true });
    const badge = m.where("data-debug-source")[0]!;
    expect(badge.props["data-state"] ?? textOf(badge)).toContain("override");
  });

  it("shows what was there before for each edited row", async () => {
    const m = await debug(view({ enabled: false, nodeEnabled: false, nodeNamespace: "ops" }));
    m.store.onDebugEnabledChange(true);
    expect(textOf(m.rowOf("enabled"))).toContain("was off");
    m.store.onDebugNodeEnabledChange(true);
    expect(textOf(m.rowOf("node"))).toContain("was off");
    h.combos.at(-1)!.onPick("kube-ops");
    expect(textOf(m.rowOf("ns"))).toContain("was ops");

    const on = await debug(view());
    on.store.onDebugEnabledChange(false);
    expect(textOf(on.rowOf("enabled"))).toContain("was on");
    on.store.onDebugEnabledChange(true);
    on.store.onDebugNodeEnabledChange(false);
    expect(textOf(on.rowOf("node"))).toContain("was on");
  });

  it("shows the load error and the chart's warning", async () => {
    const bad = await debug(view(), { onLoadDebug: vi.fn(() => Promise.reject(new Error("500 broken"))) }).catch(() => null);
    expect(bad!.text()).toContain("broken");
    const warned = await debug(view({ helmWarning: "installed without debug" }));
    expect(textOf(warned.where("data-debug-helm-warn")[0]!)).toBe("installed without debug");
  });

  it("reports a passed test and marks a warning check", async () => {
    const onTestDebug = vi.fn(async () => ({
      cluster: "prod",
      nodeNamespace: "ops",
      ok: true,
      checks: [{ id: "pod_security", label: "PSA", status: "warn" as const, message: "audit only" }],
    }));
    const m = await debug(view(), { onTestDebug });
    await m.store.runDebugTest();
    expect(m.text()).toContain('All checks passed for namespace "ops".');
    expect(textOf(m.where("data-debug-check", "pod_security")[0]!)).toContain("!");
  });
});

describe("Metrics source tab", () => {
  const override = (over: Partial<MetricsView> = {}): MetricsView => ({
    cluster: "prod",
    source: "override",
    override: { url: "http://vm:8428", authType: "bearer", secret: "set", insecureSkipTLSVerify: false },
    default: { url: "http://dep:9090", authType: "none", allowRawPromQL: true },
    writable: true,
    ...over,
  });
  async function metrics(v: MetricsView, over: Partial<ClusterEditModalProps> = {}) {
    const m = mount(MetricsTab, { onLoadMetrics: vi.fn(async () => v), ...over });
    m.store.ensureMetrics();
    await flush();
    return m;
  }

  it("words the override and its removal by how k9w is installed", async () => {
    for (const [inCluster, reset, words] of [
      [true, "Reset to Helm", ["Helm values are not in use", "enabled by Helm", "will revert to Helm on Save", "fall back to Helm values"]],
      [false, "Reset to file", ["The config file is not in use", "enabled by the config file", "will revert to file on Save", "fall back to the config file"]],
    ] as const) {
      const m = await metrics(override(), { inCluster });
      const revert = m.button(reset)!;
      expect(revert.props.title).toContain(inCluster ? "Helm values" : "config file");
      expect(m.text()).toContain(words[0]);
      expect(m.text()).toContain(words[1]);
      revert.props.onClick();
      expect(m.text()).toContain(words[2]);
      expect(m.text()).toContain(words[3]);
      m.button("Undo remove")!.props.onClick();
      expect(m.text()).not.toContain(words[2]);
    }
  });

  it("warns that a broken stored override pauses the queries", async () => {
    const m = await metrics(override({ override: { url: "http://vm", authType: "none", problem: "secret cannot be opened", insecureSkipTLSVerify: false } }));
    expect(textOf(m.where("data-metrics-override-problem")[0]!)).toContain("secret cannot be opened. Metrics queries are paused");
  });

  it("asks for the secret again once the address changes", async () => {
    const m = await metrics(override());
    expect(m.where("aria-label", "metrics secret is set")).toHaveLength(1);
    m.store.setMetric("url", "http://other:8428");
    expect(m.where("aria-label", "metrics secret is set")).toHaveLength(0);
    expect(m.where("id", "ms-secret")[0]!.props.placeholder).toBe("set: leave empty to keep it");
  });

  it("asks for a new secret with no hint when nothing is stored", async () => {
    const m = await metrics({ cluster: "prod", source: "none", writable: true });
    m.store.setMetric("authType", "bearer");
    expect(m.where("id", "ms-secret")[0]!.props.placeholder).toBe("");
  });

  it("asks to type again a secret the deployment set", async () => {
    const m = await metrics(override({ source: "default", override: undefined, default: { url: "http://dep", authType: "bearer" } }));
    expect(m.where("id", "ms-secret")[0]!.props.placeholder).toBe("set by the deployment; type it again to save here");
  });
});

describe("General tab", () => {
  const info = (source: string) => ({ key: "kubeconfig", value: "/k", source }) as never;

  it("says where the primary kubeconfig path comes from", () => {
    for (const [source, words] of [
      ["default", "from the default"],
      ["helm", "from Helm values"],
      ["env", "from the environment"],
      ["flag", "from a flag"],
      ["web", "from this page"],
    ]) {
      const m = mount(GeneralTab, { cluster: primary, kubeconfig: info(source!) });
      expect(m.text()).toContain(`(${words})`);
    }
    const none = mount(GeneralTab, { cluster: primary });
    expect(none.text()).toContain("path on the machine k9w runs on ()");
  });

  it("names the primary's server, or in-cluster, to a restricted admin", () => {
    expect(mount(GeneralTab, { cluster: primary, restricted: true }).text()).toContain("connects to https://prod:6443");
    expect(mount(GeneralTab, { cluster: { ...primary, server: "" }, restricted: true }).text()).toContain("connects to in-cluster");
  });

  it("shows a managed primary's kubeconfig without a context", () => {
    const m = mount(GeneralTab, { cluster: primary, managed: true, kubeconfig: info("helm") });
    expect(m.text()).toContain("Connection: kubeconfig /k.");
  });

  describe("a stale console record shadowed by Helm", () => {
    const cluster: AdminCluster = { ...remote, managed: true, shadowedConsoleState: true };

    it("clears it once, and hides the warning", async () => {
      let done = () => {};
      h.clearShadowed.mockImplementationOnce(() => new Promise<void>((r) => (done = r)));
      const m = mount(GeneralTab, { cluster });
      const b = m.button("Clear")!;
      b.props.onClick();
      b.props.onClick();
      expect(textOf(b)).toContain("Clearing…");
      done();
      await flush();
      expect(h.clearShadowed).toHaveBeenCalledTimes(1);
      expect(m.where("data-shadowed-cluster")).toHaveLength(0);
    });

    it("shows why it could not", async () => {
      for (const [thrown, shown] of [
        [new Error("denied"), "denied"],
        ["plain", "plain"],
      ] as const) {
        h.clearShadowed.mockRejectedValueOnce(thrown);
        const m = mount(GeneralTab, { cluster });
        m.button("Clear")!.props.onClick();
        await flush();
        expect(textOf(m.where("data-shadowed-cluster")[0]!)).toContain(shown);
      }
    });
  });

  it("offers Production as the name placeholder while there is no id", () => {
    const m = mount(GeneralTab, { cluster: { ...remote, id: "" } });
    expect(m.where("id", "cl-name")[0]!.props.placeholder).toBe("Production");
  });

  it("opens a stored kubeconfig for replacement", () => {
    const m = mount(GeneralTab, { cluster: { ...remote, fromKubeconfig: true } });
    m.where("aria-label", "edit kubeconfig")[0]!.props.onClick();
    expect(m.where("id", "cl-kc")[0]!.parent!.props.class).toBe("sec-masked-editor");
  });

  it("shows a plain textarea for a kubeconfig that is not stored yet", () => {
    const m = mount(GeneralTab, { cluster: remote });
    m.store.setGenMode("kubeconfig");
    expect(m.where("id", "cl-kc")[0]!.parent!.props.class).toBeUndefined();
  });

  describe("Right-sizing section", () => {
    async function sizing(sw: SizingSwitch, over: Partial<ClusterEditModalProps> = {}) {
      const m = mount(GeneralTab, { onLoadSizing: vi.fn(async () => sw), ...over });
      m.store.initMount();
      m.store.setGenSection("rightsizing");
      await flush();
      return m;
    }
    const web = (deploymentEnabled: boolean): SizingSwitch => ({ enabled: !deploymentEnabled, enabledSource: "web", deploymentEnabled, writable: true });

    it("resets a console value to the deployment's", async () => {
      for (const [inCluster, label, pending] of [
        [true, "Reset to Helm", "will revert to Helm on Save"],
        [false, "Reset to default", "will revert to default on Save"],
      ] as const) {
        const m = await sizing(web(false), { inCluster });
        m.button(label)!.props.onClick();
        expect(m.store.sizingEnabled()).toBe(false);
        expect(m.text()).toContain(pending);
        expect(m.button(label)).toBeUndefined();
      }
    });

    it("warns about the chart's missing role only when turning it on in a cluster", async () => {
      const off: SizingSwitch = { enabled: false, enabledSource: "deployment", deploymentEnabled: false, writable: true, helmWarning: "note from chart" };
      const m = await sizing(off, { inCluster: true });
      expect(textOf(m.where("data-rightsizing-helm-warn")[0]!)).toBe("note from chart");
      m.store.onSizingChange(true);
      expect(m.where("data-helm-rbac-warn", "rightsizing")).toHaveLength(1);
      expect(m.where("data-rightsizing-helm-warn")).toHaveLength(0);
    });
  });

  describe("Traffic map section", () => {
    const view = (over: Partial<TrafficAdmin> = {}): TrafficAdmin =>
      ({ cluster: "prod", enabled: false, enabledSource: "deployment", deploymentEnabled: false, source: "auto", sourceSource: "deployment", writable: true, ...over }) as TrafficAdmin;
    async function traffic(v: TrafficAdmin, over: Partial<ClusterEditModalProps> = {}) {
      const m = mount(GeneralTab, { onLoadTraffic: vi.fn(async () => v), onSaveTraffic: vi.fn(async () => ({})), ...over });
      m.store.initMount();
      m.store.setGenSection("traffic");
      await flush();
      return m;
    }

    it("shows why the settings could not be read, and a refused save", async () => {
      const m = await traffic(view(), { onLoadTraffic: vi.fn(() => Promise.reject(new Error("500 broken"))) });
      expect(m.text()).toContain("broken");
      const n = await traffic(view(), { onSaveTraffic: vi.fn(async () => ({ error: "refused" })) });
      n.store.onTrafficEnabledChange(true);
      await n.store.save();
      expect(n.text()).toContain("refused");
    });

    it("resets a console value to the deployment's", async () => {
      for (const [inCluster, label, pending] of [
        [true, "Reset to Helm", "will revert to Helm on Save"],
        [false, "Reset to default", "will revert to default on Save"],
      ] as const) {
        const m = await traffic(view({ enabled: true, enabledSource: "web" }), { inCluster });
        m.button(label)!.props.onClick();
        expect(m.store.trafficEnabled()).toBe(false);
        expect(m.text()).toContain(pending);
      }
    });

    it("badges a source that Helm sets and locks the choice", async () => {
      await traffic(view({ helmSource: "otel", source: "otel" } as never));
      expect(h.selects.at(-1)!.disabled).toBe(true);
    });

    it("words what was detected, and a read-only store", async () => {
      const m = await traffic(view({ writable: false, sourceSource: "web", deploymentSource: "otel", detected: { otel: true, obi: true, labels: true } } as never));
      expect(m.text()).toContain("OTel service_graph yes · OBI network flows yes · k8s labels yes");
      expect(m.text()).toContain("traffic map settings cannot be changed here");
      const none = await traffic(view({ deploymentEnabled: true, enabledSource: "web", detected: { otel: false, obi: false, labels: false, error: "no series" } } as never));
      expect(none.text()).toContain("OTel service_graph no · OBI network flows no · k8s labels missing");
      expect(none.text()).toContain("! no series");
    });
  });

  describe("AI models section", () => {
    const view: ClusterAIView = {
      cluster: "prod",
      mode: "all",
      models: [],
      aiEnabled: true,
      writable: true,
      availableModels: [
        { ref: "p/small", label: "", provider: "p" },
        { ref: "other", label: "Named", provider: "p" },
      ],
    };
    it("labels a model by its id without the provider, and scrolls to the choices", async () => {
      const m = mount(GeneralTab, { onLoadAI: vi.fn(async () => view) });
      m.store.initMount();
      m.store.setGenSection("ai");
      await flush();
      const pick = () => m.where("id", "ce-ai-selected")[0]!.props.onChange();
      pick();
      const scrollIntoView = vi.fn();
      const list = m.all("div").find((d) => d.props.class === "ce-ai-pick")!;
      (list as any).scrollIntoView = scrollIntoView;
      await flush();
      expect(m.text()).toContain("small p");
      expect(m.text()).toContain("Named p other");
      for (const [matches, behavior] of [
        [true, "auto"],
        [false, "smooth"],
      ] as const) {
        vi.stubGlobal("matchMedia", () => ({ matches }));
        pick();
        await flush();
        expect(scrollIntoView).toHaveBeenLastCalledWith({ block: "nearest", behavior });
      }
    });
  });
});
