import { createSignal } from "solid-js";
import { afterEach, describe, expect, it, vi } from "vitest";
import { createComponent, createNode, render } from "../test/renderer";
import { EnvCtx, type Env } from "./env";
import ProfileView, { type FocusRequest } from "./ProfileView";

// The panels of the Security page load on demand: these stand-ins hand out their focus function only when told to.
const h = vi.hoisted(() => ({ sessionsRef: undefined as ((fn: () => void) => void) | undefined }));

vi.mock("../components/Frame", () => ({ Frame: (p: any) => p.children, Banner: (p: any) => p.children }));
vi.mock("../components/Splitter", () => ({ Splitter: () => null }));
vi.mock("../auth/totp/TotpPanel", () => ({ default: () => null }));
vi.mock("../auth/passkeys/PasskeysPanel", () => ({ default: () => null }));
vi.mock("../auth/sessions/SessionsPanel", () => ({
  default: (p: { focusRef: (fn: () => void) => void }) => {
    h.sessionsRef = p.focusRef;
    return null;
  },
}));

describe("ProfileView: a jump to a panel that is still loading", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("focuses the panel once it has arrived", async () => {
    vi.stubGlobal("localStorage", { getItem: () => null, setItem() {}, removeItem() {} });
    vi.stubGlobal("document", { activeElement: null, getElementById: () => null, querySelector: () => null, querySelectorAll: () => [], addEventListener() {}, removeEventListener() {} });
    vi.stubGlobal("fetch", vi.fn(() => new Promise(() => {})));
    const [target, setTarget] = createSignal<FocusRequest | undefined>(undefined);
    const env = {
      me: { username: "vera", groups: [], features: {}, csrfToken: "t", mode: "local", clusterId: "default" },
      router: { navigate: vi.fn() },
      setView: () => {},
      flash: vi.fn(),
      back: vi.fn(),
    } as unknown as Env;
    const markConsumed = vi.fn();
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: env,
          get children() {
            return createComponent(ProfileView as any, { section: "security", focusTarget: target, markConsumed, onPassword() {}, onTheme() {}, onApiKeys() {} });
          },
        }) as any,
      createNode("root"),
    );
    setTarget({ block: "sessions", seq: 1 });
    await vi.waitFor(() => expect(h.sessionsRef).toBeDefined());
    const focus = vi.fn();
    h.sessionsRef!(focus);
    await vi.waitFor(() => expect(focus).toHaveBeenCalled());
    dispose();
  });
});
