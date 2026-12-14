// Passkeys panel (Profile > Security, opened directly via :passkeys): the passkeys of the
// signed-in account. Add, rename and delete need a recent two-factor verification (the step-up
// dialog opens over the page); the browser asks for the new passkey itself.

import { createMemo, createSignal, For, onCleanup, onMount, Show, type JSX } from "solid-js";
import { ApiError, errorText } from "../../api";
import { ConfirmDialog, Modal, useDiscardGuard } from "../../components/Dialogs";
import { InfoTip, suppressFocusTip } from "../../components/InfoTip";
import { Hints } from "../../components/MenuBox";
import { PasswordInput } from "../../components/PasswordInput";
import type { FlashLevel } from "../../views/env";
import { RecoveryCodesDialog } from "../RecoveryCodesDialog";
import { withStepUp } from "../stepup";
import { beginRegistration, createCredential, deletePasskey, finishRegistration, labelProblem, listPasskeys, MAX_LABEL, passkeyError, passkeysSupported, renamePasskey, type Passkey, type PasskeyList } from "../webauthn";
import { ageText, keyAction, nextName, whenText } from "./rows";
import "./passkeys.css";

export interface PasskeysPanelProps {
  /** The toast: results of actions go there. Without it they show in the panel. */
  onFlash?: (msg: string, level?: FlashLevel) => void;
  /** Called after a passkey is deleted (other sessions end, so a sibling Sessions panel can refresh). */
  onChanged?: () => void;
  /** Called whenever the passkey/factor list is loaded so sibling Authenticator/Recovery blocks stay in sync. */
  onData?: (data: PasskeyList) => void;
  /** Called whenever loading the passkey/factor list fails or clears its error. */
  onLoadError?: (err: string) => void;
  /** Focus this panel when mounted and when its list finishes loading (e.g. opened via :passkeys). */
  autoFocus?: boolean;
  /** Exposes an imperative focus + scroll handle to the parent view. */
  focusRef?: (fn: () => void) => void;
  /** Exposes a reload handle so sibling security panels can refresh the list after changes. */
  reloadRef?: (fn: () => void) => void;
}

type Sub = { kind: "add" } | { kind: "rename"; key: Passkey } | { kind: "delete"; key: Passkey } | { kind: "codes"; codes: string[] };

export default function PasskeysPanel(props: PasskeysPanelProps): JSX.Element {
  const [data, setData] = createSignal<PasskeyList>();
  const [err, setErr] = createSignal("");
  const [note, setNote] = createSignal("");
  const [sel, setSel] = createSignal(0);
  const [sub, setSub] = createSignal<Sub>();
  const [busy, setBusy] = createSignal(false);
  let body!: HTMLDivElement;
  let alive = true;
  onCleanup(() => {
    alive = false;
    setSub(undefined);
  });

  /** The one-shot result of an action: the toast, or the panel's line without one. */
  function say(text: string, level: FlashLevel = "ok") {
    if (props.onFlash) return props.onFlash(text, level);
    if (level === "err") setErr(text);
    else setNote(text);
  }

  const keys = () => data()?.credentials ?? [];
  const selected = () => keys()[Math.min(sel(), keys().length - 1)];
  /** Why no passkey can be added now, or "". */
  const cannotAdd = createMemo(() => {
    const d = data();
    if (!d) return "loading";
    if (!d.available) return d.reason || "passkeys are not available on this server";
    if (!passkeysSupported()) return "this browser cannot use passkeys here: open k9w over HTTPS or localhost";
    if (d.credentials.length >= d.max) return `an account can have at most ${d.max} passkeys; delete one first`;
    return "";
  });

  const isInside = (el: Element | null) => !!el && (el === body || (typeof body.contains === "function" && body.contains(el)));
  const inOtherFocus = (el: Element | null) =>
    !!el && !isInside(el) && (!!el.closest?.(".admin-side") || !!el.closest?.(".passkeys") || el.tagName === "BUTTON" || el.tagName === "INPUT");

  /** The list takes the keys again: after loading (when this panel owns focus) and after a sub-dialog. */
  const focusInner = () => {
    if (!alive || sub() || document.querySelector("[data-modal]")) return;
    (body.querySelector?.<HTMLElement>(".passkeys-list") ?? body.querySelector?.<HTMLElement>(".passkeys-add:not([disabled])") ?? body).focus?.({ preventScroll: true });
  };
  const focusList = () => queueMicrotask(() => queueMicrotask(focusInner));
  const focusPanel = () => {
    if (!alive) return;
    body.scrollIntoView?.({ block: "nearest" });
    focusInner();
  };

  async function load() {
    try {
      const d = await listPasskeys();
      if (!alive) return;
      setData(d);
      setSel((i) => Math.max(0, Math.min(i, d.credentials.length - 1)));
      setErr("");
      props.onLoadError?.("");
      props.onData?.(d);
    } catch (e) {
      const msg = errorText(e);
      setErr(msg);
      props.onLoadError?.(msg);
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

  function open(s: Sub) {
    setNote("");
    setErr("");
    setSub(s);
  }
  function closeSub() {
    setSub(undefined);
    focusList();
  }

  const act = (a: "add" | "rename" | "delete") => {
    if (busy()) return;
    if (a === "add") {
      const why = cannotAdd();
      if (why) return say(why, "warn");
      return open({ kind: "add" });
    }
    const key = selected();
    if (key) open({ kind: a, key });
  };

  async function remove(key: Passkey) {
    closeSub();
    setBusy(true);
    try {
      await withStepUp(() => deletePasskey(key.id));
      say(`passkey "${key.label}" deleted; your other sessions have ended`);
      props.onChanged?.();
      await load();
    } catch (e) {
      // A cancelled step-up is not an error.
      if (!(e instanceof ApiError && e.code === "stepup_required")) say(passkeyError(e, "get"), "err");
    } finally {
      setBusy(false);
      focusList();
    }
  }

  function onKey(e: KeyboardEvent) {
    const t = e.target as HTMLElement;
    if (t instanceof HTMLInputElement) return;
    const a = keyAction(e, sel(), keys().length);
    if (!a) return;
    // j and k outside the list leave movement to the page, not the list.
    if (a.kind === "move" && !t.closest(".passkeys-list") && t !== body) return;
    e.preventDefault();
    e.stopPropagation();
    if (a.kind === "move") {
      setSel(a.to);
      body.querySelector(`[data-row="${a.to}"]`)?.scrollIntoView({ block: "nearest" });
    } else act(a.kind);
  }

  return (
    <>
      <div ref={body} id="profile-passkeys" class="passkeys auth-form acct-form" tabindex="-1" on:keydown={onKey}>
        <p class="acct-hint">
          A passkey replaces the authenticator code: your fingerprint, face, screen lock or a security key.
          <Show when={data()?.available}> It works at {data()!.rpId} only, for everything served from that address.</Show>
        </p>
        <Show when={data() && !data()!.available}>
          <p class="acct-hint acct-bad">Passkeys cannot be used here: {data()!.reason}</p>
        </Show>
        <Show when={!data() && !err()}>
          <p class="acct-hint" role="status">
            Loading…
          </p>
        </Show>
        <Show when={data() && keys().length === 0}>
          <p class="acct-hint passkeys-none">No passkeys yet. Press a to add one.</p>
        </Show>
        <Show when={keys().length > 0}>
          <div class="passkeys-list" role="listbox" aria-label="Your passkeys" tabindex="0" aria-activedescendant={`passkey-row-${sel()}`}>
            <div class="passkeys-row passkeys-head" aria-hidden="true">
              <span>NAME</span>
              <span>AGE</span>
              <span>USED</span>
            </div>
            <For each={keys()}>
              {(k, i) => (
                <div
                  id={`passkey-row-${i()}`}
                  data-row={i()}
                  class="passkeys-row"
                  classList={{ "passkeys-sel": i() === sel(), "passkeys-unusable": !k.usable }}
                  role="option"
                  aria-selected={i() === sel()}
                  onClick={() => setSel(i())}
                  onDblClick={() => act("rename")}
                >
                  <span class="passkeys-name">
                    {k.label}
                    <Show when={!k.usable}>
                      <span class="passkeys-tag"> {k.suspect ? "(disabled: may be copied, delete it)" : "(not usable here)"}</span>
                    </Show>
                    <Show when={k.usable && k.unverified}>
                      <span class="passkeys-tag"> (no PIN: cannot confirm actions)</span>
                    </Show>
                  </span>
                  <span title={whenText(k.createdAt)}>{ageText(k.createdAt)}</span>
                  <span title={whenText(k.lastUsedAt, "never")}>{ageText(k.lastUsedAt, "never")}</span>
                </div>
              )}
            </For>
          </div>
        </Show>
        <Show when={data() && !data()!.totp && keys().length === 1}>
          <p class="acct-hint">This is your only second factor besides the recovery codes ({data()!.recoveryCodes} left). Add another passkey in case you lose it.</p>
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
          <button type="button" class="btn passkeys-add" title="a" disabled={busy() || cannotAdd() !== ""} onClick={() => act("add")}>
            &lt;<u>A</u>dd&gt;
          </button>
          <button type="button" class="btn" title="r" disabled={busy() || !selected()} onClick={() => act("rename")}>
            &lt;<u>R</u>ename&gt;
          </button>
          <button type="button" class="btn btn-danger" title="d" disabled={busy() || !selected()} onClick={() => act("delete")}>
            &lt;<u>D</u>elete&gt;
          </button>
        </div>
      </div>
      <Show when={sub()?.kind === "add"}>
        <AddDialog
          initial={nextName(keys().map((k) => k.label))}
          onCancel={closeSub}
          onAdded={(label, codes) => {
            say(`passkey "${label}" added`);
            if (codes.length) setSub({ kind: "codes", codes });
            else closeSub();
            void load().then(focusList);
          }}
        />
      </Show>
      <Show when={renaming()}>
        {(key) => (
          <RenameDialog
            current={key().label}
            id={key().id}
            onCancel={closeSub}
            onRenamed={(label) => {
              say(`passkey renamed to "${label}"`);
              closeSub();
              void load().then(focusList);
            }}
          />
        )}
      </Show>
      <Show when={deleting()}>
        {(key) => (
          <ConfirmDialog
            title="Delete passkey"
            message={
              <p>
                Delete the passkey <b>{key().label}</b>? It can no longer sign in, and your other sessions end. The device or security key may still list it: remove it
                there too.
              </p>
            }
            confirmLabel="Delete"
            danger
            onCancel={closeSub}
            onConfirm={() => void remove(key())}
          />
        )}
      </Show>
      <Show when={newCodes()}>
        {(codes) => (
          <RecoveryCodesDialog
            codes={codes()}
            hint="Each code signs you in once if you lose your passkey. They are shown only now."
            onClose={closeSub}
          />
        )}
      </Show>
    </>
  );

  function renaming() {
    const s = sub();
    return s?.kind === "rename" ? s.key : undefined;
  }
  function deleting() {
    const s = sub();
    return s?.kind === "delete" ? s.key : undefined;
  }
  function newCodes() {
    const s = sub();
    return s?.kind === "codes" ? s.codes : undefined;
  }
}

/** Names a new passkey, then asks the browser for it. */
function AddDialog(props: { initial: string; onAdded: (label: string, codes: string[]) => void; onCancel: () => void }): JSX.Element {
  let input!: HTMLInputElement;
  let pass: HTMLInputElement | undefined;
  let ok!: HTMLButtonElement;
  const [name, setName] = createSignal(props.initial);
  const [needsPassword, setNeedsPassword] = createSignal(false);
  const [err, setErr] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  const [waiting, setWaiting] = createSignal(false);
  let ceremony: AbortController | undefined;
  onCleanup(() => ceremony?.abort());
  onMount(() => {
    suppressFocusTip(() => input.focus());
    input.select();
  });
  const guard = useDiscardGuard(() => name() !== props.initial, () => props.onCancel());

  async function submit(e: Event) {
    e.preventDefault();
    if (busy()) return;
    const label = name().trim();
    const problem = labelProblem(label);
    if (problem) {
      setErr(problem);
      input.focus();
      return;
    }
    let password = needsPassword() ? pass!.value : undefined;
    if (password === "") {
      setErr("enter your password");
      pass!.focus();
      return;
    }
    const ac = (ceremony = new AbortController());
    setBusy(true);
    setErr("");
    let after: () => HTMLElement | undefined = () => ok;
    try {
      const o = await withStepUp(beginRegistration);
      if (ac.signal.aborted) return;
      if (o.passwordRequired && !needsPassword()) {
        setNeedsPassword(true);
        setErr("enter your password, then press OK again");
        after = () => pass;
        return;
      }
      setWaiting(true);
      const credential = await createCredential(o.publicKey, ac.signal);
      setWaiting(false);
      // No withStepUp: a step-up replaces the session, and the challenge belongs to it.
      // The server allows more time here than at the start.
      const r = await finishRegistration(label, credential, password);
      password = undefined;
      if (pass) pass.value = "";
      props.onAdded(label, r.recoveryCodes ?? []);
    } catch (ex) {
      if (ac.signal.aborted) return;
      // A browser may refuse a passkey request that follows the step-up dialog without a
      // fresh click: OK, now focused, is one.
      if (ex instanceof ApiError && ex.code === "stepup_required") setErr("adding a passkey needs a recent two-factor verification");
      else setErr(passkeyError(ex, "create"));
    } finally {
      password = undefined;
      setBusy(false);
      setWaiting(false);
      if (!ac.signal.aborted) queueMicrotask(() => after()?.focus());
    }
  }

  return (
    <>
      <Modal title="Add a passkey" onCancel={guard.request} foot={<Hints items={[["tab", "next"], ["enter", "ok"], ["esc", "cancel"]]} />}>
        <form class="auth-form acct-form passkey-add" onSubmit={submit}>
          <label for="passkey-name">
            Name
            <InfoTip
              id="passkey-name-help"
              for="passkey-name"
              text="A name you will recognise, such as the device it is on. Your browser then asks for your fingerprint, face, screen lock or security key."
            />
          </label>
          <input ref={input} id="passkey-name" aria-describedby="passkey-name-help" autocomplete="off" spellcheck={false} maxlength={MAX_LABEL} value={name()} onInput={(e) => setName(e.currentTarget.value)} />
          <Show when={needsPassword()}>
            <label for="passkey-password">Your password</label>
            <PasswordInput ref={pass} id="passkey-password" autocomplete="current-password" />
          </Show>
          <Show when={waiting()}>
            <p class="acct-hint" role="status">
              Waiting for the passkey…
            </p>
          </Show>
          <div class="auth-err" role="alert">
            {err()}
          </div>
          <div class="row">
            <button ref={ok} type="submit" class="btn" disabled={busy()}>
              &lt;OK&gt;
            </button>
            <button type="button" class="btn btn-dim" onClick={() => guard.request()}>
              &lt;Cancel&gt;
            </button>
          </div>
        </form>
      </Modal>
      {guard.dialog()}
    </>
  );
}

function RenameDialog(props: { id: string; current: string; onRenamed: (label: string) => void; onCancel: () => void }): JSX.Element {
  let input!: HTMLInputElement;
  const [name, setName] = createSignal(props.current);
  const [err, setErr] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  onMount(() => {
    suppressFocusTip(() => input.focus());
    input.select();
  });
  const guard = useDiscardGuard(() => name() !== props.current, () => props.onCancel());

  async function submit(e: Event) {
    e.preventDefault();
    if (busy()) return;
    const label = name().trim();
    const problem = labelProblem(label);
    if (problem) return setErr(problem);
    if (label === props.current) return props.onCancel();
    setBusy(true);
    setErr("");
    try {
      await withStepUp(() => renamePasskey(props.id, label));
      props.onRenamed(label);
    } catch (ex) {
      // A step-up the person cancelled: stay in the form.
      if (!(ex instanceof ApiError && ex.code === "stepup_required")) setErr(passkeyError(ex, "get"));
      queueMicrotask(() => input.focus());
    } finally {
      setBusy(false);
    }
  }

  return (
    <>
      <Modal title="Rename passkey" onCancel={guard.request} foot={<Hints items={[["tab", "next"], ["enter", "ok"], ["esc", "cancel"]]} />}>
        <form class="auth-form acct-form passkey-rename" onSubmit={submit}>
          <label for="passkey-newname">Name</label>
          <input ref={input} id="passkey-newname" autocomplete="off" spellcheck={false} maxlength={MAX_LABEL} value={name()} onInput={(e) => setName(e.currentTarget.value)} />
          <div class="auth-err" role="alert">
            {err()}
          </div>
          <div class="row">
            <button type="submit" class="btn" disabled={busy()}>
              &lt;OK&gt;
            </button>
            <button type="button" class="btn btn-dim" onClick={() => guard.request()}>
              &lt;Cancel&gt;
            </button>
          </div>
        </form>
      </Modal>
      {guard.dialog()}
    </>
  );
}
