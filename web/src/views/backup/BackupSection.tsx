// The Backup section of the admin console (its own chunk), built on SettingsView (Security's
// pattern): uppercase orange section headings, read-only info rows and inline OBJECT STORAGE
// setting rows under one j/k cursor, row-level action icons, and a single
// SaveBar footer (<s> Save and <d> Discard only).
//
// Keys: e export, i import / restore, n run a scheduled backup now, r refresh bucket status & list,
// c jump to the first Object storage setting row, t test the object storage values on screen,
// Enter / Space edit setting or run the row action (restore on a bucket backup row),
// x remove web value, u undo row edit, s save, d discard, Esc back.
// See docs/decisions/0016-backup-restore.md and docs/decisions/0017-object-storage-backups.md.

import { createEffect, createMemo, createSignal, For, Match, on, onCleanup, onMount, Show, Switch, type JSX } from "solid-js";
import { ADMIN_GROUP, ApiError, errorText, getBackupSettings, holdSessionLoss, putBackupSettings, testBackupSettings, type StorageTestResult } from "../../api";
import { putValues, settingsErrorText } from "../../adminSettings";
import { withStepUp } from "../../auth/stepup";
import { withBase } from "../../base";
import { Modal } from "../../components/Dialogs";
import { Check } from "../../components/Check";
import { Banner } from "../../components/Frame";
import { InfoTip } from "../../components/InfoTip";
import { Hints } from "../../components/MenuBox";
import { PasswordInput } from "../../components/PasswordInput";
import type { Binding } from "../../keys";
import { formatLocaleDateTime, formatLocaleTime } from "../../timezone";
import { useEnv } from "../env";
import { SettingsOverlays, SettingsSection, type CustomRow, type CustomSection, type SettingsViewApi } from "../SettingsView";
import { createSettingsStore } from "../settingsStore";
import {
  bucketURL,
  cancelPreview,
  exportBackup,
  getBackupInfo,
  keyName,
  MIN_PASSPHRASE,
  partsText,
  previewBackup,
  readRestore,
  saveBlob,
  sha256Hex,
  sizeText,
  startRestore,
  strength,
  waitForServer,
  type BackupInfo,
  type BucketObject,
  type BucketPreviewAnswer,
  type Preview,
  type PreviewAnswer,
  type RestoreOutcome,
  type Summary,
} from "./api";
import { createBucketModel, restorable } from "./bucket";
import { BucketRestoreDialog, bucketSections, fitBackupMessage, focusSoon, IdentityDialog } from "./BucketPanel";
import "./backup.css";

export { partsText };

/** What the console says while the storage settings cannot be changed here (a cluster). */
export const STORAGE_MANAGED_TEXT =
  "In a cluster the object storage settings come from the Helm chart values (backup.objectStorage): change them with helm upgrade, so the app and Helm never disagree.";

const STEP_TITLES: Record<string, string> = { settings: "settings and keys", write: "write a test object", list: "list the prefix", delete: "delete the test object" };

type TestState = { running: true } | { result: StorageTestResult } | { error: string };

/** A preview of a restore as the dialogs show it: from an upload (a token, an expiry) or from the bucket (the key is kept by the page). */
type Shown = Pick<PreviewAnswer, "file" | "preview" | "safetyDir"> & { expiresAt?: string };

type Dialog =
  | { d: "export" }
  | { d: "import" }
  | { d: "preview"; a: PreviewAnswer }
  | { d: "confirm"; a: PreviewAnswer }
  | { d: "restore"; a: PreviewAnswer; word: string }
  | { d: "bkey"; obj: BucketObject }
  | { d: "bpreview"; obj: BucketObject; a: BucketPreviewAnswer; identity: string }
  | { d: "bconfirm"; obj: BucketObject; a: BucketPreviewAnswer; identity: string }
  | { d: "brestore"; obj: BucketObject; a: BucketPreviewAnswer; identity: string; word: string };

/** The preview of a restore from the bucket in the shape of the dialogs of an upload. */
export function bucketShown(obj: BucketObject, a: BucketPreviewAnswer): Shown {
  return { file: { name: keyName(a.key), size: obj.size, sha256: a.sha256 }, preview: a.preview, safetyDir: a.safetyPrefix };
}

const BACKUP_ADMIN_ONLY = "Only members of k9w:super-admin can export or restore a backup: it holds every account and the signing keys.";
const STORAGE_ADMIN_ONLY = "Only members of k9w:super-admin can see or change where the scheduled backups go: the bucket receives every secret of the installation (encrypted).";

export default function BackupSection(): JSX.Element {
  const env = useEnv();
  // A backup holds every account and the signing keys: the server lets only k9w:super-admin take one out or put one back.
  const locked = !env.me.groups.includes(ADMIN_GROUP);
  const refuse = () => void env.flash(BACKUP_ADMIN_ONLY, "warn");
  const [info, setInfo] = createSignal<BackupInfo | null>(null);
  const [err, setErr] = createSignal("");
  const [dialog, setDialog] = createSignal<Dialog | null>(null);
  const [test, setTest] = createSignal<TestState | null>(null);
  const [testedSig, setTestedSig] = createSignal("");
  const [now, setNow] = createSignal(Date.now());
  const bucket = createBucketModel();
  const store = createSettingsStore(env, { get: getBackupSettings, put: putBackupSettings, managedText: STORAGE_MANAGED_TEXT });
  let viewApi: SettingsViewApi | undefined;

  const tick = setInterval(() => setNow(Date.now()), 30_000);
  onCleanup(() => {
    clearInterval(tick);
    bucket.dispose();
  });

  async function load() {
    try {
      setInfo(await getBackupInfo({ background: true }));
      setErr("");
    } catch (e) {
      setErr(errorText(e));
    }
  }
  onMount(() => {
    void load();
    void bucket.load();
    if (!locked) void store.reload();
  });

  // After a storage-settings save restarts k9w, re-read backup info and bucket status/list too.
  createEffect(
    on(
      () => store.state()?.restartedAt,
      () => {
        void load();
        void bucket.load();
      },
      { defer: true },
    ),
  );

  // While a dialog is open the status is not read: a restore signs everyone out, and a dialog is
  // where the admin looks at one thing.
  createEffect(() => bucket.pause(!!dialog()));

  const openExport = () => (locked ? refuse() : setDialog({ d: "export" }));
  const openImport = () => (locked ? refuse() : setDialog({ d: "import" }));
  const jumpToStorage = () => (locked ? void env.flash(STORAGE_ADMIN_ONLY, "warn") : viewApi?.focusFirstSetting());

  function restoreObject(o: BucketObject) {
    if (locked) return refuse();
    if (!restorable(o)) return void env.flash("not a backup file (.k9wb)", "warn");
    setDialog({ d: "bkey", obj: o });
  }

  const runNow = () => {
    if (!bucket.status()?.enabled) return void env.flash("scheduled backups to object storage are not configured", "warn");
    if (bucket.busy()) return void env.flash("a backup is running already", "warn");
    void bucket.runNow();
  };

  function effectiveBackupMap(): Record<string, string> {
    const out: Record<string, string> = {};
    for (const s of store.state()?.settings ?? []) {
      const ch = store.changes().find((c) => c.key === s.key);
      if (ch) out[s.key] = ch.to === null ? s.default : String(ch.to);
      else out[s.key] = s.value;
    }
    return out;
  }

  function storageTestSig(): string {
    const eff = effectiveBackupMap();
    return JSON.stringify(Object.keys(eff).sort().map((k) => [k, eff[k]]));
  }

  async function runTest(): Promise<boolean> {
    if (locked) {
      env.flash(STORAGE_ADMIN_ONLY, "warn");
      return false;
    }
    if (store.readOnly()) {
      env.flash(store.state()?.hint || STORAGE_MANAGED_TEXT, "warn");
      return false;
    }
    if (test() && "running" in test()!) {
      env.flash("a test is running", "warn");
      return false;
    }
    const sig = storageTestSig();
    setTest({ running: true });
    try {
      const r = await withStepUp(() => testBackupSettings(putValues(store.changes())));
      setTest({ result: r });
      if (r.ok) setTestedSig(sig);
      env.flash(r.ok ? "the storage works with these values" : "the storage test failed: see the steps", r.ok ? "info" : "err");
      return !!r.ok;
    } catch (e) {
      setTest({ error: settingsErrorText(e) });
      return false;
    }
  }

  async function beforeSaveStorage(): Promise<boolean> {
    const eff = effectiveBackupMap();
    if (eff["backup-enabled"] !== "true") return true;
    if (!(eff["backup-s3-bucket"] ?? "").trim()) return true;
    const connDirty = store.changes().some(
      (c) => c.key === "backup-enabled" || c.key === "backup-recipients" || c.key.startsWith("backup-s3-"),
    );
    if (!connDirty || storageTestSig() === testedSig()) return true;
    return await runTest();
  }

  const copyHelm = (text: string) =>
    navigator.clipboard.writeText(text).then(
      () => env.flash("copied the Helm values"),
      () => env.flash("could not copy: select the values and copy them by hand", "warn"),
    );

  function onAct(b: Binding): boolean {
    if (dialog()) return true;
    switch (b.action) {
      case "backupExport":
        openExport();
        return true;
      case "backupImport":
        openImport();
        return true;
      case "backupRun":
        runNow();
        return true;
      case "backupRefresh":
        void load();
        void bucket.load();
        return true;
      case "backupConfigure":
        jumpToStorage();
        return true;
      case "backupTest":
        void runTest();
        return true;
      default:
        if (locked && b.action.startsWith("setting") && b.action !== "settingEdit") {
          env.flash(STORAGE_ADMIN_ONLY, "warn");
          return true;
        }
        return false;
    }
  }

  const close = () => {
    setDialog(null);
    void load();
    void bucket.load(true);
    viewApi?.focusList();
  };

  const i = () => info();
  const where = () => (i()?.mode === "in-cluster" ? `namespace ${i()!.namespace}` : `data directory ${i()?.dir ?? ""}`);

  const beforeSections = createMemo<CustomSection[]>(() => {
    const out: CustomSection[] = [];
    const inf = i();
    if (inf) {
      out.push(
        {
          id: "backup",
          title: "Backup",
          rows: [
            {
              id: "bk-install",
              name: "Installation",
              tip: "Where this installation keeps its state.",
              control: (
                <span class="set-value">
                  {inf.mode} · {where()}
                </span>
              ),
            },
            {
              id: "bk-url",
              name: "External URL",
              tip: "Recorded in each backup; passkeys are bound to this address.",
              control: <span class="set-value">{inf.externalURL || "-"}</span>,
            },
            {
              id: "bk-export",
              name: "Export backup",
              tip: "A backup holds every key, the accounts, cluster credentials, assistant settings and API keys, statistics and usage, and the stored AI conversations and the log of refused questions only when you include conversations, in one file encrypted with your passphrase (argon2id, XChaCha20-Poly1305). It also holds object change history (k9w-history-*) and right-sizing samples (k9w-rightsizing).",
              meta: `passphrase ${MIN_PASSPHRASE}+ characters, never stored`,
              actions: [
                {
                  icon: "↓",
                  label: "Export a backup",
                  title: locked ? BACKUP_ADMIN_ONLY : "Export a backup (e)",
                  act: "export",
                  disabled: locked,
                  onClick: openExport,
                },
              ],
              onActivate: openExport,
            },
          ],
        },
        {
          id: "restore",
          title: "Restore",
          rows: [
            {
              id: "bk-import",
              name: "Import & restore",
              tip: (
                <>
                  A restore <b>replaces everything</b> with the backup and signs everyone out. You check the file first (nothing is written), then type <code>{inf.confirm}</code> and verify again. Before anything is written, the current state comes down to your browser as a safety backup
                  {inf.safetyOnDisk ? <> and is also kept in {inf.dir}</> : null}.
                </>
              ),
              actions: [
                {
                  icon: "↑",
                  label: "Import and restore a backup",
                  title: locked ? BACKUP_ADMIN_ONLY : "Import a backup and restore it (i)",
                  act: "import",
                  disabled: locked,
                  onClick: openImport,
                },
              ],
              onActivate: openImport,
            },
            {
              id: "bk-limits",
              name: "Limits",
              help: (
                <>
                  passphrase {MIN_PASSPHRASE}+ characters, never stored · uploads up to {sizeText(inf.maxUpload)} (larger: <code>k9w restore</code>) · a checked backup waits {Math.round(inf.previewTTL / 60)} minutes for its confirmation
                </>
              ),
            },
            {
              id: "bk-cli",
              name: "Command line",
              tip: (
                <>
                  <code>k9w backup</code> and <code>k9w restore</code> perform the same encrypted export/import from the CLI or pod.{" "}
                  <a href="https://github.com/QuanBlue/k9w/blob/master/docs/deploy.md#backup-and-restore" target="_blank" rel="noreferrer">
                    Backup documentation
                  </a>
                </>
              ),
              control: (
                <span class="set-value">
                  <code>k9w backup</code> · <code>k9w restore</code>
                </span>
              ),
            },
          ],
        },
      );
    }
    out.push(
      ...bucketSections({
        m: bucket,
        now: now(),
        locked,
        inCluster: !!env.me.inCluster,
        onRun: runNow,
        onRefresh: () => {
          void load();
          void bucket.load();
        },
        onRestore: restoreObject,
        onConfigure: jumpToStorage,
      }),
    );
    return out;
  });

  const settingsAfterRows = createMemo<CustomRow[]>(() => {
    if (locked || !store.state()) return [];
    const rows: CustomRow[] = [];
    if (!store.readOnly()) {
      const t = test();
      const running = !!t && "running" in t;
      rows.push({
        id: "bk-storage-test",
        name: "Test object storage",
        tip: "Write, list and delete a small probe object with the values on screen (nothing is saved yet). Saving restarts k9w for a moment.",
        note: (
          <Show when={t}>
            {(ts) => (
              <div class="bk-test-result" role="status" aria-live="polite" data-storage-test>
                <Show when={"running" in ts()}>
                  <p>Testing the storage…</p>
                </Show>
                <Show when={"error" in ts() ? (ts() as { error: string }).error : undefined}>
                  {(e) => <Banner level="err">{fitBackupMessage(e())}</Banner>}
                </Show>
                <Show when={"result" in ts() ? (ts() as { result: StorageTestResult }).result : undefined}>
                  {(r) => (
                    <>
                      <p classList={{ "bk-ok": r().ok, "bk-bad": !r().ok }} data-test-ok={r().ok ? "true" : "false"}>
                        {r().ok ? "✓ The storage works with these values" : "✗ The storage test failed"}: {r().endpoint}, bucket {r().bucket}, prefix {r().prefix || "(none)"}.
                        {r().ok ? " Nothing was saved yet." : ""}
                      </p>
                      <ul class="bk-steps">
                        <For each={r().steps}>
                          {(s) => (
                            <li classList={{ "bk-ok": s.ok, "bk-bad": !s.ok }} data-step={s.step}>
                              {s.ok ? "✓" : "✗"} {STEP_TITLES[s.step] ?? s.step}: {s.message}
                            </li>
                          )}
                        </For>
                      </ul>
                    </>
                  )}
                </Show>
              </div>
            )}
          </Show>
        ),
        actions: [
          {
            icon: "✓",
            label: "Test object storage",
            title: "Test the storage with the values on screen (t)",
            act: "test",
            disabled: running,
            onClick: () => void runTest(),
          },
        ],
        onActivate: () => void runTest(),
      });
    }
    const helm = store.state()?.helm;
    if (helm) {
      rows.push({
        id: "bk-helm",
        name: "Helm values",
        help: (
          <>
            These values give the settings above (the access key stays in a Secret the values name, or an IRSA role). Change them in your values file and run <code>helm upgrade</code>; the pod restarts with them.
          </>
        ),
        note: (
          <pre class="bk-pre" data-helm-snippet tabindex="-1">
            {helm}
          </pre>
        ),
        actions: [
          {
            icon: "⧉",
            label: "Copy Helm values",
            title: "Copy the Helm values snippet",
            act: "copy-helm",
            onClick: () => void copyHelm(helm),
          },
        ],
        onActivate: () => void copyHelm(helm),
      });
    }
    return rows;
  });

  return (
    <>
      <SettingsSection
        store={store}
        section="backup"
        title="Backup"
        keyCtx="backup"
        resetKey="x"
        hideSettings={locked}
        api={(a) => (viewApi = a)}
        onAct={onAct}
        beforeSave={beforeSaveStorage}
        topBanners={
          <>
            <Show when={err()}>
              <Banner level="err">{err()}</Banner>
            </Show>
            <Show when={!i() && !err()}>
              <Banner level="info">Loading…</Banner>
            </Show>
            <Show when={locked}>
              <Banner level="info">{BACKUP_ADMIN_ONLY}</Banner>
            </Show>
            <Show when={i()?.restoreLock}>
              {(l) => (
                <Banner level="warn">
                  A restore holds the lock (started by {l().by || "the CLI"}, it expires at {formatLocaleTime(l().until)}). If it died, <code>k9w restore --unlock</code> removes it.
                </Banner>
              )}
            </Show>
          </>
        }
        beforeSections={beforeSections()}
        settingsAfterRows={settingsAfterRows()}
      />
      <SettingsOverlays store={store} />
      <Switch>
        <Match when={dialog()?.d === "export"}>
          <ExportDialog onClose={close} />
        </Match>
        <Match when={dialog()?.d === "import"}>
          <ImportDialog maxUpload={i()?.maxUpload ?? 64 << 20} onCancel={close} onPreview={(a) => setDialog({ d: "preview", a })} />
        </Match>
        <Match when={dialog()?.d === "preview" && (dialog() as { a: PreviewAnswer }).a}>
          {(a) => (
            <PreviewDialog
              a={a()}
              onCancel={() => {
                void cancelPreview(a().token).catch(() => undefined);
                close();
              }}
              onGo={() => setDialog({ d: "confirm", a: a() })}
            />
          )}
        </Match>
        <Match when={dialog()?.d === "confirm" && (dialog() as { a: PreviewAnswer }).a}>
          {(a) => (
            <ConfirmRestoreDialog
              a={a()}
              onCancel={() => {
                void cancelPreview(a().token).catch(() => undefined);
                close();
              }}
              onBack={() => setDialog({ d: "preview", a: a() })}
              onConfirm={(word) => setDialog({ d: "restore", a: a(), word })}
            />
          )}
        </Match>
        <Match when={dialog()?.d === "restore" && (dialog() as { a: PreviewAnswer; word: string })}>
          {(d) => <RestoreDialog a={d().a} word={d().word} onClose={close} />}
        </Match>
        <Match when={dialog()?.d === "bkey" && (dialog() as { obj: BucketObject }).obj}>
          {(o) => <IdentityDialog obj={o()} onCancel={close} onPreview={(a, identity) => setDialog({ d: "bpreview", obj: o(), a, identity })} />}
        </Match>
        <Match when={dialog()?.d === "bpreview" && (dialog() as { obj: BucketObject; a: BucketPreviewAnswer; identity: string })}>
          {(d) => (
            <PreviewDialog
              a={bucketShown(d().obj, d().a)}
              from={bucketURL({ bucket: bucket.status()?.bucket, prefix: "" }) + d().a.key}
              onCancel={close}
              onGo={() => setDialog({ d: "bconfirm", obj: d().obj, a: d().a, identity: d().identity })}
            />
          )}
        </Match>
        <Match when={dialog()?.d === "bconfirm" && (dialog() as { obj: BucketObject; a: BucketPreviewAnswer; identity: string })}>
          {(d) => (
            <ConfirmRestoreDialog
              a={bucketShown(d().obj, d().a)}
              toBucket={d().a.safetyPrefix}
              onCancel={close}
              onBack={() => setDialog({ d: "bpreview", obj: d().obj, a: d().a, identity: d().identity })}
              onConfirm={(word) => setDialog({ d: "brestore", obj: d().obj, a: d().a, identity: d().identity, word })}
            />
          )}
        </Match>
        <Match when={dialog()?.d === "brestore" && (dialog() as { obj: BucketObject; a: BucketPreviewAnswer; identity: string; word: string })}>
          {(d) => <BucketRestoreDialog objKey={d().a.key} identity={d().identity} token={d().a.token} sha256={d().a.sha256} word={d().word} onClose={close} />}
        </Match>
      </Switch>
    </>
  );
}

/** The strength hint under a passphrase field. */
function StrengthHint(props: { value: string }): JSX.Element {
  const s = () => strength(props.value);
  return (
    <p class="bk-strength" data-level={props.value.length > 0 ? s().level : undefined} aria-live="polite">
      strength: {s().text}
    </p>
  );
}

export function ExportDialog(props: { onClose: () => void }): JSX.Element {
  let pass!: HTMLInputElement;
  let again!: HTMLInputElement;
  const [typed, setTyped] = createSignal("");
  // The stored conversations are left out unless the admin includes them.
  const [conv, setConv] = createSignal(false);
  const [err, setErr] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  const [saved, setSaved] = createSignal<{ name: string; size: number; sha: string } | null>(null);
  let alive = true;
  onMount(() => focusSoon(pass));
  onCleanup(() => {
    alive = false;
    setTyped("");
  });
  // While the export runs the dialog stays: closing it would not stop the download.
  const close = () => (busy() ? setErr("the export is running; wait for the download") : props.onClose());
  async function submit(e: Event) {
    e.preventDefault();
    if (busy()) return;
    const p = pass.value;
    const fail = (msg: string, el: HTMLInputElement) => {
      setErr(msg);
      el.focus();
    };
    if ([...p].length < MIN_PASSPHRASE) return fail(`the passphrase needs at least ${MIN_PASSPHRASE} characters`, pass);
    if (p !== again.value) {
      again.value = "";
      return fail("the two passphrases differ", again);
    }
    setBusy(true);
    setErr("");
    try {
      const { blob, name } = await withStepUp(() => exportBackup(p, conv()));
      if (!alive) return;
      saveBlob(blob, name);
      pass.value = again.value = "";
      setTyped("");
      setSaved({ name, size: blob.size, sha: await sha256Hex(blob) });
    } catch (e2) {
      setErr(errorText(e2));
      pass.focus();
    } finally {
      setBusy(false);
    }
  }
  return (
    <Modal title="Export backup" onCancel={close} foot={<Hints items={[["tab", "next"], ["enter", saved() ? "close" : "export"], ["esc", "close"]]} />}>
      <Show
        when={saved()}
        fallback={
          <form class="auth-form acct-form bk-form" onSubmit={submit}>
            <label for="bk-pass">Passphrase</label>
            <PasswordInput ref={pass} id="bk-pass" autocomplete="new-password" onInput={(e) => (setTyped(e.currentTarget.value), setErr(""))} />
            <StrengthHint value={typed()} />
            <label for="bk-pass2">Passphrase again</label>
            <PasswordInput ref={again} id="bk-pass2" autocomplete="new-password" onInput={() => setErr("")} />
            <div class="info-tip-check">
              <Check id="bk-conv" class="bk-check" checked={conv()} aria-describedby="bk-conv-why" onChange={setConv}>
                Include stored AI conversations
              </Check>
              <InfoTip
                id="bk-conv-why"
                for="bk-conv"
                label="Info for Include stored AI conversations"
                text="Gives whoever holds the file and its passphrase every user's conversations."
              />
            </div>
            <p class="acct-hint">
              At least {MIN_PASSPHRASE} characters; a phrase of a few words is best. It is stored nowhere and there is no other way to open the file: keep it apart from the file. The file holds every key of k9w. A new two-factor verification may be asked.
            </p>
            <div class="auth-err" role="alert">
              {err()}
            </div>
            <div class="row">
              <button type="submit" class="btn" disabled={busy()}>
                &lt;{busy() ? "Exporting…" : "Export"}&gt;
              </button>
              <button type="button" class="btn btn-dim" disabled={busy()} onClick={close}>
                &lt;Cancel&gt;
              </button>
            </div>
          </form>
        }
      >
        {(s) => <ExportDone s={s()} onClose={props.onClose} />}
      </Show>
    </Modal>
  );
}

function ExportDone(props: { s: { name: string; size: number; sha: string }; onClose: () => void }): JSX.Element {
  let ok!: HTMLButtonElement;
  onMount(() => focusSoon(ok));
  return (
    <div class="bk-done" role="status">
      <p>
        Downloaded <b data-backup-file>{props.s.name}</b> ({sizeText(props.s.size)}).
      </p>
      <Show when={props.s.sha}>
        <p class="bk-mono">sha256 {props.s.sha}</p>
      </Show>
      <p class="acct-hint">The audit log records the export with this hash. Keep the file and the passphrase apart.</p>
      <div class="row">
        <button ref={ok} type="button" class="btn" onClick={() => props.onClose()}>
          &lt;Close&gt;
        </button>
      </div>
    </div>
  );
}

export function ImportDialog(props: { maxUpload: number; onCancel: () => void; onPreview: (a: PreviewAnswer) => void }): JSX.Element {
  let fileEl!: HTMLInputElement;
  let pass!: HTMLInputElement;
  const [file, setFile] = createSignal<File | null>(null);
  const [err, setErr] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  let alive = true;
  onMount(() => focusSoon(fileEl));
  onCleanup(() => (alive = false));
  // While the server checks the upload the dialog stays: closing it would not stop the check, whose
  // preview would then come back unasked.
  const cancel = () => (busy() ? setErr("the backup is being checked; wait for the preview, then cancel it there") : props.onCancel());
  async function submit(e: Event) {
    e.preventDefault();
    if (busy()) return;
    const f = file();
    const p = pass.value;
    if (!f) {
      setErr("choose a backup file (.k9wb)");
      return fileEl.focus();
    }
    if (f.size > props.maxUpload) {
      setErr(`the file is larger than ${sizeText(props.maxUpload)}, the limit here; restore it with k9w restore`);
      return fileEl.focus();
    }
    if ([...p].length < MIN_PASSPHRASE) {
      setErr(`the passphrase has at least ${MIN_PASSPHRASE} characters`);
      return pass.focus();
    }
    setBusy(true);
    setErr("");
    try {
      const a = await withStepUp(() => previewBackup(f, p));
      if (!alive) {
        // The dialog went away meanwhile (another page): drop the check on the server.
        void cancelPreview(a.token).catch(() => {});
        return;
      }
      pass.value = "";
      props.onPreview(a);
    } catch (e2) {
      setErr(e2 instanceof ApiError && e2.code === "wrong_passphrase" ? "wrong passphrase (or the file's header was changed)" : errorText(e2));
      pass.value = "";
      pass.focus();
    } finally {
      setBusy(false);
    }
  }
  return (
    <Modal title="Import backup" onCancel={cancel} foot={<Hints items={[["tab", "next"], ["enter", "check"], ["esc", "cancel"]]} />}>
      <form class="auth-form acct-form bk-form" onSubmit={submit}>
        <label for="bk-file">Backup file (.k9wb)</label>
        <input ref={fileEl} id="bk-file" type="file" accept=".k9wb,application/octet-stream" onChange={(e) => setFile(e.currentTarget.files?.[0] ?? null)} />
        <Show when={file()}>{(f) => <p class="acct-hint">{f().name} · {sizeText(f().size)}</p>}</Show>
        <label for="bk-ipass">Passphrase</label>
        <PasswordInput ref={pass} id="bk-ipass" autocomplete="off" />
        <p class="acct-hint">Nothing is written yet: the server decrypts and checks the file (format, every part, integrity, k9w version) and shows what a restore would change.</p>
        <div class="auth-err" role="alert">
          {err()}
        </div>
        <div class="row">
          <button type="submit" class="btn" disabled={busy()}>
            &lt;{busy() ? "Checking…" : "Check"}&gt;
          </button>
          <button type="button" class="btn btn-dim" disabled={busy()} onClick={cancel}>
            &lt;Cancel&gt;
          </button>
        </div>
      </form>
    </Modal>
  );
}

function whereOf(s: Summary): string {
  if (s.mode === "in-cluster" && s.namespace) return `in-cluster (namespace ${s.namespace})`;
  if (s.dir) return `${s.mode} (${s.dir})`;
  return s.mode || "-";
}

const list = (v: string[] | undefined) => (v && v.length ? v.join(", ") : "-");

/** Where the backup comes from: "same", "unproven" (names this installation, proves nothing), "other" or "unknown" (no ID recorded). */
export function originOf(pv: Preview): "same" | "unproven" | "other" | "unknown" {
  if (pv.sameInstallation) return "same";
  if (pv.originUnproven) return "unproven";
  return pv.backup.installation ? "other" : "unknown";
}

/** The title and the sentence of the origin banner, by origin. */
const originBanner: Record<ReturnType<typeof originOf>, [string, string]> = {
  same: ["", ""],
  unproven: ["UNPROVEN ORIGIN.", "This backup names this installation but does not prove it was made here (an older k9w did not sign its backups; the installation ID is public, anyone can copy it)."],
  other: ["ANOTHER INSTALLATION.", "This backup was not made here."],
  unknown: ["UNKNOWN INSTALLATION.", "This backup does not say which installation made it (an older k9w): maybe another one."],
};

/** The confirmation's line about an origin other than this installation. */
const originConfirm: Record<ReturnType<typeof originOf>, string> = {
  same: "",
  unproven: "This backup does not prove that this installation made it.",
  other: "This backup comes from another installation.",
  unknown: "This backup does not say which installation made it.",
};

const shortID = (id?: string) => (id ? id.slice(0, 12) : "-");

/** The banner about the backup's origin: it decides whom a restore trusts. */
function Origin(props: { pv: Preview }): JSX.Element {
  const o = () => originOf(props.pv);
  return (
    <div class={o() === "same" ? "bk-origin" : "bk-origin bk-origin-bad"} role={o() === "same" ? undefined : "alert"} data-origin={o()}>
      <Show when={o() !== "same"} fallback={<p>This backup was made by this installation{props.pv.safety ? " (a safety backup, written by an earlier restore)" : ""}.</p>}>
        <p>
          <b>{originBanner[o()][0]}</b> {originBanner[o()][1]} A restore
          installs all of its keys and cluster credentials: whoever made or can change the file, and knows its passphrase, could sign in here as anyone. Restore it only if you trust where it comes from.
        </p>
      </Show>
      <Show when={props.pv.problems?.length}>
        <p>
          This safety backup does not pass the checks ({props.pv.problems!.join("; ")}). The admin console does not restore it: use <code>k9w restore --force</code> on the command line.
        </p>
      </Show>
    </div>
  );
}

/** The warnings, without those the origin banner shows; the external URL goes first. */
export function sortWarnings(w: string[]): string[] {
  const shown = (s: string) => /^This (backup comes from|safety backup does not pass)/.test(s);
  const first = (s: string) => /external URL/i.test(s);
  const rest = w.filter((s) => !shown(s));
  return [...rest.filter(first), ...rest.filter((s) => !first(s))];
}

export function PreviewDialog(props: { a: Shown; /** The backup comes from the bucket: s3://bucket/key. */ from?: string; onCancel: () => void; onGo: () => void }): JSX.Element {
  let go!: HTMLButtonElement;
  onMount(() => focusSoon(go));
  const pv = () => props.a.preview;
  const b = () => pv().backup;
  const c = () => pv().current;
  const rows = (): [string, string, string][] => [
    ["made by", `k9w ${b().version || "-"}${b().created ? ", " + formatLocaleDateTime(b().created!) : ""}`, `k9w ${c().version || "-"}`],
    ["installation", shortID(b().installation), shortID(c().installation)],
    ["mode", whereOf(b()), whereOf(c())],
    ["external URL", b().externalURL || "-", c().externalURL || "-"],
    ["users (admins)", `${b().users} (${b().admins})`, `${c().users} (${c().admins})`],
    ["remote clusters", String(b().clusters), String(c().clusters)],
    pv().noConversations
      ? ["AI conversations", "not in this backup", `${c().conversations} (deleted)`]
      : ["AI conversations", String(b().conversations), String(c().conversations)],
    ["AI providers", list(b().aiProviders), list(c().aiProviders)],
    ["AI API keys", String(b().aiKeys), String(c().aiKeys)],
    [c().mode === "kubernetes" ? "Server settings (k9w-settings)" : "settings.json", b().settings ? "yes" : "-", c().settings ? "yes" : "-"],
  ];
  const others = () => pv().parts.filter((p) => p.action !== "replace");
  return (
    <Modal title="Restore preview · nothing written yet" onCancel={props.onCancel} danger class="bk-preview" foot={<Hints items={[["tab", "next"], ["enter", "choose"], ["esc", "cancel"]]} />}>
      <div class="bk-body" data-backup-preview>
        <Origin pv={pv()} />
        <Show when={sortWarnings(pv().warnings).length}>
          <ul class="bk-warn" role="alert" aria-label="Warnings">
            <For each={sortWarnings(pv().warnings)}>{(w) => <li>{w}</li>}</For>
          </ul>
        </Show>
        <table class="bk-table">
          <thead>
            <tr>
              <th />
              <th>BACKUP</th>
              <th>HERE NOW</th>
            </tr>
          </thead>
          <tbody>
            <For each={rows()}>
              {(r) => (
                <tr classList={{ "bk-diff": r[1] !== r[2] }} data-row={r[0]}>
                  <th scope="row">{r[0]}</th>
                  <td>{r[1]}</td>
                  <td>{r[2]}</td>
                </tr>
              )}
            </For>
          </tbody>
        </table>
        <p class="bk-note">
          Every part is replaced
          <Show when={others().length}>; besides: {others().map((p) => `${p.name} ${p.action}`).join(", ")}</Show>.
        </p>
        <Show when={pv().reach?.length}>
          <p class="bk-note">Remote clusters of the backup, tested from this server:</p>
          <ul class="bk-list">
            <For each={pv().reach}>
              {(r) => (
                <li classList={{ "bk-bad": !r.ok }}>
                  {r.id} ({r.name}): {r.ok ? "answers" : `does not answer: ${r.error ?? ""}`}
                </li>
              )}
            </For>
          </ul>
          <Show when={pv().reachNotChecked}>
            <p class="bk-note">{pv().reachNotChecked} more were not tested (a check tests at most 20, within 20 s).</p>
          </Show>
        </Show>
        <Show when={pv().valuesDiff.length} fallback={<p class="bk-note">Reference values: the same as here (never applied anyway).</p>}>
          <p class="bk-note">Reference values that differ (current → backup; a restore never applies them):</p>
          <ul class="bk-list bk-mono">
            <For each={pv().valuesDiff}>{(d) => <li>{d}</li>}</For>
          </ul>
        </Show>
        <p class="bk-note bk-mono">
          {props.a.file.name} · {sizeText(props.a.file.size)} · sha256 {props.a.file.sha256}
        </p>
        <Show
          when={props.from}
          fallback={<p class="bk-note">Checked: format, every part, integrity with the backup's own keys. This check waits until {formatLocaleTime(props.a.expiresAt!)}.</p>}
        >
          <p class="bk-note" data-bucket-source>
            Downloaded from <span class="bk-mono">{props.from}</span> and decrypted with your key. Checked: format, every part, integrity with the backup's own keys. The restore downloads it again and refuses it if its hash is not the one above.
          </p>
        </Show>
      </div>
      <div class="row">
        <button ref={go} type="button" class="btn btn-danger" disabled={!!pv().problems?.length} onClick={() => props.onGo()}>
          &lt;Restore…&gt;
        </button>
        <button type="button" class="btn btn-dim" onClick={() => props.onCancel()}>
          &lt;Cancel&gt;
        </button>
      </div>
    </Modal>
  );
}

export function ConfirmRestoreDialog(props: {
  a: Shown;
  /** A restore from the bucket: the key prefix the safety backup is uploaded to (it does not come down to the browser). */
  toBucket?: string;
  onCancel: () => void;
  onBack: () => void;
  onConfirm: (word: string) => void;
}): JSX.Element {
  let input!: HTMLInputElement;
  const [typed, setTyped] = createSignal("");
  const word = () => props.a.preview.confirm;
  const match = () => typed() === word();
  onMount(() => focusSoon(input));
  return (
    <Modal title="Restore: replace everything" onCancel={props.onCancel} danger foot={<Hints items={[["tab", "next"], ["enter", "restore"], ["esc", "cancel"]]} />}>
      <form
        class="auth-form"
        onSubmit={(e) => {
          e.preventDefault();
          if (match()) props.onConfirm(word());
        }}
      >
        <div class="confirm-msg">
          <Show when={originOf(props.a.preview) !== "same"}>
            <p class="bk-bad" data-origin-confirm>
              <b>{originConfirm[originOf(props.a.preview)]}</b> Its keys and credentials will be trusted here.
            </p>
          </Show>
          <p>
            Everything here is replaced by the backup: accounts, keys, clusters, assistant settings and conversations. <b>Everyone is signed out</b>, you too. The servers answer "restore in progress" for about 15 seconds.
          </p>
          <Show
            when={props.toBucket}
            fallback={
              <p>
                Before anything is written, the current state comes down to this browser as a <b>safety backup</b> (same passphrase){props.a.safetyDir ? ` and is kept in ${props.a.safetyDir}` : ""}. A new two-factor verification is asked first.
              </p>
            }
          >
            <p data-bucket-safety>
              Before anything is written, the current state is uploaded to the bucket as a <b>safety backup</b> under <code>{props.toBucket}</code>, encrypted to the key that opened this backup and to the configured recipients; it does not come down to this browser. A new two-factor
              verification is asked first.
            </p>
          </Show>
        </div>
        <label for="bk-word">
          Type <span class="confirm-name">{word()}</span> to confirm
        </label>
        <input ref={input} id="bk-word" autocomplete="off" spellcheck={false} autocapitalize="off" value={typed()} onInput={(e) => setTyped(e.currentTarget.value)} />
        <div class="row">
          <button type="submit" class="btn btn-danger" disabled={!match()}>
            &lt;Restore&gt;
          </button>
          <button type="button" class="btn btn-dim" onClick={() => props.onBack()}>
            &lt;Back&gt;
          </button>
          <button type="button" class="btn btn-dim" onClick={() => props.onCancel()}>
            &lt;Cancel&gt;
          </button>
        </div>
      </form>
    </Modal>
  );
}

type Phase = { p: "running"; bytes: number } | { p: "refused"; message: string } | { p: "result"; r: RestoreOutcome };

/** Runs the restore and shows its result. The end of the session is held until the admin leaves:
 * the result and the safety backup are on this page. */
export function RestoreDialog(props: { a: PreviewAnswer; word: string; onClose: () => void }): JSX.Element {
  const [phase, setPhase] = createSignal<Phase>({ p: "running", bytes: 0 });
  const [ready, setReady] = createSignal(false);
  const [sha, setSha] = createSignal("");
  const [note, setNote] = createSignal("");
  const release = holdSessionLoss();
  let alive = true;
  // Leaving the page while the restore runs would lose its result and maybe the safety backup.
  const unloadGuard = (e: BeforeUnloadEvent) => {
    e.preventDefault();
    // Older browsers ask only when returnValue is set.
    e.returnValue = true;
  };
  const guard = (on: boolean) => {
    if (typeof window === "undefined" || !window.addEventListener) return;
    if (on) window.addEventListener("beforeunload", unloadGuard);
    else window.removeEventListener("beforeunload", unloadGuard);
  };
  guard(true);
  onCleanup(() => {
    alive = false;
    guard(false);
    release();
  });
  let main: HTMLButtonElement | undefined;

  onMount(async () => {
    let res: Response;
    try {
      res = await withStepUp(() => startRestore(props.a.token, props.word));
    } catch (e) {
      guard(false);
      setPhase({ p: "refused", message: errorText(e) });
      return;
    }
    let saved = false;
    // The safety backup is saved as soon as it is complete, before the server writes anything.
    const r = await readRestore(
      res,
      (n) => setPhase({ p: "running", bytes: n }),
      (s) => {
        saved = true;
        saveBlob(s.blob, s.name);
        void sha256Hex(s.blob).then((got) => {
          setSha(got);
          if (got && s.sha256 && got !== s.sha256) setNote("the safety backup that arrived differs from the one the server sent: keep the one in the data directory, or use the CLI");
        });
      },
    );
    guard(false);
    if (r.safety && !saved) {
      saveBlob(r.safety, r.safetyName);
      void sha256Hex(r.safety).then(setSha);
    }
    setPhase({ p: "result", r });
    if (r.ok) void waitUntilBack();
  });

  /** After a restore the servers answer 503 until the lock is gone and they reloaded. */
  const waitUntilBack = () => waitForServer(() => alive).then(() => alive && setReady(true));

  // The result's main button takes the focus, again when it is enabled (the server is back).
  createEffect(() => {
    ready();
    if (phase().p !== "running") focusSoon(main);
  });

  function signIn() {
    release();
    window.location.replace(withBase("/"));
  }
  const cancel = () => {
    const ph = phase();
    if (ph.p === "running") return setNote("the restore is running; its result shows here");
    if (ph.p === "result" && (ph.r.ok || ph.r.written.length > 0 || ph.r.unknown)) return signIn();
    props.onClose();
  };
  const saveAgain = (r: RestoreOutcome) => r.safety && saveBlob(r.safety, r.safetyName);

  return (
    <Modal title="Restore" onCancel={cancel} danger={phase().p !== "result" || !(phase() as { r: RestoreOutcome }).r.ok} foot={<Hints items={[["←/→", "move"], ["enter", "choose"]]} />}>
      <div class="bk-body" data-restore-phase={phase().p === "result" ? ((phase() as { r: RestoreOutcome }).r.ok ? "done" : "failed") : phase().p}>
        <Switch>
          <Match when={phase().p === "running" && (phase() as { bytes: number })}>
            {(ph) => (
              <p role="status">
                Restoring: lock, safety backup ({sizeText(ph().bytes)} received), then every part. About 15 seconds; do not close this page.
              </p>
            )}
          </Match>
          <Match when={phase().p === "refused" && (phase() as { message: string })}>
            {(ph) => (
              <>
                <p class="bk-bad" role="alert">
                  The restore did not start: {ph().message}
                </p>
                <p>Nothing was written.</p>
                <div class="row">
                  <button ref={main} type="button" class="btn" onClick={() => props.onClose()}>
                    &lt;Close&gt;
                  </button>
                </div>
              </>
            )}
          </Match>
          <Match when={phase().p === "result" && (phase() as { r: RestoreOutcome }).r}>
            {(r) => (
              <>
                <Show
                  when={r().ok}
                  fallback={
                    <div role="alert">
                      <Show
                        when={!r().unknown}
                        fallback={
                          <p class="bk-bad">The connection ended before the result came: the restore may have finished or stopped part way. Sign in again and look at the audit log (backup_restore).</p>
                        }
                      >
                        <p class="bk-bad">
                          The restore failed{r().part ? ` writing ${r().part}` : ""}: {r().message}
                        </p>
                        <Show when={r().written.length} fallback={<p>Nothing was written; the state is as it was{r().lockReleased ? "" : " (the lock expires within 10 minutes)"}.</p>}>
                          <p>
                            <b>Written: {partsText(r().written)}.</b> The state is mixed and the lock stays until it expires (10 minutes), so the servers keep answering "restore in progress".
                          </p>
                          <p>
                            Roll back with the safety backup and the same passphrase: <code>k9w restore --in {r().safetyPath || r().safetyName}</code> (local mode: <code>--users-file</code>; a cluster: <code>--namespace</code> with a kubeconfig, or <code>kubectl exec</code>), then <code>k9w restore --unlock</code> if the lock is still held.
                          </p>
                        </Show>
                      </Show>
                    </div>
                  }
                >
                  <p role="status">
                    <b>Restored</b>: {partsText(r().written)}.
                  </p>
                  <Show when={r().skipped?.length}>
                    <ul class="bk-list">
                      <For each={r().skipped}>{(s) => <li>not restored: {s}</li>}</For>
                    </ul>
                  </Show>
                  <Show when={!r().lockReleased}>
                    <p>The lock could not be removed; it expires within 10 minutes (<code>k9w restore --unlock</code> removes it now).</p>
                  </Show>
                  <p>
                    <b>Everyone is signed out</b>, you too: sign in again with an account of the backup.
                  </p>
                </Show>
                <Show when={r().safety}>
                  <p class="bk-note">
                    Safety backup of the state before the restore: <b data-safety-file>{r().safetyName}</b>, downloaded{r().safetyPath ? <>, and kept at {r().safetyPath}</> : null}. Same passphrase. Delete it once the restore is confirmed good.
                  </p>
                  <Show when={sha()}>
                    <p class="bk-note bk-mono">sha256 {sha()}</p>
                  </Show>
                </Show>
                <Show when={note()}>
                  <p class="acct-hint">{note()}</p>
                </Show>
                <div class="row">
                  <Show
                    when={r().ok || r().written.length || r().unknown}
                    fallback={
                      <button ref={main} type="button" class="btn" onClick={() => props.onClose()}>
                        &lt;Close&gt;
                      </button>
                    }
                  >
                    <button ref={main} type="button" class="btn" onClick={signIn} disabled={r().ok && !ready()} data-signin>
                      &lt;{r().ok && !ready() ? "Waiting for the server…" : "Sign in"}&gt;
                    </button>
                  </Show>
                  <Show when={r().safety}>
                    <button type="button" class="btn btn-dim" onClick={() => saveAgain(r())}>
                      &lt;Save safety backup again&gt;
                    </button>
                  </Show>
                </div>
              </>
            )}
          </Match>
        </Switch>
        <Show when={phase().p === "running" && note()}>
          <p class="acct-hint">{note()}</p>
        </Show>
      </div>
    </Modal>
  );
}
