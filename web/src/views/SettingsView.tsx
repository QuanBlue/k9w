// Admin console, Security and Server: the serve flags an admin can change from the web,
// as a form with one row per setting. j/k pick a row, Enter or Space edits (a bool toggles,
// a duration has days/hours/minutes/seconds fields, groups open a checklist), r removes the
// web value, u undoes the row, s saves (after a summary), d discards. Saving restarts k9w;
// network settings roll back unless confirmed in time (see settingsStore). Leaving with
// unsaved edits, by any route, asks first (the router's leave guard).

import { createEffect, createMemo, createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { SaveBar } from "../components/SaveBar";
import { ADMIN_GROUP, listUsers, type SettingInfo, type SettingSource } from "../api";
import {
  cidrListProblem,
  durationProblems,
  groupOptions,
  groupsOf,
  GROUP_TITLES,
  MANAGED_SETTINGS_TEXT,
  needsConfirm,
  normalize,
  PAIRED_KEYS,
  parseList,
  sameValue,
  showValue,
  toggleOption,
  unsavedTitle,
  valueProblem,
  type SettingsSection as SectionId,
} from "../adminSettings";
import { ConfirmDialog, LeaveDialog } from "../components/Dialogs";
import { Banner, Frame } from "../components/Frame";
import type { Binding, KeyCtx } from "../keys";
import { DialogBox } from "../components/MenuBox";
import { useEnv } from "./env";
import { ChoiceField, DurationField, fitsFields, MultiSelect } from "./SettingFields";
import type { SettingsStore } from "./settingsStore";

const TITLES: Record<SectionId, string> = { security: "Security", server: "Server", backup: "Object storage" };

const SOURCE_TITLES: Record<SettingSource, string> = {
  default: "the built-in default: no flag, environment variable or web value sets it",
  env: "set by an environment variable",
  flag: "set by a command-line flag",
  web: "set from this page (settings.json); removing it brings back the flag, environment or default",
  helm: "set by the Helm chart's values: change it with helm upgrade",
};

const GROUPS_ADMIN_ONLY = "Only members of k9w:super-admin can change the group allowlist.";
const inputId = (key: string) => `set-in-${key}`;
const rowId = (key: string) => `set-row-${key}`;

/** The settings whose values come from a known set: the options, and the ones that cannot be turned off. */
function knownOptions(s: SettingInfo, fromUsers: readonly string[]): { options: string[]; required: string[] } | null {
  if (s.key !== "groups") return null;
  return { options: groupOptions(parseList(s.value), parseList(s.default), fromUsers, [ADMIN_GROUP]), required: [ADMIN_GROUP] };
}

export function SettingsSection(props: {
  store: SettingsStore;
  section: SectionId;
  /** Esc goes here instead of back in the history (a form inside another section); unsaved edits ask first. */
  onBack?: () => void;
  /** More key contexts, and their actions: onAct returns true when it took the key. */
  extraCtxs?: readonly KeyCtx[];
  onAct?: (b: Binding) => boolean;
  /** Shown under the list (a test's result, a Helm snippet). */
  below?: JSX.Element;
}): JSX.Element {
  const env = useEnv();
  const st = props.store;
  /** The group allowlist is for k9w:super-admin to change: a group in it can have a row with cluster-admin rights. */
  const adminOnly = (s: SettingInfo) => s.key === "groups" && !env.me.groups.includes(ADMIN_GROUP);
  let list!: HTMLDivElement;
  const [sel, setSel] = createSignal(0);
  const [picking, setPicking] = createSignal<string | null>(null);
  const [userGroups, setUserGroups] = createSignal<string[]>([]);
  const [leave, setLeave] = createSignal<{ go: () => void } | null>(null);

  const groups = createMemo(() => groupsOf(props.section, st.state()?.settings ?? []));
  const flat = createMemo(() => groups().flatMap((g) => g.items));
  const index = (s: SettingInfo) => flat().findIndex((x) => x.key === s.key);
  const current = (): SettingInfo | undefined => flat()[Math.min(sel(), flat().length - 1)];
  const dirty = (s: SettingInfo) => st.changes().some((c) => c.key === s.key);
  const edited = (s: SettingInfo) => st.edits()[s.key];
  const valueOf = (s: SettingInfo) => {
    const e = edited(s);
    return e === undefined || e === null ? s.value : e;
  };
  const isOn = (s: SettingInfo) => normalize("bool", valueOf(s)) === "true";
  const count = () => st.changes().length;
  const durProblems = createMemo(() => durationProblems(st.state()?.settings ?? [], st.edits()));

  const focusList = () => queueMicrotask(() => list?.focus({ preventScroll: true }));
  onMount(focusList);

  // The groups users have are choices for the allowlist; the allowlist itself is what the server lists.
  onMount(async () => {
    try {
      const r = await listUsers({ background: true });
      setUserGroups([...r.groups, ...r.users.flatMap((u) => u.groups)]);
    } catch {
      // the allowlist and the defaults are still offered
    }
  });

  // Leaving with unsaved edits, by any route (section, Esc, a command, the browser's back and
  // forward) asks first; closing or reloading the tab gets the browser's own prompt.
  onMount(() => {
    const off = env.router.setGuard((_to, go) => {
      if (count() === 0) return true;
      setPicking(null);
      setLeave({ go });
      return false;
    });
    const unload = (e: BeforeUnloadEvent) => {
      if (count() === 0) return;
      e.preventDefault();
      e.returnValue = "";
    };
    window.addEventListener("beforeunload", unload);
    onCleanup(() => {
      off();
      window.removeEventListener("beforeunload", unload);
    });
  });

  function move(to: number) {
    const n = flat().length;
    if (n === 0) return;
    const i = Math.min(Math.max(to, 0), n - 1);
    setSel(i);
    document.getElementById(rowId(flat()[i]!.key))?.scrollIntoView({ block: "nearest" });
  }

  function toggle(s: SettingInfo) {
    st.edit(s, isOn(s) ? "false" : "true");
  }

  function editRow(s: SettingInfo) {
    if (s.kind === "bool") return toggle(s);
    if (edited(s) === null) st.unedit(s.key);
    if (s.options?.length || knownOptions(s, userGroups())) return setPicking(s.key);
    queueMicrotask(() => {
      const el = document.getElementById(inputId(s.key)) as HTMLInputElement | null;
      el?.focus();
      el?.select();
    });
  }

  /** The row and the one set and removed with it (the access key id and its secret). */
  const withPair = (s: SettingInfo): SettingInfo[] => {
    const other = PAIRED_KEYS[s.key];
    const o = other ? flat().find((x) => x.key === other) : undefined;
    return o ? [s, o] : [s];
  };

  function toggleReset(s: SettingInfo) {
    if (edited(s) === null) return withPair(s).forEach((x) => st.unedit(x.key));
    if (s.source !== "web") {
      const from = s.source === "default" ? "the default" : s.source === "env" ? "the environment" : "a flag";
      return env.flash(`${s.key} has no web value to remove: it comes from ${from}. ↺ default sets the default instead`, "warn");
    }
    for (const x of withPair(s)) st.edit(x, null);
  }

  const atDefault = (s: SettingInfo) => edited(s) !== null && sameValue(s.kind, valueOf(s), s.default);

  function undo(s: SettingInfo) {
    if (!dirty(s)) return env.flash(`${s.key} has no edit to undo`, "warn");
    st.unedit(s.key);
    if (picking() === s.key) setPicking(null);
  }

  function act(b: Binding) {
    const s = current();
    // A cluster's settings are the chart's: moving and reading work, nothing edits.
    if (props.onAct?.(b)) return;
    if (st.readOnly() && b.action.startsWith("setting")) return env.flash(st.state()?.hint || MANAGED_SETTINGS_TEXT, "warn");
    switch (b.action) {
      case "down":
        return move(sel() + 1);
      case "up":
        return move(sel() - 1);
      case "top":
        return move(0);
      case "bottom":
        return move(flat().length - 1);
      case "pageDown":
        return move(sel() + 5);
      case "pageUp":
        return move(sel() - 5);
      case "settingEdit":
        return s && editRow(s);
      case "settingReset":
        return s && toggleReset(s);
      case "settingUndo":
        return s && undo(s);
      case "settingSave":
        return st.requestSave();
      case "settingDiscard":
        if (count() === 0) return env.flash("no edits to discard", "warn");
        st.discard();
        return env.flash("edits discarded");
      case "escape":
        if (props.onBack) {
          if (count() === 0) return props.onBack();
          setPicking(null);
          return setLeave({ go: props.onBack });
        }
        // With unsaved edits the router's guard asks first.
        return env.back();
    }
  }

  createEffect(() =>
    env.setView({
      ctxs: ["global", "nav", "settings", ...(props.extraCtxs ?? [])],
      labels: {},
      helpTitle: TITLES[props.section],
      act,
    }),
  );

  /** What is wrong with the row's edited value, as a sentence; "" when nothing. The server decides on save. */
  const problemOf = (s: SettingInfo): string => {
    const e = edited(s);
    if (e === undefined || e === null) return "";
    if (s.kind === "duration") {
      const limit = durProblems()[s.key];
      if (limit) return `Must be ${limit}.`;
      const p = fitsFields(s.value) ? "" : valueProblem(s, e);
      return p ? `Expected ${p}.` : "";
    }
    if (s.options?.length) {
      const p = valueProblem(s, e);
      return p ? `Expected ${p}.` : "";
    }
    if (s.key === "trusted-proxies") {
      const p = cidrListProblem(e);
      return p ? `${p}.` : "";
    }
    return "";
  };

  return (
    <Frame title={{ name: TITLES[props.section], count: count() > 0 ? `${count()} edited` : undefined }}>
      <Show when={st.loadError()}>
        <Banner level="err">{st.loadError()}</Banner>
      </Show>
      <Show when={!st.state() && !st.loadError()}>
        <Banner level="info">Loading the settings…</Banner>
      </Show>
      <Show when={st.readOnly()}>
        <Banner level="info">{st.state()?.hint || MANAGED_SETTINGS_TEXT}</Banner>
      </Show>
      <Show when={st.state()?.ignored?.length}>
        <Banner level="warn">
          This version of k9w does not know these saved settings, so they are not applied (they stay in the file): {st.state()!.ignored!.join(", ")}
        </Banner>
      </Show>
      <Show when={st.state()?.setAside}>
        <Banner level="warn">
          An earlier settings file could not be used and was moved to {st.state()!.setAside}. Check the values here, then delete or rename that file.
        </Banner>
      </Show>
      <div class="set-wrap">
      <Show when={!st.readOnly()}>
        <p class="set-keyhint">? keys</p>
      </Show>
      <Show when={props.section === "backup" && !st.readOnly()}>
        <p class="set-note">
          <span aria-hidden="true">ⓘ </span>Values saved here override the flags and environment. Saving restarts k9w for a moment (your session stays); <b>t</b> tests the values on screen first.
        </p>
      </Show>
      <Show when={props.section === "server" && !st.readOnly()}>
        <p class="set-note">
          <span aria-hidden="true">ⓘ </span>Network settings (listen, external-url, trusted-proxies) restart k9w and roll back unless confirmed within 60 s.
        </p>
      </Show>
      <div
        id="settings-list"
        ref={list}
        class="set-list"
        tabindex="0"
        role="group"
        aria-label={`${TITLES[props.section]} settings`}
        aria-activedescendant={current() ? rowId(current()!.key) : undefined}
      >
        <For each={groups()}>
          {(g) => (
            <section class="set-group" aria-label={GROUP_TITLES[g.group]}>
              <h3 class="set-group-title">{GROUP_TITLES[g.group]}</h3>
              <For each={g.items}>
                {(s) => {
                  const i = () => index(s);
                  const reset = () => edited(s) === null;
                  const problem = () => problemOf(s);
                  const known = () => knownOptions(s, userGroups());
                  const helpId = `${rowId(s.key)}-help`;
                  const selectRow = () => setSel(i());
                  return (
                    <div
                      id={rowId(s.key)}
                      class="set-row"
                      role="group"
                      aria-labelledby={`${rowId(s.key)}-name`}
                      classList={{ "set-sel": i() === sel(), "set-dirty": dirty(s) }}
                      onClick={(e) => {
                        setSel(i());
                        if (!(e.target as HTMLElement).closest("input, button, [data-menu]")) focusList();
                      }}
                    >
                      <span class="set-mark" aria-hidden="true">
                        {i() === sel() ? "▶" : ""}
                      </span>
                      <div class="set-id">
                        <div class="set-head">
                          <label id={`${rowId(s.key)}-name`} class="set-key" for={s.kind === "bool" ? undefined : inputId(s.key)}>
                            {s.key}
                          </label>
                          <span class={`set-src set-src-${s.source}`} title={SOURCE_TITLES[s.source]}>
                            {s.source}
                          </span>
                          <Show when={s.confirm && !st.readOnly()}>
                            <span class="set-tag" title="Changing it restarts k9w and needs a confirmation within 60 s, or it rolls back">
                              restart
                            </span>
                          </Show>
                          <Show when={dirty(s)}>
                            <span class="set-edited" title="Edited, not saved yet">
                              ● edited
                            </span>
                          </Show>
                        </div>
                        <div class="set-sub">
                          <Show when={adminOnly(s)}>
                            <span class="set-help" role="note">
                              {GROUPS_ADMIN_ONLY}
                            </span>
                          </Show>
                          <span id={helpId} class="set-help" title={s.help}>
                            {describe(s.help).text}
                          </span>
                          <Show when={s.note}>
                            <span class="set-help set-from" data-note>
                              {s.note}
                            </span>
                          </Show>
                          <span class="set-meta">
                            <Show when={describe(s.help).env}>{(e) => <span>{e()} · </span>}</Show>
                            <span>default {showValue(s.kind, s.default)}</span>
                            <Show when={reset()}>
                              <span class="set-was"> · falls back to the flag, environment or default</span>
                            </Show>
                            <Show when={dirty(s) && !reset()}>
                              <span class="set-was"> · was {s.kind === "secret" ? (s.set ? "set" : "not set") : showValue(s.kind, s.value)}</span>
                            </Show>
                          </span>
                          <Show when={problem()}>
                            <span class="set-problem" role="alert">
                              {problem()}
                            </span>
                          </Show>
                        </div>
                      </div>
                      <Show
                        when={!st.readOnly()}
                        fallback={
                          <span class="set-edit">
                            <span class="set-value">
                              {s.kind === "secret" ? (s.set ? "set" : "not set") : showValue(s.kind, s.value)}
                            </span>
                          </span>
                        }
                      >
                      <span class="set-edit">
                        <Show
                          when={s.kind !== "bool"}
                          fallback={
                            <button
                              type="button"
                              role="checkbox"
                              aria-checked={isOn(s)}
                              aria-labelledby={`${rowId(s.key)}-name`}
                              class="set-bool"
                              tabindex="-1"
                              onMouseDown={(e) => e.preventDefault()}
                              onClick={() => {
                                setSel(i());
                                toggle(s);
                                focusList();
                              }}
                            >
                              {isOn(s) ? "[x]" : "[ ]"} {isOn(s) ? "on" : "off"}
                            </button>
                          }
                        >
                          <Show
                            when={s.kind === "duration" && fitsFields(s.value)}
                            fallback={
                              <Show
                                when={s.options?.length ? s.options : undefined}
                                fallback={
                              <Show
                                when={known()}
                                fallback={
                                  <input
                                    id={inputId(s.key)}
                                    class="set-input"
                                    type={s.kind === "secret" ? "password" : "text"}
                                    value={valueOf(s)}
                                    disabled={reset()}
                                    autocomplete={s.kind === "secret" ? "new-password" : "off"}
                                    autocapitalize="off"
                                    spellcheck={false}
                                    placeholder={s.kind === "list" ? "comma-separated" : s.kind === "secret" ? (s.set ? "stored · type to replace" : "not set") : ""}
                                    aria-describedby={helpId}
                                    aria-invalid={problem() !== ""}
                                    onFocus={selectRow}
                                    onInput={(e) => st.edit(s, e.currentTarget.value)}
                                    onKeyDown={(e) => {
                                      if (e.key === "Enter" || e.key === "Escape" || e.key === "Tab") {
                                        e.preventDefault();
                                        focusList();
                                      }
                                    }}
                                  />
                                }
                              >
                                {(k) => (
                                  <MultiSelect
                                    id={inputId(s.key)}
                                    label={s.key}
                                    options={k().options}
                                    selected={toggleOption(k().options, parseList(valueOf(s)), "", k().required)}
                                    required={k().required}
                                    disabled={reset() || adminOnly(s)}
                                    open={picking() === s.key}
                                    describedBy={helpId}
                                    onFocus={selectRow}
                                    onToggle={(o) => {
                                      selectRow();
                                      if (k().required.includes(o)) return;
                                      st.edit(s, toggleOption(k().options, parseList(valueOf(s)), o, k().required).join(","));
                                    }}
                                    onOpen={() => {
                                      selectRow();
                                      setPicking(s.key);
                                    }}
                                    onClose={() => {
                                      setPicking(null);
                                      focusList();
                                    }}
                                  />
                                )}
                              </Show>
                                }
                              >
                                {(opts) => (
                                  <ChoiceField
                                    id={inputId(s.key)}
                                    label={s.key}
                                    options={opts()}
                                    value={valueOf(s)}
                                    disabled={reset()}
                                    open={picking() === s.key}
                                    describedBy={helpId}
                                    invalid={problem() !== ""}
                                    onFocus={selectRow}
                                    onPick={(o) => {
                                      selectRow();
                                      st.edit(s, o);
                                    }}
                                    onOpen={() => {
                                      selectRow();
                                      setPicking(s.key);
                                    }}
                                    onClose={() => {
                                      setPicking(null);
                                      focusList();
                                    }}
                                  />
                                )}
                              </Show>
                            }
                          >
                            <DurationField
                              id={inputId(s.key)}
                              value={valueOf(s)}
                              disabled={reset()}
                              describedBy={helpId}
                              invalid={problem() !== ""}
                              onChange={(v) => st.edit(s, v)}
                              onFocus={selectRow}
                              onDone={focusList}
                            />
                          </Show>
                        </Show>
                      </span>
                        <span class="set-act">
                          <button
                            type="button"
                            class="tool set-ico"
                            tabindex="-1"
                            disabled={reset() || adminOnly(s) || s.kind === "secret" || atDefault(s) || (!dirty(s) && s.source !== "web" && sameValue(s.kind, s.value, s.default))}
                            title={adminOnly(s) ? GROUPS_ADMIN_ONLY : `Reset to default: set the edit to ${showValue(s.kind, s.default)}`}
                            aria-label={`Reset ${s.key} to default`}
                            onMouseDown={(e) => e.preventDefault()}
                            onClick={() => {
                              selectRow();
                              st.edit(s, s.default);
                            }}
                          >
                            ↺
                          </button>
                            <button
                              type="button"
                              class="tool set-ico"
                              tabindex="-1"
                              disabled={!dirty(s)}
                              title="Undo: drop the edit of this row (u)"
                              aria-label={`Undo the edit of ${s.key}`}
                              onMouseDown={(e) => e.preventDefault()}
                              onClick={() => {
                                selectRow();
                                undo(s);
                              }}
                            >
                              ↶
                            </button>
                            <button
                              type="button"
                              class="tool set-ico"
                              tabindex="-1"
                              disabled={adminOnly(s) || !(s.source === "web" && !reset())}
                              title="Remove the web value: back to the flag, environment or default (r)"
                              aria-label={`Remove the web value of ${s.key}`}
                              onMouseDown={(e) => e.preventDefault()}
                              onClick={() => {
                                selectRow();
                                toggleReset(s);
                              }}
                            >
                              ×
                            </button>
                        </span>
                      </Show>
                    </div>
                  );
                }}
              </For>
            </section>
          )}
        </For>
      </div>
      {props.below}
      <Show when={st.error()}>
        <div class="auth-err set-error" role="alert">
          {st.error()}
        </div>
      </Show>
      <SaveBar
        status={count() === 0 ? "no changes" : `${count()} ${count() === 1 ? "change" : "changes"}`}
        meta={
          <Show when={st.state()?.file}>
            <span class="set-file" title="Where the web values are stored">
              {st.state()!.file}
            </span>
          </Show>
        }
        hideButtons={st.readOnly()}
        canSave={count() > 0 && !st.busy()}
        canDiscard={count() > 0}
        onSave={() => act({ action: "settingSave" } as Binding)}
        onDiscard={() => act({ action: "settingDiscard" } as Binding)}
      />
      </div>
      <Show when={leave()} keyed>
        {(l) => (
          <LeaveDialog
            title={unsavedTitle(TITLES[props.section], count())}
            message={`Leaving drops what you changed here: ${st.changes().map((c) => c.key).join(", ")}.`}
            onSave={() => {
              setLeave(null);
              st.requestSave(l.go);
            }}
            onDiscard={() => {
              setLeave(null);
              st.discard();
              l.go();
            }}
            onCancel={() => setLeave(null)}
          />
        )}
      </Show>
    </Frame>
  );
}

/** The countdown to confirm a network change; shown above every section while one is pending. */
export function PendingBanner(props: { store: SettingsStore }): JSX.Element {
  const st = props.store;
  const pending = () => (st.restart() ? null : st.state()?.pending);
  return (
    <Show when={pending()} keyed>
      {(p) => (
        <div class="set-pending" classList={{ "set-pending-low": (st.secondsLeft() ?? 0) <= 10 }} role="group" aria-label="Pending settings">
          <span class="sr-only" role="alert">
            Confirm the new settings within {p.secondsLeft} seconds, or k9w rolls back.
          </span>
          <span>
            <b>Confirm the new settings</b> ({p.keys.join(", ")}): k9w rolls back in <b class="set-secs">{st.secondsLeft() ?? 0} s</b>.
          </span>
          <button type="button" class="btn" tabindex="-1" title="Keep the new settings (Shift-c)" onMouseDown={(e) => e.preventDefault()} onClick={() => void st.confirm()}>
            &lt;Confirm&gt;
          </button>
          <span class="set-pending-note">Do nothing to roll back.</span>
        </div>
      )}
    </Show>
  );
}

/** The summary before a save, and the overlay while k9w restarts. */
export function SettingsOverlays(props: { store: SettingsStore }): JSX.Element {
  const st = props.store;
  return (
    <>
      <Show when={st.summary()} keyed>
        {(cs) => (
          <ConfirmDialog
            title="Save the settings"
            confirmLabel="Save and restart"
            danger={needsConfirm(cs)}
            message={
              <>
                <p>These settings change, and k9w restarts for a moment:</p>
                <ul class="set-diff">
                  <For each={cs}>
                    {(c) => (
                      <li>
                        <b>{c.key}</b>: {showValue(c.kind, c.from)} → {c.to === null ? "(remove the web value: flag, environment or default)" : showValue(c.kind, c.to)}
                      </li>
                    )}
                  </For>
                </ul>
                <Show when={needsConfirm(cs)}>
                  <p class="confirm-warn">
                    These change how k9w is reached or which cluster it uses. After the restart you have 60 s to confirm them; if you do not, k9w rolls back to the
                    previous values and restarts again.
                  </p>
                </Show>
                <Show when={cs.some((c) => c.key === "external-url")}>
                  <p class="confirm-warn">Changing external-url means you sign in again at the new address, and confirm there.</p>
                  <p class="confirm-warn">
                    A new host name also stops every passkey from working: they belong to the old name. Make sure each account, yours first, has an authenticator app
                    or recovery codes.
                  </p>
                </Show>
              </>
            }
            onConfirm={() => void st.applySummary()}
            onCancel={() => st.cancelSummary()}
          />
        )}
      </Show>
      <Show when={st.restart()} keyed>
        {(r) => <RestartOverlay r={r} store={st} />}
      </Show>
    </>
  );
}

function RestartOverlay(props: { r: NonNullable<ReturnType<SettingsStore["restart"]>>; store: SettingsStore }): JSX.Element {
  let btn: HTMLButtonElement | undefined;
  onMount(() => btn?.focus());
  const safeUrl = () => (props.r.url && /^https?:\/\//i.test(props.r.url) ? props.r.url : undefined);
  return (
    <div class="overlay menu-backdrop menu-page" data-modal="" role="alertdialog" aria-modal="true" aria-labelledby="restart-title" aria-describedby="restart-text">
      <DialogBox title={props.r.moved ? "k9w moves" : props.r.failed ? "k9w did not answer" : "k9w is restarting…"} titleId="restart-title" class="dialog-confirm" danger={props.r.failed}>
        <div class="confirm-msg" id="restart-text">
          <p>{props.r.text}</p>
          <Show when={props.r.moved}>
            <p>
              Open <Show when={safeUrl()} fallback={<b>{props.r.url}</b>}>
                {(u) => (
                  <a href={u()}>
                    {u()}
                  </a>
                )}
              </Show>
              , sign in there, and confirm the settings within 60 s; otherwise k9w rolls back.
            </p>
          </Show>
          <Show when={props.r.failed}>
            <p class="confirm-warn">
              No answer in 90 s. If the new settings keep k9w from starting, it rolls back by itself after the confirmation time. Try again, or open k9w at its address
              <Show when={safeUrl()}>
                {" ("}
                <a href={safeUrl()}>
                  {safeUrl()}
                </a>
                {")"}
              </Show>
              .
            </p>
          </Show>
          <Show when={!props.r.moved && !props.r.failed}>
            <p class="acct-hint" role="status">
              Waiting for k9w to answer. Your session stays.
            </p>
          </Show>
        </div>
        <Show when={props.r.moved || props.r.failed}>
          <div class="row">
            <Show when={props.r.failed}>
              <button ref={btn} type="button" class="btn" onClick={() => props.store.retryRestart()}>
                &lt;Try again&gt;
              </button>
            </Show>
            <button ref={(el) => !btn && (btn = el)} type="button" class="btn btn-dim" onClick={() => props.store.dismissRestart()}>
              &lt;Close&gt;
            </button>
          </div>
        </Show>
      </DialogBox>
    </div>
  );
}

/** The help sentence without its "(env K9W_X)" tail, and that env name on its own: the row shows them apart. */
function describe(help: string): { text: string; env: string | null } {
  const m = /\s*\((env [A-Z0-9_]+)\)/.exec(help);
  return { text: help.replace(/\s*\(env [A-Z0-9_]+\)/, "").replace(/[.\s]+$/, ""), env: m ? m[1]! : null };
}
