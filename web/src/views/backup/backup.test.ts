// The Backup section and its dialogs, mounted with the DOM-less renderer (src/test/renderer.ts),
// and the pure helpers of its API module.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../../test/renderer";
import type { Binding } from "../../keys";
import { EnvCtx, type Env, type ViewHandle } from "../env";

const h = vi.hoisted(() => ({
  exports: [] as { pass: string; conv: boolean }[],
  previews: [] as { file: { name: string; size: number }; pass: string }[],
  saved: [] as string[],
  previewError: undefined as Error | undefined,
  /** When set, previewBackup and exportBackup wait for it. */
  gate: undefined as Promise<void> | undefined,
  cancelled: [] as string[],
  exportError: undefined as Error | undefined,
  cancelError: undefined as Error | undefined,
}));

vi.mock("../../api", async (orig) => {
  const real = await orig<typeof import("../../api")>();
  return {
    ...real,
    getBackupSettings: async () => ({ settings: [], pending: null, file: "/data/settings.json", restartedAt: "t0" }),
  };
});

vi.mock("./api", async (orig) => {
  const real = await orig<typeof import("./api")>();
  return {
    ...real,
    getBackupInfo: async () => ({ mode: "local", dir: "/data", externalURL: "http://localhost:9114/", confirm: "restore", maxUpload: 64 << 20, previewTTL: 600, minPassphrase: 16, safetyOnDisk: true }),
    exportBackup: async (pass: string, conv: boolean) => {
      h.exports.push({ pass, conv });
      if (h.gate) await h.gate;
      if (h.exportError) throw h.exportError;
      return { blob: new Blob(["x"]), name: "k9w-backup-20261202-101010.k9wb" };
    },
    previewBackup: async (file: { name: string; size: number }, pass: string) => {
      h.previews.push({ file, pass });
      if (h.gate) await h.gate;
      if (h.previewError) throw h.previewError;
      return answer();
    },
    cancelPreview: async (tok: string) => {
      h.cancelled.push(tok);
      if (h.cancelError) throw h.cancelError;
      return {};
    },
    saveBlob: (_b: Blob, name: string) => void h.saved.push(name),
    sha256Hex: async () => "ab".repeat(32),
  };
});

import { ApiError } from "../../api";
import BackupSection, { ConfirmRestoreDialog, ExportDialog, ImportDialog, originOf, partsText, PreviewDialog, sortWarnings } from "./BackupSection";
import { dispositionName, readRestore, strength, type PreviewAnswer } from "./api";

function answer(): PreviewAnswer {
  const s = { mode: "local", dir: "/data", users: 1, admins: 1, clusters: 0, conversations: 0, aiKeys: 0, aiProviders: [], settings: false };
  return {
    token: "tok",
    expiresAt: new Date(Date.now() + 600_000).toISOString(),
    file: { name: "k9w-backup.k9wb", size: 2048, sha256: "cd".repeat(32) },
    safetyDir: "/data",
    preview: {
      backup: { ...s, version: "v1", installation: "inst-backup-0001" },
      current: { ...s, users: 2, version: "v1", installation: "inst-here-0002" },
      parts: [{ name: "users", action: "replace" }],
      warnings: ["Every session ends: everyone signs in again.", "The external URL differs (backup a, here b): passkeys ...", "This backup comes from another installation. A restore installs every key."],
      valuesDiff: [],
      sameInstallation: false,
      confirm: "restore",
    },
  };
}

const flush = () => vi.advanceTimersByTimeAsync(10);

function byId(root: Node, id: string): Node {
  const all = (n: Node): Node[] => [n, ...n.kids.flatMap(all)];
  const hit = all(root).find((n) => n.props.id === id);
  if (!hit) throw new Error(`no #${id}`);
  return hit;
}

const overlay = (root: Node) => findAll(root, "div").find((n) => n.props["data-modal"] !== undefined)!;
const form = (root: Node) => findAll(root, "form")[0]!;
const submit = (root: Node) => form(root).props.onSubmit({ preventDefault() {} });
const errText = (root: Node) => textOf(findAll(root, "div").find((n) => n.props.class === "auth-err")!);
const key = (k: string) => ({ key: k, preventDefault() {}, stopPropagation() {}, target: {} });

let view: ViewHandle | null = null;
const env = { me: { groups: ["k9w:super-admin"] }, flash() {}, back: vi.fn(), setView: (v: ViewHandle | null) => (view = v), router: { setGuard: () => () => undefined } } as unknown as Env;

function mount(c: (p: any) => unknown, props: Record<string, unknown> = {}): Node {
  const root = createNode("root");
  render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(c as any, props);
        },
      }) as any,
    root,
  );
  return root;
}

beforeEach(() => {
  vi.useFakeTimers();
  h.exports.length = 0;
  h.previews.length = 0;
  h.saved.length = 0;
  h.previewError = undefined;
  h.gate = undefined;
  h.cancelled.length = 0;
  h.exportError = undefined;
  h.cancelError = undefined;
  view = null;
  vi.stubGlobal("document", { activeElement: null, getElementById: () => null, querySelector: () => null, querySelectorAll: () => [], addEventListener() {}, removeEventListener() {} });
  vi.stubGlobal("window", { addEventListener() {}, removeEventListener() {} });
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("export dialog", () => {
  it("asks the passphrase twice, at least 16 characters, and downloads the file", async () => {
    const onClose = vi.fn();
    const root = mount(ExportDialog, { onClose });
    const pass = byId(root, "bk-pass") as Node & { value: string };
    const again = byId(root, "bk-pass2") as Node & { value: string };
    pass.value = "short";
    again.value = "short";
    await submit(root);
    expect(errText(root)).toContain("at least 16 characters");
    pass.value = "correct horse battery staple";
    again.value = "correct horse battery stapler";
    await submit(root);
    expect(errText(root)).toContain("differ");
    expect(again.value).toBe("");
    expect(h.exports).toHaveLength(0);

    // The conversations are left out unless included: a good passphrase.
    expect(byId(root, "bk-conv").props.checked).toBe(false);
    pass.value = again.value = "correct horse battery staple";
    await submit(root);
    await flush();
    expect(h.exports).toEqual([{ pass: "correct horse battery staple", conv: false }]);
    expect(h.saved).toEqual(["k9w-backup-20261202-101010.k9wb"]);
    expect(textOf(root)).toContain("k9w-backup-20261202-101010.k9wb");
    expect(textOf(root)).toContain("sha256 " + "ab".repeat(32));
    // The fields are emptied.
    expect(pass.value).toBe("");
  });

  it("includes the stored AI conversations only when the admin checks the box, and says what that gives away", async () => {
    const root = mount(ExportDialog, { onClose: vi.fn() });
    const box = byId(root, "bk-conv");
    // A real checkbox in the form, reached with Tab like the passphrase fields, unchecked.
    expect(box.tag).toBe("input");
    expect(box.props.type).toBe("checkbox");
    expect(box.props.checked).toBe(false);
    expect(box.props.tabIndex).toBeUndefined();
    const label = findAll(root, "label").find((n) => String(n.props.class).includes("bk-check"))!;
    expect(textOf(label)).toContain("Include stored AI conversations");
    // The one-line explanation is tied to the box.
    expect(box.props["aria-describedby"]).toBe("bk-conv-why");
    expect(textOf(byId(root, "bk-conv-why"))).toBe("Gives whoever holds the file and its passphrase every user's conversations.");
    box.props.onChange({ currentTarget: { checked: true } });
    const pass = byId(root, "bk-pass") as Node & { value: string };
    const again = byId(root, "bk-pass2") as Node & { value: string };
    pass.value = again.value = "correct horse battery staple";
    await submit(root);
    await flush();
    expect(h.exports).toEqual([{ pass: "correct horse battery staple", conv: true }]);
  });

  it("shows a strength hint", () => {
    const root = mount(ExportDialog, { onClose() {} });
    const hint = () => findAll(root, "p").find((n) => n.props.class === "bk-strength")!;
    expect(textOf(hint())).toContain("at least 16 characters");
    expect(hint().props["data-level"]).toBeUndefined();
    byId(root, "bk-pass").props.onInput({ currentTarget: { value: "aaaaaaaaaaaaaaaaaaaa" } });
    expect(textOf(hint())).toContain("weak");
    expect(hint().props["data-level"]).toBe(1);
  });

  it("closes on Esc and on a click outside, not on a click inside", () => {
    const onClose = vi.fn();
    const root = mount(ExportDialog, { onClose });
    const ov = overlay(root);
    ov.props.onMouseDown({ target: {}, preventDefault() {} });
    expect(onClose).not.toHaveBeenCalled();
    ov.props.onMouseDown({ target: ov, preventDefault() {} });
    expect(onClose).toHaveBeenCalledTimes(1);
    ov.props.onKeyDown(key("Escape"));
    expect(onClose).toHaveBeenCalledTimes(2);
  });
});

describe("import dialog", () => {
  it("needs a file within the limit and the passphrase, then shows the preview", async () => {
    const onPreview = vi.fn();
    const onCancel = vi.fn();
    const root = mount(ImportDialog, { maxUpload: 1000, onPreview, onCancel });
    const pass = byId(root, "bk-ipass") as Node & { value: string };
    await submit(root);
    expect(errText(root)).toContain("choose a backup file");
    const fileIn = byId(root, "bk-file");
    fileIn.props.onChange({ currentTarget: { files: [{ name: "big.k9wb", size: 5000 }] } });
    await submit(root);
    expect(errText(root)).toContain("larger than");
    fileIn.props.onChange({ currentTarget: { files: [{ name: "b.k9wb", size: 500 }] } });
    pass.value = "too short";
    await submit(root);
    expect(errText(root)).toContain("at least 16");
    expect(h.previews).toHaveLength(0);

    h.previewError = new ApiError(400, "wrong_passphrase", "wrong passphrase");
    pass.value = "not the passphrase at all";
    await submit(root);
    await flush();
    expect(errText(root)).toContain("wrong passphrase");
    expect(pass.value).toBe("");

    h.previewError = undefined;
    pass.value = "correct horse battery staple";
    await submit(root);
    await flush();
    expect(h.previews.at(-1)).toEqual({ file: { name: "b.k9wb", size: 500 }, pass: "correct horse battery staple" });
    expect(onPreview).toHaveBeenCalledTimes(1);
    overlay(root).props.onKeyDown(key("Escape"));
    expect(onCancel).toHaveBeenCalled();
  });

  it("stays open while the server checks the upload; a check that comes back after it went away is dropped", async () => {
    let open!: () => void;
    h.gate = new Promise((ok) => (open = ok));
    const onPreview = vi.fn();
    const onCancel = vi.fn();
    const root = mount(ImportDialog, { maxUpload: 1000, onPreview, onCancel });
    byId(root, "bk-file").props.onChange({ currentTarget: { files: [{ name: "b.k9wb", size: 500 }] } });
    (byId(root, "bk-ipass") as Node & { value: string }).value = "correct horse battery staple";
    void submit(root);
    await flush();
    overlay(root).props.onKeyDown(key("Escape"));
    overlay(root).props.onMouseDown({ target: overlay(root), preventDefault() {} });
    expect(onCancel).not.toHaveBeenCalled();
    expect(errText(root)).toContain("being checked");
    open();
    await flush();
    expect(onPreview).toHaveBeenCalledTimes(1);
    h.gate = undefined;

    // Unmounted meanwhile (another page): the server's check is cancelled, no preview opens.
    h.gate = new Promise((ok) => (open = ok));
    const onPreview2 = vi.fn();
    const root2 = createNode("root");
    const dispose = render(() => createComponent(EnvCtx.Provider as any, { value: env, get children() { return createComponent(ImportDialog as any, { maxUpload: 1000, onPreview: onPreview2, onCancel() {} }); } }) as any, root2);
    byId(root2, "bk-file").props.onChange({ currentTarget: { files: [{ name: "b.k9wb", size: 500 }] } });
    (byId(root2, "bk-ipass") as Node & { value: string }).value = "correct horse battery staple";
    void submit(root2);
    await flush();
    dispose();
    open();
    await flush();
    expect(onPreview2).not.toHaveBeenCalled();
    expect(h.cancelled).toEqual(["tok"]);
    h.gate = undefined;
  });

  it("export stays open while it runs", async () => {
    let open!: () => void;
    h.gate = new Promise((ok) => (open = ok));
    const onClose = vi.fn();
    const root = mount(ExportDialog, { onClose });
    (byId(root, "bk-pass") as Node & { value: string }).value = "correct horse battery staple";
    (byId(root, "bk-pass2") as Node & { value: string }).value = "correct horse battery staple";
    void submit(root);
    await flush();
    overlay(root).props.onKeyDown(key("Escape"));
    expect(onClose).not.toHaveBeenCalled();
    expect(errText(root)).toContain("export is running");
    open();
    await flush();
    expect(h.saved).toEqual(["k9w-backup-20261202-101010.k9wb"]);
    h.gate = undefined;
  });
});

describe("preview and confirmation", () => {
  it("shows the origin first, then the comparison and the other warnings", () => {
    const onGo = vi.fn();
    const onCancel = vi.fn();
    const root = mount(PreviewDialog, { a: answer(), onGo, onCancel });
    const text = textOf(root);
    expect(text).toContain("nothing written yet");
    expect(text).toContain("BACKUP");
    const origin = findAll(root, "div").find((n) => n.props["data-origin"] !== undefined)!;
    expect(origin.props["data-origin"]).toBe("other");
    expect(origin.props.role).toBe("alert");
    expect(textOf(origin)).toContain("ANOTHER INSTALLATION");
    const warn = findAll(root, "ul").find((n) => n.props.class === "bk-warn")!;
    // The banner says it: not twice; the external URL goes first.
    expect(warn.kids.length).toBe(2);
    expect(textOf(warn.kids[0]!)).toContain("external URL");
    expect(textOf(findAll(root, "tr").find((n) => n.props["data-row"] === "installation")!)).toBe("installationinst-backup-inst-here-00");
    const users = findAll(root, "tr").find((n) => n.props["data-row"] === "users (admins)")!;
    expect(textOf(users)).toBe("users (admins)1 (1)2 (1)");
    findAll(root, "button")[0]!.props.onClick();
    expect(onGo).toHaveBeenCalled();
    overlay(root).props.onMouseDown({ target: overlay(root), preventDefault() {} });
    expect(onCancel).toHaveBeenCalled();
  });

  it("tells a backup of this installation, of another, and of an unknown one apart", () => {
    const a = answer();
    expect(originOf(a.preview)).toBe("other");
    expect(originOf({ ...a.preview, backup: { ...a.preview.backup, installation: undefined } })).toBe("unknown");
    expect(originOf({ ...a.preview, sameInstallation: true })).toBe("same");
    expect(originOf({ ...a.preview, originUnproven: true })).toBe("unproven");
    const unproven = mount(PreviewDialog, { a: { ...a, preview: { ...a.preview, originUnproven: true } }, onGo() {}, onCancel() {} });
    expect(textOf(unproven)).toContain("UNPROVEN ORIGIN");
    const same = mount(PreviewDialog, { a: { ...a, preview: { ...a.preview, sameInstallation: true, safety: true } }, onGo() {}, onCancel() {} });
    const o = findAll(same, "div").find((n) => n.props["data-origin"] !== undefined)!;
    expect(o.props["data-origin"]).toBe("same");
    expect(o.props.role).toBeUndefined();
    expect(textOf(o)).toContain("a safety backup");
    const unknown = mount(PreviewDialog, { a: { ...a, preview: { ...a.preview, backup: { ...a.preview.backup, installation: "" } } }, onGo() {}, onCancel() {} });
    expect(textOf(unknown)).toContain("UNKNOWN INSTALLATION");
  });

  it("says a backup without the stored AI conversations deletes the current ones, and shows the count of one with them", () => {
    const a = answer();
    const row = (root: Node) => textOf(findAll(root, "tr").find((n) => n.props["data-row"] === "AI conversations")!);
    const warning = "Stored AI conversations: not in this backup; the current ones will be deleted.";
    const without = mount(PreviewDialog, {
      a: { ...a, preview: { ...a.preview, noConversations: true, current: { ...a.preview.current, conversations: 3 }, warnings: [...a.preview.warnings, warning] } },
      onGo() {},
      onCancel() {},
    });
    expect(row(without)).toBe("AI conversationsnot in this backup3 (deleted)");
    expect(textOf(without)).toContain(warning);
    const withConv = mount(PreviewDialog, {
      a: { ...a, preview: { ...a.preview, backup: { ...a.preview.backup, conversations: 2 }, current: { ...a.preview.current, conversations: 3 } } },
      onGo() {},
      onCancel() {},
    });
    expect(row(withConv)).toBe("AI conversations23");
    expect(textOf(withConv)).not.toContain("not in this backup");
  });

  it("never offers the restore of a damaged safety backup: that is the CLI's --force", () => {
    const a = answer();
    const root = mount(PreviewDialog, { a: { ...a, preview: { ...a.preview, safety: true, problems: ["users: a record does not verify"] } }, onGo() {}, onCancel() {} });
    expect(textOf(root)).toContain("k9w restore --force");
    expect(findAll(root, "button")[0]!.props.disabled).toBe(true);
    expect(sortWarnings(["This safety backup does not pass the checks (x): ...", "y"])).toEqual(["y"]);
  });

  it("asks for the typed word before it goes ahead", () => {
    const onConfirm = vi.fn();
    const onCancel = vi.fn();
    const root = mount(ConfirmRestoreDialog, { a: answer(), onConfirm, onCancel, onBack() {} });
    expect(textOf(root)).toContain("Type restore to confirm");
    submit(root);
    expect(onConfirm).not.toHaveBeenCalled();
    byId(root, "bk-word").props.onInput({ currentTarget: { value: "restor" } });
    submit(root);
    expect(onConfirm).not.toHaveBeenCalled();
    byId(root, "bk-word").props.onInput({ currentTarget: { value: "restore" } });
    submit(root);
    expect(onConfirm).toHaveBeenCalledWith("restore");
    overlay(root).props.onKeyDown(key("Escape"));
    expect(onCancel).toHaveBeenCalled();
  });
});

describe("the section", () => {
  it("offers neither export nor import to a k9w cluster admin, and says why", async () => {
    const me = env.me;
    env.me = { groups: [], adminClusters: ["prod"], mode: "local" } as unknown as Env["me"];
    try {
      const root = mount(BackupSection);
      await flush();
      expect(textOf(root)).toContain("Only members of k9w:super-admin");
      for (const action of ["backupExport", "backupImport"]) view!.act({ action } as Binding, {} as KeyboardEvent);
      expect(findAll(root, "div").filter((n) => n.props["data-modal"] !== undefined)).toHaveLength(0);
      expect(findAll(root, "div").filter((n) => n.props.class === "auth-err")).toHaveLength(0);
    } finally {
      env.me = me;
    }
  });

  it("opens export with e and import with i, follows SettingsView layout, and Esc goes back", async () => {
    const root = mount(BackupSection);
    await flush();
    expect(textOf(root)).toContain("data directory /data");
    expect(textOf(root)).toContain("replaces everything");
    expect(textOf(root)).not.toContain("? keys");
    // No ad-hoc top button bar or long key-hint string; SaveBar footer has only Save and Discard.
    expect(findAll(root, "div").filter((n) => n.props.class === "bk-bar")).toHaveLength(0);
    expect(findAll(root, "p").filter((n) => n.props.class === "bk-keys")).toHaveLength(0);
    const saveBar = findAll(root, "div").find((n) => String(n.props.class).includes("savebar"))!;
    expect(findAll(saveBar, "button").map(textOf)).toEqual(["&lt;s&gt; Save", "&lt;d&gt; Discard"]);

    const act = (action: string) => view!.act({ action } as Binding, {} as KeyboardEvent);
    expect(view!.ctxs).toContain("backup");
    act("backupExport");
    expect(textOf(overlay(root))).toContain("Export backup");
    overlay(root).props.onKeyDown(key("Escape"));
    await flush();
    expect(findAll(root, "div").filter((n) => n.props["data-modal"] !== undefined)).toHaveLength(0);
    act("backupImport");
    expect(textOf(overlay(root))).toContain("Import backup");
    // While a dialog is open the section's keys do nothing.
    act("backupExport");
    expect(textOf(overlay(root))).not.toContain("Export backup");
    overlay(root).props.onKeyDown(key("Escape"));
    act("escape");
    expect(env.back).toHaveBeenCalled();
  });
});

describe("helpers", () => {
  it("rates passphrases", () => {
    expect(strength("").level).toBe(0);
    expect(strength("fifteen chars!!").level).toBe(0);
    expect(strength("aaaaaaaaaaaaaaaaaaaa").level).toBe(1);
    expect(strength("correct horse battery staple").level).toBeGreaterThanOrEqual(2);
    expect(strength("Tr0ub4dor&3-xkcd-Zq9!vL2#mP").level).toBe(3);
  });

  it("names the parts of a restore with the conversation shards as one", () => {
    expect(partsText(["users", "ai", "conv-0", "conv-1", "settings", "keys"])).toBe("users, ai, conversations (2 shards), settings, keys");
    expect(partsText(["users", "keys"])).toBe("users, keys");
  });

  it("reads the file name of a download", () => {
    expect(dispositionName('attachment; filename="k9w-backup-1.k9wb"', "x")).toBe("k9w-backup-1.k9wb");
    expect(dispositionName(null, "x")).toBe("x");
  });

  it("reads a restore's stream: the safety backup and the result", async () => {
    const b64 = (s: string) => Buffer.from(s).toString("base64");
    const lines = [{ start: { name: "k9w-safety-1.k9wb", path: "/data/k9w-safety-1.k9wb" } }, { safety: b64("hello ") }, { safety: b64("world") }, { done: { written: ["users", "keys"], skipped: [], lockReleased: true, safetySHA256: "ff" } }];
    const body = lines.map((l) => JSON.stringify(l) + "\n").join("");
    // Split in odd places, as a network does.
    const chunks = [body.slice(0, 7), body.slice(7, 60), body.slice(60)];
    const stream = new ReadableStream({
      start(c) {
        for (const ch of chunks) c.enqueue(new TextEncoder().encode(ch));
        c.close();
      },
    });
    const seen: number[] = [];
    const r = await readRestore(new Response(stream), (n) => seen.push(n));
    expect(r.ok).toBe(true);
    // An older stream without safetyDone: the file is still there, not marked complete.
    expect(r.safetyComplete).toBe(false);
    expect(r.written).toEqual(["users", "keys"]);
    expect(r.safetyName).toBe("k9w-safety-1.k9wb");
    expect(r.safetyPath).toBe("/data/k9w-safety-1.k9wb");
    expect(await r.safety!.text()).toBe("hello world");
    expect(seen).toEqual([6, 11]);
  });

  it("hands the safety backup over at safetyDone, before the result", async () => {
    const b64 = (s: string) => Buffer.from(s).toString("base64");
    const order: string[] = [];
    const body = [{ start: { name: "s.k9wb" } }, { safety: b64("abc") }, { safetyDone: { name: "s.k9wb", size: 3, sha256: "ba7816bf" } }, { done: { written: ["users"], lockReleased: true } }]
      .map((l) => JSON.stringify(l) + "\n")
      .join("");
    const got: { name: string; sha256: string; text: string }[] = [];
    const r = await readRestore(
      new Response(body),
      () => order.push("progress"),
      (s) => {
        order.push("safety");
        void s.blob.text().then((text) => got.push({ name: s.name, sha256: s.sha256, text }));
      },
    );
    await Promise.resolve();
    expect(order).toEqual(["progress", "safety"]);
    expect(r.safetyComplete).toBe(true);
    expect(r.ok).toBe(true);
    await vi.waitFor(() => expect(got).toEqual([{ name: "s.k9wb", sha256: "ba7816bf", text: "abc" }]));
  });

  it("reports a failure part way and a cut connection", async () => {
    const mk = (s: string) => new Response(s);
    const failed = await readRestore(mk(JSON.stringify({ start: { name: "s.k9wb" } }) + "\n" + JSON.stringify({ failed: { message: "boom", part: "ai", written: ["users"], lockReleased: false } }) + "\n"), () => {});
    expect(failed.ok).toBe(false);
    expect(failed.part).toBe("ai");
    expect(failed.written).toEqual(["users"]);
    const cut = await readRestore(mk(JSON.stringify({ start: { name: "s.k9wb" } }) + "\n"), () => {});
    expect(cut.ok).toBe(false);
    expect(cut.unknown).toBe(true);
  });
});

describe("export, import and preview: the remaining paths", () => {
  const mountD = (c: (p: any) => unknown, props: Record<string, unknown>) => {
    const root = createNode("root");
    const dispose = render(() => createComponent(EnvCtx.Provider as any, { value: env, get children() { return createComponent(c as any, props); } }) as any, root);
    return { root, dispose };
  };
  const PASS = "correct horse battery staple";
  const fill = (root: Node) => {
    (byId(root, "bk-pass") as Node & { value: string }).value = PASS;
    (byId(root, "bk-pass2") as Node & { value: string }).value = PASS;
  };

  it("export: a second submit while it runs does nothing; a failure says why and keeps the dialog; Close after the download", async () => {
    let open!: () => void;
    h.gate = new Promise((ok) => (open = ok));
    const onClose = vi.fn();
    const root = mount(ExportDialog, { onClose });
    fill(root);
    void submit(root);
    void submit(root);
    await flush();
    expect(h.exports).toHaveLength(1);
    h.exportError = new Error("disk full");
    open();
    await flush();
    expect(errText(root)).toContain("disk full");
    expect(h.saved).toEqual([]);
    byId(root, "bk-pass2").props.onInput();
    expect(textOf(root)).not.toContain("disk full");
    h.gate = undefined;
    h.exportError = undefined;
    fill(root);
    await submit(root);
    await flush();
    expect(h.saved).toEqual(["k9w-backup-20261202-101010.k9wb"]);
    findAll(root, "button").find((b) => textOf(b).includes("Close"))!.props.onClick();
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("export: closed while it runs, the file is not saved", async () => {
    let open!: () => void;
    h.gate = new Promise((ok) => (open = ok));
    const d = mountD(ExportDialog, { onClose() {} });
    fill(d.root);
    void submit(d.root);
    await flush();
    d.dispose();
    open();
    await flush();
    expect(h.saved).toEqual([]);
  });

  it("import: one check at a time, a wrong passphrase in words, and a cancel of a dropped check that fails quietly", async () => {
    let open!: () => void;
    h.gate = new Promise((ok) => (open = ok));
    const root = mount(ImportDialog, { maxUpload: 1000, onPreview() {}, onCancel() {} });
    byId(root, "bk-file").props.onChange({ currentTarget: { files: [{ name: "b.k9wb", size: 500 }] } });
    (byId(root, "bk-ipass") as Node & { value: string }).value = PASS;
    void submit(root);
    void submit(root);
    await flush();
    expect(h.previews).toHaveLength(1);
    h.previewError = new ApiError(400, "wrong_passphrase", "bad");
    open();
    await flush();
    expect(errText(root)).toBe("wrong passphrase (or the file's header was changed)");
    h.gate = undefined;
    h.previewError = undefined;

    h.gate = new Promise((ok) => (open = ok));
    h.cancelError = new Error("gone");
    const d = mountD(ImportDialog, { maxUpload: 1000, onPreview() {}, onCancel() {} });
    byId(d.root, "bk-file").props.onChange({ currentTarget: { files: [{ name: "b.k9wb", size: 500 }] } });
    (byId(d.root, "bk-ipass") as Node & { value: string }).value = PASS;
    void submit(d.root);
    await flush();
    d.dispose();
    open();
    await flush();
    expect(h.cancelled).toEqual(["tok"]);
  });

  it("preview: the modes without a directory, empty lists, no version, settings.json, a cluster that does not answer without a reason", () => {
    const a = answer();
    a.preview.backup = { ...a.preview.backup, mode: "in-cluster", dir: undefined, version: "", settings: true, aiProviders: undefined } as any;
    a.preview.current = { ...a.preview.current, mode: "", dir: undefined, aiProviders: [] } as any;
    a.preview.reach = [{ id: "c1", name: "Prod", ok: false }] as any;
    const root = mount(PreviewDialog, { a, onGo() {}, onCancel() {} });
    const row = (name: string) => textOf(findAll(root, "tr").find((n) => n.props["data-row"] === name)!);
    expect(row("mode")).toBe("modein-cluster-");
    expect(row("made by")).toBe("made byk9w -k9w v1");
    expect(row("AI providers")).toBe("AI providers--");
    expect(row("settings.json")).toBe("settings.jsonyes-");
    expect(textOf(root)).toContain("c1 (Prod): does not answer: ");
  });

  it("preview: a namespace, a list of providers, settings.json here; import: a plain error, a pick with no file", async () => {
    const a = answer();
    a.preview.backup = { ...a.preview.backup, mode: "in-cluster", namespace: "k9w", aiProviders: ["openai", "ollama"] } as any;
    a.preview.current = { ...a.preview.current, settings: true } as any;
    const root = mount(PreviewDialog, { a, onGo() {}, onCancel() {} });
    const row = (name: string) => textOf(findAll(root, "tr").find((n) => n.props["data-row"] === name)!);
    expect(row("mode")).toBe("modein-cluster (namespace k9w)local (/data)");
    expect(row("AI providers")).toBe("AI providersopenai, ollama-");
    expect(row("settings.json")).toBe("settings.json-yes");

    const imp = mount(ImportDialog, { maxUpload: 1000, onPreview() {}, onCancel() {} });
    byId(imp, "bk-file").props.onChange({ currentTarget: { files: [] } });
    byId(imp, "bk-file").props.onChange({ currentTarget: { files: [{ name: "b.k9wb", size: 500 }] } });
    (byId(imp, "bk-ipass") as Node & { value: string }).value = PASS;
    h.previewError = new ApiError(413, "too_large", "too large");
    await submit(imp);
    await flush();
    expect(errText(imp)).toContain("too large");
  });
});

describe("preview against a running Kubernetes install", () => {
  it("names the settings object the cluster keeps", () => {
    const a = answer();
    a.preview.current = { ...a.preview.current, mode: "kubernetes", settings: true } as any;
    const root = mount(PreviewDialog, { a, onGo() {}, onCancel() {} });
    const rows = findAll(root, "tr").map(textOf).join("|");
    expect(rows).toContain("Server settings (k9w-settings)");
  });
});
