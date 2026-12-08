import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { SecretHistoryState } from "../changes";
import type { Binding } from "../keys";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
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
    return [createNode("confirm"), props.message];
  },
}));
vi.mock("./SettingsView", () => ({
  SettingsSection: (props: any) => {
    h.section = props;
    return [
      ...(props.afterSections ?? []).flatMap((sec: any) => [
        createNode("h3", sec.title),
        ...sec.rows.flatMap((r: any) => [createNode("span", r.name), r.help ?? null, r.meta ?? null, r.note ?? null, r.control ?? null]),
      ]),
      props.below ?? null,
    ];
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
    expect(h.section.store).toEqual({});
    expect(h.section.section).toBe("security");
    expect(h.section.extraCtxs).toEqual(["secretHistory"]);
    expect(h.put).not.toHaveBeenCalled();
  });

  it("asks before it turns on, and turns off at once", async () => {
    const s = await open();
    expect(press()).toBe(true);
    expect(textOf(s.root)).toContain("Values are never stored.");
    expect(textOf(s.root)).toContain("history.secrets=true");
    expect(h.put).not.toHaveBeenCalled();
    h.confirm.onConfirm();
    await settle();
    expect(h.put).toHaveBeenCalledWith(true);
    expect(textOf(s.root)).toContain("[x] on");

    const cb = findAll(s.root, "label").find((l) => String(l.props.class).includes("set-bool"))!;
    const preventDefault = vi.fn();
    cb.props.onMouseDown({ preventDefault });
    expect(preventDefault).toHaveBeenCalledTimes(1);
    const cbIn = findAll(cb, "input")[0]!;
    expect(cbIn.props.type).toBe("checkbox");
    expect(cbIn.props.checked).toBe(true);

    h.put.mockResolvedValue(off);
    h.confirm = null;
    cbIn.props.onChange({ currentTarget: { checked: false } });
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

  it("polls while starting, shows unavailable notice, flashes put warnings, and guards busy/unmounted", async () => {
    vi.useFakeTimers();
    try {
      // Starting state schedules a background poll; unavailable state renders the retry alert.
      h.get
        .mockResolvedValueOnce({ available: true, secrets: true, status: "starting" })
        .mockResolvedValueOnce({ available: true, secrets: true, status: "unavailable" });
      const s = setup();
      disposers.push(s.dispose);
      await vi.advanceTimersByTimeAsync(0);
      expect(h.get).toHaveBeenCalledTimes(1);
      await vi.advanceTimersByTimeAsync(2000);
      expect(h.get).toHaveBeenCalledTimes(2);
      expect(h.get).toHaveBeenLastCalledWith({ background: true });
      expect(textOf(s.root)).toContain("k9w cannot watch Secrets right now: it keeps trying.");

      // Put returning a warning flashes it with "warn".
      h.put.mockResolvedValueOnce({ available: true, secrets: false, status: "off", warning });
      press();
      await vi.advanceTimersByTimeAsync(0);
      expect(s.flash).toHaveBeenCalledWith(warning, "warn");

      // Pressing before initial load finishes is a no-op; disposing before load resolves drops it.
      let resolveLoad!: (v: SecretHistoryState) => void;
      h.get.mockImplementationOnce(() => new Promise((r) => (resolveLoad = r)));
      const s2 = setup();
      press();
      expect(h.confirm).toBeNull();
      s2.dispose();
      resolveLoad(off);
      await vi.advanceTimersByTimeAsync(0);

      // Pressing while put is in-flight is ignored; disposing mid-put skips post-resolve state updates.
      h.get.mockResolvedValueOnce(on);
      const s3 = setup();
      await vi.advanceTimersByTimeAsync(0);
      let resolvePut!: (v: SecretHistoryState) => void;
      h.put.mockImplementationOnce(() => new Promise((r) => (resolvePut = r)));
      const putCount = h.put.mock.calls.length;
      press();
      expect(h.put).toHaveBeenCalledTimes(putCount + 1);
      press();
      expect(h.put).toHaveBeenCalledTimes(putCount + 1);
      s3.dispose();
      resolvePut(off);
      await vi.advanceTimersByTimeAsync(0);
    } finally {
      vi.useRealTimers();
    }
  });
});
