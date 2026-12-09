// "My sessions" (:sessions): where the signed-in account is signed in, and a way
// to end the sessions that are not this one. j/k select, d ends, Esc closes.

import { createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { ApiError, endSession, errorText, listSessions, type LoginSession } from "../../api";
import { ConfirmDialog, Modal } from "../../components/Dialogs";
import { Hints } from "../../components/MenuBox";
import { keyAction, whenText } from "../passkeys/rows";
import "../passkeys/passkeys.css";

export default function SessionsDialog(props: { onClose: () => void }): JSX.Element {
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

  const rows = () => data()?.sessions ?? [];
  const otherRows = () => rows().filter((s) => !s.current);
  const selected = () => rows()[Math.min(sel(), rows().length - 1)];
  const focusList = () =>
    queueMicrotask(() =>
      queueMicrotask(() => {
        if (alive && !ending() && !endingAll()) (body.querySelector?.<HTMLElement>(".passkeys-list") ?? body).focus?.({ preventScroll: true });
      }),
    );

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
    body.focus({ preventScroll: true });
    void load().then(focusList);
  });

  function ask() {
    const s = selected();
    if (!s || busy()) return;
    setNote("");
    if (s.current) return setNote("this is the session you are using: sign out instead (:logout)");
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
    if (list.length === 0) return;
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
      setNote(`ended ${list.length} other ${list.length === 1 ? "session" : "sessions"}`);
      await load();
    } catch (e) {
      setErr(errorText(e));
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
      setNote("session ended");
      await load();
    } catch (e) {
      const gone = e instanceof ApiError && e.code === "session_not_found";
      if (gone) await load();
      setErr(gone ? "that session had ended already" : errorText(e));
    } finally {
      setBusy(false);
      focusList();
    }
  }

  function onKey(e: KeyboardEvent) {
    const t = e.target as HTMLElement;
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
      <Modal title="My sessions" class="dialog-passkeys dialog-wide-logins" onCancel={props.onClose} noFoot>
        <div ref={body} class="passkeys sessions auth-form acct-form" tabindex="-1" onKeyDown={onKey}>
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
                <span>SIGNED IN</span>
                <span>LAST ACTIVE</span>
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
                    <span>{whenText(s.createdAt)}</span>
                    <span>{whenText(s.lastSeenAt)}</span>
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
              <Hints items={[["j/k", "select"], ["esc", "close"]]} />
            </span>
            <Show when={otherRows().length > 1}>
              <button type="button" class="btn btn-danger" disabled={busy()} onClick={() => setEndingAll(true)}>
                &lt;End other sessions&gt;
              </button>
            </Show>
            <button type="button" class="btn btn-danger" title="d" disabled={busy() || !selected() || selected()!.current} onClick={ask}>
              &lt;En<u>d</u> session&gt;
            </button>
            <button type="button" class="btn btn-dim" title="esc" onClick={() => props.onClose()}>
              &lt;Close&gt;
            </button>
          </div>
        </div>
      </Modal>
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
