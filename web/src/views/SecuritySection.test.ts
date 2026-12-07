import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { SecretHistoryState } from "../changes";
import type { Binding } from "../keys";
import { createComponent, createNode, render, textOf } from "../test/renderer";
import { EnvCtx, type Env } from "./env";
import { SecuritySection } from "./SecuritySection";

const h = vi.hoisted(() => ({
  get: vi.fn(),
  put: vi.fn(),
  confirm: null as any,
  section: null as any,
}));

vi.mock("../changes", async (orig) => ({
  ...(await orig<typeof import("../changes")>()),
  getSecretHistory: (...a: unknown[]) => h.get(...a),
  putSecretHistory: (...a: unknown[]) => h.put(...a),
}));
vi.mock("../auth/stepup", () => ({ withStepUp: (fn: () => Promise<unknown>) => fn() }));
vi.mock("../components/Dialogs", () => ({
  ConfirmDialog: (props: any) => {
    h.confirm = props;
    return createNode("confirm");
  },
}));
vi.mock("./SettingsView", () => ({
  SettingsSection: (props: any) => {
    h.section = props;
    return props.below;
  },
}));

const off: SecretHistoryState = { available: true, secrets: false, status: "off" };
const on: SecretHistoryState = { available: true, secrets: true, status: "ok" };
const warning = "k9w may not watch Secrets: set history.secrets=true in the chart (gives k9w read access to every Secret)";

const settle = () => new Promise((r) => setTimeout(r, 0));

function setup() {
  const flash = vi.fn();
  const env = { flash } as unknown as Env;
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(SecuritySection as any, { store: {} });
        },
      }) as any,
    root,
  );
  return { root, flash, dispose };
}

const press = () => h.section.onAct({ action: "secretHistory" } as Binding);

let disposers: (() => void)[] = [];

beforeEach(() => {
  h.get.mockReset().mockResolvedValue(off);
  h.put.mockReset().mockResolvedValue(on);
  h.confirm = null;
  h.section = null;
  vi.stubGlobal("document", { getElementById: () => null });
});

afterEach(() => {
  disposers.forEach((d) => d());
  disposers = [];
  vi.unstubAllGlobals();
});

async function open() {
  const s = setup();
  disposers.push(s.dispose);
  await settle();
  return s;
}

describe("Admin > Security: Record Secret history", () => {
  it("is off by default and says so", async () => {
    const s = await open();
    expect(textOf(s.root)).toContain("Record Secret history");
    expect(textOf(s.root)).toContain("[ ] off");
    expect(h.section.section).toBe("security");
    expect(h.section.extraCtxs).toEqual(["secretHistory"]);
    expect(h.put).not.toHaveBeenCalled();
  });

  it("asks before it turns on, and turns off at once", async () => {
    const s = await open();
    expect(press()).toBe(true);
    expect(h.put).not.toHaveBeenCalled();
    h.confirm.onConfirm();
    await settle();
    expect(h.put).toHaveBeenCalledWith(true);
    expect(textOf(s.root)).toContain("[x] on");

    h.put.mockResolvedValue(off);
    h.confirm = null;
    press();
    await settle();
    expect(h.put).toHaveBeenLastCalledWith(false);
    expect(h.confirm).toBeNull();
    expect(textOf(s.root)).toContain("[ ] off");
  });

  it("changes nothing when the question is cancelled, and leaves other keys alone", async () => {
    await open();
    press();
    h.confirm.onCancel();
    await settle();
    expect(h.put).not.toHaveBeenCalled();
    expect(h.section.onAct({ action: "settingSave" } as Binding)).toBe(false);
  });

  it("shows the warning when k9w may not watch Secrets", async () => {
    h.get.mockResolvedValue({ available: true, secrets: true, status: "forbidden", warning });
    const s = await open();
    expect(textOf(s.root)).toContain(warning);
  });

  it("cannot be turned on while the history is off on the server", async () => {
    h.get.mockResolvedValue({ available: false, secrets: false, status: "off" });
    const s = await open();
    press();
    expect(h.confirm).toBeNull();
    expect(h.put).not.toHaveBeenCalled();
    expect(s.flash).toHaveBeenCalledWith(expect.stringContaining("history.enabled"), "warn");
  });

  it("reports a failed read and a refused change", async () => {
    h.get.mockRejectedValueOnce(new Error("offline"));
    const bad = await open();
    expect(textOf(bad.root)).toContain("cannot read the Secret history setting: offline");

    const s = await open();
    h.put.mockRejectedValue(new Error("no"));
    press();
    h.confirm.onConfirm();
    await settle();
    expect(s.flash).toHaveBeenCalledWith("no", "err");
  });
});
