// Admin console, Security and Server: the serve flags an admin can change from the web,
// as a form with one row per setting. j/k pick a row, Enter or Space edits (a bool toggles),
// r removes the web value, s saves (after a summary), d discards. Saving restarts k9w;
// network settings roll back unless confirmed in time (see settingsStore).

import { createEffect, createMemo, createSignal, For, onMount, Show, type JSX } from "solid-js";
import type { SettingInfo, SettingSource } from "../api";
import { groupsOf, GROUP_TITLES, needsConfirm, normalize, showValue, valueProblem, type SettingsSection as SectionId } from "../adminSettings";
import { ConfirmDialog } from "../components/Dialogs";
import { Banner, Frame } from "../components/Frame";
import type { Binding } from "../keys";
import { useEnv } from "./env";
import type { SettingsStore } from "./settingsStore";

const TITLES: Record<SectionId, string> = { security: "Security", server: "Server" };

const SOURCE_TITLES: Record<SettingSource, string> = {
  default: "the built-in default: no flag, environment variable or web value sets it",
  env: "set by an environment variable",
  flag: "set by a command-line flag",
  web: "set from this page (settings.json); reset removes it",
};

const inputId = (key: string) => `set-in-${key}`;
const rowId = (key: string) => `set-row-${key}`;

export function SettingsSection(props: { store: SettingsStore; section: SectionId }): JSX.Element {
  const env = useEnv();
  const st = props.store;
  let list!: HTMLDivElement;
  const [sel, setSel] = createSignal(0);
  let warned = false;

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

  const focusList = () => queueMicrotask(() => list?.focus({ preventScroll: true }));
  onMount(focusList);
  // A new edit starts a new "unsaved edits" warning for Esc.
  createEffect(() => {
    count();
    warned = false;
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
    queueMicrotask(() => {
      const el = document.getElementById(inputId(s.key)) as HTMLInputElement | null;
      el?.focus();
      el?.select();
    });
  }

  function toggleReset(s: SettingInfo) {
    if (edited(s) === null) return st.unedit(s.key);
    if (s.source !== "web") return env.flash(`${s.key} has no web value to remove: it comes from ${s.source === "default" ? "the default" : s.source === "env" ? "the environment" : "a flag"}`, "warn");
    st.edit(s, null);
  }

  function act(b: Binding) {
    const s = current();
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
      case "settingSave":
        return st.requestSave();
      case "settingDiscard":
        if (count() === 0) return env.flash("no edits to discard", "warn");
        st.discard();
        return env.flash("edits discarded");
      case "escape":
        if (count() > 0 && !warned) {
          warned = true;
          return env.flash(`${count()} unsaved ${count() === 1 ? "edit" : "edits"}: s saves, d discards, Esc again leaves`, "warn");
        }
        return env.back();
    }
  }

  createEffect(() =>
    env.setView({
      ctxs: ["global", "nav", "settings"],
      labels: {},
      helpTitle: TITLES[props.section],
      act,
    }),
  );

  return (
    <Frame title={{ name: TITLES[props.section], count: count() > 0 ? `${count()} edited` : undefined }}>
      <Show when={st.loadError()}>
        <Banner level="err">{st.loadError()}</Banner>
      </Show>
      <Show when={!st.state() && !st.loadError()}>
        <Banner level="info">Loading the settings…</Banner>
      </Show>
      <Show when={props.section === "server"}>
        <Banner level="warn">Network settings (listen, external-url, trusted-proxies, kubeconfig, context) restart k9w and roll back unless confirmed within 60 s.</Banner>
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
                  const problem = () => (s.kind === "duration" && !reset() ? valueProblem(s, valueOf(s)) : "");
                  return (
                    <div
                      id={rowId(s.key)}
                      class="set-row"
                      role="group"
                      aria-labelledby={`${rowId(s.key)}-name`}
                      classList={{ "set-sel": i() === sel(), "set-dirty": dirty(s) }}
                      onClick={(e) => {
                        setSel(i());
                        if (!(e.target as HTMLElement).closest("input, button")) focusList();
                      }}
                    >
                      <span class="set-mark" aria-hidden="true">
                        {i() === sel() ? "▶" : ""}
                      </span>
                      <label id={`${rowId(s.key)}-name`} class="set-key" for={s.kind === "bool" ? undefined : inputId(s.key)}>
                        {s.key}
                      </label>
                      <span class="set-edit">
                        <Show
                          when={s.kind === "bool"}
                          fallback={
                            <input
                              id={inputId(s.key)}
                              class="set-input"
                              value={valueOf(s)}
                              disabled={reset()}
                              autocomplete="off"
                              autocapitalize="off"
                              spellcheck={false}
                              placeholder={s.kind === "list" ? "comma-separated" : ""}
                              aria-describedby={`${rowId(s.key)}-help`}
                              aria-invalid={problem() !== ""}
                              onFocus={() => setSel(i())}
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
                        </Show>
                      </span>
                      <span class={`set-src set-src-${s.source}`} title={SOURCE_TITLES[s.source]}>
                        {s.source}
                      </span>
                      <span class="set-act">
                        <Show when={s.source === "web" || reset()}>
                          <button
                            type="button"
                            class="tool"
                            tabindex="-1"
                            title={reset() ? "Keep the web value" : "Remove the web value: back to the flag, environment or default (r)"}
                            onMouseDown={(e) => e.preventDefault()}
                            onClick={() => {
                              setSel(i());
                              toggleReset(s);
                            }}
                          >
                            {reset() ? "undo" : "reset"}
                          </button>
                        </Show>
                      </span>
                      <span id={`${rowId(s.key)}-help`} class="set-help">
                        {s.help}
                        <Show when={s.confirm}>
                          <span class="set-confirm"> Needs confirmation after the restart.</span>
                        </Show>
                        <Show when={reset()}>
                          <span class="set-was"> Will fall back to the flag, environment or default.</span>
                        </Show>
                        <Show when={dirty(s) && !reset()}>
                          <span class="set-was"> Was: {showValue(s.kind, s.value)}.</span>
                        </Show>
                        <Show when={problem()}>
                          <span class="set-problem" role="alert">
                            {" "}
                            Expected {problem()}.
                          </span>
                        </Show>
                      </span>
                    </div>
                  );
                }}
              </For>
            </section>
          )}
        </For>
      </div>
      <Show when={st.error()}>
        <div class="auth-err set-error" role="alert">
          {st.error()}
        </div>
      </Show>
      <div class="set-bar">
        <button type="button" class="btn" tabindex="-1" disabled={count() === 0 || st.busy()} title="Save the edits (s)" onMouseDown={(e) => e.preventDefault()} onClick={() => st.requestSave()}>
          &lt;Save&gt;
        </button>
        <button type="button" class="btn btn-dim" tabindex="-1" disabled={count() === 0} title="Discard the edits (d)" onMouseDown={(e) => e.preventDefault()} onClick={() => act({ action: "settingDiscard" } as Binding)}>
          &lt;Discard&gt;
        </button>
        <span class="set-count" role="status">
          {count() === 0 ? "no changes" : `${count()} ${count() === 1 ? "change" : "changes"}`}
        </span>
        <Show when={st.state()?.file}>
          <span class="set-file" title="Where the web values are stored">
            {st.state()!.file}
          </span>
        </Show>
      </div>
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
    <div class="overlay" data-modal="" role="alertdialog" aria-modal="true" aria-labelledby="restart-title" aria-describedby="restart-text">
      <div class="dialog dialog-confirm" classList={{ "dialog-danger": props.r.failed }}>
        <div class="dialog-title" id="restart-title">
          {props.r.moved ? "k9w moves" : props.r.failed ? "k9w did not answer" : "k9w is restarting…"}
        </div>
        <div class="confirm-msg" id="restart-text">
          <p>{props.r.text}</p>
          <Show when={props.r.moved}>
            <p>
              Open <Show when={safeUrl()} fallback={<b>{props.r.url}</b>}>
                {(u) => (
                  <a href={u()} rel="noopener">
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
                <a href={safeUrl()} rel="noopener">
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
      </div>
    </div>
  );
}
