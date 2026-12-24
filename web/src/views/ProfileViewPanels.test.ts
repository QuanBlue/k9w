// ProfileView with its lazy panels stubbed: what it wires into each one.
import { createSignal } from "solid-js";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ClusterInfo, Me } from "../api";
import type { Binding } from "../keys";
import type { ProfileSection } from "../profile";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import ProfileView from "./ProfileView";

const h = vi.hoisted(() => ({ props: {} as Record<string, any> }));

vi.mock("../components/Frame", () => ({
  // The title is read, as the real frame does.
  Frame: (p: any) => [createNode("#text", JSON.stringify(p.title)), p.children],
  Banner: (p: any) => p.children,
}));
vi.mock("../components/Splitter", () => ({ Splitter: () => null }));
const stub = (name: string) => ({
  default: (p: any) => {
    h.props[name] = p;
    return createNode("#text", `panel:${name}`);
  },
});
vi.mock("../auth/totp/TotpPanel", () => stub("totp"));
vi.mock("../auth/passkeys/PasskeysPanel", () => stub("passkeys"));
vi.mock("../auth/sessions/SessionsPanel", () => stub("sessions"));
vi.mock("./ActivityPanel", () => stub("activity"));
vi.mock("./ProfileStatsPanel", () => stub("stats"));
vi.mock("./ProfileAiPanel", () => stub("ai"));
vi.mock("../auth/telegram/TelegramPanel", () => stub("telegram"));

const ME = {
  username: "vera",
  groups: [],
  features: { ai: true },
  csrfToken: "tok",
  mode: "local",
  cluster: "default",
  access: { role: "viewer", all: true },
} as unknown as Me;

beforeEach(() => {
  h.props = {};
  vi.stubGlobal("document", { activeElement: null, querySelector: () => null, addEventListener() {}, removeEventListener() {} });
});
afterEach(() => vi.unstubAllGlobals());

function mount(
  section: ProfileSection,
  target?: { block: "passkeys" | "sessions" | "authenticator" | "recovery"; seq: number },
  me: Me = ME,
  clusters: ClusterInfo[] = [],
  focusTarget: () => { block: "passkeys" | "sessions" | "authenticator" | "recovery"; seq: number } | undefined = () => target,
) {
  let view!: ViewHandle;
  const flash = vi.fn();
  const navigate = vi.fn();
  const env = { me, router: { navigate }, setView: (v: ViewHandle) => (view = v), flash, back: vi.fn() } as unknown as Env;
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(ProfileView as any, { section, focusTarget, onPassword() {}, onTheme() {}, onApiKeys() {}, clusters: () => clusters, clustersError: () => (clusters.length ? null : "no list") });
        },
      }) as any,
    root,
  );
  return { root, env, flash, navigate, view: () => view, dispose };
}

const loaded = (name: string) => vi.waitFor(() => expect(h.props[name]).toBeDefined());
const flush = () => new Promise<void>((r) => setImmediate(r));

describe("ProfileView panels", () => {
  it("shows the given cluster error", () => {
    const t = mount("overview");
    expect(textOf(t.root)).toContain("Cannot load clusters: ");
    expect(textOf(t.root)).toContain("no list");
    t.dispose();
  });

  it("Security passes panel messages to the toast and reloads the lists a change touches", async () => {
    const t = mount("security");
    await loaded("totp");
    await loaded("passkeys");
    await loaded("sessions");
    for (const name of ["totp", "passkeys", "sessions"]) h.props[name].onFlash(`from ${name}`, "ok");
    expect(t.flash.mock.calls).toEqual([["from totp", "ok"], ["from passkeys", "ok"], ["from sessions", "ok"]]);
    const passkeys = vi.fn();
    const sessions = vi.fn();
    h.props.passkeys.reloadRef(passkeys);
    h.props.sessions.reloadRef(sessions);
    h.props.totp.onChanged({ sessionsEnded: false });
    expect([passkeys.mock.calls.length, sessions.mock.calls.length]).toEqual([1, 0]);
    h.props.totp.onChanged({ sessionsEnded: true });
    expect(sessions).toHaveBeenCalledTimes(1);
    h.props.passkeys.onChanged();
    expect(sessions).toHaveBeenCalledTimes(2);
    h.props.totp.onFocusBlock("recovery");
    expect(t.view().panes!.current()).toBe(3);
    h.props.passkeys.onData({ credentials: [] });
    h.props.passkeys.onLoadError("boom");
    expect(h.props.totp.data()).toEqual({ credentials: [] });
    expect(h.props.totp.error()).toBe("boom");
    t.dispose();
  });

  it.each([
    ["authenticator", "totp", "focusAuthRef"],
    ["recovery", "totp", "focusRecoveryRef"],
    ["passkeys", "passkeys", "focusRef"],
    ["sessions", "sessions", "focusRef"],
  ] as const)("focuses the %s block as soon as its panel offers the focus, once", async (block, panel, ref) => {
    const t = mount("security", { block, seq: 1 });
    await loaded(panel);
    const focus = vi.fn();
    h.props[panel][ref](focus);
    await flush();
    expect(focus).toHaveBeenCalledTimes(1);
    h.props[panel][ref](focus);
    await flush();
    expect(focus).toHaveBeenCalledTimes(1);
    t.dispose();
  });

  it("Activity lets the panel report its panes, focus and messages", async () => {
    const t = mount("activity");
    await loaded("activity");
    const p = h.props.activity;
    const focus = vi.fn();
    p.focusRef(focus);
    p.onPaneCount(3);
    p.onFlash("plain");
    p.onFlash("bad", "err");
    expect(t.flash.mock.calls).toEqual([["plain"], ["bad", "err"]]);
    p.onFocusIndex(2);
    expect(t.view().panes!.current()).toBe(3);
    t.view().act({ action: "down" } as Binding, {} as KeyboardEvent);
    t.view().panes!.go(2);
    await flush();
    expect(focus).toHaveBeenCalledWith(1);
    expect(p.username).toBe("vera");
    t.dispose();
  });

  it("Statistics takes its refresh and scroll root from the panel", async () => {
    const t = mount("stats");
    await loaded("stats");
    const p = h.props.stats;
    const refresh = vi.fn();
    const scrollBy = vi.fn();
    const act = (action: string) => t.view().act({ action } as Binding, {} as KeyboardEvent);
    act("down");
    p.refreshRef(refresh);
    p.rootRef(() => ({ scrollBy, clientHeight: 100 }));
    act("statsRefresh");
    act("pageUp");
    expect(refresh).toHaveBeenCalled();
    expect(scrollBy).toHaveBeenCalledWith({ top: -90 });
    act("statsDay");
    expect(p.range()).toBe("24h");
    p.onRange("30d");
    expect(p.range()).toBe("30d");
    p.onOpenPreferences();
    expect(t.navigate).toHaveBeenCalledWith({ ns: "_", resource: "k9w-profile", name: "preferences" });
    t.dispose();
  });

  it("AI shows the panel's plain and levelled messages", async () => {
    const t = mount("ai");
    await loaded("ai");
    h.props.ai.onFlash("plain");
    h.props.ai.onFlash("warned", "warn");
    expect(t.flash.mock.calls).toEqual([["plain"], ["warned", "warn"]]);
    h.props.ai.onFocusCount(4);
    h.props.ai.onFocusIndex(3);
    expect(t.view().panes!.current()).toBe(4);
    t.dispose();
  });

  it("Chat apps passes the pairing panel's messages to the toast", async () => {
    const t = mount("telegram");
    await loaded("telegram");
    h.props.telegram.onFlash("paired", "ok");
    expect(t.flash).toHaveBeenCalledWith("paired", "ok");
    t.view().act({ action: "down" } as Binding, {} as KeyboardEvent);
    expect(textOf(t.root)).toContain('"name":"Chat apps"');
    t.dispose();
  });

  it("goes to the passkeys asked for while Security is open", async () => {
    const [target, setTarget] = createSignal<{ block: "passkeys"; seq: number }>();
    const t = mount("security", undefined, ME, [], target);
    await loaded("passkeys");
    const focus = vi.fn();
    h.props.passkeys.focusRef(focus);
    setTarget({ block: "passkeys", seq: 1 });
    await flush();
    expect(focus).toHaveBeenCalledTimes(1);
    expect(t.view().panes!.current()).toBe(4);
    t.dispose();
  });

  it("names a missing username, an unknown cluster state and a role without per-namespace text", () => {
    const me = { ...ME, username: "", access: { role: "editor", all: false, namespaces: [], nsRoles: { a: "editor" } } } as unknown as Me;
    const t = mount("overview", undefined, me, [{ id: "default", displayName: "One", server: "s", primary: true, status: "checking", role: "editor", all: false, namespaces: [] } as unknown as ClusterInfo]);
    expect(textOf(t.root)).toContain("—");
    expect(textOf(t.root)).toContain("editor");
    t.dispose();
  });

  it("leaves the focus where it is while the section sidebar or a dialog has it", async () => {
    for (const doc of [{ activeElement: { closest: () => ({}) }, querySelector: () => null }, { activeElement: null, querySelector: () => ({}) }]) {
      vi.stubGlobal("document", { ...doc, addEventListener() {}, removeEventListener() {} });
      const t = mount("activity");
      const region = findAll(t.root, "div").find((d) => d.props.id === "profile-content")!;
      const focus = vi.spyOn(region, "focus");
      await flush();
      expect(focus).not.toHaveBeenCalled();
      t.dispose();
    }
  });
});
