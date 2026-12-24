import { createSignal } from "solid-js";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { AdminSection } from "../admin";
import type { Binding } from "../keys";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { AdminView } from "./AdminView";
import { EnvCtx, type Env, type ViewHandle } from "./env";

const h = vi.hoisted(() => ({
  store: {
    reload: vi.fn(() => Promise.resolve()),
    confirm: vi.fn(() => Promise.resolve()),
    state: vi.fn(() => null as { pending?: boolean } | null),
    readOnly: vi.fn(() => false),
  },
  childAct: vi.fn(),
  aiDispose: vi.fn(),
  lazyLoaderCount: 0,
}));

vi.mock("./settingsStore", () => ({
  createSettingsStore: () => h.store,
}));

vi.mock("../components/Frame", () => ({
  Frame: (p: any) => [createNode("frame"), p.children],
  Banner: (p: any) => [createNode("banner", p.level), p.children],
}));

vi.mock("../components/Splitter", () => ({
  Splitter: () => createNode("splitter"),
}));

vi.mock("../ai/admin/AdminAI", () => ({ default: () => null }));
vi.mock("./backup/BackupSection", () => ({ default: () => null }));

vi.mock("../components/Lazy", () => ({
  lazyView: (loader: () => Promise<unknown>, title: string) => {
    h.lazyLoaderCount++;
    void loader();
    return (props: any) => {
      if (props.keep) props.keep.dispose = h.aiDispose;
      const env = useEnvMock();
      env?.setView({ ctxs: ["global", "table"], helpTitle: title, act: h.childAct });
      return createNode("lazy", title);
    };
  },
}));

let currentInnerEnv: Env | null = null;
function useEnvMock() {
  return currentInnerEnv;
}

function makeSection(name: string, withHandle = true) {
  return () => {
    const env = (AdminView as any)._unused ? null : null;
    void env;
    return createComponent(
      (() => {
        const e = useEnvDirect();
        if (withHandle) {
          e.setView({
            ctxs: ["global", "table"],
            labels: { select: "Open" },
            infos: { select: "Open row" },
            helpTitle: name,
            act: h.childAct,
            filter: { value: () => "", set: () => {}, label: "Filter" },
            hidden: ["delete"],
          });
        } else {
          e.setView(null);
        }
        return createNode("section-stub", name);
      }) as any,
      {},
    );
  };
}

import { useEnv as useEnvDirect } from "./env";

vi.mock("./UsersView", () => ({ UsersView: () => makeSection("Users")() }));
vi.mock("./AuditView", () => ({ AuditView: () => makeSection("Audit")() }));
vi.mock("./ClustersView", () => ({ ClustersView: () => makeSection("Clusters")() }));
vi.mock("./StatsView", () => ({ StatsSection: () => makeSection("Stats", false)() }));
vi.mock("./SettingsView", () => ({
  PendingBanner: () => createNode("pending-banner"),
  SettingsOverlays: () => createNode("settings-overlays"),
  SettingsSection: (p: { section: string }) => makeSection(`Settings:${p.section}`)(),
}));

function setup(opts: { me: any; initialSection?: AdminSection }) {
  const [section, setSection] = createSignal<AdminSection>(opts.initialSection ?? "users");
  let view: ViewHandle | null = null;
  const flash = vi.fn();
  const back = vi.fn();
  const navigate = vi.fn();
  const env = {
    me: opts.me,
    router: { navigate },
    setView: (v: ViewHandle | null) => {
      view = v;
    },
    flash,
    back,
  } as unknown as Env;
  currentInnerEnv = env;
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(AdminView as any, {
            get section() {
              return section();
            },
          });
        },
      }) as any,
    root,
  );
  return { root, env, flash, back, navigate, setSection, view: () => view!, dispose };
}

beforeEach(() => {
  h.store.reload.mockClear();
  h.store.confirm.mockClear();
  h.store.state.mockReset().mockReturnValue(null);
  h.store.readOnly.mockReset().mockReturnValue(false);
  h.childAct.mockReset();
  h.aiDispose.mockReset();
  vi.stubGlobal("document", {
    querySelector: vi.fn(() => null),
  });
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("AdminView", () => {
  it("denies non-admin users in both local and dev modes", () => {
    const tLocal = setup({ me: { mode: "local", groups: [] } });
    expect(textOf(tLocal.root)).toContain("k9w:super-admin");
    tLocal.view().act({ action: "other" as any } as Binding, {} as KeyboardEvent);
    expect(tLocal.back).not.toHaveBeenCalled();
    tLocal.view().act({ action: "escape" } as Binding, {} as KeyboardEvent);
    expect(tLocal.back).toHaveBeenCalledTimes(1);
    tLocal.dispose();

    const tDev = setup({ me: { mode: "dev", groups: [] } });
    expect(textOf(tDev.root)).toContain("this server runs in dev mode (no sign-in, no accounts)");
    tDev.dispose();
  });

  it("renders all super-admin sections, handles sidebar/content focus, keys, confirm, and cleanup", async () => {
    const contentEl = { focus: vi.fn() };
    const modalExists = { value: false };
    (document.querySelector as any).mockImplementation((sel: string) => {
      if (sel === "[data-modal]") return modalExists.value ? {} : null;
      return contentEl;
    });

    const t = setup({ me: { mode: "local", groups: ["k9w:super-admin"] }, initialSection: "users" });
    expect(h.store.reload).toHaveBeenCalledTimes(1);
    expect(textOf(t.root)).toContain("Users");

    // Cycle through all 8 sections
    for (const sec of ["audit", "security", "server", "clusters", "stats", "backup", "ai"] as AdminSection[]) {
      t.setSection(sec);
    }
    expect(textOf(t.root)).toContain("AI");

    // When on stats (no child ViewHandle), helpTitle falls back to "Admin"
    t.setSection("stats");
    expect(t.view().helpTitle).toBe("Admin");
    t.setSection("users");
    expect(t.view().helpTitle).toBe("Users");

    // Content-mode delegation to child act
    const bDown = { action: "down" } as Binding;
    t.view().act(bDown, {} as KeyboardEvent);
    expect(h.childAct).toHaveBeenCalledWith(bDown, expect.anything());

    // adminSection keys: valid and out-of-range
    t.view().act({ action: "adminSection" } as Binding, { key: "2" } as KeyboardEvent);
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: "_", resource: "admin", name: "clusters" }, { replace: true });
    t.view().act({ action: "adminSection" } as Binding, { key: "1" } as KeyboardEvent); // same section -> no-op
    t.view().act({ action: "adminSection" } as Binding, { key: "0" } as KeyboardEvent); // out of range -> no-op

    // adminConfirm: nothing pending, readOnly, and pending
    t.view().act({ action: "adminConfirm" } as Binding, {} as KeyboardEvent);
    expect(t.flash).toHaveBeenLastCalledWith("nothing is waiting for a confirmation", "warn");

    h.store.readOnly.mockReturnValueOnce(true);
    t.view().act({ action: "adminConfirm" } as Binding, {} as KeyboardEvent);
    expect(t.flash).toHaveBeenLastCalledWith("the settings come from the Helm chart: nothing to confirm", "warn");

    h.store.state.mockReturnValueOnce({ pending: true });
    t.view().act({ action: "adminConfirm" } as Binding, {} as KeyboardEvent);
    expect(h.store.confirm).toHaveBeenCalledTimes(1);

    // Sidebar focus via onFocusIn + adminFocus + panes
    const adminDiv = findAll(t.root, "div").find((d) => d.props.class === "admin")!;
    const sideList = findAll(t.root, "ul")[0]!;
    const sideFocus = vi.spyOn(sideList, "focus");

    expect(t.view().panes!.current()).toBe(1);
    t.view().panes!.go(0);
    await Promise.resolve();
    expect(sideFocus).toHaveBeenCalled();

    // adminFocus from content -> focuses side; with modal open skips side focus
    modalExists.value = true;
    t.view().act({ action: "adminFocus" } as Binding, {} as KeyboardEvent);
    await Promise.resolve();
    modalExists.value = false;

    // Focus enters sidebar
    adminDiv.props.onFocusIn({ target: { closest: () => ({}) } });
    expect(t.view().panes!.current()).toBe(0);
    expect(t.view().helpTitle).toBe("Admin");
    expect(t.view().labels).toEqual({ select: "Open" });

    // Sidebar navigation keys: down, up, pageDown, bottom, pageUp, top, select, adminFocus, escape, unknown
    t.view().act({ action: "down" } as Binding, {} as KeyboardEvent);
    t.view().act({ action: "up" } as Binding, {} as KeyboardEvent);
    t.view().act({ action: "pageDown" } as Binding, {} as KeyboardEvent);
    t.view().act({ action: "bottom" } as Binding, {} as KeyboardEvent);
    t.view().act({ action: "pageUp" } as Binding, {} as KeyboardEvent);
    t.view().act({ action: "top" } as Binding, {} as KeyboardEvent);
    t.view().act({ action: "select" } as Binding, {} as KeyboardEvent);
    t.view().act({ action: "adminFocus" } as Binding, {} as KeyboardEvent);
    t.view().act({ action: "escape" } as Binding, {} as KeyboardEvent);
    t.view().act({ action: "other" as any } as Binding, {} as KeyboardEvent);
    t.view().panes!.go(1);
    await Promise.resolve();
    expect(contentEl.focus).toHaveBeenCalled();
    expect(t.back).toHaveBeenCalledTimes(1);

    // Click sidebar item
    const items = findAll(t.root, "li");
    items[1]!.props.onClick();
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: "_", resource: "admin", name: "clusters" }, { replace: true });

    // Focus returns to content
    adminDiv.props.onFocusIn({ target: { closest: () => null } });
    expect(t.view().panes!.current()).toBe(1);

    t.dispose();
    expect(h.aiDispose).toHaveBeenCalledTimes(1);
  });

  it("shows Hidden banner for cluster-admin on super-admin-only sections and skips store.reload", () => {
    const t = setup({ me: { mode: "local", groups: [], clusterAdmin: true, adminClusters: ["c1"] }, initialSection: "security" });
    expect(h.store.reload).not.toHaveBeenCalled();
    expect(textOf(t.root)).toContain("this section is for members of k9w:super-admin");
    // Enter opens things elsewhere: it must not leave this page.
    t.view().act({ action: "escape" } as Binding, { key: "Enter" } as KeyboardEvent);
    expect(t.back).not.toHaveBeenCalled();
    t.view().act({ action: "escape" } as Binding, { key: "Escape" } as KeyboardEvent);
    expect(t.back).toHaveBeenCalledTimes(1);
    // Invoke child Hidden act (no-op)
    t.view().act({ action: "down" } as Binding, {} as KeyboardEvent);
    t.dispose();
  });
});
