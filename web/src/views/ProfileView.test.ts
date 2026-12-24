import { createSignal } from "solid-js";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import type { ClusterInfo, Me } from "../api";
import type { Binding } from "../keys";
import { notifyPrefsApplied, setPrefChangedHandler } from "../prefsBus";
import type { ProfileSection } from "../profile";
import { clearLastViewedRoute, LAST_VIEWED_VALUE, noteLastViewedRoute, PULSES_START, readStartPath } from "../startPage";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { readWrap, writeWrap } from "../text/wrap";
import { noteServerTimezone, personalTimezone, setPersonalTimezone } from "../timezone";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import ProfileView, { type FocusRequest } from "./ProfileView";

const frame = vi.hoisted(() => ({ title: (): { name: string; count?: string } | undefined => undefined, splitKey: (): string => "" }));

vi.mock("../components/Frame", () => ({
  Frame: (p: any) => {
    frame.title = () => p.title;
    return [createNode("frame"), p.children];
  },
  Banner: (p: any) => [createNode("banner", p.level), p.children],
}));

vi.mock("../components/Splitter", () => ({
  Splitter: (p: any) => {
    frame.splitKey = () => p.storeKey;
    return createNode("splitter");
  },
}));

const flush = () => new Promise<void>((r) => setImmediate(r));

function jsonRes(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

const VIEWER_ME: Me = {
  username: "vera",
  groups: ["k9w:viewer", "team-alpha"],
  features: { readOnly: true, exec: false, secretReveal: false, portForward: false, ai: true },
  csrfToken: "tok",
  mode: "local",
  cluster: "default",
  clusterId: "default",
  access: { role: "viewer", all: false, namespaces: ["ns-a", "ns-b"] },
};

const CLUSTERS: ClusterInfo[] = [
  { id: "default", displayName: "Primary", server: "https://k8s:6443", primary: true, status: "ok", role: "viewer", all: false, namespaces: ["ns-a", "ns-b"] },
  { id: "prod", displayName: "Production", server: "https://prod:6443", primary: false, status: "ok", role: "cluster-admin", all: true, label: "PROD", color: "red" },
  { id: "lab", displayName: "Lab", server: "https://lab:6443", primary: false, status: "unreachable", role: "editor", all: true },
];

class FakeInput {}

function setupStorage() {
  const map = new Map<string, string>();
  vi.stubGlobal("localStorage", {
    getItem: (k: string) => map.get(k) ?? null,
    setItem: (k: string, v: string) => map.set(k, v),
    removeItem: (k: string) => map.delete(k),
  });
  return map;
}

function mountProfile(opts: {
  me?: Me;
  initialSection?: ProfileSection;
  clusters?: () => readonly ClusterInfo[] | null;
  clustersError?: () => string | null;
  initialTarget?: FocusRequest;
  setGuard?: (g: (to: unknown, go: () => void) => boolean) => () => void;
} = {}) {
  const [section, setSection] = createSignal<ProfileSection>(opts.initialSection ?? "overview");
  const [focusTarget, setFocusTarget] = createSignal<FocusRequest | undefined>(opts.initialTarget);
  let view: ViewHandle | null = null;
  const flash = vi.fn();
  const back = vi.fn();
  const navigate = vi.fn((r: any) => {
    if (r?.name) setSection(r.name as ProfileSection);
  });
  const onPassword = vi.fn();
  const onTheme = vi.fn();
  const onApiKeys = vi.fn();

  const env = {
    me: opts.me ?? VIEWER_ME,
    router: { navigate, setGuard: opts.setGuard },
    setView: (v: ViewHandle | null) => {
      view = v;
    },
    flash,
    back,
  } as unknown as Env;

  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(ProfileView as any, {
            get section() {
              return section();
            },
            clusters: opts.clusters,
            clustersError: opts.clustersError,
            focusTarget,
            onPassword,
            onTheme,
            onApiKeys,
          });
        },
      }) as any,
    root,
  );
  return { root, env, flash, back, navigate, section, setSection, setFocusTarget, onPassword, onTheme, onApiKeys, view: () => view!, dispose };
}

function wirePanelDom(panel: Node) {
  const scrollIntoView = vi.fn();
  (panel as any).scrollIntoView = scrollIntoView;
  (panel as any).closest = (sel: string) => (sel === ".passkeys" ? panel : sel === ".sessions" && String(panel.props.class).includes("sessions") ? panel : null);
  (panel as any).contains = (el: unknown) => el === panel || findAll(panel, "div").includes(el as Node) || findAll(panel, "button").includes(el as Node);
  const listEl = findAll(panel, "div").find((d) => d.props.class === "passkeys-list");
  if (listEl) (listEl as any).closest = (sel: string) => (sel === ".passkeys-list" ? listEl : (panel as any).closest(sel));
  (panel as any).querySelector = (sel: string) => {
    if (sel === ".passkeys-list") return findAll(panel, "div").find((d) => d.props.class === "passkeys-list") ?? null;
    if (sel === ".passkeys-add:not([disabled])") return findAll(panel, "button").find((b) => String(b.props.class).includes("passkeys-add") && !b.props.disabled) ?? null;
    const m = sel.match(/\[data-row="(\d+)"\]/);
    if (m) {
      const row = findAll(panel, "div").find((d) => d.props["data-row"] === Number(m[1]));
      if (row) (row as any).scrollIntoView = scrollIntoView;
      return row ?? null;
    }
    return null;
  };
  return scrollIntoView;
}

beforeAll(async () => {
  await Promise.all([
    import("../auth/totp/TotpPanel"),
    import("../auth/totp/TotpSetupDialog"),
    import("../auth/passkeys/PasskeysPanel"),
    import("../auth/sessions/SessionsPanel"),
    import("../auth/telegram/TelegramPanel"),
    import("./ProfileAiPanel"),
    import("./ActivityPanel"),
  ]);
}, 60_000);

beforeEach(() => {
  setupStorage();
  clearLastViewedRoute();
  noteServerTimezone("");
  setPersonalTimezone("");
  vi.stubGlobal("HTMLInputElement", FakeInput);
  vi.stubGlobal("PublicKeyCredential", function () {});
  vi.stubGlobal("navigator", { credentials: { create: vi.fn() }, clipboard: { writeText: vi.fn().mockResolvedValue(undefined) } });
  vi.stubGlobal("document", {
    activeElement: null,
    getElementById: () => null,
    querySelector: () => null,
    querySelectorAll: () => [],
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  });
});

afterEach(() => {
  setPrefChangedHandler(undefined);
  clearLastViewedRoute();
  noteServerTimezone("");
  setPersonalTimezone("");
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("ProfileView", () => {
  it("allows a viewer to open every section and shows Overview identity, checklist and cluster roles", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        const u = String(url);
        if (u.includes("/api/auth/webauthn/credentials")) {
          return jsonRes({ available: true, reason: "", rpId: "k9w.local", max: 10, totp: true, recoveryCodes: 2, credentials: [] });
        }
        if (u.includes("/api/auth/sessions")) {
          return jsonRes({
            idleSeconds: 1800,
            sessions: [
              { id: "s1", current: true, createdAt: "2026-03-01T10:00:00Z", lastSeenAt: "2026-03-01T10:05:00Z", address: "10.0.0.1", agent: "Firefox" },
              { id: "s2", current: false, createdAt: "2026-03-01T10:00:00Z", lastSeenAt: "2026-03-01T10:05:00Z", address: "10.0.0.2", agent: "Chrome" },
            ],
          });
        }
        if (u.includes("/api/auth/telegram")) {
          return jsonRes({ available: true, paired: false, totpEnabled: true, bots: ["k9w_bot"] });
        }
        if (u.includes("/api/ai/config")) return jsonRes({ models: [], readOnly: true, toolCallsPerTurn: 0, userKeys: true });
        if (u.includes("/api/ai/keys")) return jsonRes({ providers: [{ id: "claude", label: "Claude", type: "anthropic", allowUserKeys: true, hasOwnKey: false, hasSharedKey: true }] });
        if (u.includes("/api/ai/conversations")) return jsonRes({ conversations: [] });
        if (u.includes("/api/auth/activity")) return jsonRes({ events: [], more: false, source: "file" });
        if (u.includes("/api/auth/stats")) {
          return jsonRes({
            range: "7d",
            step: "day",
            from: 1000,
            to: 2000,
            now: 1500,
            points: [{ t: 1000, loginsOk: 2, loginsFailed: 0, writes: 1, secretReveals: 0, execs: 0, portForwards: 0, aiQuestions: 1 }],
            totals: { loginsOk: 2, loginsFailed: 0, writes: 1, secretReveals: 0, execs: 0, portForwards: 0, aiQuestions: 1, refused: 0 },
            writes: [{ name: "apply", count: 1 }],
            source: "file",
          });
        }
        return jsonRes({ clusters: [] });
      }),
    );

    const t = mountProfile({
      me: { ...VIEWER_ME, access: { role: "editor", all: false, namespaces: ["ns-a", "ns-b"], nsRoles: { "ns-a": "viewer", "ns-b": "editor" } } },
      initialSection: "overview",
      clusters: () => CLUSTERS,
    });

    // Sidebar lists all 7 sections for viewer with AI enabled
    const sideItems = findAll(t.root, "li").map((li) => textOf(li));
    expect(sideItems).toHaveLength(7);
    expect(sideItems.join(" ")).toContain("Overview");
    expect(sideItems.join(" ")).toContain("Security");
    expect(sideItems.join(" ")).toContain("Chat apps");
    expect(sideItems.join(" ")).toContain("Preferences");
    expect(sideItems.join(" ")).toContain("AI");
    expect(sideItems.join(" ")).toContain("Activity");
    expect(sideItems.join(" ")).toContain("Statistics");

    await vi.waitFor(() => expect(textOf(t.root)).toContain("Only one second factor"));
    const txt = textOf(t.root);
    expect(txt).toContain("vera");
    expect(txt).toContain("k9w:viewer, team-alpha");
    expect(txt).toContain("Active sessions:");
    expect(txt).toContain("Running low on recovery codes");
    expect(txt).toContain("Telegram not paired");
    expect(txt).toContain("2 active sessions");
    expect(txt).toContain("Primary");
    expect(txt).toContain("(current)");
    expect(txt).toContain("editor in ns-b; viewer in ns-a");
    expect(txt).toContain("Production");
    expect(txt).toContain("k9w cluster admin");
    expect(txt).toContain("Lab");
    expect(txt).toContain("editor");

    // Clicking a checklist item links directly to its section
    findAll(t.root, "button")
      .find((b) => textOf(b).includes("Pair Telegram"))!
      .props.onClick();
    expect(t.section()).toBe("telegram");

    // Number key 4 jumps to Preferences; 5 jumps to AI; 6 jumps to Activity; 7 jumps to Statistics; Esc goes back
    t.view().act({ action: "profileSection" } as Binding, { key: "4" } as KeyboardEvent);
    expect(t.section()).toBe("preferences");
    t.view().act({ action: "profileSection" } as Binding, { key: "5" } as KeyboardEvent);
    expect(t.section()).toBe("ai");
    await vi.waitFor(() => expect(textOf(t.root)).toContain("Default model"), { timeout: 5000 });
    expect(textOf(t.root)).toContain("Answer language");
    await vi.waitFor(() => expect(textOf(t.root)).toContain("Manage API keys"), { timeout: 5000 });
    expect(t.view().panes?.count).toBe(5); // sidebar + 4 AI controls
    findAll(t.root, "button")
      .find((b) => textOf(b).includes("Manage API keys"))!
      .props.onClick();
    expect(t.onApiKeys).toHaveBeenCalledTimes(1);
    t.view().panes?.go(2);
    expect(t.view().panes?.current()).toBe(2);
    t.view().act({ action: "down" } as Binding, {} as KeyboardEvent);
    await flush();

    t.view().act({ action: "profileSection" } as Binding, { key: "6" } as KeyboardEvent);
    expect(t.section()).toBe("activity");
    await vi.waitFor(() => expect(textOf(t.root)).toContain("No activity recorded yet."), { timeout: 5000 });

    t.view().act({ action: "profileSection" } as Binding, { key: "7" } as KeyboardEvent);
    expect(t.section()).toBe("stats");
    await vi.waitFor(() => expect(textOf(t.root)).toContain("Sign-ins"), { timeout: 5000 });
    t.view().act({ action: "statsDay" } as Binding, {} as KeyboardEvent);
    t.view().act({ action: "statsWeek" } as Binding, {} as KeyboardEvent);
    t.view().act({ action: "statsMonth" } as Binding, {} as KeyboardEvent);
    t.view().act({ action: "statsRefresh" } as Binding, {} as KeyboardEvent);
    t.view().act({ action: "down" } as Binding, {} as KeyboardEvent);
    // Clicking the timezone link jumps to Preferences
    const tzJump = findAll(t.root, "button").find((b) => String(b.props.class ?? "").includes("st-utc"))!;
    tzJump.props.onClick();
    expect(t.section()).toBe("preferences");

    t.view().act({ action: "escape" } as Binding, {} as KeyboardEvent);
    expect(t.back).toHaveBeenCalledTimes(1);
    t.dispose();
  });

  it("loads clusters on its own in Overview when clusters prop is omitted, and handles empty groups / errors", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => jsonRes({ clusters: [] })));
    const t1 = mountProfile({ me: { ...VIEWER_ME, groups: [] }, initialSection: "overview" });
    await flush();
    expect(textOf(t1.root)).toContain("none");
    expect(textOf(t1.root)).toContain("No clusters available.");
    t1.dispose();

    vi.stubGlobal("fetch", vi.fn(async () => jsonRes({ error: { code: "err", message: "cluster down" } }, 500)));
    const t2 = mountProfile({ initialSection: "overview" });
    await flush();
    expect(textOf(t2.root)).toContain("Cannot load clusters: 500 cluster down");
    t2.dispose();
  });

  it("hides AI when me.features.ai is off and shows a notice if visited directly", () => {
    const t = mountProfile({
      me: { ...VIEWER_ME, features: { ...VIEWER_ME.features, ai: false } },
      initialSection: "ai",
      clusters: () => [],
    });
    expect(findAll(t.root, "li")).toHaveLength(6);
    expect(textOf(t.root)).toContain("The AI assistant is not enabled for this account.");
    t.view().act({ action: "escape" } as Binding, {} as KeyboardEvent);
    expect(t.back).toHaveBeenCalledTimes(1);
    t.dispose();
  });

  it("in dev mode shows Preferences only with an explaining line and redirects other sections", async () => {
    const devMe: Me = { ...VIEWER_ME, mode: "dev", username: "dev", groups: [], features: { ...VIEWER_ME.features, ai: true } };
    const t = mountProfile({ me: devMe, initialSection: "security" });
    const sideItems = findAll(t.root, "li");
    expect(sideItems).toHaveLength(1);
    expect(textOf(sideItems[0]!)).toContain("Preferences");
    expect(textOf(t.root)).toContain("Dev mode has no accounts or sign-in: only browser preferences are available here.");
    await flush();
    expect(t.navigate).toHaveBeenCalledWith({ ns: "_", resource: "k9w-profile", name: "preferences" }, { replace: true });
    t.dispose();
  });

  it("Preferences sets timezone, start page, wrap, and resets all synced prefs with confirmation", async () => {
    const store = setupStorage();
    const changed = vi.fn();
    setPrefChangedHandler(changed);
    noteServerTimezone("Asia/Tokyo");
    noteLastViewedRoute({ ns: "team-a", resource: "pods" });
    writeWrap(false);
    const t = mountProfile({ initialSection: "preferences" });
    const themeBtn = findAll(t.root, "button").find((b) => textOf(b).includes("Change theme"))!;
    themeBtn.props.onClick();
    expect(t.onTheme).toHaveBeenCalledTimes(1);

    // Timezone, Start page, and Wrap stage edits until Save (or Discard)
    const saveBtn = () => findAll(t.root, "button").find((b) => b.props.class?.includes("btn-save"))!;
    const discardBtn = () => findAll(t.root, "button").find((b) => b.props.class?.includes("btn-discard"))!;
    expect(saveBtn().props.disabled).toBe(true);
    expect(discardBtn().props.disabled).toBe(true);

    const tzBtn = findAll(t.root, "button").find((b) => b.props.id === "profile-timezone")!;
    tzBtn.props.onClick({ detail: 1 });
    const browserOpt = findAll(t.root, "li").find((li) => li.props["data-value"] === "browser")!;
    browserOpt.props.onClick({ preventDefault: vi.fn() });
    expect(personalTimezone()).toBe("");
    expect(saveBtn().props.disabled).toBe(false);
    expect(textOf(t.root)).toContain("1 change");

    // Discard restores the saved value
    discardBtn().props.onClick();
    expect(tzBtn.props["data-value"]).toBe("");
    expect(saveBtn().props.disabled).toBe(true);
    expect(t.flash).toHaveBeenLastCalledWith("edits discarded");

    // Re-pick timezone, Start page ("Use the last page I viewed"), and Wrap, then Save
    tzBtn.props.onClick({ detail: 1 });
    findAll(t.root, "li")
      .find((li) => li.props["data-value"] === "browser")!
      .props.onClick({ preventDefault: vi.fn() });

    const startBtn = findAll(t.root, "button").find((b) => b.props.id === "profile-start")!;
    startBtn.props.onClick({ detail: 1 });
    findAll(t.root, "li")
      .find((li) => li.props["data-value"] === LAST_VIEWED_VALUE)!
      .props.onClick({ preventDefault: vi.fn() });
    expect(readStartPath()).toBe("");
    saveBtn().props.onClick();
    expect(personalTimezone()).toBe("browser");
    expect(store.get("k9w.timezone")).toBe("browser");
    expect(readStartPath()).toBe("/ns/team-a/pods");
    expect(store.get("k9w.start")).toBe("/ns/team-a/pods");
    expect(t.flash).toHaveBeenLastCalledWith("preferences saved", "ok");

    startBtn.props.onClick({ detail: 1 });
    findAll(t.root, "li")
      .find((li) => li.props["data-value"] === PULSES_START)!
      .props.onClick({ preventDefault: vi.fn() });

    const wrapCb = findAll(t.root, "input").find((i) => i.props.id === "profile-wrap")!;
    expect(wrapCb.props.checked).toBe(false);
    wrapCb.props.onChange({ currentTarget: { checked: true } });
    expect(readWrap()).toBe(false);
    expect(wrapCb.props.checked).toBe(true);
    const vimCb = findAll(t.root, "input").find((i) => i.props.id === "profile-vim")!;
    expect(vimCb.props.checked).toBe(true);
    vimCb.props.onChange({ currentTarget: { checked: false } });
    expect(vimCb.props.checked).toBe(false);
    saveBtn().props.onClick();
    expect(readStartPath()).toBe(PULSES_START);
    expect(readWrap()).toBe(true);
    expect(store.get("k9w.vim")).toBe("0");

    // Reset to defaults opens confirmation, then clears SYNCED_KEYS and notifies listeners
    store.set("k9w.theme", "dracula");
    store.set("k9w.ai.language", "vi");
    const resetBtn = findAll(t.root, "button").find((b) => textOf(b).includes("Reset to defaults"))!;
    resetBtn.props.onClick();
    expect(textOf(t.root)).toContain("Reset preferences to defaults");
    await findAll(t.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(store.has("k9w.theme")).toBe(false);
    expect(store.has("k9w.ai.language")).toBe(false);
    expect(store.has("k9w.timezone")).toBe(false);
    expect(store.has("k9w.start")).toBe(false);
    expect(store.has("k9w.text.wrap")).toBe(false);
    expect(store.has("k9w.vim")).toBe(false);
    expect(personalTimezone()).toBe("");
    expect(readStartPath()).toBe("");
    expect(wrapCb.props.checked).toBe(false);
    expect(vimCb.props.checked).toBe(true);
    expect(t.flash).toHaveBeenLastCalledWith("preferences reset to defaults");

    // Account prefs sync updates the controls
    store.set("k9w.text.wrap", "1");
    store.set("k9w.vim", "0");
    notifyPrefsApplied();
    expect(wrapCb.props.checked).toBe(true);
    expect(vimCb.props.checked).toBe(false);
    t.dispose();
  });

  it("Security stacks Password, Passkeys, and Sessions with strict key isolation between the two lists", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        if (url.includes("/credentials")) {
          return jsonRes({
            available: true,
            reason: "",
            rpId: "localhost",
            max: 5,
            totp: true,
            recoveryCodes: 10,
            credentials: [
              { id: "pk1", label: "Work Key", createdAt: "2026-03-01T10:00:00Z", lastUsedAt: "2026-03-02T10:00:00Z", usable: true },
              { id: "pk2", label: "Backup Key", createdAt: "2026-03-01T10:00:00Z", usable: true },
            ],
          });
        }
        if (url.includes("/sessions")) {
          return jsonRes({
            idleSeconds: 1800,
            sessions: [
              { id: "s1", current: true, createdAt: "2026-03-01T10:00:00Z", lastSeenAt: "2026-03-01T10:05:00Z", address: "10.0.0.1", agent: "Firefox" },
              { id: "s2", current: false, createdAt: "2026-03-01T10:00:00Z", lastSeenAt: "2026-03-01T10:05:00Z", address: "10.0.0.2", agent: "Chrome" },
            ],
          });
        }
        return jsonRes({});
      }),
    );

    const t = mountProfile({ initialSection: "security", initialTarget: { block: "passkeys", seq: 1 } });
    // Wait for lazy panels and their data fetches to resolve
    await vi.waitFor(() => {
      const txt = textOf(t.root);
      expect(txt).toContain("Work Key");
      expect(txt).toContain("10.0.0.2 · Chrome");
      expect(txt).toContain("10 of 10 left");
      expect(txt).toContain("Move to a new device");
    });

    // Password button opens ChangePasswordDialog
    findAll(t.root, "button")
      .find((b) => textOf(b).includes("Change password"))!
      .props.onClick();
    expect(t.onPassword).toHaveBeenCalledTimes(1);

    const pkPanel = findAll(t.root, "div").find((d) => d.props.id === "profile-passkeys")!;
    const sesPanel = findAll(t.root, "div").find((d) => d.props.id === "profile-sessions")!;
    wirePanelDom(pkPanel);
    wirePanelDom(sesPanel);

    const pkList = findAll(pkPanel, "div").find((d) => d.props.class === "passkeys-list")!;
    const sesList = findAll(sesPanel, "div").find((d) => d.props.class === "passkeys-list")!;
    const pkRows = () => findAll(pkPanel, "div").filter((d) => d.props.role === "option");
    const sesRows = () => findAll(sesPanel, "div").filter((d) => d.props.role === "option");

    const sendKey = (panel: Node, target: Node, key: string) => {
      const e = { key, ctrlKey: false, metaKey: false, altKey: false, target, preventDefault: vi.fn(), stopPropagation: vi.fn() };
      panel.props["on:keydown"](e);
      return e;
    };

    // 1. Focus on Passkeys: j moves ONLY passkeys; d opens ONLY "Delete passkey" (never "End session")
    sendKey(pkPanel, pkList, "j");
    expect(pkRows()[1]!.props["aria-selected"]).toBe(true);
    expect(sesRows()[0]!.props["aria-selected"]).toBe(true);

    sendKey(pkPanel, pkList, "d");
    expect(textOf(t.root)).toContain("Delete passkey");
    expect(textOf(t.root)).toContain("Backup Key");
    expect(textOf(t.root)).not.toContain("Sign out");
    expect(textOf(t.root)).not.toContain("this is the session you are using");
    findAll(t.root, "button")
      .find((b) => textOf(b).includes("Cancel"))!
      .props.onClick();
    await flush();

    // 2. Focus on Sessions: j moves ONLY sessions; a/r are ignored (never open Add/Rename passkey); d opens ONLY "End session"
    sendKey(sesPanel, sesList, "a");
    expect(textOf(t.root)).not.toContain("Add a passkey");
    sendKey(sesPanel, sesList, "r");
    expect(textOf(t.root)).not.toContain("Rename passkey");

    sendKey(sesPanel, sesList, "j");
    expect(sesRows()[1]!.props["aria-selected"]).toBe(true);
    expect(pkRows()[1]!.props["aria-selected"]).toBe(true);

    sendKey(sesPanel, sesList, "d");
    expect(textOf(t.root)).toContain("Sign out Chrome");
    expect(textOf(t.root)).not.toContain("Delete passkey");
    findAll(t.root, "button")
      .find((b) => textOf(b).includes("Cancel"))!
      .props.onClick();
    await flush();

    // 3. Re-focusing via focusTarget while already on Security focuses Sessions without touching Passkeys
    const sesFocus = vi.spyOn(sesList, "focus");
    const pkFocus = vi.spyOn(pkList, "focus");
    t.setFocusTarget({ block: "sessions", seq: 2 });
    await flush();
    expect(sesFocus).toHaveBeenCalled();
    expect(pkFocus).not.toHaveBeenCalled();

    // 4. Tab / Shift-Tab cycles Sidebar -> Password -> Authenticator -> Recovery -> Passkeys -> Sessions -> Sidebar
    expect(t.view().panes!.count).toBe(6);
    const pwBtn = findAll(t.root, "button").find((b) => textOf(b).includes("Change password"))!;
    const pwFocus = vi.spyOn(pwBtn, "focus");
    t.view().panes!.go(1); // Password block
    await flush();
    expect(pwFocus).toHaveBeenCalled();

    // Pressing d/a/r on outer Security view (neither list focused) triggers neither list
    t.view().act({ action: "down" } as Binding, {} as KeyboardEvent);
    expect(textOf(t.root)).not.toContain("Delete passkey");
    expect(textOf(t.root)).not.toContain("Sign out");
    expect(textOf(t.root)).not.toContain("Add a passkey");

    t.view().act({ action: "profileFocus" } as Binding, { shiftKey: false } as KeyboardEvent);
    await flush();
    // Tab from the last block goes round to the side list; the width of the side is shared with Admin.
    t.view().panes!.go(5);
    await flush();
    const side = findAll(t.root, "ul").find((u) => u.props.id === "profile-side") as any;
    const sideFocus = vi.spyOn(side, "focus");
    t.view().act({ action: "profileFocus" } as Binding, { shiftKey: false } as KeyboardEvent);
    await flush();
    expect(sideFocus).toHaveBeenCalled();
    expect(frame.splitKey()).toBe("k9w.adminSideWidth");
    t.dispose();
  });

  it("Telegram 2 s poll runs only while the Telegram section is shown and stops on section switch", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval"] });
    const fetchMock = vi.fn(async (url: string) => {
      if (url.includes("/api/auth/telegram")) {
        return jsonRes({
          available: true,
          paired: false,
          totpEnabled: true,
          bots: ["k9w_bot"],
          pending: { expiresAt: "2030-01-01T00:10:00Z", claimed: false },
        });
      }
      return jsonRes({ clusters: [] });
    });
    vi.stubGlobal("fetch", fetchMock);

    const t = mountProfile({ initialSection: "telegram", clusters: () => [] });
    await vi.waitFor(() => expect(textOf(t.root)).toContain("Waiting for pairing confirmation"));
    const tgCalls = () => fetchMock.mock.calls.filter(([u]) => String(u).includes("/api/auth/telegram")).length;
    expect(tgCalls()).toBe(1);

    // Poll runs every 2 s while on Telegram
    await vi.advanceTimersByTimeAsync(2000);
    expect(tgCalls()).toBe(2);
    await vi.advanceTimersByTimeAsync(2000);
    expect(tgCalls()).toBe(3);

    // Switch to Overview -> Telegram panel unmounts -> 2 s poll stops immediately (Overview fetches once, no recurring poll)
    t.setSection("overview");
    await flush();
    const afterSwitch = tgCalls();
    await vi.advanceTimersByTimeAsync(10_000);
    expect(tgCalls()).toBe(afterSwitch);

    t.dispose();
  });

  it("navigates via sidebar keys and scrolls content with nav keys", async () => {
    const t = mountProfile({ initialSection: "overview", clusters: () => CLUSTERS });
    const content = findAll(t.root, "div").find((d) => d.props.id === "profile-content")! as any;
    content.scrollBy = vi.fn();
    content.scrollTo = vi.fn();
    content.clientHeight = 400;
    content.scrollHeight = 1200;

    // Content scroll keys
    for (const a of ["down", "up", "pageDown", "pageUp", "top", "bottom"] as const) {
      t.view().act({ action: a } as Binding, {} as KeyboardEvent);
    }
    expect(content.scrollBy).toHaveBeenCalledTimes(4);
    expect(content.scrollTo).toHaveBeenCalledTimes(2);

    // Enter sidebar focus and step through sections with j/k/G/g/Enter/Escape
    const adminDiv = findAll(t.root, "div").find((d) => d.props.class === "admin")!;
    adminDiv.props.onFocusIn({ target: { closest: () => ({}) } });
    expect(t.view().panes!.current()).toBe(0);
    t.view().act({ action: "down" } as Binding, {} as KeyboardEvent);
    expect(t.section()).toBe("security");
    t.view().act({ action: "bottom" } as Binding, {} as KeyboardEvent);
    expect(t.section()).toBe("stats");
    t.view().act({ action: "top" } as Binding, {} as KeyboardEvent);
    expect(t.section()).toBe("overview");
    t.view().act({ action: "escape" } as Binding, {} as KeyboardEvent);
    expect(t.back).toHaveBeenCalledTimes(1);
    t.dispose();
  });

  it("Profile > AI hides API keys when no provider allows them and reports 3 inner panes", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string, init?: RequestInit) => {
        const u = String(url);
        if (u.includes("/api/ai/config")) return jsonRes({ models: [], readOnly: true, toolCallsPerTurn: 0, userKeys: false });
        if (u.includes("/api/ai/keys")) return jsonRes({ providers: [{ id: "shared", label: "Shared", type: "openai", allowUserKeys: false, hasOwnKey: false, hasSharedKey: true }] });
        if (u.includes("/api/ai/conversations/c1") && init?.method === "DELETE") return new Response(null, { status: 204 });
        if (u.includes("/api/ai/conversations")) return jsonRes({ conversations: [{ id: "c1", title: "One", updatedAt: "2026-03-01T10:00:00Z", model: "m", turns: 1 }] });
        return jsonRes({});
      }),
    );
    const t = mountProfile({ initialSection: "ai", clusters: () => [] });
    await vi.waitFor(() => expect(textOf(t.root)).toContain("1 saved conversation."), { timeout: 5000 });
    expect(textOf(t.root)).toContain("Answer language");
    expect(textOf(t.root)).not.toContain("Personal API keys");
    expect(t.view().panes?.count).toBe(4); // sidebar + 3 AI controls

    // Deleting triggers onFlash in AiSection
    findAll(t.root, "button")
      .find((b) => textOf(b).includes("Delete all my conversations"))!
      .props.onClick();
    await findAll(t.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await vi.waitFor(() => expect(t.flash).toHaveBeenCalledWith("Deleted 1 saved conversation.", "ok"));
    t.dispose();
  });
});

describe("ProfileView leaving with unsaved edits", () => {
  function guarded(section: ProfileSection) {
    let guard: ((to: unknown, go: () => void) => boolean) | undefined;
    const off = vi.fn();
    const win = { addEventListener: vi.fn(), removeEventListener: vi.fn() };
    vi.stubGlobal("window", win);
    const t = mountProfile({
      initialSection: section,
      clusters: () => [],
      setGuard: (g) => {
        guard = g;
        return off;
      },
    });
    const unload = () => {
      const fn = win.addEventListener.mock.calls.find(([n]) => n === "beforeunload")![1];
      const e = { preventDefault: vi.fn(), returnValue: "x" as string };
      fn(e);
      return e;
    };
    const button = (label: string) => findAll(t.root, "button").find((b) => textOf(b).includes(label))!;
    const wrap = (on: boolean) => findAll(t.root, "input").find((i) => i.props.id === "profile-wrap")!.props.onChange({ currentTarget: { checked: on } });
    const key = (action: string) => t.view().act({ action } as Binding, {} as KeyboardEvent);
    return { t, off, win, unload, button, wrap, key, guard: (go: () => void) => guard!({}, go) };
  }

  it("Preferences holds the move and the page unload until the edits are saved, dropped or kept", () => {
    writeWrap(true);
    const g = guarded("preferences");
    const go = vi.fn();
    expect(g.guard(go)).toBe(true);
    expect(g.unload().preventDefault).not.toHaveBeenCalled();
    g.key("settingSave");
    expect(g.t.flash).toHaveBeenLastCalledWith("no changes to save", "warn");
    g.key("settingDiscard");
    expect(g.t.flash).toHaveBeenLastCalledWith("no edits to discard", "warn");

    g.wrap(false);
    expect(g.guard(go)).toBe(false);
    const e = g.unload();
    expect(e.preventDefault).toHaveBeenCalled();
    expect(e.returnValue).toBe("");
    expect(textOf(g.t.root)).toContain("Leaving drops what you changed here: Wrap long lines.");
    findAll(g.t.root, "button").find((b) => textOf(b).includes("Cancel"))!.props.onClick();
    expect(textOf(g.t.root)).not.toContain("Leaving drops");
    expect(go).not.toHaveBeenCalled();

    g.guard(go);
    findAll(g.t.root, "button").filter((b) => textOf(b).includes("Discard")).at(-1)!.props.onClick();
    expect(go).toHaveBeenCalledTimes(1);
    expect(readWrap()).toBe(true);

    g.wrap(false);
    g.guard(go);
    findAll(g.t.root, "button").filter((b) => textOf(b).includes("Save")).at(-1)!.props.onClick();
    expect(go).toHaveBeenCalledTimes(2);
    expect(readWrap()).toBe(false);

    g.wrap(true);
    g.key("settingDiscard");
    g.wrap(true);
    g.key("settingSave");
    expect(readWrap()).toBe(true);
    g.t.dispose();
    expect(g.off).toHaveBeenCalled();
    expect(g.win.removeEventListener).toHaveBeenCalledWith("beforeunload", expect.any(Function));
  });

  it("Preferences lists each edited setting and jumps to it, unless a dialog is open", async () => {
    setupStorage();
    noteLastViewedRoute({ ns: "team-a", resource: "pods" });
    noteServerTimezone("Asia/Tokyo");
    const g = guarded("preferences");
    const q = (id: string) => findAll(g.t.root, "button").concat(findAll(g.t.root, "input")).find((n) => n.props.id === id)!;
    const pick = (id: string, value: string) => {
      q(id).props.onClick({ detail: 1 });
      findAll(g.t.root, "li").find((li) => li.props["data-value"] === value)!.props.onClick({ preventDefault: vi.fn() });
    };
    pick("profile-timezone", "browser");
    pick("profile-start", PULSES_START);
    g.wrap(!readWrap());
    findAll(g.t.root, "input").find((i) => i.props.id === "profile-vim")!.props.onChange({ currentTarget: { checked: false } });
    const pills = findAll(g.t.root, "a");
    expect(pills.map(textOf)).toEqual(["Display timezone", "Start page", "Wrap long lines", "Vim keybindings"]);
    expect(frame.title()).toEqual({ name: "Preferences", count: "4 edited" });
    const ids = ["profile-timezone", "profile-start", "profile-wrap", "profile-vim"];
    for (const [i, id] of ids.entries()) {
      const target = q(id) as any;
      target.scrollIntoView = vi.fn();
      pills[i]!.props.onClick({ preventDefault: vi.fn() });
      await flush();
      expect(target.scrollIntoView).toHaveBeenCalled();
    }
    for (const [i, id] of [[0, "profile-theme-btn"], [5, "profile-reset-btn"]] as const) {
      const target = q(id) as any;
      const focus = vi.spyOn(target, "focus");
      g.t.view().panes!.go(i + 1);
      expect(g.t.view().panes!.current()).toBe(i + 1);
      await flush();
      expect(focus).toHaveBeenCalled();
    }
    (document as any).querySelector = () => ({});
    const theme = vi.spyOn(q("profile-theme-btn") as any, "focus");
    theme.mockClear();
    g.t.view().panes!.go(1);
    await flush();
    expect(theme).not.toHaveBeenCalled();
    (document as any).querySelector = () => null;

    // Focusing a row makes it the current pane.
    const rows = findAll(g.t.root, "div").filter((d) => d.props.onFocusIn && String(d.props.id ?? "").startsWith("profile-pref-"));
    for (const row of rows) row.props.onFocusIn({});
    expect(g.t.view().panes!.current()).toBe(6);

    // Escape on a list leaves it for the page instead of leaving the view.
    for (const id of ["profile-timezone", "profile-start"]) {
      const e = { key: "Escape", preventDefault: vi.fn(), stopPropagation: vi.fn() };
      q(id).props["on:keydown"]({ ...e, defaultPrevented: false });
      expect(e.stopPropagation).toHaveBeenCalled();
    }
    g.key("down");
    expect(g.t.back).not.toHaveBeenCalled();

    // Settings synced from the account do not replace what is being edited.
    notifyPrefsApplied();
    expect(findAll(g.t.root, "a")).toHaveLength(4);
    findAll(g.t.root, "form").length;
    g.button("Reset to defaults").props.onClick();
    findAll(g.t.root, "button").find((b) => textOf(b).includes("Cancel"))!.props.onClick();
    expect(textOf(g.t.root)).not.toContain("Reset preferences to defaults");
    g.t.dispose();
  });

  it("AI answer language holds the move until saved, dropped or kept", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        if (url.includes("/api/ai/config")) return jsonRes({ models: [], readOnly: true, toolCallsPerTurn: 0, userKeys: false });
        if (url.includes("/api/ai/keys")) return jsonRes({ providers: [] });
        return jsonRes({ conversations: [] });
      }),
    );
    const g = guarded("ai");
    await vi.waitFor(() => expect(textOf(g.t.root)).toContain("Answer language"), { timeout: 5000 });
    const go = vi.fn();
    expect(g.guard(go)).toBe(true);
    expect(g.unload().preventDefault).not.toHaveBeenCalled();
    g.key("settingSave");
    g.key("settingDiscard");
    g.key("down");

    const edit = () => {
      findAll(g.t.root, "button").find((b) => b.props.id === "profile-ai-language-select")!.props.onClick({ detail: 1 });
      findAll(g.t.root, "li").find((li) => li.props["data-value"] === "vi")!.props.onClick({ preventDefault: vi.fn() });
    };
    edit();
    expect(textOf(g.t.root)).toContain("1 change");
    expect(g.guard(go)).toBe(false);
    expect(g.unload().preventDefault).toHaveBeenCalled();
    expect(textOf(g.t.root)).toContain("Leaving drops what you changed here");
    findAll(g.t.root, "button").find((b) => textOf(b).includes("Cancel"))!.props.onClick();
    expect(go).not.toHaveBeenCalled();
    g.guard(go);
    findAll(g.t.root, "button").filter((b) => textOf(b).includes("Discard")).at(-1)!.props.onClick();
    expect(go).toHaveBeenCalledTimes(1);
    expect(textOf(g.t.root)).not.toContain("1 change");
    edit();
    g.guard(go);
    findAll(g.t.root, "button").filter((b) => textOf(b).includes("Save")).at(-1)!.props.onClick();
    await vi.waitFor(() => expect(go).toHaveBeenCalledTimes(2));
    expect(localStorage.getItem("k9w.ai.language")).toBe("vi");

    // The save bar and the keys do the same from the page itself.
    edit2(g, "en");
    findAll(g.t.root, "button").find((b) => String(b.props.class).includes("btn-discard"))!.props.onClick();
    expect(textOf(g.t.root)).not.toContain("1 change");
    edit2(g, "en");
    findAll(g.t.root, "button").find((b) => String(b.props.class).includes("btn-save"))!.props.onClick();
    await flush();
    expect(localStorage.getItem("k9w.ai.language")).not.toBe("vi");
    edit();
    g.key("settingDiscard");
    expect(textOf(g.t.root)).not.toContain("1 change");
    edit();
    g.key("settingSave");
    await flush();
    expect(localStorage.getItem("k9w.ai.language")).toBe("vi");
    g.t.view().panes!.go(2);
    await flush();
    expect(g.t.view().panes!.current()).toBe(2);
    g.t.dispose();
    expect(g.off).toHaveBeenCalled();
  });

  it("counts two AI changes in the title and the save bar", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        if (url.includes("/api/ai/config")) return jsonRes({ models: [{ ref: "a/one", label: "", provider: "a" }], readOnly: true, toolCallsPerTurn: 1, userKeys: false });
        if (url.includes("/api/ai/keys")) return jsonRes({ providers: [] });
        return jsonRes({ conversations: [] });
      }),
    );
    const g = guarded("ai");
    await vi.waitFor(() => expect(textOf(g.t.root)).toContain("Answer language"), { timeout: 5000 });
    edit2(g, "vi");
    expect(frame.title()).toEqual({ name: "AI", count: "1 edited" });
    const option = () => findAll(g.t.root, "li").find((li) => li.props["data-value"] === "a/one");
    await vi.waitFor(() => {
      if (!option()) findAll(g.t.root, "button").find((x) => x.props.id === "profile-ai-model-select")!.props.onClick({ detail: 1 });
      expect(option()).toBeDefined();
    });
    option()!.props.onClick({ preventDefault: vi.fn() });
    expect(textOf(g.t.root)).toContain("2 changes");
    g.t.dispose();
  });

  function edit2(g: ReturnType<typeof guarded>, value: string) {
    findAll(g.t.root, "button").find((b) => b.props.id === "profile-ai-language-select")!.props.onClick({ detail: 1 });
    findAll(g.t.root, "li").find((li) => li.props["data-value"] === value)!.props.onClick({ preventDefault: vi.fn() });
  }
});

describe("ProfileView focus targets", () => {
  const data = () =>
    vi.fn(async (url: string) => {
      if (url.includes("/credentials")) return jsonRes({ available: true, reason: "", rpId: "x", max: 5, totp: true, recoveryCodes: 1, credentials: [] });
      if (url.includes("/sessions")) return jsonRes({ idleSeconds: 1800, sessions: [] });
      return jsonRes({ available: false, paired: false });
    });

  it.each(["authenticator", "recovery", "sessions"] as const)("opens Security on the %s block once it has loaded", async (block) => {
    vi.stubGlobal("fetch", data());
    const t = mountProfile({ initialSection: "security", initialTarget: { block, seq: 1 } });
    const at = { authenticator: 1, recovery: 2, sessions: 4 }[block];
    expect(t.view().panes!.current()).toBe(at + 1);
    await vi.waitFor(() => expect(textOf(t.root)).toContain("Move to a new device"), { timeout: 5000 });
    await flush();
    // Every block can be reached by the pane keys; a dialog keeps the focus.
    for (let i = 1; i <= 5; i++) {
      t.view().panes!.go(i);
      await flush();
      expect(t.view().panes!.current()).toBe(i);
    }
    (document as any).querySelector = () => ({});
    t.view().panes!.go(1);
    await flush();
    (document as any).querySelector = () => null;
    for (const id of ["password", "passkeys", "sessions"]) {
      findAll(t.root, "section").concat(findAll(t.root, "div")).find((d) => d.props.id === `profile-sec-${id}` && d.props.onFocusIn)!.props.onFocusIn({});
    }
    expect(t.view().panes!.current()).toBe(5);
    await new Promise((r) => setTimeout(r, 50));
    t.dispose();
  });

  it("moves to a block asked for again while Security is open, loaded or not yet", async () => {
    vi.stubGlobal("fetch", data());
    const t = mountProfile({ initialSection: "security" });
    expect(t.view().panes!.current()).toBe(1);
    t.setFocusTarget({ block: "recovery", seq: 1 });
    expect(t.view().panes!.current()).toBe(3);
    await vi.waitFor(() => expect(textOf(t.root)).toContain("Move to a new device"), { timeout: 5000 });
    t.setFocusTarget({ block: "authenticator", seq: 2 });
    expect(t.view().panes!.current()).toBe(2);
    t.setFocusTarget({ block: "recovery", seq: 3 });
    t.setFocusTarget({ block: "passkeys", seq: 3 });
    expect(t.view().panes!.current()).toBe(3);
    await new Promise((r) => setTimeout(r, 50));
    t.dispose();
  });

  it("remembers a block asked for while another section is open and moves there once Security mounts", async () => {
    vi.stubGlobal("fetch", data());
    const t = mountProfile();
    t.setFocusTarget({ block: "recovery", seq: 1 });
    t.setSection("security");
    await vi.waitFor(() => expect(textOf(t.root)).toContain("Move to a new device"), { timeout: 5000 });
    await flush();
    expect(t.view().panes!.current()).toBe(3);
    t.dispose();
  });

  it("jumps from a checklist item to its block, and the pane keys walk the checklist", async () => {
    vi.stubGlobal("fetch", data());
    const t = mountProfile({ initialSection: "overview", clusters: () => [] });
    await vi.waitFor(() => expect(textOf(t.root)).toContain("recovery codes"), { timeout: 5000 });
    const items = findAll(t.root, "button").filter((b) => String(b.props.class) === "btn" && b.props.onFocus);
    const panes = t.view().panes!;
    expect(panes.count).toBe(items.length + 1);
    const scroll = vi.fn();
    (items[1] as any).scrollIntoView = scroll;
    panes.go(2);
    await flush();
    expect(scroll).toHaveBeenCalled();
    expect(panes.current()).toBe(2);
    (document as any).querySelector = () => ({});
    panes.go(2);
    await flush();
    expect(scroll).toHaveBeenCalledTimes(1);
    (document as any).querySelector = () => null;
    items[0]!.props.onFocus();
    expect(panes.current()).toBe(1);
    const recovery = findAll(t.root, "div").find((d) => d.props["data-check-id"] === "recovery")!;
    findAll(recovery, "button")[0]!.props.onClick();
    expect(t.section()).toBe("security");
    expect(t.view().panes!.current()).toBe(3);
    await new Promise((r) => setTimeout(r, 50));
    t.dispose();
  });
});

describe("ProfileView: quiet states", () => {
  it("shows no edit count on a clean Preferences page and keeps focus in a list on other keys", () => {
    const t = mountProfile({ initialSection: "preferences" });
    expect(frame.title()).toEqual({ name: "Preferences", count: undefined });
    for (const id of ["profile-timezone", "profile-start"]) {
      const stop = vi.fn();
      findAll(t.root, "button").find((b) => b.props.id === id)!.props["on:keydown"]({ key: "F5", stopPropagation: stop, preventDefault: vi.fn(), defaultPrevented: false });
      expect(stop).not.toHaveBeenCalled();
    }
    t.dispose();
  });

  it("shows the cluster's own role when the namespace roles add up to nothing to say", async () => {
    const me = { ...VIEWER_ME, clusterId: CLUSTERS[0]!.id, access: { role: "admin" as const, all: true, namespaces: [], nsRoles: { a: "admin" as const } } };
    const t = mountProfile({ me, clusters: () => [{ ...CLUSTERS[0]!, role: "viewer", all: true, namespaces: [] }] });
    await flush();
    expect(textOf(t.root)).toContain("viewer");
    t.dispose();
  });
});
