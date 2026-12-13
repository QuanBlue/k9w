// Admin > Security: the settings form, and under it the switch "Record Secret history". The
// switch is not one of the settings (those restart k9w, and in a cluster they are the chart's):
// it is kept in k9w's own state and applies at once, so it has its own request and no Save.

import { createSignal, onCleanup, onMount, Show, type JSX } from "solid-js";
import { settingsErrorText } from "../adminSettings";
import { withStepUp } from "../auth/stepup";
import { getSecretHistory, putSecretHistory, type SecretHistoryState } from "../changes";
import { ConfirmDialog } from "../components/Dialogs";
import { Check } from "../components/Check";
import type { Binding } from "../keys";
import { useEnv } from "./env";
import { SettingsSection } from "./SettingsView";
import type { SettingsStore } from "./settingsStore";

/** How soon the state is read again while the watch is starting. */
const STARTING_MS = 2000;

export function SecuritySection(props: { store: SettingsStore }): JSX.Element {
  const env = useEnv();
  const [state, setState] = createSignal<SecretHistoryState | null>(null);
  const [err, setErr] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  const [asking, setAsking] = createSignal(false);
  let alive = true;
  let timer: ReturnType<typeof setTimeout> | undefined;
  onCleanup(() => {
    alive = false;
    clearTimeout(timer);
  });

  function take(s: SecretHistoryState) {
    setState(s);
    setErr(null);
    clearTimeout(timer);
    if (s.status === "starting") timer = setTimeout(() => void load(true), STARTING_MS);
  }

  async function load(background = false) {
    try {
      const s = await getSecretHistory({ background });
      if (alive) take(s);
    } catch (e) {
      if (alive) setErr(`cannot read the Secret history setting: ${settingsErrorText(e)}`);
    }
  }
  onMount(() => void load());

  async function apply(on: boolean) {
    setBusy(true);
    try {
      const s = await withStepUp(() => putSecretHistory(on));
      if (!alive) return;
      take(s);
      if (s.warning) env.flash(s.warning, "warn");
      else env.flash(on ? "Secret history is on" : "Secret history is off");
    } catch (e) {
      env.flash(settingsErrorText(e), "err");
    } finally {
      if (alive) setBusy(false);
    }
  }

  function toggle() {
    const s = state();
    if (!s || busy()) return;
    if (!s.available) return env.flash("object history is off on this server (chart value history.enabled)", "warn");
    if (s.secrets) return void apply(false);
    setAsking(true);
  }

  const focusList = () => queueMicrotask(() => document.getElementById("settings-list")?.focus({ preventScroll: true }));
  const closeAsk = () => {
    setAsking(false);
    focusList();
  };

  return (
    <>
      <SettingsSection
        store={props.store}
        section="security"
        extraCtxs={["secretHistory"]}
        onAct={(b: Binding) => {
          if (b.action !== "secretHistory") return false;
          toggle();
          return true;
        }}
        afterSections={[
          {
            id: "object-change-history",
            title: "Object change history",
            rows: [
              {
                id: "secret-history",
                name: "Record Secret history",
                tip: "Which keys of a Secret changed, never their values. Applies at once, without a restart (h)",
                tipId: "set-row-secret-history-help",
                tipFor: "set-in-secret-history",
                meta: "default off",
                note: (
                  <>
                    <Show when={state()?.available === false}>
                      <span class="set-help" role="note">
                        Object history is off on this server (chart value history.enabled).
                      </span>
                    </Show>
                    <Show when={state()?.warning}>
                      <span class="set-problem" role="alert">
                        {state()!.warning}
                      </span>
                    </Show>
                    <Show when={state()?.secrets && state()?.status === "unavailable"}>
                      <span class="set-problem" role="alert">
                        k9w cannot watch Secrets right now: it keeps trying.
                      </span>
                    </Show>
                    <Show when={err()}>
                      <span class="set-problem" role="alert">
                        {err()}
                      </span>
                    </Show>
                  </>
                ),
                control: (
                  <Show when={state()}>
                    <Check
                      id="set-in-secret-history"
                      class="set-bool"
                      checked={state()!.secrets}
                      disabled={!state()!.available || busy()}
                      tabIndex={-1}
                      enterToggles
                      aria-labelledby="set-row-secret-history-name"
                      aria-describedby="set-row-secret-history-help"
                      onMouseDown={(e) => e.preventDefault()}
                      onChange={() => toggle()}
                    />
                  </Show>
                ),
                onActivate: toggle,
              },
            ],
          },
        ]}
      />
      <Show when={asking()}>
        <ConfirmDialog
          title="Record Secret history"
          danger
          confirmLabel="Turn on"
          message={
            <>
              <p>k9w lists and watches the Secrets of its cluster with its own account, and records which keys changed. Values are never stored.</p>
              <p class="confirm-warn">
                It needs the chart value history.secrets=true, which lets k9w's account read every Secret: whoever gets that credential can read them all.
              </p>
            </>
          }
          onCancel={closeAsk}
          onConfirm={() => {
            closeAsk();
            void apply(true);
          }}
        />
      </Show>
    </>
  );
}
