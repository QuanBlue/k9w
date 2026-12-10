// Admin > Backup: inline Object storage settings (BackupSection.tsx built on SettingsView):
// the rows of the server, a write-only secret, jumping to storage with c, testing the values
// on screen with t (or row icon), saving (summary, step-up, restart) with SaveBar (Save/Discard
// only), x removing paired web keys, leave guard with unsaved edits, and the read-only form of
// a cluster with its Helm values row. Mounted with the DOM-less renderer.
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
  guard: null as ((to: unknown, go: () => void) => boolean) | null,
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

vi.mock("./api", async (orig) => {
  const real = await orig<typeof import("./api")>();
  return {
    ...real,
    getBackupInfo: async () => ({ mode: "local", dir: "/data", externalURL: "http://localhost:9422/", confirm: "restore", maxUpload: 64 << 20, previewTTL: 600, minPassphrase: 16, safetyOnDisk: true }),
    getBucketStatus: async () => ({ enabled: false }),
  };
});

vi.mock("../../auth/stepup", () => ({
  withStepUp: async <T>(fn: () => Promise<T>): Promise<T> => {
    h.stepUps++;
    return fn();
  },
}));

import BackupSection, { STORAGE_MANAGED_TEXT } from "./BackupSection";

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
  back,
  setView: (v: ViewHandle | null) => (view = v),
  router: {
    setGuard: (g: (to: unknown, go: () => void) => boolean) => {
      h.guard = g;
      return () => {
        if (h.guard === g) h.guard = null;
      };
    },
  },
} as unknown as Env;

function mount(): { root: Node; dispose: () => void } {
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(BackupSection as any, {});
        },
      }) as any,
    root,
  );
  return { root, dispose };
}

const all = (n: Node): Node[] => [n, ...n.kids.flatMap(all)];
const byId = (root: Node, id: string) => all(root).find((n) => n.props.id === id);
const byAttr = (root: Node, attr: string) => all(root).find((n) => n.props[attr] !== undefined);
const press = (action: string) => view!.act({ action } as Binding, {} as KeyboardEvent);
const type = (root: Node, key: string, value: string) => (byId(root, `set-in-${key}`)!.props.onInput as (e: unknown) => void)({ currentTarget: { value } });
const flush = () => vi.advanceTimersByTimeAsync(10);

beforeEach(() => {
  vi.useFakeTimers();
  Object.assign(h, { state: local(), gets: 0, testResult: undefined, stepUps: 0, guard: null });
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

describe("the inline object storage settings", () => {
  it("local mode: inline rows, c jumps to first setting, write-only secret, test on screen, SaveBar has Save/Discard only", async () => {
    const { root, dispose } = mount();
    await flush();
    expect(view!.ctxs).toContain("backup");
    // Footer has only Save and Discard, no top toolbar.
    const saveBar = all(root).find((n) => String(n.props.class).includes("savebar"))!;
    expect(findAll(saveBar, "button").map(textOf)).toEqual(["&lt;s&gt; Save", "&lt;d&gt; Discard"]);

    // c moves cursor to the first Object storage setting row.
    press("backupConfigure");
    expect(byId(root, "set-row-backup-enabled")!.props["aria-selected"]).toBe(true);

    const secret = byId(root, "set-in-backup-s3-secret-access-key")!;
    expect(secret.props.type).toBe("password");
    expect(secret.props.placeholder).toBe("not set");
    expect(byAttr(root, "data-act")).toBeDefined();
    expect(all(root).some((n) => n.props["data-act"] === "test")).toBe(true);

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
    dispose();
  });

  it("auto-tests untested S3 changes on save (blocking on failure) and saves after the summary and step-up", async () => {
    const { root, dispose } = mount();
    await flush();
    type(root, "backup-s3-bucket", "my-bucket");
    type(root, "backup-s3-secret-access-key", SECRET);

    // Untested save fails auto-test -> blocks summary modal
    h.testResult = { ok: false, endpoint: "http://127.0.0.1:9000", bucket: "my-bucket", prefix: "k9w/", steps: [{ step: "write", ok: false, message: "denied" }] };
    press("settingSave");
    await flush();
    expect(h.tests).toHaveLength(1);
    expect(all(root).some((n) => n.props["data-modal"] !== undefined)).toBe(false);

    // Next save auto-tests and succeeds -> opens summary modal and saves after submit
    h.testResult = { ok: true, endpoint: "http://127.0.0.1:9000", bucket: "my-bucket", prefix: "k9w/", steps: [{ step: "write", ok: true, message: "ok" }] };
    press("settingSave");
    await flush();
    expect(h.tests).toHaveLength(2);
    const dialog = all(root).find((n) => n.props["data-modal"] !== undefined)!;
    expect(textOf(dialog)).toContain("backup-s3-bucket");
    expect(textOf(dialog)).toContain("••••••••");
    expect(textOf(dialog)).not.toContain(SECRET);
    (findAll(dialog, "form")[0]!.props.onSubmit as (e: unknown) => void)({ preventDefault() {} });
    await vi.advanceTimersByTimeAsync(1500);
    expect(h.stepUps).toBe(3);
    expect(h.puts).toEqual([{ "backup-s3-bucket": "my-bucket", "backup-s3-secret-access-key": SECRET }]);
    expect(flash).toHaveBeenCalledWith("settings saved: k9w restarted", "info");
    dispose();
  });

  it("x removes a web access key with its secret; leaving with unsaved edits asks first", async () => {
    h.state = local();
    (h.state.settings as Record<string, unknown>[])[4] = row("backup-s3-access-key-id", { value: "AKIA1", source: "web" });
    (h.state.settings as Record<string, unknown>[])[5] = row("backup-s3-secret-access-key", { kind: "secret", set: true, source: "web" });
    const { root, dispose } = mount();
    await flush();
    // Clean leave passes through the guard immediately.
    expect(h.guard!("/other", vi.fn())).toBe(true);

    // Jump to first storage setting, move down 4 rows to access-key-id, press x (settingReset).
    press("backupConfigure");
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

    // Dirty leave guard asks first.
    const go = vi.fn();
    expect(h.guard!("/other", go)).toBe(false);
    expect(go).not.toHaveBeenCalled();
    expect(textOf(root)).toContain("Unsaved changes in Backup: 2 changes");
    dispose();
  });

  it("a cluster: read-only, the source helm, no secret, the Helm values row, no test button", async () => {
    h.state = cluster();
    const { root, dispose } = mount();
    await flush();
    expect(textOf(root)).toContain("helm-bucket");
    expect(textOf(root)).toContain("helm");
    expect(textOf(root)).toContain("existingSecret");
    expect(byId(root, "set-in-backup-s3-bucket")).toBeUndefined();
    expect(textOf(byAttr(root, "data-helm-snippet")!)).toContain("stsTo");
    expect(all(root).some((n) => n.props["data-act"] === "test")).toBe(false);
    press("backupTest");
    press("backupConfigure");
    press("settingEdit");
    expect(flash).toHaveBeenCalledWith(expect.stringContaining("backup.objectStorage"), "warn");
    expect(h.tests).toHaveLength(0);
    dispose();
  });
});

describe("the inline object storage settings: the remaining wordings", () => {
  it("a test with no prefix and a step it does not know; a read-only form with no hint", async () => {
    const { root, dispose } = mount();
    await flush();
    h.testResult = { ok: true, endpoint: "e", bucket: "b", prefix: "", steps: [{ step: "future-step", ok: true, message: "fine" }] };
    press("backupTest");
    await flush();
    const res = textOf(byAttr(root, "data-storage-test")!);
    expect(res).toContain("prefix (none)");
    expect(res).toContain("future-step: fine");
    dispose();

    h.state = { ...cluster(), hint: undefined };
    const m2 = mount();
    await flush();
    flash.mockClear();
    press("backupTest");
    expect(flash).toHaveBeenCalledWith(STORAGE_MANAGED_TEXT, "warn");
    m2.dispose();
  });

  it("activates the test and Helm values rows directly, and refuses backupTest for non-super-admins", async () => {
    // Activate bk-storage-test row with Enter (settingEdit)
    h.state = local();
    h.testResult = { ok: true, endpoint: "http://127.0.0.1:9000", bucket: "b", prefix: "", steps: [] };
    const m1 = mount();
    await flush();
    press("bottom");
    press("settingEdit");
    await flush();
    expect(h.tests).toHaveLength(1);
    m1.dispose();

    // Activate bk-helm row with Enter (settingEdit) -> copies Helm snippet
    const writeText = vi.fn(async () => {});
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    h.state = cluster();
    const m2 = mount();
    await flush();
    press("bottom");
    press("settingEdit");
    await flush();
    expect(writeText).toHaveBeenCalledWith(expect.stringContaining("helm-bucket"));
    m2.dispose();

    // Non-super-admin pressing backupTest gets STORAGE_ADMIN_ONLY warning
    const origGroups = env.me.groups;
    env.me.groups = ["viewers"];
    try {
      const m3 = mount();
      await flush();
      flash.mockClear();
      press("backupTest");
      expect(flash).toHaveBeenCalledWith(expect.stringContaining("super-admin"), "warn");
      m3.dispose();
    } finally {
      env.me.groups = origGroups;
    }
  });

  it("skips auto-test on save when backup is disabled, non-connection settings change, or edits were already tested", async () => {
    // 1. Turning backup-enabled to false skips storage test and opens save summary directly
    h.state = local();
    const m1 = mount();
    await flush();
    press("backupConfigure");
    press("settingEdit"); // toggles backup-enabled from true -> false
    press("settingSave");
    await flush();
    expect(h.tests).toHaveLength(0);
    expect(all(m1.root).some((n) => n.props["data-modal"] !== undefined)).toBe(true);
    m1.dispose();

    // 2. Non-connection edit (e.g. backup-schedule) skips storage test; matching tested signature also skips re-test
    h.state = {
      ...local(),
      settings: [
        ...local().settings.slice(0, 2),
        row("backup-s3-bucket", { value: "my-bucket" }),
        ...local().settings.slice(3),
        row("backup-schedule", { value: "0 2 * * *" }),
      ],
    };
    const m2 = mount();
    await flush();
    type(m2.root, "backup-schedule", "0 3 * * *");
    press("settingSave");
    await flush();
    expect(h.tests).toHaveLength(0);
    expect(all(m2.root).some((n) => n.props["data-modal"] !== undefined)).toBe(true);
    const cancel = findAll(m2.root, "button").find((b) => textOf(b).includes("Cancel"))!;
    (cancel.props.onClick as () => void)();
    await flush();

    // Now make a connection edit, run backupTest first, then save -> skips re-testing on save
    h.testResult = { ok: true, endpoint: "http://127.0.0.1:9000", bucket: "tested-bucket", prefix: "", steps: [] };
    type(m2.root, "backup-s3-bucket", "tested-bucket");
    press("backupTest");
    await flush();
    expect(h.tests).toHaveLength(1);
    press("settingSave");
    await flush();
    expect(h.tests).toHaveLength(1);
    expect(all(m2.root).some((n) => n.props["data-modal"] !== undefined)).toBe(true);
    m2.dispose();
  });
});
