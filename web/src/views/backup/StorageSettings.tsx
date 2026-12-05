// Admin > Backup > Object storage settings (c): where the scheduled backups go. The form of the
// Security and Server sections (SettingsSection: j/k, Enter edits, r removes the web value, u
// undoes, s saves, d discards, the same unsaved-changes guard), on its own API, for k9w:super-admin
// only. t tests the values on screen (a step-up; nothing is saved): the server writes, lists and
// deletes a small object under the prefix. Saving restarts k9w in-process. In a cluster the form
// is read-only and shows the Helm values that give these settings.

import { createSignal, For, onMount, Show, type JSX } from "solid-js";
import { getBackupSettings, putBackupSettings, testBackupSettings, type StorageTestResult } from "../../api";
import { putValues, settingsErrorText } from "../../adminSettings";
import { withStepUp } from "../../auth/stepup";
import { Banner } from "../../components/Frame";
import { useEnv } from "../env";
import { SettingsOverlays, SettingsSection } from "../SettingsView";
import { createSettingsStore } from "../settingsStore";

/** What the console says while the storage settings cannot be changed here (a cluster). */
export const STORAGE_MANAGED_TEXT =
  "In a cluster the object storage settings come from the Helm chart values (backup.objectStorage): change them with helm upgrade, so the app and Helm never disagree.";

const STEP_TITLES: Record<string, string> = { settings: "settings and keys", write: "write a test object", list: "list the prefix", delete: "delete the test object" };

type TestState = { running: true } | { result: StorageTestResult } | { error: string };

export function StorageSettings(props: { onBack: () => void }): JSX.Element {
  const env = useEnv();
  const store = createSettingsStore(env, { get: getBackupSettings, put: putBackupSettings, managedText: STORAGE_MANAGED_TEXT });
  const [test, setTest] = createSignal<TestState | null>(null);
  onMount(() => void store.reload());

  async function runTest() {
    if (store.readOnly()) return env.flash(store.state()?.hint || STORAGE_MANAGED_TEXT, "warn");
    if (test() && "running" in test()!) return env.flash("a test is running", "warn");
    setTest({ running: true });
    try {
      const r = await withStepUp(() => testBackupSettings(putValues(store.changes())));
      setTest({ result: r });
      env.flash(r.ok ? "the storage works with these values" : "the storage test failed: see the steps", r.ok ? "info" : "err");
    } catch (e) {
      setTest({ error: settingsErrorText(e) });
    }
  }

  const copy = (text: string) =>
    navigator.clipboard.writeText(text).then(
      () => env.flash("copied the Helm values"),
      () => env.flash("could not copy: select the values and copy them by hand", "warn"),
    );

  // Under the rows, and never taller than 40% of the frame: the rows keep the rest (it scrolls).
  const below = (
    <div class="bk-below">
      <Show when={!store.readOnly() && store.state()}>
        <div class="bk-actions bk-test" role="group" aria-label="Storage test">
          <button type="button" class="btn" disabled={!!test() && "running" in test()!} onClick={() => void runTest()} title="Test the storage with the values on screen (t)" data-act="test">
            &lt;Test&gt;
          </button>
          <span class="bk-keys">t test · s save · d discard · r remove the web value · Esc back</span>
        </div>
      </Show>
      <Show when={test()}>
        {(t) => (
          <div class="bk-test-result" role="status" aria-live="polite" data-storage-test>
            <Show when={"running" in t()}>
              <p>Testing the storage…</p>
            </Show>
            <Show when={"error" in t() ? (t() as { error: string }).error : undefined}>
              {(e) => <Banner level="err">{e()}</Banner>}
            </Show>
            <Show when={"result" in t() ? (t() as { result: StorageTestResult }).result : undefined}>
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
      <Show when={store.state()?.helm}>
        {(h) => (
          <section class="bk-helm" aria-label="Helm values">
            <h3 class="bk-h">Helm values</h3>
            <p class="bk-note">
              These values give the settings above (the access key stays in a Secret the values name, or an IRSA role). Change them in your values file and run <code>helm upgrade</code>; the pod restarts with them.
            </p>
            <pre class="bk-pre" data-helm-snippet tabindex="-1">
              {h()}
            </pre>
            <div class="row">
              <button type="button" class="btn" onClick={() => void copy(h())} data-act="copy-helm">
                &lt;Copy&gt;
              </button>
            </div>
          </section>
        )}
      </Show>
    </div>
  );

  return (
    <>
      <SettingsSection
        store={store}
        section="backup"
        onBack={props.onBack}
        extraCtxs={["backupStorage"]}
        onAct={(b) => {
          if (b.action !== "backupTest") return false;
          void runTest();
          return true;
        }}
        below={below}
      />
      <SettingsOverlays store={store} />
    </>
  );
}
