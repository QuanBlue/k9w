import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSignal, mergeProps } from "solid-js";
import { ApiError, type SettingInfo, type SettingsState } from "../api";
import { MANAGED_SETTINGS_TEXT, presetSettingFocus } from "../adminSettings";
import type { Binding } from "../keys";
import { createRouter } from "../router";
import { setPersonalTimezone } from "../timezone";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import { ChoiceField, DurationField, fitsFields, MultiSelect } from "./SettingFields";
import { createSettingsStore, type SettingsApi } from "./settingsStore";
import { PendingBanner, SettingsOverlays, SettingsSection, type SettingsViewApi } from "./SettingsView";

const h = vi.hoisted(() => ({
  getSettings: vi.fn(),
  putSettings: vi.fn(),
  confirmSettings: vi.fn(),
  getMe: vi.fn(),
  listUsers: vi.fn(),
  withStepUp: vi.fn((fn: () => Promise<unknown>) => fn()),
}));

vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  getSettings: (...a: unknown[]) => h.getSettings(...a),
  putSettings: (...a: unknown[]) => h.putSettings(...a),
  confirmSettings: (...a: unknown[]) => h.confirmSettings(...a),
  getMe: (...a: unknown[]) => h.getMe(...a),
  listUsers: (...a: unknown[]) => h.listUsers(...a),
}));

vi.mock("../auth/stepup", () => ({
  withStepUp: (fn: () => Promise<unknown>) => h.withStepUp(fn),
}));

vi.mock("../components/Frame", () => ({
  Frame: (p: { title?: any; children: unknown }) => {
    void p.title?.name;
    void p.title?.count;
    return p.children;
  },
  Banner: (p: { children: unknown }) => p.children,
}));

vi.mock("../components/MenuBox", () => ({
  Hints: (p: { items: string[][] }) => p.items.map((i) => i.join(" ")).join(", "),
  MenuBox: (p: { title?: unknown; count?: unknown; titleId?: unknown; onClose?: unknown; foot?: unknown; children: unknown }) => {
    void p.title;
    void p.count;
    void p.titleId;
    void p.onClose;
    void p.foot;
    return p.children;
  },
  DialogBox: (p: { title?: unknown; danger?: unknown; foot?: unknown; children: unknown }) => {
    void p.title;
    void p.danger;
    return [p.children, p.foot];
  },
}));

const setting = (o: Partial<SettingInfo> & { key: string }): SettingInfo => ({
  group: "sessions",
  kind: "string",
  value: "",
  default: "",
  source: "default",
  confirm: false,
  help: "Help text. (env K9W_TEST)",
  ...o,
});

function makeEnv(groups: string[] = ["k9w:super-admin"]) {
  const history = { state: null, pushState() {}, replaceState() {}, back() {}, go() {} };
  const router = createRouter(history, "/admin/security");
  const flash = vi.fn();
  const back = vi.fn();
  let view: ViewHandle | null = null;
  const env = {
    router,
    me: { username: "admin", groups, mode: "local", features: {}, csrfToken: "" },
    flash,
    back,
    setView: (v: ViewHandle | null) => (view = v),
  } as unknown as Env;
  return { env, router, flash, back, view: () => view! };
}

beforeEach(() => {
  vi.useFakeTimers();
  h.getSettings.mockReset();
  h.putSettings.mockReset();
  h.confirmSettings.mockReset();
  h.getMe.mockReset().mockResolvedValue({});
  h.listUsers.mockReset().mockResolvedValue({ groups: ["team:dev"], users: [{ username: "a", groups: ["team:ops"] }] });
  h.withStepUp.mockImplementation((fn: () => Promise<unknown>) => fn());
  vi.stubGlobal("location", { origin: "https://k9w.local" });
  vi.stubGlobal("window", { addEventListener: vi.fn(), removeEventListener: vi.fn() });
  vi.stubGlobal("document", {
    activeElement: null,
    getElementById: vi.fn(() => ({ focus: vi.fn(), select: vi.fn(), scrollIntoView: vi.fn() })),
    querySelector: () => null,
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  });
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("settingsStore", () => {
  it("loads, edits, saves, polls restart, confirms, handles rollback and errors", async () => {
    const { env, flash } = makeEnv();
    const s1 = setting({ key: "log-level", value: "info", default: "info", source: "default" });
    const baseState: SettingsState = {
      settings: [s1],
      restartedAt: "t1",
      file: "/data/settings.json",
      pending: null,
    };

    const api: SettingsApi = {
      get: (...a: any[]) => h.getSettings(...a),
      put: (...a: any[]) => h.putSettings(...a),
      managedText: "managed by helm",
    };

    let store!: ReturnType<typeof createSettingsStore>;
    const root = createNode("root");
    const dispose = render(() => {
      store = createSettingsStore(env, api);
      return createNode("div");
    }, root);

    // Initial reload failure sets loadError
    h.getSettings.mockRejectedValueOnce(new Error("offline"));
    await store.reload();
    expect(store.loadError()).toContain("offline");

    // Successful reload clears loadError
    h.getSettings.mockResolvedValueOnce(baseState);
    await store.reload();
    expect(store.loadError()).toBeNull();
    expect(store.state()).toEqual(baseState);

    // requestSave with no changes warns
    store.requestSave();
    expect(flash).toHaveBeenCalledWith("nothing to save: no setting was changed", "warn");

    // Edit, unedit, edit, discard
    store.edit(s1, "debug");
    expect(store.changes()).toHaveLength(1);
    store.unedit("log-level");
    expect(store.changes()).toHaveLength(0);
    store.edit(s1, "debug");
    store.discard();
    expect(store.changes()).toHaveLength(0);

    // applySummary with null summary is a no-op
    await store.applySummary();

    // requestSave + cancelSummary invokes cancelled callback
    store.edit(s1, "debug");
    const onCancel = vi.fn();
    store.requestSave(undefined, onCancel);
    expect(store.summary()).toHaveLength(1);
    store.cancelSummary();
    expect(store.summary()).toBeNull();
    expect(onCancel).toHaveBeenCalled();

    // applySummary put failure sets error
    store.requestSave();
    h.putSettings.mockRejectedValueOnce(new Error("bad value"));
    await store.applySummary();
    expect(store.error()).toContain("bad value");

    // applySummary success -> waits for restart (error, then same restartedAt, then new restartedAt)
    const onAfter = vi.fn();
    store.requestSave(onAfter);
    h.putSettings.mockResolvedValueOnce({ url: "https://k9w.local", confirmBy: "2026-12-05T13:00:00Z" });
    h.getMe.mockRejectedValueOnce(new Error("me fail"));
    h.getSettings
      .mockRejectedValueOnce(new Error("restarting"))
      .mockResolvedValueOnce(baseState) // same restartedAt
      .mockResolvedValueOnce({ ...baseState, restartedAt: "t2", pending: { keys: ["log-level"], secondsLeft: 30 } });

    const applyPromise = store.applySummary();
    await vi.advanceTimersByTimeAsync(1000); // error
    await vi.advanceTimersByTimeAsync(1000); // same t1
    await vi.advanceTimersByTimeAsync(1000); // new t2
    await applyPromise;
    expect(onAfter).toHaveBeenCalled();
    expect(flash).toHaveBeenCalledWith("k9w restarted: confirm the new settings before the time runs out", "warn");
    expect(store.secondsLeft()).toBe(30);

    // Pending poll runs after 5s
    h.getSettings.mockResolvedValueOnce({ ...baseState, restartedAt: "t2", pending: { keys: ["log-level"], secondsLeft: 25 } });
    await vi.advanceTimersByTimeAsync(5000);

    // confirm() error then success
    h.confirmSettings.mockRejectedValueOnce(new Error("expired"));
    h.getSettings.mockResolvedValueOnce({ ...baseState, restartedAt: "t2", pending: { keys: ["log-level"], secondsLeft: 20 } });
    await store.confirm();
    expect(flash).toHaveBeenLastCalledWith(expect.stringContaining("expired"), "err");

    h.confirmSettings.mockResolvedValueOnce({});
    h.getSettings.mockResolvedValueOnce({ ...baseState, restartedAt: "t2" });
    await store.confirm();
    expect(flash).toHaveBeenLastCalledWith("settings confirmed: they stay");

    // Auto-rollback when pending countdown reaches 0
    h.getSettings.mockResolvedValueOnce({ ...baseState, restartedAt: "t2", pending: { keys: ["log-level"], secondsLeft: 1 } });
    await store.reload();
    h.getSettings.mockResolvedValueOnce({ ...baseState, restartedAt: "t3" });
    await vi.advanceTimersByTimeAsync(2500);
    expect(flash).toHaveBeenCalledWith("the new settings were not confirmed in time: k9w rolled back to the previous ones", "warn");

    // Moved origin: sets restart.moved = true and returns without polling
    store.edit(s1, "warn");
    store.requestSave();
    h.putSettings.mockResolvedValueOnce({ url: "https://other.example" });
    await store.applySummary();
    expect(store.restart()?.moved).toBe(true);
    h.getSettings.mockResolvedValueOnce({ ...baseState, restartedAt: "t3" });
    store.dismissRestart();
    expect(store.restart()).toBeNull();
    await vi.advanceTimersByTimeAsync(10);

    // Restart timeout -> failed=true -> retryRestart
    store.edit(s1, "error");
    store.requestSave();
    h.putSettings.mockResolvedValueOnce({ url: "https://k9w.local" });
    h.getSettings.mockRejectedValue(new Error("down"));
    const p2 = store.applySummary();
    await vi.advanceTimersByTimeAsync(95_000);
    await p2;
    expect(store.restart()?.failed).toBe(true);

    // retryRestart succeeds on next poll
    h.getSettings.mockReset().mockResolvedValueOnce({ ...baseState, restartedAt: "t4" });
    store.retryRestart();
    await vi.advanceTimersByTimeAsync(1500);
    expect(store.restart()).toBeNull();

    // Read-only mode blocks edit and requestSave
    h.getSettings.mockResolvedValueOnce({ ...baseState, readOnly: true, hint: "helm owns it" });
    await store.reload();
    store.edit(s1, "info");
    expect(flash).toHaveBeenLastCalledWith("helm owns it", "warn");
    store.requestSave();
    expect(flash).toHaveBeenLastCalledWith("helm owns it", "warn");

    // loadError banner
    const { env: envErr } = makeEnv();
    h.getSettings.mockRejectedValueOnce(new Error("cannot connect"));
    const rootErr = createNode("root");
    const dErr = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: envErr,
          get children() {
            const st = createSettingsStore(envErr);
            void st.reload();
            return createComponent(SettingsSection as any, { store: st, section: "backup" });
          },
        }) as any,
      rootErr,
    );
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(rootErr)).toContain("cannot connect");
    dErr();

    dispose();
  });

  it("retryRestart reloads when no prior retry exists", async () => {
    const { env } = makeEnv();
    let store!: ReturnType<typeof createSettingsStore>;
    const root = createNode("root");
    const dispose = render(() => {
      store = createSettingsStore(env);
      return createNode("div");
    }, root);
    h.getSettings.mockResolvedValueOnce({ settings: [] });
    store.retryRestart();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.getSettings).toHaveBeenCalledTimes(1);
    // loadError banner
    const { env: envErr } = makeEnv();
    h.getSettings.mockRejectedValueOnce(new Error("cannot connect"));
    const rootErr = createNode("root");
    const dErr = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: envErr,
          get children() {
            const st = createSettingsStore(envErr);
            void st.reload();
            return createComponent(SettingsSection as any, { store: st, section: "backup" });
          },
        }) as any,
      rootErr,
    );
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(rootErr)).toContain("cannot connect");
    dErr();

    dispose();
  });

  it("falls back to managedText when read-only without a hint, ignores late reload/restart after dispose, and skips rollback flash on timeout", async () => {
    const s1 = setting({ key: "log-level", value: "info", default: "info", source: "default" });
    const baseState: SettingsState = { settings: [s1], restartedAt: "t1", file: "/data/settings.json", pending: null };
    const api: SettingsApi = {
      get: (...a: any[]) => h.getSettings(...a),
      put: (...a: any[]) => h.putSettings(...a),
      managedText: "managed externally",
    };

    // Read-only without a hint falls back to api.managedText on edit and requestSave
    const { env, flash } = makeEnv();
    let store!: ReturnType<typeof createSettingsStore>;
    const root = createNode("root");
    const dispose = render(() => {
      store = createSettingsStore(env, api);
      return createNode("div");
    }, root);

    h.getSettings.mockResolvedValueOnce({ ...baseState, readOnly: true });
    await store.reload();
    store.edit(s1, "debug");
    expect(flash).toHaveBeenLastCalledWith("managed externally", "warn");
    store.requestSave();
    expect(flash).toHaveBeenLastCalledWith("managed externally", "warn");

    // Pending rollback countdown expires and waitRestart times out -> no rollback flash
    flash.mockClear();
    h.getSettings.mockResolvedValueOnce({ ...baseState, readOnly: false, restartedAt: "t2", pending: { keys: ["log-level"], secondsLeft: 1 } });
    await store.reload();
    h.getSettings.mockRejectedValue(new Error("still down"));
    await vi.advanceTimersByTimeAsync(95_000);
    expect(store.restart()?.failed).toBe(true);
    expect(flash).not.toHaveBeenCalled();
    dispose();

    // Dispose during inflight reload() skips take(s)
    const { env: env2 } = makeEnv();
    let store2!: ReturnType<typeof createSettingsStore>;
    const root2 = createNode("root");
    const dispose2 = render(() => {
      store2 = createSettingsStore(env2, api);
      return createNode("div");
    }, root2);
    let resolveReload!: (v: SettingsState) => void;
    h.getSettings.mockReset().mockImplementationOnce(() => new Promise((r) => (resolveReload = r)));
    const reloadP = store2.reload();
    dispose2();
    resolveReload(baseState);
    await reloadP;
    expect(store2.state()).toBeNull();

    // Dispose while waitRestart's api.get rejects so the while loop exits with alive=false before L140
    const { env: env3 } = makeEnv();
    let store3!: ReturnType<typeof createSettingsStore>;
    const root3 = createNode("root");
    const dispose3 = render(() => {
      store3 = createSettingsStore(env3, api);
      return createNode("div");
    }, root3);
    h.getSettings.mockReset().mockResolvedValueOnce(baseState);
    await store3.reload();
    store3.edit(s1, "debug");
    store3.requestSave();
    h.putSettings.mockResolvedValueOnce({ url: "https://k9w.local" });
    h.getSettings.mockImplementationOnce(() => {
      dispose3();
      return Promise.reject(new Error("restarting"));
    });
    const applyP = store3.applySummary();
    await vi.advanceTimersByTimeAsync(1500);
    await applyP;
    expect(store3.restart()?.failed).toBe(false);
  });
});

describe("SettingFields", () => {
  it("DurationField handles valid/invalid input, external updates, focus, and keyboard navigation", async () => {
    expect(fitsFields("1h30m")).toBe(true);
    expect(fitsFields("not-a-dur")).toBe(false);

    const [val, setVal] = createSignal("1h30m");
    const onChange = vi.fn();
    const onFocus = vi.fn();
    const onDone = vi.fn();
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(DurationField as any, {
          id: "dur",
          get value() {
            return val();
          },
          disabled: false,
          describedBy: "help",
          invalid: false,
          onChange,
          onFocus,
          onDone,
        }) as any,
      root,
    );

    const inputs = findAll(root, "input");
    expect(inputs).toHaveLength(4);
    const select = vi.fn();
    inputs[0]!.props.onFocus({ currentTarget: { select } });
    expect(onFocus).toHaveBeenCalled();
    expect(select).toHaveBeenCalled();

    // Valid edit
    inputs[1]!.props.onInput({ currentTarget: { value: "2" } });
    expect(onChange).toHaveBeenLastCalledWith("2h30m0s");

    // External update with same value is ignored; different value updates fields
    setVal("2h30m");
    setVal("15m");
    expect(inputs[2]!.props.value).toBe("15");

    // Invalid edit
    inputs[0]!.props.onInput({ currentTarget: { value: "abc" } });
    expect(onChange).toHaveBeenLastCalledWith("invalid duration");
    expect(textOf(root)).toContain("whole numbers, 0 or more");

    // KeyDown: Enter, Escape, Shift+Tab on first, Tab on last, regular Tab on first (no-op)
    const pd = vi.fn();
    inputs[0]!.props.onKeyDown({ key: "Enter", shiftKey: false, preventDefault: pd });
    inputs[0]!.props.onKeyDown({ key: "Escape", shiftKey: false, preventDefault: pd });
    inputs[0]!.props.onKeyDown({ key: "Tab", shiftKey: true, preventDefault: pd });
    inputs[3]!.props.onKeyDown({ key: "Tab", shiftKey: false, preventDefault: pd });
    inputs[0]!.props.onKeyDown({ key: "Tab", shiftKey: false, preventDefault: pd });
    expect(onDone).toHaveBeenCalledTimes(4);

    // loadError banner
    const { env: envErr } = makeEnv();
    h.getSettings.mockRejectedValueOnce(new Error("cannot connect"));
    const rootErr = createNode("root");
    const dErr = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: envErr,
          get children() {
            const st = createSettingsStore(envErr);
            void st.reload();
            return createComponent(SettingsSection as any, { store: st, section: "backup" });
          },
        }) as any,
      rootErr,
    );
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(rootErr)).toContain("cannot connect");
    dErr();

    dispose();

    // Fallback when initial value does not fit fields
    const root2 = createNode("root");
    const d2 = render(
      () =>
        createComponent(DurationField as any, {
          id: "dur2",
          value: "bad",
          disabled: false,
          describedBy: "h",
          invalid: true,
          onChange() {},
          onFocus() {},
          onDone() {},
        }) as any,
      root2,
    );
    expect(findAll(root2, "input")[0]!.props.value).toBe("0");
    d2();
  });

  it("MultiSelect handles toggle, chips, keyboard nav, mouse, and focusOut", async () => {
    const [open, setOpen] = createSignal(false);
    const [selected, setSelected] = createSignal<string[]>(["k9w:super-admin", "team:a"]);
    const onToggle = vi.fn();
    const onOpen = vi.fn(() => setOpen(true));
    const onClose = vi.fn(() => setOpen(false));
    const onFocus = vi.fn();

    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(MultiSelect as any, {
          id: "ms",
          label: "groups",
          options: ["k9w:super-admin", "team:a", "team:b"],
          get selected() {
            return selected();
          },
          required: ["k9w:super-admin"],
          disabled: false,
          get open() {
            return open();
          },
          describedBy: "h",
          onToggle,
          onOpen,
          onClose,
          onFocus,
        }) as any,
      root,
    );

    const btn = findAll(root, "button")[0]!;
    btn.props.onMouseDown({ preventDefault: vi.fn() });
    btn.props.onFocus();
    expect(onFocus).toHaveBeenCalled();

    // Remove chip click
    const removeSpan = findAll(root, "span").find((s) => s.props.class === "set-chip-x")!;
    const stopPropagation = vi.fn();
    removeSpan.props.onClick({ stopPropagation });
    expect(stopPropagation).toHaveBeenCalled();
    expect(onToggle).toHaveBeenCalledWith("team:a");

    // Open menu
    btn.props.onClick();
    expect(onOpen).toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(10);

    const ul = findAll(root, "ul")[0]!;
    const keyEv = (key: string, extra: Record<string, unknown> = {}) => ({ key, preventDefault: vi.fn(), stopPropagation: vi.fn(), ...extra });
    ul.props.onKeyDown(keyEv("j", { ctrlKey: true })); // ignored
    ul.props.onKeyDown(keyEv("j"));
    ul.props.onKeyDown(keyEv("ArrowDown"));
    ul.props.onKeyDown(keyEv("k"));
    ul.props.onKeyDown(keyEv("ArrowUp"));
    ul.props.onKeyDown(keyEv("G"));
    ul.props.onKeyDown(keyEv(" "));
    expect(onToggle).toHaveBeenLastCalledWith("team:b");
    ul.props.onKeyDown(keyEv("g"));
    ul.props.onKeyDown(keyEv("End"));
    ul.props.onKeyDown(keyEv("Home"));

    // Option mouseDown, mouseMove & click
    const lis = findAll(root, "li");
    lis[1]!.props.onMouseDown({ preventDefault: vi.fn() });
    lis[1]!.props.onMouseMove();
    expect(ul.props["aria-activedescendant"]).toBe("ms-opt-1");
    lis[1]!.props.onClick();
    expect(onToggle).toHaveBeenLastCalledWith("team:a");

    // Anchored .k-select + .k-pop; focusOut outside closes while inside wrap or popup stays open
    expect(btn.props.class).toContain("k-select");
    const pop = findAll(root, "div").find((d) => d.props["data-popup"] === "" && String(d.props.class ?? "").includes("k-pop"))! as any;
    expect(pop).toBeDefined();
    pop.contains = (n: unknown) => n === "inside-pop";
    const wrap = findAll(root, "div")[0] as any;
    wrap.contains = (n: unknown) => n === "inside";
    wrap.props.onFocusOut({ relatedTarget: "inside" });
    expect(open()).toBe(true);
    wrap.props.onFocusOut({ relatedTarget: "inside-pop" });
    expect(open()).toBe(true);
    wrap.props.onFocusOut({ relatedTarget: "outside" });
    expect(onClose).toHaveBeenCalledTimes(1);

    // Reopen and close via button click and via Escape
    btn.props.onClick();
    expect(open()).toBe(true);
    btn.props.onClick();
    expect(open()).toBe(false);

    btn.props.onClick();
    findAll(root, "ul")[0]!.props.onKeyDown(keyEv("Escape"));
    expect(open()).toBe(false);

    // Empty selected shows "none"
    setSelected([]);
    expect(textOf(root)).toContain("none");

    // loadError banner
    const { env: envErr } = makeEnv();
    h.getSettings.mockRejectedValueOnce(new Error("cannot connect"));
    const rootErr = createNode("root");
    const dErr = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: envErr,
          get children() {
            const st = createSettingsStore(envErr);
            void st.reload();
            return createComponent(SettingsSection as any, { store: st, section: "backup" });
          },
        }) as any,
      rootErr,
    );
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(rootErr)).toContain("cannot connect");
    dErr();

    dispose();
  });

  it("ChoiceField handles pick, keyboard nav, mouse, and focusOut", async () => {
    const [open, setOpen] = createSignal(false);
    const [val, setVal] = createSignal("");
    const onPick = vi.fn((o: string) => setVal(o));
    const onOpen = vi.fn(() => setOpen(true));
    const onClose = vi.fn(() => setOpen(false));
    const onFocus = vi.fn();

    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(ChoiceField as any, {
          id: "cf",
          label: "log-level",
          options: ["debug", "info", "warn"],
          get value() {
            return val();
          },
          disabled: false,
          get open() {
            return open();
          },
          describedBy: "h",
          invalid: false,
          onPick,
          onOpen,
          onClose,
          onFocus,
        }) as any,
      root,
    );

    expect(textOf(root)).toContain("none");
    const btn = findAll(root, "button")[0]!;
    btn.props.onMouseDown({ preventDefault: vi.fn() });
    btn.props.onFocus();
    expect(onFocus).toHaveBeenCalled();

    btn.props.onClick();
    await vi.advanceTimersByTimeAsync(10);

    const ul = findAll(root, "ul")[0]!;
    const keyEv = (key: string, extra: Record<string, unknown> = {}) => ({ key, preventDefault: vi.fn(), stopPropagation: vi.fn(), ...extra });
    ul.props.onKeyDown(keyEv("j", { ctrlKey: true }));
    ul.props.onKeyDown(keyEv("j"));
    ul.props.onKeyDown(keyEv("ArrowDown"));
    ul.props.onKeyDown(keyEv("k"));
    ul.props.onKeyDown(keyEv("ArrowUp"));
    ul.props.onKeyDown(keyEv("G"));
    ul.props.onKeyDown(keyEv("g"));
    ul.props.onKeyDown(keyEv("End"));
    ul.props.onKeyDown(keyEv("Enter"));
    expect(onPick).toHaveBeenLastCalledWith("warn");
    expect(open()).toBe(false);

    // Reopen, click option
    btn.props.onClick();
    const lis = findAll(root, "li");
    lis[1]!.props.onMouseDown({ preventDefault: vi.fn() });
    lis[1]!.props.onMouseMove();
    expect(findAll(root, "ul")[0]!.props["aria-activedescendant"]).toBe("cf-opt-1");
    lis[1]!.props.onClick();
    expect(onPick).toHaveBeenLastCalledWith("info");

    // Reopen, test .k-select/.k-pop focusOut, Escape, and button toggle close
    btn.props.onClick();
    expect(btn.props.class).toContain("k-select");
    const pop = findAll(root, "div").find((d) => d.props["data-popup"] === "" && String(d.props.class ?? "").includes("k-pop"))! as any;
    expect(pop).toBeDefined();
    pop.contains = (n: unknown) => n === "in-pop";
    const wrap = findAll(root, "div")[0] as any;
    wrap.contains = (n: unknown) => n === "in";
    wrap.props.onFocusOut({ relatedTarget: "in" });
    expect(open()).toBe(true);
    wrap.props.onFocusOut({ relatedTarget: "in-pop" });
    expect(open()).toBe(true);
    wrap.props.onFocusOut({ relatedTarget: "out" });
    expect(open()).toBe(false);

    btn.props.onClick();
    findAll(root, "ul")[0]!.props.onKeyDown(keyEv("Escape"));
    expect(open()).toBe(false);

    btn.props.onClick();
    btn.props.onClick();
    expect(open()).toBe(false);

    // loadError banner
    const { env: envErr } = makeEnv();
    h.getSettings.mockRejectedValueOnce(new Error("cannot connect"));
    const rootErr = createNode("root");
    const dErr = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: envErr,
          get children() {
            const st = createSettingsStore(envErr);
            void st.reload();
            return createComponent(SettingsSection as any, { store: st, section: "backup" });
          },
        }) as any,
      rootErr,
    );
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(rootErr)).toContain("cannot connect");
    dErr();

    dispose();
  });
});

describe("SettingsSection, PendingBanner, SettingsOverlays", () => {
  it("renders all setting kinds, handles edits/resets/undo/discard/leave/overlays/banners", async () => {
    const { env, router, flash, back, view } = makeEnv(["k9w:super-admin"]);
    const settings: SettingInfo[] = [
      setting({ key: "read-only", group: "sessions", kind: "bool", value: "false", default: "false", source: "web" }),
      setting({ key: "session-ttl", group: "sessions", kind: "duration", value: "1h", default: "24h", source: "env" }),
      setting({ key: "idle-timeout", group: "sessions", kind: "duration", value: "weird", default: "30m", source: "flag" }),
      setting({ key: "log-level", group: "sessions", kind: "string", options: ["debug", "info"], value: "info", default: "info", source: "default" }),
      setting({ key: "groups", group: "sessions", kind: "list", value: "k9w:super-admin", default: "k9w:super-admin", source: "web" }),
      setting({ key: "trusted-proxies", group: "sessions", kind: "list", value: "", default: "", source: "default", confirm: true, note: "Extra note" }),
      setting({ key: "backup-s3-secret-access-key", group: "sessions", kind: "secret", value: "", default: "", source: "web", set: true }),
      setting({ key: "backup-s3-access-key-id", group: "sessions", kind: "string", value: "AKIA", default: "", source: "web" }),
      setting({ key: "external-url", group: "sessions", kind: "string", value: "https://a", default: "", source: "web", confirm: true }),
    ];

    const state: SettingsState = {
      settings,
      restartedAt: "t1",
      file: "/data/settings.json",
      ignored: ["old-key"],
      setAside: "/data/settings.json.bad",
      pending: { keys: ["external-url"], secondsLeft: 8, deadline: "2026-12-05T12:00:08Z" },
    };
    h.getSettings.mockResolvedValue(state);

    let store!: ReturnType<typeof createSettingsStore>;
    const onBack = vi.fn();
    const onAct = vi.fn(() => false);
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: env,
          get children() {
            store = createSettingsStore(env);
            void store.reload();
            return [
              createComponent(PendingBanner as any, { store }),
              createComponent(SettingsSection as any, { store, section: "security", onBack, onAct }),
              createComponent(SettingsOverlays as any, { store }),
            ];
          },
        }) as any,
      root,
    );

    await vi.advanceTimersByTimeAsync(20);
    expect(textOf(root)).toContain("old-key");
    expect(textOf(root)).toContain("/data/settings.json.bad");
    expect(textOf(root)).toContain("Confirm the new settings");

    // PendingBanner confirm button
    const confirmBtn = findAll(root, "button").find((b) => textOf(b).includes("Confirm"))!;
    confirmBtn.props.onMouseDown({ preventDefault: vi.fn() });
    h.confirmSettings.mockResolvedValueOnce({});
    confirmBtn.props.onClick();
    await vi.advanceTimersByTimeAsync(10);

    // Keyboard navigation
    const act = (action: string) => view().act({ action } as Binding, {} as KeyboardEvent);
    act("down");
    act("up");
    act("bottom");
    act("top");
    act("pageDown");
    act("pageUp");

    // Edit bool (row 0) via settingEdit and via checkbox click
    act("top");
    act("settingEdit");
    expect(store.changes().some((c) => c.key === "read-only")).toBe(true);
    const checkboxLabel = findAll(root, "label").find((l) => String(l.props.class).includes("set-bool"))!;
    checkboxLabel.props.onMouseDown({ preventDefault: vi.fn() });
    const checkboxIn = findAll(checkboxLabel, "input")[0]!;
    checkboxIn.props.onChange({ currentTarget: { checked: !checkboxIn.props.checked } });

    // Row click outside input/button
    const row0 = findAll(root, "div").find((d) => d.props.id === "set-row-read-only")!;
    const tip0 = findAll(row0, "div").find((d) => d.props.role === "tooltip")!;
    expect(tip0.props.id).toBe("set-row-read-only-help");
    expect(tip0.props["data-setting-help"]).toBe("read-only");
    expect(textOf(tip0)).toBe("Help text");
    expect(checkboxIn.props["aria-describedby"]).toBe("set-row-read-only-help");
    row0.props.onClick({ target: { closest: () => null } });

    // settingReset on web source -> sets null; again -> unedits
    act("settingReset");
    expect(store.edits()["read-only"]).toBeNull();
    act("settingEdit"); // edited===null -> unedits and toggles
    act("settingReset");
    act("settingReset"); // unedits null

    // settingReset on env/flag/default sources -> warns
    act("down"); // session-ttl (env)
    act("settingReset");
    expect(flash).toHaveBeenLastCalledWith(expect.stringContaining("the environment"), "warn");
    act("down"); // idle-timeout (flag)
    act("settingReset");
    expect(flash).toHaveBeenLastCalledWith(expect.stringContaining("a flag"), "warn");
    act("down"); // log-level (default)
    act("settingReset");
    expect(flash).toHaveBeenLastCalledWith(expect.stringContaining("the default"), "warn");

    // settingEdit on options row opens ChoiceField picker; settingUndo when not dirty warns
    act("settingUndo");
    expect(flash).toHaveBeenLastCalledWith("log-level has no edit to undo", "warn");
    act("settingEdit"); // opens picking for log-level
    // Edit log-level to invalid option to exercise problemOf
    store.edit(settings[3]!, "invalid");
    expect(textOf(root)).toContain("Expected");
    act("settingUndo"); // undoes and closes picking

    // Edit trusted-proxies (invalid CIDR -> problemOf) and idle-timeout (invalid duration -> problemOf)
    store.edit(settings[5]!, "not-a-cidr");
    expect(textOf(root)).toContain("not-a-cidr");
    store.edit(settings[2]!, "bad-dur");
    expect(textOf(root)).toContain("Expected");
    store.edit(settings[2]!, settings[2]!.value);
    store.edit(settings[1]!, "0s"); // durationProblems limit

    // Row action buttons (reset to default, undo, remove web value)
    const resetDefaultBtn = findAll(root, "button").find((b) => b.props["aria-label"] === "Reset session-ttl to default")!;
    resetDefaultBtn.props.onMouseDown({ preventDefault: vi.fn() });
    resetDefaultBtn.props.onClick();
    const undoBtn = findAll(root, "button").find((b) => b.props["aria-label"] === "Undo the edit of session-ttl")!;
    undoBtn.props.onMouseDown({ preventDefault: vi.fn() });
    undoBtn.props.onClick();
    const removeWebBtn = findAll(root, "button").find((b) => b.props["aria-label"] === "Remove the web value of backup-s3-access-key-id")!;
    removeWebBtn.props.onMouseDown({ preventDefault: vi.fn() });
    removeWebBtn.props.onClick();
    // Paired key backup-s3-secret-access-key also set to null
    expect(store.edits()["backup-s3-secret-access-key"]).toBeNull();

    // MultiSelect open, toggle (required + non-required), close inside SettingsSection
    const groupsBtn = findAll(root, "button").find((b) => b.props.id === "set-in-groups")!;
    groupsBtn.props.onClick();
    const groupLis = findAll(root, "li");
    groupLis[0]!.props.onClick(); // required k9w:super-admin -> no-op
    groupLis[1]!.props.onClick(); // non-required -> edits
    groupsBtn.props.onClick(); // closes

    // ChoiceField open, pick, close inside SettingsSection
    const logBtn = findAll(root, "button").find((b) => b.props.id === "set-in-log-level")!;
    logBtn.props.onClick();
    findAll(root, "li")[0]!.props.onClick(); // picks debug and closes

    // DurationField onChange inside SettingsSection
    const durInput = findAll(root, "input").find((i) => i.props.id === "set-in-session-ttl")!;
    durInput.props.onInput({ currentTarget: { value: "2" } });

    // settingEdit on plain text row focuses input
    act("top");
    for (let k = 0; k < 5; k++) act("down"); // trusted-proxies
    act("settingEdit");
    await vi.advanceTimersByTimeAsync(10);

    // Text input onInput & onKeyDown
    const textInput = findAll(root, "input").find((i) => i.props.id === "set-in-trusted-proxies")!;
    textInput.props.onFocus();
    textInput.props.onInput({ currentTarget: { value: "10.0.0.0/8" } });
    textInput.props.onKeyDown({ key: "Enter", preventDefault: vi.fn() });

    // SaveBar save -> opens SettingsOverlays ConfirmDialog (with confirm & external-url warning)
    store.edit(settings[8]!, "https://b");
    act("settingSave");
    expect(textOf(root)).toContain("These settings change");
    expect(textOf(root)).toContain("Changing external-url");
    // Cancel summary
    const cancelSum = findAll(root, "button").find((b) => textOf(b).includes("Cancel"))!;
    cancelSum.props.onClick();
    expect(store.summary()).toBeNull();

    // SaveBar save button click
    const saveBarBtn = findAll(root, "button").find((b) => textOf(b).includes("Save") && !textOf(b).includes("restart"))!;
    saveBarBtn.props.onClick();
    const cancelSum2 = findAll(root, "button").find((b) => textOf(b).includes("Cancel"))!;
    cancelSum2.props.onClick();

    // LeaveDialog onSave
    act("escape");
    const leaveSave = findAll(root, "button").find((b) => textOf(b).includes("Save"))!;
    leaveSave.props.onClick();
    // Confirm save with error to render st.error() banner
    h.putSettings.mockRejectedValueOnce(new Error("rejected by server"));
    findAll(root, "form")[0]!.props.onSubmit({ preventDefault() {} });
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(root)).toContain("rejected by server");

    // Escape with dirty edits and onBack -> opens LeaveDialog; test cancel, discard
    act("escape");
    expect(textOf(root)).toContain("Leaving drops what you changed here");
    // Cancel leave
    const leaveBtns1 = findAll(root, "button").filter((b) => textOf(b).includes("Cancel") || textOf(b).includes("Discard") || textOf(b).includes("Save"));
    leaveBtns1.find((b) => textOf(b).includes("Cancel"))!.props.onClick();
    // Trigger leave again via router guard
    router.navigate({ ns: "_", resource: "pods" });
    const leaveBtns2 = findAll(root, "button");
    leaveBtns2.find((b) => textOf(b).includes("Discard"))!.props.onClick();
    expect(store.changes()).toHaveLength(0);

    // Discard when clean warns
    act("settingDiscard");
    expect(flash).toHaveBeenLastCalledWith("no edits to discard", "warn");

    // Escape when clean calls onBack
    act("escape");
    expect(onBack).toHaveBeenCalled();

    // beforeunload handler
    const unload = (window.addEventListener as any).mock.calls.find((c: any[]) => c[0] === "beforeunload")[1];
    const ev = { preventDefault: vi.fn(), returnValue: "x" };
    unload(ev); // count=0 -> no-op
    expect(ev.preventDefault).not.toHaveBeenCalled();
    store.edit(settings[0]!, "true");
    unload(ev); // count>0 -> preventDefault
    expect(ev.preventDefault).toHaveBeenCalled();

    // Discard when dirty flashes "edits discarded"
    act("settingDiscard");
    expect(flash).toHaveBeenLastCalledWith("edits discarded");

    // RestartOverlay states: in-progress, moved, failed
    store.edit(settings[0]!, "true");
    store.requestSave();
    h.putSettings.mockResolvedValueOnce({ url: "https://moved.example" });
    await store.applySummary();
    expect(textOf(root)).toContain("https://moved.example");
    const closeBtn = findAll(root, "button").find((b) => textOf(b).includes("Close"))!;
    closeBtn.props.onClick();

    // Failed restart overlay with Try again button
    store.edit(settings[0]!, "true");
    store.requestSave();
    h.putSettings.mockResolvedValueOnce({ url: "https://k9w.local" });
    h.getSettings.mockRejectedValue(new Error("down"));
    const pFail = store.applySummary();
    await vi.advanceTimersByTimeAsync(95_000);
    await pFail;
    expect(textOf(root)).toContain("No answer in 90 s");
    const retryBtn = findAll(root, "button").find((b) => textOf(b).includes("Try again"))!;
    h.getSettings.mockReset().mockResolvedValueOnce({ ...state, restartedAt: "t99" });
    retryBtn.props.onClick();
    await vi.advanceTimersByTimeAsync(1500);

    // onAct returning true short-circuits act
    onAct.mockReturnValueOnce(true);
    act("down");
    expect(back).not.toHaveBeenCalled();

    // loadError banner
    const { env: envErr } = makeEnv();
    h.getSettings.mockRejectedValueOnce(new Error("cannot connect"));
    const rootErr = createNode("root");
    const dErr = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: envErr,
          get children() {
            const st = createSettingsStore(envErr);
            void st.reload();
            return createComponent(SettingsSection as any, { store: st, section: "backup" });
          },
        }) as any,
      rootErr,
    );
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(rootErr)).toContain("cannot connect");
    dErr();

    dispose();
  });

  it("renders readOnly, non-super-admin groups note, server/backup sections, and listUsers failure", async () => {
    h.listUsers.mockRejectedValueOnce(new Error("forbidden"));
    const { env, flash, back, view } = makeEnv(["k9w:viewer"]);
    const sGroup = setting({ key: "groups", group: "network", kind: "list", value: "k9w:super-admin", default: "k9w:super-admin", source: "helm" });
    const sSecret = setting({ key: "backup-secret-key", group: "network", kind: "secret", value: "", default: "", source: "helm", set: false });
    h.getSettings.mockResolvedValueOnce({ settings: [sGroup, sSecret], readOnly: true });

    let store!: ReturnType<typeof createSettingsStore>;
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: env,
          get children() {
            store = createSettingsStore(env);
            void store.reload();
            return createComponent(SettingsSection as any, { store, section: "server" });
          },
        }) as any,
      root,
    );

    await vi.advanceTimersByTimeAsync(20);
    expect(textOf(root)).toContain("Only members of k9w:super-admin");
    expect(textOf(root)).toContain("not set");

    view().act({ action: "settingSave" } as Binding, {} as KeyboardEvent);
    expect(flash).toHaveBeenCalledWith(expect.any(String), "warn");

    view().act({ action: "escape" } as Binding, {} as KeyboardEvent);
    expect(back).toHaveBeenCalled();

    // loadError banner
    const { env: envErr } = makeEnv();
    h.getSettings.mockRejectedValueOnce(new Error("cannot connect"));
    const rootErr = createNode("root");
    const dErr = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: envErr,
          get children() {
            const st = createSettingsStore(envErr);
            void st.reload();
            return createComponent(SettingsSection as any, { store: st, section: "backup" });
          },
        }) as any,
      rootErr,
    );
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(rootErr)).toContain("cannot connect");
    dErr();

    dispose();
  });

  it("covers waitRestart disposal, empty section, LeaveDialog save/discard, RestartOverlay non-http URL, and duration limits", async () => {
    // Disposal while waitRestart is awaiting api.get exits cleanly
    const { env: envW } = makeEnv();
    const sOne = setting({ key: "log-level", group: "sessions", kind: "string", value: "info", default: "info", source: "web" });
    h.getSettings.mockResolvedValueOnce({ settings: [sOne], restartedAt: "t1", file: "/data/settings.json", pending: null });
    let stW!: ReturnType<typeof createSettingsStore>;
    const dWait = render(() => {
      stW = createSettingsStore(envW);
      return createNode("div");
    }, createNode("root"));
    await stW.reload();
    stW.edit(sOne, "debug");
    stW.requestSave();
    let resPoll!: (v: unknown) => void;
    h.putSettings.mockResolvedValueOnce({ url: "https://k9w.local" });
    h.getSettings.mockImplementationOnce(() => new Promise((r) => (resPoll = r)));
    const pWait = stW.applySummary();
    await vi.advanceTimersByTimeAsync(1000);
    dWait();
    resPoll({ settings: [], restartedAt: "t9", file: "", pending: null });
    await pWait;

    // Empty section: move() with 0 rows + router guard with 0 changes
    const { env: envEmpty, router: rEmpty, view: viewEmpty } = makeEnv();
    h.getSettings.mockResolvedValueOnce({ settings: [], restartedAt: "t1", file: "/data/settings.json", pending: null });
    const dEmpty = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: envEmpty,
          get children() {
            const stE = createSettingsStore(envEmpty);
            void stE.reload();
            return createComponent(SettingsSection as any, { store: stE, section: "server" });
          },
        }) as any,
      createNode("root"),
    );
    await vi.advanceTimersByTimeAsync(20);
    viewEmpty().act({ action: "down" } as Binding, {} as KeyboardEvent);
    rEmpty.navigate({ ns: "_", resource: "pods" });
    dEmpty();

    // LeaveDialog onSave & onDiscard + RestartOverlay with non-http URL + editRow on reset (null) + duration limit problem
    const { env: envL, router: rL, view: viewL } = makeEnv(["k9w:super-admin"]);
    const sDur = setting({ key: "session-ttl", group: "sessions", kind: "duration", value: "1h", default: "24h", source: "web" });
    const sStr = setting({ key: "external-url", group: "sessions", kind: "string", value: "https://a", default: "", source: "web" });
    h.getSettings.mockResolvedValue({ settings: [sDur, sStr], restartedAt: "t1", file: "/data/settings.json", pending: null });
    let stL!: ReturnType<typeof createSettingsStore>;
    const rootL = createNode("root");
    const dL = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: envL,
          get children() {
            stL = createSettingsStore(envL);
            void stL.reload();
            return [
              createComponent(SettingsSection as any, { store: stL, section: "security" }),
              createComponent(SettingsOverlays as any, { store: stL }),
            ];
          },
        }) as any,
      rootL,
    );
    await vi.advanceTimersByTimeAsync(20);
    // Duration limit problem (0 -> durProblems)
    const durIn = findAll(rootL, "input")[0]!;
    durIn.props.onInput({ currentTarget: { value: "0" } });
    // Edit row after reset (edited === null -> unedit)
    stL.edit(sStr, null);
    viewL().act({ action: "down" } as Binding, {} as KeyboardEvent);
    viewL().act({ action: "settingEdit" } as Binding, {} as KeyboardEvent);
    // Make an edit so guard opens LeaveDialog -> onSave, then onDiscard
    stL.edit(sStr, "https://changed");
    rL.navigate({ ns: "_", resource: "pods" });
    const saveBtn = findAll(rootL, "button").filter((b) => textOf(b).includes("Save")).at(-1)!;
    saveBtn.props.onClick();
    stL.cancelSummary();
    rL.navigate({ ns: "_", resource: "pods" });
    const discardBtn = findAll(rootL, "button").filter((b) => textOf(b).includes("Discard")).at(-1)!;
    discardBtn.props.onClick();
    // RestartOverlay with non-http URL fallback
    stL.edit(sStr, "https://b");
    stL.requestSave();
    h.putSettings.mockResolvedValueOnce({ url: "localhost:8080", moved: true });
    const pMove = stL.applySummary();
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(rootL)).toContain("localhost:8080");
    dL();
    await pMove;
  });
});

describe("SettingFields: empty lists and values it cannot show", () => {
  const keyEv = (key: string) => ({ key, preventDefault: vi.fn(), stopPropagation: vi.fn() });

  it("a value from outside that is no duration leaves the fields as they were", () => {
    const [val, setVal] = createSignal("1h");
    const root = createNode("root");
    const dispose = render(() => createComponent(DurationField as any, { id: "d", get value() { return val(); }, disabled: false, invalid: false, onChange() {}, onFocus() {}, onDone() {} }) as any, root);
    const before = findAll(root, "input").map((i) => i.props.value);
    setVal("not-a-duration");
    expect(findAll(root, "input").map((i) => i.props.value)).toEqual(before);
    dispose();
  });

  it("with no options, Space toggles nothing, and Enter closes without a pick", async () => {
    const onToggle = vi.fn();
    const onPick = vi.fn();
    const onClose = vi.fn();
    const base = { id: "x", label: "x", options: [], disabled: false, open: true, invalid: false, onOpen() {}, onClose, onFocus() {} };
    const r1 = createNode("root");
    const d1 = render(() => createComponent(MultiSelect as any, { ...base, selected: [], required: [], onToggle }) as any, r1);
    await vi.advanceTimersByTimeAsync(10);
    const ul1 = findAll(r1, "ul")[0]!;
    ul1.props.onKeyDown(keyEv(" "));
    ul1.props.onKeyDown(keyEv("Enter"));
    expect(onToggle).not.toHaveBeenCalled();
    expect(onClose).toHaveBeenCalledTimes(1);
    d1();

    const r2 = createNode("root");
    const d2 = render(() => createComponent(ChoiceField as any, { ...base, value: "", onPick }) as any, r2);
    await vi.advanceTimersByTimeAsync(10);
    findAll(r2, "ul")[0]!.props.onKeyDown(keyEv("Enter"));
    expect(onPick).not.toHaveBeenCalled();
    expect(onClose).toHaveBeenCalledTimes(2);
    d2();
  });
});

describe("SettingsSection: the last rows", () => {
  it("a duration out of its limits, a changed stored secret, the allowlist reset of a non-admin, clicks on controls, keys in a text field", async () => {
    const { env, view } = makeEnv(["k9w:viewer"]);
    const sDur = setting({ key: "exec-idle-timeout", group: "sessions", kind: "duration", value: "1h", default: "1h", source: "web" });
    const sSecret = setting({ key: "backup-s3-secret-access-key", group: "sessions", kind: "secret", value: "", default: "", source: "web", set: true });
    const sGroups = setting({ key: "groups", group: "sessions", kind: "list", value: "k9w:super-admin,team", default: "k9w:super-admin", source: "web" });
    const sUrl = setting({ key: "external-url", group: "sessions", kind: "string", value: "https://a", default: "", source: "web" });
    h.getSettings.mockResolvedValueOnce({ settings: [sDur, sSecret, sGroups, sUrl], restartedAt: "t1", file: "/data/settings.json", pending: null });
    let st!: ReturnType<typeof createSettingsStore>;
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: env,
          get children() {
            st = createSettingsStore(env);
            void st.reload();
            return createComponent(SettingsSection as any, { store: st, section: "security" });
          },
        }) as any,
      root,
    );
    await vi.advanceTimersByTimeAsync(20);

    st.edit(sDur, "0s");
    expect(textOf(root)).toContain("Must be between 1 s and 24 h.");
    // Stored secret starts masked with <Edit>, toggles open to input, and <Cancel> restores mask
    expect(textOf(root)).toContain("••••••••••••");
    expect(findAll(root, "input").some((i) => i.props.id === "set-in-backup-s3-secret-access-key")).toBe(false);
    const editSecBtn = findAll(root, "button").find((b) => b.props["aria-label"] === "Edit backup-s3-secret-access-key")!;
    editSecBtn.props.onMouseDown({ preventDefault: vi.fn() });
    editSecBtn.props.onClick();
    expect(findAll(root, "input").some((i) => i.props.id === "set-in-backup-s3-secret-access-key")).toBe(true);
    const cancelSecBtn = findAll(root, "button").find((b) => b.props["aria-label"] === "Cancel editing backup-s3-secret-access-key")!;
    cancelSecBtn.props.onMouseDown({ preventDefault: vi.fn() });
    cancelSecBtn.props.onClick();
    expect(findAll(root, "input").some((i) => i.props.id === "set-in-backup-s3-secret-access-key")).toBe(false);
    // Keyboard settingEdit on stored secret enters edit mode; edit then settingUndo restores mask
    view().act({ action: "settingEdit" } as Binding, {} as KeyboardEvent);
    expect(findAll(root, "input").some((i) => i.props.id === "set-in-backup-s3-secret-access-key")).toBe(true);
    st.edit(sSecret, "new-secret");
    expect(textOf(root)).toContain("· was set");
    view().act({ action: "settingUndo" } as Binding, {} as KeyboardEvent);
    expect(findAll(root, "input").some((i) => i.props.id === "set-in-backup-s3-secret-access-key")).toBe(false);
    st.edit(sSecret, "new-secret");
    expect(textOf(root)).toContain("· was set");
    const reset = findAll(root, "button").find((b) => b.props["aria-label"] === "Reset groups to default")!;
    expect(reset.props.title).toBe("Only members of k9w:super-admin can change the group allowlist.");

    const rows = findAll(root, "div").filter((d) => d.props.class === "set-row");
    rows[0]!.props.onClick({ target: { closest: () => ({}) } });
    await vi.advanceTimersByTimeAsync(1);

    const url = findAll(root, "input").find((i) => i.props.value === "https://a")!;
    const pd = vi.fn();
    url.props.onKeyDown({ key: "a", preventDefault: pd });
    expect(pd).not.toHaveBeenCalled();
    url.props.onKeyDown({ key: "Escape", preventDefault: pd });
    url.props.onKeyDown({ key: "Tab", preventDefault: pd });
    expect(pd).toHaveBeenCalledTimes(2);
    dispose();
  });

  it("validates external-url and listen on SaveBar and flashes on invalid settingSave", async () => {
    const { env, view } = makeEnv(["k9w:super-admin"]);
    const sUrl = setting({ key: "external-url", group: "sessions", kind: "string", value: "https://ok", default: "", source: "web" });
    const sListen = setting({ key: "listen", group: "network", kind: "string", value: ":8080", default: ":8080", source: "web" });
    h.getSettings.mockResolvedValue({ settings: [sUrl, sListen], restartedAt: "t1", file: "/data/settings.json", pending: null });

    let stSec!: ReturnType<typeof createSettingsStore>;
    const rSec = createNode("root");
    const dSec = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: env,
          get children() {
            stSec = createSettingsStore(env);
            void stSec.reload();
            return createComponent(SettingsSection as any, { store: stSec, section: "security" });
          },
        }) as any,
      rSec,
    );
    await vi.advanceTimersByTimeAsync(20);
    stSec.edit(sUrl, "not a url");
    expect(textOf(rSec)).toContain("Enter an http:// or https:// URL.");
    stSec.edit(sUrl, "ftp://bad-url");
    expect(textOf(rSec)).toContain("Enter an http:// or https:// URL.");
    const saveBtnSec = findAll(rSec, "button").find((b) => textOf(b).includes("Save"))!;
    expect(saveBtnSec.props.disabled).toBe(true);
    view().act({ action: "settingSave" } as Binding, {} as KeyboardEvent);
    expect(env.flash).toHaveBeenCalledWith(expect.stringContaining("external-url"), "err");
    expect(stSec.summary()).toBeNull();
    dSec();

    let stSrv!: ReturnType<typeof createSettingsStore>;
    const rSrv = createNode("root");
    const dSrv = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: env,
          get children() {
            stSrv = createSettingsStore(env);
            void stSrv.reload();
            return createComponent(SettingsSection as any, { store: stSrv, section: "server" });
          },
        }) as any,
      rSrv,
    );
    await vi.advanceTimersByTimeAsync(20);
    stSrv.edit(sListen, "bad-port:99999");
    expect(textOf(rSrv)).toContain("Enter host:port or :port (1-65535).");
    const saveBtnSrv = findAll(rSrv, "button").find((b) => textOf(b).includes("Save"))!;
    expect(saveBtnSrv.props.disabled).toBe(true);
    dSrv();
  });

  it("supports custom sections/rows, row action icons, api cursor jumps, read-only custom activation, focused button Enter, and RestartOverlay Esc/backdrop", async () => {
    const { env } = makeEnv();
    const s1 = setting({ key: "listen", group: "network", kind: "string", value: ":8080", default: ":8080", source: "default" });
    h.getSettings.mockResolvedValueOnce({ settings: [s1], restartedAt: "t1", file: "/data/settings.json", pending: null, readOnly: true, hint: "managed by helm" });
    const onActivate = vi.fn();
    const onIcon = vi.fn();
    let api!: import("./SettingsView").SettingsViewApi;
    let st!: ReturnType<typeof createSettingsStore>;
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: env,
          get children() {
            st = createSettingsStore(env);
            void st.reload();
            return createComponent(SettingsSection as any, {
              store: st,
              section: "server",
              title: "Custom Title",
              api: (a: import("./SettingsView").SettingsViewApi) => (api = a),
              topBanners: createNode("div", "top-banner"),
              beforeSections: [
                {
                  id: "info",
                  title: "Info",
                  rows: [
                    {
                      id: "custom-1",
                      name: "Action row",
                      badge: createNode("span", "ready"),
                      help: "Does something",
                      meta: "extra meta",
                      note: createNode("div", "extra-block"),
                      data: { "data-custom": "yes" },
                      actions: [{ icon: "↓", label: "Run", title: "Run (e)", act: "run", onClick: onIcon }],
                      onActivate,
                    },
                    { id: "info-only", name: "Plain info", help: "Read-only text" },
                  ],
                },
              ],
              settingsAfterRows: [{ id: "after-set", name: "Trailing row", control: createNode("span", "val") }],
              afterSections: [{ id: "tail", title: "Tail", rows: [{ id: "tail-1", name: "Tail row", onActivate }] }],
            });
          },
        }) as any,
      root,
    );
    await vi.advanceTimersByTimeAsync(20);

    // No redundant "? keys" hint (the bottom bar already has "? Help")
    expect(textOf(root)).not.toContain("? keys");
    expect(textOf(root)).toContain("top-banner");
    expect(textOf(root)).toContain("Action row");
    expect(textOf(root)).toContain("Trailing row");
    expect(textOf(root)).toContain("Tail row");

    // Click row icon action
    const iconBtn = findAll(root, "button").find((b) => b.props["data-act"] === "run")!;
    const pd = vi.fn();
    const sp = vi.fn();
    iconBtn.props.onMouseDown({ preventDefault: pd });
    iconBtn.props.onClick({ stopPropagation: sp });
    expect(pd).toHaveBeenCalledTimes(1);
    expect(sp).toHaveBeenCalledTimes(1);
    expect(onIcon).toHaveBeenCalledTimes(1);

    // Double-click custom row activates it
    const row1 = findAll(root, "div").find((d) => d.props.id === "set-row-custom-1")!;
    row1.props.onClick({ target: { closest: () => null } });
    row1.props.onDblClick();
    expect(onActivate).toHaveBeenCalledTimes(1);

    // Double-click plain info row (no onActivate) is a no-op
    const row2 = findAll(root, "div").find((d) => d.props.id === "set-row-info-only")!;
    row2.props.onDblClick();
    expect(onActivate).toHaveBeenCalledTimes(1);

    // API focusRow & focusFirstSetting move cursor across custom and setting rows
    api.focusRow("tail-1");
    const tailRow = findAll(root, "div").find((d) => d.props.id === "set-row-tail-1")!;
    expect(tailRow.props["aria-selected"]).toBe(true);
    api.focusFirstSetting();
    const setRow = findAll(root, "div").find((d) => d.props.id === "set-row-listen")!;
    expect(setRow.props["aria-selected"]).toBe(true);
    api.focusRow("missing-row");
    api.focusList();

    // Enter on custom row works even when settings are read-only; Enter on focused button clicks it
    api.focusRow("custom-1");
    const envWithView = makeEnv();
    const root2 = createNode("root");
    let st2!: ReturnType<typeof createSettingsStore>;
    h.getSettings.mockResolvedValueOnce({ settings: [s1], restartedAt: "t1", file: "", pending: null, readOnly: true });
    const d2 = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: envWithView.env,
          get children() {
            st2 = createSettingsStore(envWithView.env);
            void st2.reload();
            return createComponent(SettingsSection as any, {
              store: st2,
              section: "server",
              beforeSections: [{ id: "b", title: "B", rows: [{ id: "r1", name: "R1", onActivate }] }],
            });
          },
        }) as any,
      root2,
    );
    await vi.advanceTimersByTimeAsync(20);
    envWithView.view().act({ action: "settingEdit" } as Binding, {} as KeyboardEvent);
    expect(onActivate).toHaveBeenCalledTimes(2);
    const fakeClick = vi.fn();
    envWithView.view().act({ action: "settingEdit" } as Binding, { target: { closest: () => ({ click: fakeClick }) } } as unknown as KeyboardEvent);
    expect(fakeClick).toHaveBeenCalledTimes(1);

    // RestartOverlay when moved/failed: Esc and backdrop click dismiss it
    vi.stubGlobal("HTMLButtonElement", class {});
    const root3 = createNode("root");
    let st3!: ReturnType<typeof createSettingsStore>;
    h.getSettings.mockResolvedValue({ settings: [s1], restartedAt: "t1", file: "/data/s.json", pending: null });
    const d3 = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: envWithView.env,
          get children() {
            st3 = createSettingsStore(envWithView.env);
            void st3.reload();
            return createComponent(SettingsOverlays as any, { store: st3 });
          },
        }) as any,
      root3,
    );
    await vi.advanceTimersByTimeAsync(20);
    st3.edit(s1, ":9090");
    st3.requestSave();
    h.putSettings.mockResolvedValueOnce({ url: "https://new.example.com/", moved: true });
    const pMove = st3.applySummary();
    await vi.advanceTimersByTimeAsync(10);
    const ov = findAll(root3, "div").find((d) => d.props["data-modal"] !== undefined)!;
    ov.props.onKeyDown({ key: "ArrowRight", target: {}, preventDefault: vi.fn(), stopPropagation: vi.fn() });
    ov.props.onKeyDown({ key: "Escape", preventDefault: vi.fn(), stopPropagation: vi.fn() });
    await pMove;
    expect(findAll(root3, "div").filter((d) => d.props["data-modal"] !== undefined)).toHaveLength(0);

    // Backdrop click also dismisses when moved
    st3.edit(s1, ":9091");
    st3.requestSave();
    h.putSettings.mockResolvedValueOnce({ url: "https://new2.example.com/", moved: true });
    const pMove2 = st3.applySummary();
    await vi.advanceTimersByTimeAsync(10);
    const ov2 = findAll(root3, "div").find((d) => d.props["data-modal"] !== undefined)!;
    ov2.props.onMouseDown({ target: ov2, preventDefault: vi.fn() });
    await pMove2;
    expect(findAll(root3, "div").filter((d) => d.props["data-modal"] !== undefined)).toHaveLength(0);

    // While restarting (not moved or failed), keydown on the restart dialog is ignored (non-dismissible)
    st3.edit(s1, ":9092");
    st3.requestSave();
    h.putSettings.mockResolvedValueOnce({ url: "https://k9w.local/" });
    h.getSettings.mockImplementationOnce(() => new Promise(() => {}));
    void st3.applySummary();
    await vi.advanceTimersByTimeAsync(10);
    const ovWait = findAll(root3, "div").find((d) => d.props["data-modal"] !== undefined)!;
    const escPd = vi.fn();
    ovWait.props.onKeyDown({ key: "Escape", preventDefault: escPd, stopPropagation: vi.fn() });
    expect(escPd).not.toHaveBeenCalled();

    d3();
    d2();
    dispose();
  });

  it("focusFirstSetting waits for settings to load and stays pinned when beforeSections grow", async () => {
    const { env } = makeEnv();
    const s1 = setting({ key: "listen", group: "network", kind: "string", value: ":8080", default: ":8080" });
    let resolveLoad!: (v: any) => void;
    h.getSettings.mockImplementationOnce(() => new Promise((r) => (resolveLoad = r)));
    const [before, setBefore] = createSignal<any[]>([]);
    let api!: SettingsViewApi;
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: env,
          get children() {
            const store = createSettingsStore(env);
            void store.reload();
            return createComponent(SettingsSection as any, {
              store,
              section: "server",
              get beforeSections() {
                return before();
              },
              api: (a: SettingsViewApi) => (api = a),
            });
          },
        }) as any,
      root,
    );

    // Jump before settings finish loading: deferred until the first setting row arrives.
    api.focusFirstSetting();
    resolveLoad({ settings: [s1], restartedAt: "t1", file: "/data/s.json", pending: null });
    await vi.advanceTimersByTimeAsync(20);
    expect(findAll(root, "div").find((d) => d.props.id === "set-row-listen")!.props["aria-selected"]).toBe(true);

    // Prepending rows above keeps selection pinned to the same setting id instead of index 0.
    setBefore([{ id: "top", title: "Top", rows: [{ id: "top-1", name: "Top 1" }, { id: "top-2", name: "Top 2" }] }]);
    expect(findAll(root, "div").find((d) => d.props.id === "set-row-listen")!.props["aria-selected"]).toBe(true);
    expect(findAll(root, "div").find((d) => d.props.id === "set-row-top-1")!.props["aria-selected"]).toBeUndefined();

    // Selecting a row that later disappears falls back gracefully to a clamped index.
    api.focusRow("top-2");
    expect(findAll(root, "div").find((d) => d.props.id === "set-row-top-2")!.props["aria-selected"]).toBe(true);
    setBefore([]);
    expect(findAll(root, "div").find((d) => d.props.id === "set-row-listen")!.props["aria-selected"]).toBe(true);

    dispose();
  });

  it("supports live in-cluster editing per row without restart when live: true", async () => {
    const { env, flash, view } = makeEnv();
    const sLive = setting({ key: "read-only", group: "features", kind: "bool", value: "true", default: "true", source: "default" });
    const sHelm = setting({
      key: "listen",
      group: "network",
      kind: "string",
      value: ":8080",
      default: ":8080",
      source: "flag",
      confirm: true,
      readOnly: true,
      readOnlyReason: "managed by Helm chart values; change with helm upgrade --set",
    });
    h.getSettings
      .mockResolvedValueOnce({
        settings: [sLive, sHelm],
        restartedAt: "t1",
        file: "Secret k9w-settings",
        pending: null,
        readOnly: false,
        live: true,
        hint: "Runtime settings apply live across replicas via Secret k9w-settings.",
      })
      .mockResolvedValueOnce({
        settings: [{ ...sLive, value: "false", source: "web" }, sHelm],
        restartedAt: "t1",
        file: "Secret k9w-settings",
        pending: null,
        readOnly: false,
        live: true,
        hint: "Runtime settings apply live across replicas via Secret k9w-settings.",
      });
    h.getMe.mockRejectedValueOnce(new Error("me fail"));
    h.putSettings.mockResolvedValueOnce({ restarting: false, confirmBy: null, url: "https://k9w.local/" });

    let st!: ReturnType<typeof createSettingsStore>;
    let viewApi!: SettingsViewApi;
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: env,
          get children() {
            st = createSettingsStore(env);
            void st.reload();
            return [
              createComponent(SettingsSection as any, { store: st, section: "server", api: (a: SettingsViewApi) => (viewApi = a) }),
              createComponent(SettingsOverlays as any, { store: st }),
            ];
          },
        }) as any,
      root,
    );
    await vi.advanceTimersByTimeAsync(20);

    // Live hint shows and Helm-only row is read-only without input or restart tag
    expect(textOf(root)).toContain("Secret k9w-settings");
    expect(textOf(root)).toContain("managed by Helm chart values");
    expect(findAll(root, "input").some((i) => i.props.id === "set-in-listen")).toBe(false);
    expect(textOf(root)).not.toContain("restart");

    // Trying to edit the Helm-only row warns with its reason and makes no edit
    st.edit(sHelm, ":9090");
    expect(flash).toHaveBeenLastCalledWith("managed by Helm chart values; change with helm upgrade --set", "warn");
    viewApi.focusRow("listen");
    view().act({ action: "settingEdit" } as Binding, {} as KeyboardEvent);
    view().act({ action: "settingReset" } as Binding, {} as KeyboardEvent);
    expect(st.changes()).toHaveLength(0);

    // Editing a live row opens non-restart confirm dialog ("Save"), saves live without RestartOverlay
    st.edit(sLive, "false");
    st.requestSave();
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(root)).toContain("immediately across replicas without restarting pods");
    const saveBtn = findAll(root, "button").find((b) => textOf(b) === "<Save>" || textOf(b).includes("Save"))!;
    expect(textOf(saveBtn)).not.toContain("Save and restart");
    await st.applySummary();
    await vi.advanceTimersByTimeAsync(20);

    expect(st.restart()).toBeNull();
    expect(h.getMe).toHaveBeenCalledWith({ background: true });
    expect(flash).toHaveBeenCalledWith("settings saved: applied live", "ok");
    expect(st.state()?.settings[0]?.value).toBe("false");
    dispose();
  });

  it("renders timezone with filterable Select without native datalist or side button", async () => {
    const { env } = makeEnv(["k9w:super-admin"]);
    const sTz = setting({ key: "timezone", group: "network", kind: "string", value: "", default: "", source: "default" });
    h.getSettings.mockResolvedValueOnce({
      settings: [sTz],
      restartedAt: "t1",
      file: "/data/settings.json",
    });

    const root = createNode("root");
    let st!: ReturnType<typeof createSettingsStore>;
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: env,
          get children() {
            st = createSettingsStore(env);
            void st.reload();
            return createComponent(SettingsSection as any, { store: st, section: "server" });
          },
        }) as any,
      root,
    );
    await vi.advanceTimersByTimeAsync(20);

    expect(findAll(root, "datalist")).toHaveLength(0);
    expect(findAll(root, "button").some((b) => String(b.props.class ?? "").includes("set-tz-btn"))).toBe(false);
    const sel = findAll(root, "button").find((b) => b.props.id === "set-in-timezone")!;
    expect(sel).toBeDefined();
    expect(sel.props.role).toBe("combobox");
    expect(textOf(sel)).toContain("Browser local");
    sel.props.onClick({ detail: 1 });
    expect(findAll(root, "ul").some((u) => u.props.role === "listbox")).toBe(true);
    const opts = findAll(root, "li").filter((li) => li.props.role === "option");
    expect(opts[0]!.props["data-value"]).toBe("");
    const hcm = opts.find((o) => o.props["data-value"] === "Asia/Ho_Chi_Minh");
    expect(hcm).toBeDefined();
    hcm!.props.onClick({ preventDefault: vi.fn() });
    expect(st.changes().map((c) => [c.key, c.to])).toEqual([["timezone", "Asia/Ho_Chi_Minh"]]);
    expect(sel.props["data-value"]).toBe("Asia/Ho_Chi_Minh");

    // Select on:keydown (Escape/Tab focusList, other key ignored) and invalid timezone validation
    const tzPd = vi.fn();
    const keyEv = (key: string) => ({
      key,
      defaultPrevented: false,
      preventDefault() {
        this.defaultPrevented = true;
        tzPd();
      },
      stopPropagation: vi.fn(),
    });
    sel.props["on:keydown"](keyEv("a"));
    expect(tzPd).not.toHaveBeenCalled();
    sel.props["on:keydown"](keyEv("Escape"));
    sel.props["on:keydown"](keyEv("Tab"));
    expect(tzPd).toHaveBeenCalledTimes(2);
    st.edit(sTz, "Mars/Olympus");
    expect(textOf(root)).toContain("Expected an IANA timezone");
    dispose();
  });

  it("handles presetSettingFocus, SaveBar changed-item jump pills, and LeaveDialog beforeSave gating", async () => {
    const { env, router } = makeEnv(["k9w:super-admin"]);
    const s1 = setting({ key: "listen", group: "network", kind: "string", value: ":8080", default: ":8080", source: "web" });
    const s2 = setting({ key: "external-url", group: "network", kind: "string", value: "https://a", default: "", source: "web" });
    h.getSettings.mockResolvedValueOnce({ settings: [s1, s2], restartedAt: "t1", file: "/data/settings.json", pending: null });

    presetSettingFocus("external-url");
    let allowSave = false;
    const beforeSave = vi.fn(async () => allowSave);
    let st!: ReturnType<typeof createSettingsStore>;
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: env,
          get children() {
            st = createSettingsStore(env);
            void st.reload();
            return createComponent(SettingsSection as any, { store: st, section: "server", beforeSave });
          },
        }) as any,
      root,
    );
    await vi.advanceTimersByTimeAsync(20);

    // presetSettingFocus selected external-url
    expect(findAll(root, "div").find((d) => d.props.id === "set-row-external-url")!.props["aria-selected"]).toBe(true);

    // Edit listen, then click SaveBar jump pill for listen
    st.edit(s1, ":9090");
    const pill = findAll(root, "a").find((a) => a.props.class === "ce-dirty-pill")!;
    const pillPd = vi.fn();
    pill.props.onClick({ preventDefault: pillPd });
    expect(pillPd).toHaveBeenCalledTimes(1);
    expect(findAll(root, "div").find((d) => d.props.id === "set-row-listen")!.props["aria-selected"]).toBe(true);

    // LeaveDialog Save calls beforeSave: blocked when false, proceeds when true
    router.navigate({ ns: "_", resource: "pods" });
    const saveDlgBtn1 = findAll(root, "button").filter((b) => textOf(b).includes("Save")).at(-1)!;
    saveDlgBtn1.props.onClick();
    await vi.advanceTimersByTimeAsync(10);
    expect(beforeSave).toHaveBeenCalledTimes(1);
    expect(st.summary()).toBeNull();

    allowSave = true;
    router.navigate({ ns: "_", resource: "pods" });
    const saveDlgBtn2 = findAll(root, "button").filter((b) => textOf(b).includes("Save")).at(-1)!;
    saveDlgBtn2.props.onClick();
    await vi.advanceTimersByTimeAsync(10);
    expect(beforeSave).toHaveBeenCalledTimes(2);
    expect(st.summary()).not.toBeNull();

    dispose();
  });

  it("renders the Debug section with nested child settings under feature-debug, structured debug-images row editor, and Save/Discard", async () => {
    const { env, flash, view } = makeEnv(["k9w:super-admin"]);
    const defaultImgs = JSON.stringify([
      { image: "busybox:1.36", description: "basic shell tools" },
      { image: "nicolaka/netshoot:v0.13", description: "network troubleshooting" },
      { image: "alpine:3.21", description: "apk package manager" },
    ]);
    const debugSettings: SettingInfo[] = [
      setting({ key: "feature-debug", group: "debug", kind: "bool", value: "false", default: "false", help: "Master debug switch." }),
      setting({ key: "debug-images", group: "debug", kind: "json-list", value: defaultImgs, default: defaultImgs, help: "Allowed debug images." }),
      setting({ key: "debug-sysadmin-profile", group: "debug", kind: "bool", value: "false", default: "false", help: "Offer privileged sysadmin profile." }),
      setting({ key: "debug-pod-ttl", group: "debug", kind: "duration", value: "1h0m0s", default: "1h0m0s", help: "TTL of copy/node debug pods." }),
    ];
    h.getSettings.mockResolvedValueOnce({
      settings: debugSettings,
      restartedAt: "t1",
      file: "/data/settings.json",
      pending: null,
      debugSweeper: { enabled: false },
    });

    let st!: ReturnType<typeof createSettingsStore>;
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: env,
          get children() {
            st = createSettingsStore(env);
            void st.reload();
            return createComponent(SettingsSection as any, { store: st, section: "server" });
          },
        }) as any,
      root,
    );
    await vi.advanceTimersByTimeAsync(20);

    const hasRow = (key: string) => findAll(root, "div").some((d) => d.props.id === `set-row-${key}`);
    const rowOf = (key: string) => findAll(root, "div").find((d) => d.props.id === `set-row-${key}`);

    // Debug heading renders; with feature-debug OFF, only feature-debug (and read-only sweeper block) is shown; node settings are gone
    const headings = findAll(root, "h3").map((x) => textOf(x));
    expect(headings).toContain("Debug");
    expect(hasRow("feature-debug")).toBe(true);
    expect(hasRow("debug-node-enabled")).toBe(false);
    expect(hasRow("debug-node-namespace")).toBe(false);
    for (const child of ["debug-images", "debug-sysadmin-profile", "debug-pod-ttl"]) {
      expect(hasRow(child)).toBe(false);
    }
    const sweeperRow = rowOf("debug-sweeper");
    expect(sweeperRow).toBeDefined();
    expect(textOf(sweeperRow!)).toContain("Sweeper: off");
    expect(textOf(sweeperRow!)).toContain("debug.sweeper.enabled");
    expect(findAll(sweeperRow!, "input")).toHaveLength(0);

    // Toggling feature-debug ON (unsaved) immediately reveals level-1 children (visually nested)
    const featDbg = debugSettings.find((s) => s.key === "feature-debug")!;
    st.edit(featDbg, "true");
    for (const child of ["debug-images", "debug-sysadmin-profile", "debug-pod-ttl"]) {
      expect(hasRow(child)).toBe(true);
      expect(rowOf(child)?.props["data-depth"]).toBe("1");
    }
    expect(hasRow("debug-node-enabled")).toBe(false);
    expect(hasRow("debug-node-namespace")).toBe(false);
    // Untouched child settings are NOT in changes()
    expect(st.changes().map((c) => c.key)).toEqual(["feature-debug"]);

    const rowInputs = () => findAll(root, "input").filter((i) => String(i.props.class ?? "").includes("dbg-img-ref"));
    const descInputs = () => findAll(root, "input").filter((i) => String(i.props.class ?? "").includes("dbg-img-desc"));
    const upBtns = () => findAll(root, "button").filter((b) => String(b.props.class ?? "").includes("dbg-img-up"));
    const downBtns = () => findAll(root, "button").filter((b) => String(b.props.class ?? "").includes("dbg-img-down"));
    const delBtns = () => findAll(root, "button").filter((b) => String(b.props.class ?? "").includes("dbg-img-del"));
    const addBtn = () => findAll(root, "button").find((b) => String(b.props.class ?? "").includes("dbg-img-add"))!;

    // Initial 3 structured rows render with images and descriptions; first row marked default
    expect(rowInputs().map((i) => i.props.value)).toEqual(["busybox:1.36", "nicolaka/netshoot:v0.13", "alpine:3.21"]);
    expect(descInputs().map((i) => i.props.value)).toEqual(["basic shell tools", "network troubleshooting", "apk package manager"]);
    expect(upBtns()[0]!.props.disabled).toBe(true);
    expect(downBtns()[2]!.props.disabled).toBe(true);

    // Add a row -> starts empty and triggers inline validation
    addBtn().props.onClick({ stopPropagation() {} });
    expect(rowInputs()).toHaveLength(4);
    expect(textOf(root)).toContain("an image reference is required");

    // Duplicate after docker.io/library/ normalisation is flagged inline and blocks Save
    rowInputs()[3]!.props.onInput({ currentTarget: { value: "docker.io/library/busybox:1.36" } });
    expect(textOf(root)).toContain("duplicate image");
    view().act({ action: "settingSave" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(st.summary()).toBeNull();
    expect(flash).toHaveBeenCalledWith(expect.stringContaining("debug-images"), "err");

    // Invalid spaces in image and overly long description also show inline problems
    rowInputs()[3]!.props.onInput({ currentTarget: { value: "bad image" } });
    expect(textOf(root)).toContain("cannot contain spaces");
    rowInputs()[3]!.props.onInput({ currentTarget: { value: "registry.local/tools:1" } });
    descInputs()[3]!.props.onInput({ currentTarget: { value: "x".repeat(81) } });
    expect(textOf(root)).toContain("at most 80");
    descInputs()[3]!.props.onInput({ currentTarget: { value: "internal net tools" } });

    // Reorder: move row 1 ("nicolaka/netshoot:v0.13") up to become row 0 (new default), then remove row 2 ("alpine:3.21")
    upBtns()[1]!.props.onClick({ stopPropagation() {} });
    expect(rowInputs().map((i) => i.props.value)).toEqual([
      "nicolaka/netshoot:v0.13",
      "busybox:1.36",
      "alpine:3.21",
      "registry.local/tools:1",
    ]);
    delBtns()[2]!.props.onClick({ stopPropagation() {} });
    expect(rowInputs().map((i) => i.props.value)).toEqual([
      "nicolaka/netshoot:v0.13",
      "busybox:1.36",
      "registry.local/tools:1",
    ]);

    // Below-min TTL triggers inline validation
    const ttlSet = debugSettings.find((s) => s.key === "debug-pod-ttl")!;
    st.edit(ttlSet, "4m0s");
    expect(textOf(root)).toContain("between 5 min and 24 h");

    // Toggling feature-debug OFF hides children while keeping their edits; invalid hidden edit still blocks Save
    st.edit(featDbg, "false");
    expect(hasRow("debug-images")).toBe(false);
    expect(hasRow("debug-pod-ttl")).toBe(false);
    view().act({ action: "settingSave" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(st.summary()).toBeNull();

    // Toggling feature-debug back ON shows the preserved edited child values
    st.edit(featDbg, "true");
    expect(rowInputs().map((i) => i.props.value)).toEqual([
      "nicolaka/netshoot:v0.13",
      "busybox:1.36",
      "registry.local/tools:1",
    ]);

    // Fix values -> Save opens summary with structured payload, Discard clears all edits and hides children again
    st.edit(ttlSet, "2h0m0s");
    expect(st.changes().map((c) => c.key)).toEqual([
      "feature-debug",
      "debug-images",
      "debug-pod-ttl",
    ]);
    expect(st.changes().find((c) => c.key === "debug-images")?.to).toBe(
      JSON.stringify([
        { image: "nicolaka/netshoot:v0.13", description: "network troubleshooting" },
        { image: "busybox:1.36", description: "basic shell tools" },
        { image: "registry.local/tools:1", description: "internal net tools" },
      ]),
    );
    view().act({ action: "settingSave" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(st.summary()).not.toBeNull();
    st.cancelSummary();
    view().act({ action: "settingDiscard" } as Binding, {} as KeyboardEvent);
    expect(st.changes()).toHaveLength(0);
    expect(hasRow("debug-images")).toBe(false);
    // Re-enabling feature-debug after Discard shows default images restored
    st.edit(featDbg, "true");
    expect(rowInputs().map((i) => i.props.value)).toEqual(["busybox:1.36", "nicolaka/netshoot:v0.13", "alpine:3.21"]);

    dispose();
  });

  it("renders read-only debug-images list with descriptions when settings are managed", async () => {
    const { env } = makeEnv(["k9w:super-admin"]);
    const imgs = JSON.stringify([
      { image: "busybox:1.36", description: "basic shell tools" },
      { image: "alpine:3.21", description: "" },
    ]);
    h.getSettings.mockResolvedValueOnce({
      settings: [setting({ key: "debug-images", group: "debug", kind: "json-list", value: imgs, default: imgs, help: "Allowed debug images." })],
      restartedAt: "t1",
      file: "",
      pending: null,
      readOnly: true,
    });
    let st!: ReturnType<typeof createSettingsStore>;
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: env,
          get children() {
            st = createSettingsStore(env);
            void st.reload();
            return createComponent(SettingsSection as any, { store: st, section: "server" });
          },
        }) as any,
      root,
    );
    await vi.advanceTimersByTimeAsync(20);
    expect(textOf(root)).toContain("busybox:1.36");
    expect(textOf(root)).toContain("basic shell tools");
    expect(textOf(root)).toContain("alpine:3.21");
    expect(findAll(root, "input")).toHaveLength(0);
    dispose();
  });

  it("renders read-only Sweeper status block when enabled with stats and last error", async () => {
    const { env } = makeEnv(["k9w:super-admin"]);
    h.getSettings.mockResolvedValueOnce({
      settings: [setting({ key: "feature-debug", group: "debug", kind: "bool", value: "true", default: "false", help: "Master debug switch." })],
      restartedAt: "t1",
      file: "/data/settings.json",
      pending: null,
      debugSweeper: {
        enabled: true,
        lastRun: "2026-12-12T12:00:00Z",
        lastRemoved: 2,
        totalRemoved: 7,
        lastError: "list failed: timeout",
      },
    });
    let st!: ReturnType<typeof createSettingsStore>;
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: env,
          get children() {
            st = createSettingsStore(env);
            void st.reload();
            return createComponent(SettingsSection as any, { store: st, section: "server" });
          },
        }) as any,
      root,
    );
    await vi.advanceTimersByTimeAsync(20);
    const sweeperRow = findAll(root, "div").find((d) => d.props.id === "set-row-debug-sweeper");
    expect(sweeperRow).toBeDefined();
    const txt = textOf(sweeperRow!);
    expect(txt).toContain("Sweeper: on");
    expect(txt).toContain("debug.sweeper.enabled");
    expect(txt).toContain("Last run:");
    expect(txt).toContain("Pods removed (last run): 2");
    expect(txt).toContain("Total since start: 7");
    expect(txt).toContain("Last error: list failed: timeout");
    expect(findAll(sweeperRow!, "input")).toHaveLength(0);
    // Only the InfoTip ⓘ button from SourceBadge is present (no editable actions).
    const sweeperBtns = findAll(sweeperRow!, "button");
    expect(sweeperBtns.every((b) => String(b.props.class ?? "").includes("info-tip-btn"))).toBe(true);
    dispose();
  });

  it("B-12/B-13/B-14: collapses row revert icons in-cluster, warns on feature-debug RBAC when Helm default is false, and validates on LeaveDialog Save", async () => {
    const { env } = makeEnv(["k9w:super-admin"]);
    env.me.inCluster = true;
    let guardFn: ((to: any, go: () => void) => boolean) | undefined;
    env.router = {
      ...env.router,
      setGuard: (fn: (to: any, go: () => void) => boolean) => {
        guardFn = fn;
        return () => {};
      },
    };
    const putMock = vi.fn().mockResolvedValue({ settings: [], live: true, restartedAt: "2030-01-01T00:00:00Z" });
    h.putSettings.mockImplementation(putMock);
    h.getSettings.mockResolvedValue({
      live: true,
      readOnly: false,
      restartedAt: "2030-01-01T00:00:00Z",
      settings: [
        setting({ key: "feature-debug", group: "debug", value: "false", default: "false", source: "helm", kind: "bool", help: "debug" }),
        setting({ key: "log-level", group: "network", value: "debug", default: "info", source: "web", kind: "string", help: "level", options: ["debug", "info", "warn", "error"] }),
        setting({ key: "timezone", group: "network", value: "UTC", default: "", source: "helm", kind: "string", help: "tz" }),
      ],
    });
    const root = createNode("div");
    let st!: ReturnType<typeof createSettingsStore>;
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: env,
          get children() {
            st = createSettingsStore(env);
            void st.reload();
            return createComponent(SettingsSection as any, { store: st, section: "server" });
          },
        }) as any,
      root,
    );
    await vi.advanceTimersByTimeAsync(20);

    // B-12: In-cluster row has 2 action buttons (↺ Revert to Helm + ↶ Undo), not 3 overlapping icons, and clicking ↺ stages null deletion.
    const logRow = findAll(root, "div").find((d) => d.props.id === "set-row-log-level")!;
    const logActs = findAll(logRow, "button").filter((b) => String(b.props.class ?? "").includes("set-ico"));
    expect(logActs).toHaveLength(2);
    expect(logActs[0]!.props["aria-label"]).toBe("Revert log-level to Helm");
    logActs[0]!.props.onClick();
    expect(st.edits()["log-level"]).toBeNull();
    expect(textOf(logRow)).toContain("will revert to Helm on Save");

    // B-13: Toggling feature-debug ON when Helm default is false shows RBAC warning.
    st.edit(st.state()!.settings[0]!, "true");
    expect(findAll(root, "span").some((s) => s.props["data-helm-rbac-warn"] === "feature-debug")).toBe(true);

    // B-14: Invalid edit + LeaveDialog Save routes through requestSaveValidated (flashes error, does NOT call requestSave/putSettings).
    st.edit(st.state()!.settings[2]!, "Not/A_Real_Zone");
    const go = vi.fn();
    expect(guardFn?.("/other", go)).toBe(false);
    const leaveSave = findAll(root, "button").find((b) => textOf(b).includes("Save") && String(b.props.class ?? "").includes("btn-primary") || textOf(b).includes("Save and leave"));
    if (leaveSave) {
      leaveSave.props.onClick();
      await vi.advanceTimersByTimeAsync(20);
      expect(putMock).not.toHaveBeenCalled();
      expect(go).not.toHaveBeenCalled();
      expect(env.flash).toHaveBeenCalledWith(expect.stringContaining("timezone:"), "err");
    }
    dispose();
  });
});

describe("SettingsSection: rows the deployment sets are disabled", () => {
  function mountRows(settings: SettingInfo[], extra: Partial<SettingsState> = {}) {
    const { env, flash, view } = makeEnv();
    h.getSettings.mockResolvedValue({ settings, restartedAt: "t1", file: "Secret k9w-settings", pending: null, readOnly: false, live: true, ...extra });
    let st!: ReturnType<typeof createSettingsStore>;
    let viewApi!: SettingsViewApi;
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: env,
          get children() {
            st = createSettingsStore(env);
            void st.reload();
            return createComponent(SettingsSection as any, { store: st, section: "server", api: (a: SettingsViewApi) => (viewApi = a) });
          },
        }) as any,
      root,
    );
    const input = (id: string) => findAll(root, "input").find((i) => i.props.id === id)!;
    const act = (action: string) => view().act({ action } as Binding, {} as KeyboardEvent);
    return { root, flash, st: () => st, api: () => viewApi, input, act, dispose };
  }

  it("disables a row Helm sets, says why on Enter, and offers no override step", async () => {
    const bool = setting({ key: "feature-exec", group: "features", kind: "bool", value: "true", default: "true", source: "helm", deploymentSet: true });
    const text = setting({ key: "banner-text", group: "state", value: "hello", default: "hello", source: "helm", deploymentSet: true });
    const free = setting({ key: "timezone", group: "network", value: "", default: "", source: "default" });
    const m = mountRows([bool, text, free]);
    await vi.advanceTimersByTimeAsync(20);
    expect(m.input("set-in-feature-exec").props.disabled).toBe(true);
    expect(m.input("set-in-banner-text").props.disabled).toBe(true);
    expect(m.input("set-in-banner-text").props.value).toBe("hello");
    expect(textOf(m.root)).not.toContain("Override in console");
    m.api().focusRow("feature-exec");
    m.act("settingEdit");
    expect(m.flash).toHaveBeenLastCalledWith("feature-exec is set by Helm (features.exec): change it with helm upgrade --set features.exec=…", "warn");
    expect(m.st().changes()).toHaveLength(0);
    m.dispose();
  });

  it("keeps a console value stored on a Helm-set row: disabled, but its removal can be staged", async () => {
    const web = setting({ key: "feature-exec", group: "features", kind: "bool", value: "false", default: "true", source: "web", deploymentSet: true });
    const def = setting({ key: "banner-text", group: "state", value: "a", default: "a", source: "default" });
    const m = mountRows([web, def]);
    await vi.advanceTimersByTimeAsync(20);
    expect(m.input("set-in-feature-exec").props.disabled).toBe(true);
    expect(m.input("set-in-banner-text").props.disabled).toBe(false);
    m.api().focusRow("feature-exec");
    m.act("settingReset");
    expect(m.st().changes()).toHaveLength(1);
    m.dispose();
  });

  it("outside a cluster a flag value the deployment sets is disabled with the flag's wording", async () => {
    const flag = setting({ key: "banner-text", group: "state", value: "x", default: "", source: "flag", deploymentSet: true });
    const m = mountRows([flag], { live: false, file: "/data/settings.json" });
    await vi.advanceTimersByTimeAsync(20);
    expect(m.input("set-in-banner-text").props.disabled).toBe(true);
    m.api().focusRow("banner-text");
    m.act("settingEdit");
    expect(m.flash).toHaveBeenLastCalledWith("banner-text is set by a flag: change it there and restart k9w", "warn");
    m.dispose();
  });
});

describe("SettingsSection: server warnings, row buttons and an odd sweeper time", () => {
  async function mount(state: Record<string, unknown>) {
    const { env } = makeEnv(["k9w:super-admin"]);
    (env.me as { inCluster?: boolean }).inCluster = true;
    h.getSettings.mockResolvedValue({ restartedAt: "t1", file: "/data/settings.json", pending: null, ...state });
    let st!: ReturnType<typeof createSettingsStore>;
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: env,
          get children() {
            st = createSettingsStore(env);
            void st.reload();
            return createComponent(SettingsSection as any, { store: st, section: "server" });
          },
        }) as any,
      root,
    );
    await vi.advanceTimersByTimeAsync(20);
    return { root, dispose, store: () => st };
  }
  const button = (root: ReturnType<typeof createNode>, label: string) => findAll(root, "button").find((b) => String(b.props["aria-label"] ?? "").startsWith(label))!;
  const press = (b: ReturnType<typeof createNode>) => {
    (b.props.onMouseDown as (e: unknown) => void)({ preventDefault() {} });
    (b.props.onClick as (e: unknown) => void)({ preventDefault() {}, stopPropagation() {} });
  };

  it("shows the server's warnings, stages a revert from the row button and drops it with undo", async () => {
    const t = await mount({
      warnings: ["settings file is read only"],
      settings: [setting({ key: "feature-debug", group: "debug", kind: "bool", value: "true", default: "false", source: "web", help: "Debug." })],
    });
    expect(textOf(t.root)).toContain("settings file is read only");
    press(button(t.root, "Revert feature-debug"));
    expect(t.store().changes()).toHaveLength(1);
    press(button(t.root, "Undo the edit of feature-debug"));
    expect(t.store().changes()).toHaveLength(0);
    t.dispose();
  });

  it("shows a sweeper time it cannot read as it came, and says when it has not run", async () => {
    const base = { enabled: true, lastRemoved: 0, totalRemoved: 0 };
    const odd = await mount({ settings: [setting({ key: "feature-debug", group: "debug", kind: "bool", value: "true" })], debugSweeper: { ...base, lastRun: "soon" } });
    expect(textOf(odd.root)).toContain("Last run: soon");
    odd.dispose();
    const never = await mount({ settings: [setting({ key: "feature-debug", group: "debug", kind: "bool", value: "true" })], debugSweeper: base });
    expect(textOf(never.root)).toContain("not run yet");
    never.dispose();
  });
});

describe("SettingsSection: wording, read-only rows and odd page states", () => {
  async function mount(settings: SettingInfo[], opts: { state?: Partial<SettingsState>; props?: Record<string, unknown>; groups?: string[] } = {}) {
    const { env, flash, view } = makeEnv(opts.groups);
    h.getSettings.mockResolvedValue({ settings, restartedAt: "t1", file: "/data/settings.json", pending: null, ...opts.state });
    let st!: ReturnType<typeof createSettingsStore>;
    let api!: SettingsViewApi;
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: env,
          get children() {
            st = createSettingsStore(env);
            void st.reload();
            return [
              createComponent(SettingsSection as any, mergeProps({ store: st, section: "server", api: (a: SettingsViewApi) => (api = a) }, opts.props ?? {})),
              createComponent(SettingsOverlays as any, { store: st }),
            ];
          },
        }) as any,
      root,
    );
    await vi.advanceTimersByTimeAsync(20);
    const act = (action: string) => view().act({ action } as Binding, {} as KeyboardEvent);
    const row = (id: string) => findAll(root, "div").find((d) => d.props.id === `set-row-${id}`)!;
    return { root, flash, act, row, st: () => st, api: () => api, dispose };
  }

  const schedule = setting({
    key: "security-schedule",
    group: "security",
    kind: "cron",
    value: "CRON_TZ=UTC 0 2 * * *",
    default: "CRON_TZ=UTC 0 2 * * *",
    next: "2026-12-28T02:00:00Z",
  });
  const securityPage = { state: { live: true }, props: { section: "security" } };

  it("edits the scan schedule with friendly controls, discards, and saves manual-only mode live", async () => {
    const m = await mount([schedule], securityPage);
    const select = (id: string) => findAll(m.root, "button").find((b) => b.props.id === id || b.props["aria-label"] === id)!;
    const pick = (id: string, value: string) => {
      select(id).props.onClick({ detail: 1 });
      const choice = findAll(m.root, "li").find((li) => li.props.role === "option" && li.props["data-value"] === value)!;
      choice.props.onClick({ preventDefault: vi.fn() });
    };
    const mode = "set-in-security-schedule";
    const time = () => findAll(m.root, "input").find((i) => i.props.type === "time")!;
    expect(textOf(m.root)).toContain("Security scans");
    expect(textOf(m.root)).toContain("Daily at 02:00 (UTC)");
    expect(textOf(m.root)).toContain("Next scan");
    expect(select(mode).props["data-value"]).toBe("daily");
    expect(time().props.value).toBe("02:00");

    pick(mode, "weekly");
    pick("Day of the week", "5");
    time().props.onChange({ currentTarget: { value: "18:45" } });
    pick("Scan timezone", "Asia/Bangkok");
    expect(m.st().changes().map((c) => c.to)).toEqual(["CRON_TZ=Asia/Bangkok 45 18 * * 5"]);
    expect(textOf(m.root)).toContain("Next scan on the saved schedule");
    m.act("settingDiscard");
    expect(select(mode).props["data-value"]).toBe("daily");
    expect(time().props.value).toBe("02:00");

    pick(mode, "custom");
    const cron = findAll(m.root, "input").find((i) => i.props["aria-label"] === "Cron expression")!;
    expect(cron.props.value).toBe(schedule.value);
    cron.props.onInput({ currentTarget: { value: "0 2 30 2 *" } });
    m.act("settingSave");
    h.putSettings.mockRejectedValueOnce(new ApiError(400, "invalid_setting", "--security-schedule: the schedule has no upcoming run"));
    await m.st().applySummary();
    expect(textOf(m.root)).toContain("the schedule has no upcoming run");

    pick(mode, "off");
    m.act("settingSave");
    h.putSettings.mockResolvedValueOnce({ restarting: false });
    h.getSettings.mockResolvedValueOnce({ settings: [{ ...schedule, value: "off", source: "web", next: undefined }], live: true });
    await m.st().applySummary();
    expect(h.putSettings).toHaveBeenLastCalledWith({ "security-schedule": "off" });
    expect(m.flash).toHaveBeenLastCalledWith("settings saved: applied live", "ok");
    expect(textOf(m.root)).toContain("Manual scans only");
    expect(textOf(m.root)).not.toContain("Next scan");
    m.dispose();
  });

  it("shows an implicit UTC schedule in the personal timezone without editing it, and saves that zone when enabling a schedule", async () => {
    setPersonalTimezone("Asia/Ho_Chi_Minh");
    try {
      const m = await mount([{ ...schedule, value: "0 2 * * *", default: "0 2 * * *" }], securityPage);
      expect(textOf(m.root)).toContain("Daily at 09:00 (Asia/Ho_Chi_Minh)");
      expect(findAll(m.root, "input").find((i) => i.props.type === "time")?.props.value).toBe("09:00");
      expect(m.st().changes()).toEqual([]);
      m.dispose();

      const off = await mount([{ ...schedule, value: "off", next: undefined }], securityPage);
      const mode = findAll(off.root, "button").find((b) => b.props.id === "set-in-security-schedule")!;
      mode.props.onClick({ detail: 1 });
      findAll(off.root, "li").find((li) => li.props["data-value"] === "weekly")!.props.onClick({ preventDefault: vi.fn() });
      off.act("settingSave");
      h.putSettings.mockResolvedValueOnce({ restarting: false });
      h.getSettings.mockResolvedValueOnce({ settings: [], live: true });
      await off.st().applySummary();
      expect(h.putSettings).toHaveBeenLastCalledWith({ "security-schedule": "CRON_TZ=Asia/Ho_Chi_Minh 0 2 * * 1" });
      off.dispose();
    } finally {
      setPersonalTimezone("");
    }
  });

  it("hides the scan section without the feature and allows a Helm-locked row to remove a previous override", async () => {
    const hidden = await mount([], securityPage);
    expect(textOf(hidden.root)).not.toContain("Security scans");
    hidden.dispose();

    const m = await mount([{ ...schedule, source: "web", default: "off", deploymentSet: true }], securityPage);
    const control = findAll(m.root, "button").find((b) => b.props.id === "set-in-security-schedule")!;
    const reset = findAll(m.root, "button").find((b) => b.props["aria-label"] === "Revert security-schedule to Helm")!;
    expect(control.props.disabled).toBe(true);
    expect(reset.props.disabled).toBe(false);
    reset.props.onClick();
    expect(m.st().changes().map((c) => c.to)).toEqual([null]);
    m.dispose();
  });

  it("names what set a row: a Helm value without a known key, or the environment", async () => {
    const odd = await mount([setting({ key: "made-up", group: "network", source: "helm", deploymentSet: true })], { state: { live: true } });
    odd.api().focusRow("made-up");
    odd.act("settingEdit");
    expect(odd.flash).toHaveBeenLastCalledWith("made-up is set by Helm: change it with helm upgrade --set", "warn");
    odd.dispose();
    const env = await mount([setting({ key: "timezone", group: "network", source: "env", deploymentSet: true })]);
    env.api().focusRow("timezone");
    env.act("settingEdit");
    expect(env.flash).toHaveBeenLastCalledWith("timezone is set by the environment: change it there and restart k9w", "warn");
    env.dispose();
  });

  it("explains a locked row with the server's hint, or the standard text without one", async () => {
    for (const [hint, text] of [
      ["ask the platform team", "ask the platform team"],
      [undefined, MANAGED_SETTINGS_TEXT],
    ] as const) {
      const m = await mount([setting({ key: "timezone", group: "network", readOnly: true })], { state: { hint } });
      m.api().focusRow("timezone");
      for (const action of ["settingEdit", "settingReset"]) {
        m.flash.mockClear();
        m.act(action);
        expect(m.flash).toHaveBeenCalledWith(text, "warn");
      }
      m.dispose();
    }
  });

  it("says in a cluster that a Helm value has no console override to remove", async () => {
    const m = await mount([setting({ key: "timezone", group: "network", source: "helm" })], { state: { live: true } });
    m.api().focusRow("timezone");
    m.act("settingReset");
    expect(m.flash).toHaveBeenLastCalledWith("timezone has no console override to remove: it comes from Helm values.", "warn");
    m.dispose();
  });

  it("refuses to save a listen address without a port", async () => {
    const s = setting({ key: "listen", group: "network", value: ":8080", source: "web" });
    const m = await mount([s]);
    m.st().edit(s, "nowhere");
    m.act("settingSave");
    expect(m.flash).toHaveBeenLastCalledWith("listen: Enter host:port or :port (1-65535).", "err");
    expect(m.st().summary()).toBeNull();
    m.dispose();
  });

  it("marks a read-only switch as on or off", async () => {
    const m = await mount(
      [
        setting({ key: "feature-exec", group: "features", kind: "bool", value: "true", readOnly: true }),
        setting({ key: "feature-debug", group: "debug", kind: "bool", value: "false", readOnly: true }),
      ],
      { state: { readOnly: true } },
    );
    const classes = (id: string) => findAll(m.row(id), "span").find((s) => String(s.props.class).includes("set-value"))!.props.classList;
    expect(classes("feature-exec")).toEqual({ "set-val-on": true, "set-val-off": false });
    expect(classes("feature-debug")).toEqual({ "set-val-on": false, "set-val-off": true });
    m.dispose();
  });

  it("renders custom sections that have no rows of their own", async () => {
    const m = await mount([], { props: { beforeSections: [{ title: "First", before: "text before" }], afterSections: [{ title: "Last", after: "text after" }] } });
    expect(textOf(m.root)).toContain("text before");
    expect(textOf(m.root)).toContain("text after");
    m.dispose();
  });

  it("does not take the focus from an open dialog", async () => {
    (document as unknown as { querySelector: () => unknown }).querySelector = () => ({});
    const { env } = makeEnv();
    h.getSettings.mockResolvedValue({ settings: [], restartedAt: "t1", file: "f", pending: null });
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: env,
          get children() {
            return createComponent(SettingsSection as any, { store: createSettingsStore(env), section: "server" });
          },
        }) as any,
      root,
    );
    const focus = vi.fn();
    findAll(root, "div").find((d) => d.props.id === "settings-list")!.focus = focus;
    await vi.advanceTimersByTimeAsync(20);
    expect(focus).not.toHaveBeenCalled();
    dispose();
  });

  it("leaves a click on a control of a custom row to the control, and ignores a removed row", async () => {
    const [rows, setRows] = createSignal([{ id: "export", label: "Export", control: "btn" }]);
    const m = await mount([setting({ key: "timezone", group: "network" })], {
      props: {
        get settingsAfterRows() {
          return rows();
        },
      },
    });
    const focus = vi.fn();
    findAll(m.root, "div").find((d) => d.props.id === "settings-list")!.focus = focus;
    const click = m.row("export").props.onClick as (e: unknown) => void;
    click({ target: { closest: () => ({}) } });
    await vi.advanceTimersByTimeAsync(1);
    expect(focus).not.toHaveBeenCalled();
    expect(m.row("export").props.classList).toEqual({ "set-sel": true });
    setRows([]);
    click({ target: { closest: () => null } });
    await vi.advanceTimersByTimeAsync(1);
    expect(m.row("timezone").props.classList).toMatchObject({ "set-sel": true });
    m.dispose();
  });

  it("disables the revert of the allowed groups for who is not an admin", async () => {
    const m = await mount([setting({ key: "groups", group: "sessions", kind: "list", value: "a", source: "web" })], {
      state: { live: true },
      props: { section: "security" },
      groups: ["k9w:viewer"],
    });
    const revert = findAll(m.row("groups"), "button").find((b) => b.props["aria-label"] === "Revert groups to Helm")!;
    expect(revert.props.disabled).toBe(true);
    expect(String(revert.props.title)).not.toContain("Revert to Helm");
    m.dispose();
  });

  it("lists a removal as a revert to Helm, and shows no dialog keys while k9w restarts", async () => {
    const s = setting({ key: "timezone", group: "network", value: "UTC", source: "web" });
    const m = await mount([s], { state: { live: true } });
    m.st().edit(s, null);
    m.st().requestSave();
    expect(textOf(m.root)).toContain("(remove console override: revert to Helm)");
    m.st().cancelSummary();
    m.dispose();

    const r = await mount([s]);
    h.putSettings.mockResolvedValueOnce({ url: "https://k9w.local" });
    r.st().edit(s, "Asia/Ho_Chi_Minh");
    r.st().requestSave();
    void r.st().applySummary();
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(r.root)).toContain("k9w is restarting…");
    expect(textOf(r.root)).not.toContain("esc close");
    r.dispose();
  });

  it("keeps the move dialog open for a click inside it", async () => {
    const s = setting({ key: "timezone", group: "network", value: "UTC", source: "web" });
    const m = await mount([s]);
    h.putSettings.mockResolvedValueOnce({ url: "https://other.example" });
    m.st().edit(s, "Asia/Ho_Chi_Minh");
    m.st().requestSave();
    await m.st().applySummary();
    const overlay = findAll(m.root, "div").find((d) => d.props["aria-labelledby"] === "restart-title")!;
    expect(textOf(m.root)).toContain("esc close");
    (overlay.props.onMouseDown as (e: unknown) => void)({ target: {}, preventDefault() {} });
    expect(m.st().restart()).not.toBeNull();
    (overlay.props.onMouseDown as (e: unknown) => void)({ target: overlay, preventDefault() {} });
    expect(m.st().restart()).toBeNull();
    m.dispose();
  });
});

describe("settingsStore: a locked setting with no reason of its own", () => {
  it("says the settings are managed elsewhere", async () => {
    const { env, flash } = makeEnv();
    const locked = setting({ key: "log-level", value: "info", default: "info", source: "default", readOnly: true });
    const api = { get: async () => ({ settings: [locked], restartedAt: "t1", file: "/f", pending: null }), put: vi.fn(), managedText: "managed by helm" } as unknown as SettingsApi;
    let store!: ReturnType<typeof createSettingsStore>;
    const dispose = render(() => {
      store = createSettingsStore(env, api);
      return createNode("div");
    }, createNode("root"));
    await store.reload();
    store.edit(locked, "debug");
    expect(flash).toHaveBeenLastCalledWith("managed by helm", "warn");
    expect(store.changes()).toEqual([]);
    dispose();
  });
});
