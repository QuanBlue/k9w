// Sessions panel (Profile > Security, opened directly via :sessions): where the signed-in account
// is signed in, and a way to end the sessions that are not this one. j/k select, d ends.

import { createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { ApiError, endSession, errorText, listSessions, type LoginSession } from "../../api";
import { ConfirmDialog } from "../../components/Dialogs";
import { Hints } from "../../components/MenuBox";
import type { FlashLevel } from "../../views/env";
import { ageText, keyAction, whenText } from "../passkeys/rows";
import "../passkeys/passkeys.css";

export interface SessionsPanelProps {
  /** Focus this panel when mounted and when its list finishes loading (e.g. opened via :sessions). */
  autoFocus?: boolean;
  /** Exposes an imperative focus + scroll handle to the parent view. */
  focusRef?: (fn: () => void) => void;
  /** Exposes a reload handle so a sibling panel (e.g. Passkeys deletion) can refresh the list. */
  reloadRef?: (fn: () => void) => void;
  /** The toast: results of actions go there. Without it they show in the panel. */
  onFlash?: (msg: string, level?: FlashLevel) => void;
}

export default function SessionsPanel(props: SessionsPanelProps): JSX.Element {
  const [data, setData] = createSignal<{ sessions: LoginSession[]; idleSeconds: number }>();
  const [err, setErr] = createSignal("");
  const [note, setNote] = createSignal("");
  const [sel, setSel] = createSignal(0);
  const [ending, setEnding] = createSignal<LoginSession>();
  const [endingAll, setEndingAll] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  let body!: HTMLDivElement;
  let alive = true;
  onCleanup(() => (alive = false));

  /** The one-shot result of an action: the toast, or the panel's line without one. */
  function say(text: string, level: FlashLevel = "ok") {
    if (props.onFlash) return props.onFlash(text, level);
    if (level === "err") setErr(text);
    else setNote(text);
  }

  const rows = () => data()?.sessions ?? [];
  const otherRows = () => rows().filter((s) => !s.current);
  const selected = () => rows()[Math.min(sel(), rows().length - 1)];

  const isInside = (el: Element | null) => !!el && (el === body || (typeof body.contains === "function" && body.contains(el)));
  const inOtherFocus = (el: Element | null) =>
    !!el && !isInside(el) && (!!el.closest?.(".admin-side") || !!el.closest?.(".passkeys") || el.tagName === "BUTTON" || el.tagName === "INPUT");

  const focusInner = () => {
    if (!alive || ending() || endingAll() || document.querySelector("[data-modal]")) return;
    (body.querySelector?.<HTMLElement>(".passkeys-list") ?? body).focus?.({ preventScroll: true });
  };
  const focusList = () => queueMicrotask(() => queueMicrotask(focusInner));
  const focusPanel = () => {
    if (!alive) return;
    body.scrollIntoView?.({ block: "nearest" });
    focusInner();
  };

  async function load() {
    try {
      const d = await listSessions();
      if (!alive) return;
      setData(d);
      setSel((i) => Math.max(0, Math.min(i, d.sessions.length - 1)));
      setErr("");
    } catch (e) {
      setErr(errorText(e));
    }
  }
  onMount(() => {
    props.focusRef?.(focusPanel);
    props.reloadRef?.(() => void load());
    if (props.autoFocus) {
      body.scrollIntoView?.({ block: "nearest" });
      body.focus({ preventScroll: true });
    }
    void load().then(() => {
      const active = document.activeElement;
      if ((props.autoFocus && !inOtherFocus(active)) || isInside(active)) focusList();
    });
  });

  function ask() {
    const s = selected();
    if (!s || busy()) return;
    setNote("");
    if (s.current) return say("this is the session you are using: sign out instead (:logout)", "warn");
    setEnding(s);
  }
  function closeConfirm() {
    setEnding(undefined);
    setEndingAll(false);
    focusList();
  }

  async function endAllOthers() {
    const list = otherRows();
    closeConfirm();
    setBusy(true);
    setErr("");
    try {
      for (const s of list) {
        try {
          await endSession(s.id);
        } catch (e) {
          if (!(e instanceof ApiError && e.code === "session_not_found")) throw e;
        }
      }
      say(`ended ${list.length} other ${list.length === 1 ? "session" : "sessions"}`);
      await load();
    } catch (e) {
      say(errorText(e), "err");
      await load();
    } finally {
      setBusy(false);
      focusList();
    }
  }

  async function end(s: LoginSession) {
    closeConfirm();
    setBusy(true);
    try {
      await endSession(s.id);
      say("session ended");
      await load();
    } catch (e) {
      const gone = e instanceof ApiError && e.code === "session_not_found";
      if (gone) await load();
      if (gone) say("that session had ended already", "warn");
      else say(errorText(e), "err");
    } finally {
      setBusy(false);
      focusList();
    }
  }

  function onKey(e: KeyboardEvent) {
    const t = e.target as HTMLElement;
    if (t instanceof HTMLInputElement) return;
    const a = keyAction(e, sel(), rows().length);
    if (!a || a.kind === "add" || a.kind === "rename") return;
    if (a.kind === "move" && !t.closest(".passkeys-list") && t !== body) return;
    e.preventDefault();
    e.stopPropagation();
    if (a.kind === "move") {
      setSel(a.to);
      body.querySelector(`[data-row="${a.to}"]`)?.scrollIntoView({ block: "nearest" });
    } else ask();
  }

  const idle = () => Math.round((data()?.idleSeconds ?? 0) / 60);

  return (
    <>
      <div ref={body} id="profile-sessions" class="passkeys sessions auth-form acct-form" tabindex="-1" on:keydown={onKey}>
        <p class="acct-hint">
          Where your account is signed in.
          <Show when={data()}> A session ends after {idle()} min without activity.</Show>
        </p>
        <Show when={!data() && !err()}>
          <p class="acct-hint" role="status">
            Loading…
          </p>
        </Show>
        <Show when={rows().length > 0}>
          <div class="passkeys-list" role="listbox" aria-label="Your sessions" tabindex="0" aria-activedescendant={`session-row-${sel()}`}>
            <div class="passkeys-row passkeys-head" aria-hidden="true">
              <span>FROM</span>
              <span>AGE</span>
              <span>ACTIVE</span>
            </div>
            <For each={rows()}>
              {(s, i) => (
                <div
                  id={`session-row-${i()}`}
                  data-row={i()}
                  class="passkeys-row"
                  classList={{ "passkeys-sel": i() === sel() }}
                  role="option"
                  aria-selected={i() === sel()}
                  onClick={() => setSel(i())}
                >
                  <span class="passkeys-name">
                    {s.address || "unknown address"} · {s.agent || "unknown browser"}
                    <Show when={s.current}>
                      <span class="passkeys-tag"> (this session)</span>
                    </Show>
                  </span>
                  <span title={whenText(s.createdAt)}>{ageText(s.createdAt)}</span>
                  <span title={whenText(s.lastSeenAt)}>{ageText(s.lastSeenAt)}</span>
                </div>
              )}
            </For>
          </div>
        </Show>
        <div class="auth-notice" role="status">
          {note()}
        </div>
        <Show when={err()}>
          <div class="auth-err" role="alert">
            {err()}
          </div>
        </Show>
        <div class="row passkeys-actions">
          <span class="passkeys-keys">
            <Hints items={[["j/k", "select"]]} />
          </span>
          <Show when={otherRows().length > 1}>
            <button type="button" class="btn btn-danger" disabled={busy()} onClick={() => setEndingAll(true)}>
              &lt;End other sessions&gt;
            </button>
          </Show>
          <button type="button" class="btn btn-danger" title="d" disabled={busy() || !selected() || selected()!.current} onClick={ask}>
            &lt;En<u>d</u> session&gt;
          </button>
        </div>
      </div>
      <Show when={endingAll()}>
        <ConfirmDialog
          title="End all other sessions"
          message={<p>Sign out all {otherRows().length} other sessions? Only this session will stay active.</p>}
          confirmLabel="End all"
          danger
          onCancel={closeConfirm}
          onConfirm={() => void endAllOthers()}
        />
      </Show>
      <Show when={ending()}>
        {(s) => (
          <ConfirmDialog
            title="End session"
            message={
              <p>
                Sign out <b>{s().agent || "unknown browser"}</b> at <b>{s().address || "an unknown address"}</b>? If you do not know it, change your password too
                (:passwd).
              </p>
            }
            confirmLabel="End"
            danger
            onCancel={closeConfirm}
            onConfirm={() => void end(s())}
          />
        )}
      </Show>
    </>
  );
}
