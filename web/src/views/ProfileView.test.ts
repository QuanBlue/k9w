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

vi.mock("../components/Frame", () => ({
  Frame: (p: any) => [createNode("frame"), p.children],
  Banner: (p: any) => [createNode("banner", p.level), p.children],
}));

vi.mock("../components/Splitter", () => ({
  Splitter: () => createNode("splitter"),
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
    router: { navigate },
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
