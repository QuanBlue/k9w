// Admin > Backup > the object storage settings (StorageSettings.tsx): the rows of the server,
// a write-only secret, the test of the values on screen, the save (summary, step-up, restart),
// Esc with unsaved edits, and the read-only form of a cluster with its Helm values. Mounted with
// the DOM-less renderer.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../../test/renderer";
import type { Binding } from "../../keys";
import { EnvCtx, type Env, type ViewHandle } from "../env";

const SECRET = "wJalrXUtnFEMI-K7MDENG-bPxRfiCYEXAMPLEKEY";

const h = vi.hoisted(() => ({
  state: null as Record<string, unknown> | null,
  gets: 0,
  puts: [] as Record<string, string | null>[],
  tests: [] as Record<string, string | null>[],
  testResult: undefined as Record<string, unknown> | undefined,
  stepUps: 0,
}));

vi.mock("../../api", async (orig) => {
  const real = await orig<typeof import("../../api")>();
  return {
    ...real,
    getBackupSettings: async () => {
      h.gets++;
      return structuredClone(h.state);
    },
    putBackupSettings: async (values: Record<string, string | null>) => {
      h.puts.push(values);
      // The restart: the next read has another restartedAt.
      h.state = { ...h.state!, restartedAt: "2026-12-04T10:00:00Z" };
      return { restarting: true, confirmBy: null, url: "http://127.0.0.1:9422/" };
    },
    testBackupSettings: async (values: Record<string, string | null>) => {
      h.tests.push(values);
      return h.testResult;
    },
    getMe: async () => ({}),
  };
});

vi.mock("../../auth/stepup", () => ({
  withStepUp: async <T>(fn: () => Promise<T>): Promise<T> => {
    h.stepUps++;
    return fn();
  },
}));

import { STORAGE_MANAGED_TEXT, StorageSettings } from "./StorageSettings";

const row = (key: string, over: Record<string, unknown> = {}) => ({
  key,
  group: "backup",
  value: "",
  default: "",
  source: "default",
  confirm: false,
  kind: "string",
  help: `scheduled backups: ${key} (env K9W_X)`,
  ...over,
});

const local = () => ({
  settings: [
    row("backup-enabled", { kind: "bool", value: "true", default: "true" }),
    row("backup-s3-endpoint"),
    row("backup-s3-bucket"),
    row("backup-recipients", { kind: "list" }),
    row("backup-s3-access-key-id"),
    row("backup-s3-secret-access-key", { kind: "secret", set: false }),
  ],
  pending: null,
  file: "/data/settings.json",
  restartedAt: "2026-12-04T09:00:00Z",
});

const cluster = () => ({
  settings: [
    row("backup-s3-bucket", { value: "helm-bucket", source: "helm" }),
    row("backup-s3-secret-access-key", { kind: "secret", set: true, source: "helm", note: "from the Secret of backup.objectStorage.credentials.existingSecret" }),
  ],
  pending: null,
  file: "",
  restartedAt: "2026-12-04T09:00:00Z",
  readOnly: true,
  hint: "In a cluster these settings come from the Helm chart values (backup.objectStorage)",
  helm: 'backup:\n  objectStorage:\n    bucket: "helm-bucket"\nnetworkPolicy:\n  objectStorage:\n    stsTo: []\n',
});

let view: ViewHandle | null = null;
const flash = vi.fn();
const back = vi.fn();
const env = {
  me: { groups: ["k9w:super-admin"], mode: "local" },
  flash,
  back: vi.fn(),
  setView: (v: ViewHandle | null) => (view = v),
  router: { setGuard: () => () => undefined },
} as unknown as Env;

function mount(): Node {
  const root = createNode("root");
  render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(StorageSettings as any, { onBack: back });
        },
      }) as any,
    root,
  );
  return root;
}

const all = (n: Node): Node[] => [n, ...n.kids.flatMap(all)];
const byId = (root: Node, id: string) => all(root).find((n) => n.props.id === id);
const byAttr = (root: Node, attr: string) => all(root).find((n) => n.props[attr] !== undefined);
const press = (action: string) => view!.act({ action } as Binding, {} as KeyboardEvent);
const type = (root: Node, key: string, value: string) => (byId(root, `set-in-${key}`)!.props.onInput as (e: unknown) => void)({ currentTarget: { value } });
const flush = () => vi.advanceTimersByTimeAsync(10);

beforeEach(() => {
  vi.useFakeTimers();
  Object.assign(h, { state: local(), gets: 0, testResult: undefined, stepUps: 0 });
  h.puts.length = 0;
  h.tests.length = 0;
  view = null;
  flash.mockClear();
  back.mockClear();
  vi.stubGlobal("document", { activeElement: null, getElementById: () => null, querySelector: () => null, querySelectorAll: () => [], addEventListener() {}, removeEventListener() {} });
  vi.stubGlobal("window", { addEventListener() {}, removeEventListener() {} });
  vi.stubGlobal("location", { origin: "http://127.0.0.1:9422" });
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("the object storage settings", () => {
  it("local mode: the rows, a write-only secret, the test of the values on screen", async () => {
    const root = mount();
    await flush();
    expect(view!.ctxs).toContain("settings");
    expect(view!.ctxs).toContain("backupStorage");
    const secret = byId(root, "set-in-backup-s3-secret-access-key")!;
    expect(secret.props.type).toBe("password");
    expect(secret.props.placeholder).toBe("not set");
    expect(byAttr(root, "data-act")).toBeDefined();

    type(root, "backup-s3-bucket", "my-bucket");
    type(root, "backup-s3-secret-access-key", SECRET);
    h.testResult = {
      ok: true,
      endpoint: "http://127.0.0.1:9000",
      bucket: "my-bucket",
      prefix: "k9w/",
      steps: [
        { step: "settings", ok: true, message: "the schedule and 1 age public key are valid" },
        { step: "write", ok: true, message: "wrote k9w/.k9w-storage-test-x" },
        { step: "list", ok: true, message: "listed k9w/" },
        { step: "delete", ok: true, message: "deleted the test object" },
      ],
    };
    press("backupTest");
    await flush();
    expect(h.stepUps).toBe(1);
    expect(h.tests).toEqual([{ "backup-s3-bucket": "my-bucket", "backup-s3-secret-access-key": SECRET }]);
    const res = byAttr(root, "data-storage-test")!;
    expect(textOf(res)).toContain("The storage works with these values");
    expect(findAll(res, "li")).toHaveLength(4);
    expect(h.puts).toHaveLength(0);
    // The secret is in the password field only, never in the page's text.
    expect(textOf(root)).not.toContain(SECRET);

    // A failed step is shown as such.
    h.testResult = { ...h.testResult, ok: false, steps: [{ step: "settings", ok: true, message: "ok" }, { step: "write", ok: false, message: "put k9w/x: HTTP 403 AccessDenied" }] };
    press("backupTest");
    await flush();
    expect(textOf(byAttr(root, "data-storage-test")!)).toContain("HTTP 403 AccessDenied");
    expect(byAttr(root, "data-test-ok")!.props["data-test-ok"]).toBe("false");
  });

  it("saves after the summary (the secret masked) and a step-up, then waits for the restart", async () => {
    const root = mount();
    await flush();
    type(root, "backup-s3-bucket", "my-bucket");
    type(root, "backup-s3-secret-access-key", SECRET);
    press("settingSave");
    await flush();
    const dialog = all(root).find((n) => n.props["data-modal"] !== undefined)!;
    expect(textOf(dialog)).toContain("backup-s3-bucket");
    expect(textOf(dialog)).toContain("••••••••");
    expect(textOf(dialog)).not.toContain(SECRET);
    (findAll(dialog, "form")[0]!.props.onSubmit as (e: unknown) => void)({ preventDefault() {} });
    await vi.advanceTimersByTimeAsync(1500);
    expect(h.stepUps).toBe(1);
    expect(h.puts).toEqual([{ "backup-s3-bucket": "my-bucket", "backup-s3-secret-access-key": SECRET }]);
    expect(flash).toHaveBeenCalledWith("settings saved: k9w restarted", "info");
  });

  it("Esc goes back, but asks first with unsaved edits; r removes a web access key with its secret", async () => {
    h.state = local();
    (h.state.settings as Record<string, unknown>[])[4] = row("backup-s3-access-key-id", { value: "AKIA1", source: "web" });
    (h.state.settings as Record<string, unknown>[])[5] = row("backup-s3-secret-access-key", { kind: "secret", set: true, source: "web" });
    const root = mount();
    await flush();
    press("escape");
    expect(back).toHaveBeenCalledTimes(1);
    for (let i = 0; i < 4; i++) press("down");
    press("settingReset");
    await flush();
    press("settingSave");
    await flush();
    const dialog = all(root).find((n) => n.props["data-modal"] !== undefined)!;
    expect(textOf(dialog)).toContain("backup-s3-access-key-id");
    expect(textOf(dialog)).toContain("backup-s3-secret-access-key");
    const cancel = findAll(dialog, "button").find((b) => textOf(b).includes("Cancel"))!;
    (cancel.props.onClick as () => void)();
    await flush();
    press("escape");
    await flush();
    expect(back).toHaveBeenCalledTimes(1);
    expect(textOf(root)).toContain("Unsaved changes in Object storage: 2 changes");
  });

  it("a cluster: read-only, the source helm, no secret, the Helm values to copy, no test", async () => {
    h.state = cluster();
    const root = mount();
    await flush();
    expect(textOf(root)).toContain("helm-bucket");
    expect(textOf(root)).toContain("helm");
    expect(textOf(root)).toContain("existingSecret");
    expect(byId(root, "set-in-backup-s3-bucket")).toBeUndefined();
    expect(textOf(byAttr(root, "data-helm-snippet")!)).toContain("stsTo");
    expect(all(root).some((n) => n.props["data-act"] === "test")).toBe(false);
    press("backupTest");
    press("settingEdit");
    expect(flash).toHaveBeenCalledWith(expect.stringContaining("backup.objectStorage"), "warn");
    expect(h.tests).toHaveLength(0);
  });
});

describe("the object storage settings: the remaining wordings", () => {
  it("a test with no prefix and a step it does not know; a read-only form with no hint", async () => {
    const root = mount();
    await flush();
    h.testResult = { ok: true, endpoint: "e", bucket: "b", prefix: "", steps: [{ step: "future-step", ok: true, message: "fine" }] };
    press("backupTest");
    await flush();
    const res = textOf(byAttr(root, "data-storage-test")!);
    expect(res).toContain("prefix (none)");
    expect(res).toContain("future-step: fine");

    h.state = { ...cluster(), hint: undefined };
    mount();
    await flush();
    flash.mockClear();
    press("backupTest");
    expect(flash).toHaveBeenCalledWith(STORAGE_MANAGED_TEXT, "warn");
  });
});
