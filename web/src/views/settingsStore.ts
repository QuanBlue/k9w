// State of the Security and Server sections, shared by both: the settings as the server
// reports them, the edits, the save flow (summary, step-up, PUT), the restart the server
// does after a save, and the confirmation window of network changes. Created by the
// admin console, so edits survive a move between its sections.

import { createEffect, createMemo, createSignal, onCleanup, type Accessor } from "solid-js";
import { confirmSettings, errorText, getMe, getSettings, putSettings, type SettingInfo, type SettingsState } from "../api";
import { changes as diff, isReadOnly, MANAGED_SETTINGS_TEXT, movedTo, putValues, secondsUntil, settingsErrorText, withEdit, withoutEdit, type Change, type Edits } from "../adminSettings";
import { BASE } from "../base";
import { withStepUp } from "../auth/stepup";
import type { Env } from "./env";

/** How often a pending change is re-read, and how long a restart is waited for. */
const POLL_MS = 5000;
const RESTART_POLL_MS = 1000;
const RESTART_WAIT_MS = 90_000;

export interface RestartInfo {
  /** What is happening, in a sentence. */
  text: string;
  /** Where k9w answers after the change (the external URL). */
  url?: string;
  /** The page's origin is not where k9w will answer: the admin has to go there. */
  moved: boolean;
  /** The restart was not seen in time. */
  failed: boolean;
}

export interface SettingsStore {
  state: Accessor<SettingsState | null>;
  /** The server shows the settings but takes no change (a cluster: the Helm chart owns them). */
  readOnly: Accessor<boolean>;
  loadError: Accessor<string | null>;
  edits: Accessor<Edits>;
  /** What the edits change, in the order of the settings. */
  changes: Accessor<Change[]>;
  edit(s: SettingInfo, v: string | null): void;
  unedit(key: string): void;
  discard(): void;
  /** A refusal of the last save, shown under the form. */
  error: Accessor<string | null>;
  busy: Accessor<boolean>;
  /** The changes the summary dialog asks about. */
  summary: Accessor<Change[] | null>;
  /** Opens the summary; `then` runs once the save went through and k9w is back (not when it is cancelled or refused). */
  requestSave(then?: () => void, cancelled?: () => void): void;
  cancelSummary(): void;
  applySummary(): Promise<void>;
  restart: Accessor<RestartInfo | null>;
  retryRestart(): void;
  dismissRestart(): void;
  /** Seconds left to confirm; null when nothing is pending. */
  secondsLeft: Accessor<number | null>;
  confirm(): Promise<void>;
  reload(): Promise<void>;
}

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));

/** Where a store reads and saves its settings: the server's settings, or Admin > Backup's object storage. */
export interface SettingsApi {
  get: typeof getSettings;
  put: typeof putSettings;
  /** Shown when the settings are read-only (a cluster). */
  managedText: string;
}

const SERVER_SETTINGS: SettingsApi = { get: getSettings, put: putSettings, managedText: MANAGED_SETTINGS_TEXT };

export function createSettingsStore(env: Env, api: SettingsApi = SERVER_SETTINGS): SettingsStore {
  const [state, setState] = createSignal<SettingsState | null>(null);
  const [loadError, setLoadError] = createSignal<string | null>(null);
  const [edits, setEdits] = createSignal<Edits>({});
  const [error, setError] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  const [summary, setSummary] = createSignal<Change[] | null>(null);
  const [restart, setRestart] = createSignal<RestartInfo | null>(null);
  const [deadline, setDeadline] = createSignal<number | null>(null);
  const [now, setNow] = createSignal(Date.now());
  let alive = true;
  let waiting = false;
  onCleanup(() => (alive = false));

  const changes = createMemo(() => diff(state()?.settings ?? [], edits()));
  const readOnly = createMemo(() => isReadOnly(state()));

  /** Takes a state from the server; the countdown runs on the local clock from secondsLeft. */
  function take(s: SettingsState) {
    setState(s);
    setLoadError(null);
    setDeadline(s.pending ? Date.now() + s.pending.secondsLeft * 1000 : null);
    setNow(Date.now());
  }

  async function reload(background = false) {
    try {
      const s = await api.get({ background });
      if (alive) take(s);
    } catch (e) {
      if (alive && !state()) setLoadError(`cannot read the settings: ${errorText(e)}`);
    }
  }

  // The countdown ticks while a change is pending; the pending state is re-read now and then,
  // so a confirmation from another tab (or a rollback) shows up.
  createEffect(() => {
    if (deadline() === null) return;
    const tick = setInterval(() => setNow(Date.now()), 500);
    const poll = setInterval(() => {
      if (!waiting) void reload(true);
    }, POLL_MS);
    onCleanup(() => {
      clearInterval(tick);
      clearInterval(poll);
    });
  });
  const secondsLeft = createMemo(() => (deadline() === null ? null : secondsUntil(deadline()!, now())));

  /** Waits until the server answers with a restartedAt other than `prev`, then takes its state. */
  async function waitRestart(prev: string | undefined, info: Omit<RestartInfo, "failed">): Promise<boolean> {
    waiting = true;
    setRestart({ ...info, failed: false });
    try {
      const stop = Date.now() + RESTART_WAIT_MS;
      while (alive && Date.now() < stop) {
        await sleep(RESTART_POLL_MS);
        try {
          const s = await api.get({ background: true });
          if (!alive) return false;
          if (prev === undefined || s.restartedAt !== prev) {
            take(s);
            setRestart(null);
            // The restarted server may have other features (read-only off, exec on, …): the whole app follows.
            void getMe({ background: true }).catch(() => undefined);
            return true;
          }
        } catch {
          // the server is down or restarting: keep asking
        }
      }
      if (alive) setRestart({ ...info, failed: true });
      return false;
    } finally {
      waiting = false;
    }
  }

  // Not confirmed in time: the server rolls back by itself and restarts.
  createEffect(() => {
    if (secondsLeft() !== 0 || !state()?.pending || restart() || waiting) return;
    const prev = state()!.restartedAt;
    void waitRestart(prev, { text: "The time to confirm has passed: k9w is rolling back to the previous settings…", moved: false }).then((ok) => {
      if (ok) env.flash("the new settings were not confirmed in time: k9w rolled back to the previous ones", "warn");
    });
  });

  let afterSave: (() => void) | undefined;
  let afterCancel: (() => void) | undefined;
  let retry: { prev: string | undefined; info: Omit<RestartInfo, "failed"> } | undefined;

  async function applySummary() {
    const cs = summary();
    if (!cs) return;
    const after = afterSave;
    afterCancel = undefined;
    afterSave = undefined;
    setSummary(null);
    setBusy(true);
    setError(null);
    const prev = state()?.restartedAt;
    try {
      const r = await withStepUp(() => api.put(putValues(cs)));
      setEdits({});
      if (r.restarting === false) {
        setBusy(false);
        await reload();
        void getMe({ background: true }).catch(() => undefined);
        env.flash("settings saved: applied live", "ok");
        after?.();
        return;
      }
      const moved = movedTo(r.url, location.origin, BASE);
      const info = {
        text: r.confirmBy ? "k9w is restarting with the new settings…" : "k9w is restarting…",
        url: r.url,
        moved,
      };
      setBusy(false);
      if (moved) {
        // This origin is going away: the admin signs in at the new address and confirms there.
        setRestart({ text: info.text, url: r.url, moved, failed: false });
        return;
      }
      retry = { prev, info };
      const ok = await waitRestart(prev, info);
      if (ok) {
        env.flash(r.confirmBy ? "k9w restarted: confirm the new settings before the time runs out" : "settings saved: k9w restarted", r.confirmBy ? "warn" : "info");
        after?.();
      }
    } catch (e) {
      setError(settingsErrorText(e));
    } finally {
      setBusy(false);
    }
  }

  async function confirm() {
    try {
      await withStepUp(confirmSettings);
      env.flash("settings confirmed: they stay");
    } catch (e) {
      env.flash(settingsErrorText(e), "err");
    }
    await reload();
  }

  return {
    state,
    readOnly,
    loadError,
    edits,
    changes,
    edit: (s, v) => {
      if (readOnly()) return env.flash(state()?.hint || api.managedText, "warn");
      if (s.readOnly) return env.flash(s.readOnlyReason || state()?.hint || api.managedText, "warn");
      setError(null);
      setEdits((e) => withEdit(e, s, v));
    },
    unedit: (key) => setEdits((e) => withoutEdit(e, key)),
    discard: () => {
      setEdits({});
      setError(null);
    },
    error,
    busy,
    summary,
    requestSave(then, cancelled) {
      if (readOnly()) return env.flash(state()?.hint || api.managedText, "warn");
      const cs = changes();
      if (cs.length === 0) return env.flash("nothing to save: no setting was changed", "warn");
      setError(null);
      afterSave = then;
      afterCancel = cancelled;
      setSummary(cs);
    },
    cancelSummary: () => {
      const c = afterCancel;
      afterSave = afterCancel = undefined;
      setSummary(null);
      c?.();
    },
    applySummary,
    restart,
    retryRestart() {
      if (retry) void waitRestart(retry.prev, retry.info);
      else void reload();
    },
    dismissRestart() {
      setRestart(null);
      void reload();
    },
    secondsLeft,
    confirm,
    reload: () => reload(),
  };
}
