// Authenticator app and Recovery codes blocks for Profile > Security (ADR 0024).
// Reuses TotpSetupDialog (qr.ts + CodeInput), RecoveryCodesDialog and withStepUp.
// Loaded lazily as its own chunk.

import { createMemo, createSignal, onCleanup, onMount, Show, type JSX } from "solid-js";
import { ApiError, errorText, removeTotp, renewRecoveryCodes } from "../../api";
import { ConfirmDialog } from "../../components/Dialogs";
import type { FlashLevel } from "../../views/env";
import { ProfileGroup, ProfileRow } from "../../views/ProfileParts";
import { RecoveryCodesDialog } from "../RecoveryCodesDialog";
import { withStepUp } from "../stepup";
import { listPasskeys, type PasskeyList } from "../webauthn";
import TotpSetupDialog from "./TotpSetupDialog";

const TOTAL_RECOVERY_CODES = 10;

export interface TotpPanelProps {
  /** Shared PasskeyList data from SecuritySection; when omitted, this panel loads it itself. */
  data?: () => PasskeyList | undefined;
  /** Shared load error from SecuritySection. */
  error?: () => string;
  /** The toast: results of actions go there. Without it they show in the block. */
  onFlash?: (msg: string, level?: FlashLevel) => void;
  /** Called after any authenticator or recovery-code change so Passkeys, Sessions and Overview refresh. */
  onChanged?: (opts: { sessionsEnded: boolean }) => void;
  /** Reports focus on Authenticator (0) or Recovery codes (1) to parent Tab pane cycling. */
  onFocusBlock?: (block: "authenticator" | "recovery") => void;
  /** Exposes imperative focus handles for Tab cycling and checklist jumps. */
  focusAuthRef?: (fn: () => void) => void;
  focusRecoveryRef?: (fn: () => void) => void;
}

export default function TotpPanel(props: TotpPanelProps): JSX.Element {
  const [ownData, setOwnData] = createSignal<PasskeyList | undefined>(undefined);
  const [ownErr, setOwnErr] = createSignal("");
  const [setupMode, setSetupMode] = createSignal<"add" | "replace" | null>(null);
  const [confirmRemove, setConfirmRemove] = createSignal(false);
  const [confirmRenew, setConfirmRenew] = createSignal(false);
  const [newCodes, setNewCodes] = createSignal<string[] | undefined>(undefined);
  const [authNote, setAuthNote] = createSignal("");
  const [authErr, setAuthErr] = createSignal("");
  const [recNote, setRecNote] = createSignal("");
  const [recErr, setRecErr] = createSignal("");
  const [busy, setBusy] = createSignal(false);

  let authPrimaryBtn: HTMLButtonElement | undefined;
  let recoveryBtn: HTMLButtonElement | undefined;
  let alive = true;
  onCleanup(() => {
    alive = false;
    setNewCodes(undefined);
  });

  /** The one-shot result of an action: the toast, or the block's line without one. */
  function say(block: "auth" | "rec", text: string, level: FlashLevel = "ok") {
    if (props.onFlash) return props.onFlash(text, level);
    if (level === "err") (block === "auth" ? setAuthErr : setRecErr)(text);
    else (block === "auth" ? setAuthNote : setRecNote)(text);
  }

  const data = () => (props.data ? props.data() : ownData());
  const loadErr = () => (props.error ? props.error() : ownErr());

  async function loadOwn() {
    try {
      const d = await listPasskeys();
      if (!alive) return;
      setOwnData(d);
      setOwnErr("");
    } catch (e) {
      if (alive) setOwnErr(errorText(e));
    }
  }

  onMount(() => {
    props.focusAuthRef?.(() => {
      if (document.querySelector("[data-modal]")) return;
      authPrimaryBtn?.scrollIntoView?.({ block: "nearest" });
      authPrimaryBtn?.focus?.({ preventScroll: true });
    });
    props.focusRecoveryRef?.(() => {
      if (document.querySelector("[data-modal]")) return;
      recoveryBtn?.scrollIntoView?.({ block: "nearest" });
      recoveryBtn?.focus?.({ preventScroll: true });
    });
    if (!props.data) void loadOwn();
  });

  const usablePasskeys = createMemo(() => (data()?.credentials ?? []).filter((c) => c.usable && !c.suspect && !c.unverified).length);

  async function afterChange(sessionsEnded: boolean) {
    if (!props.data) await loadOwn();
    props.onChanged?.({ sessionsEnded });
  }

  async function doRemove() {
    setConfirmRemove(false);
    if (busy()) return;
    setBusy(true);
    setAuthErr("");
    setAuthNote("");
    try {
      await withStepUp(() => removeTotp(), "Remove authenticator app");
      if (!alive) return;
      say("auth", "Authenticator app removed; your other sessions have ended");
      await afterChange(true);
      queueMicrotask(() => alive && authPrimaryBtn?.focus?.({ preventScroll: true }));
    } catch (e) {
      if (!alive) return;
      if (e instanceof ApiError && e.code === "stepup_required") return;
      if (e instanceof ApiError && e.status === 401 && e.code === "unauthenticated") return;
      if (e instanceof ApiError && e.code === "last_factor") {
        say("auth", e.message || "Cannot remove your only second factor; add a usable passkey first.", "err");
        return;
      }
      if (e instanceof ApiError && e.code === "totp_not_enrolled") {
        say("auth", "Authenticator app is already removed", "info");
        await afterChange(false);
        return;
      }
      say("auth", errorText(e), "err");
    } finally {
      if (alive) setBusy(false);
    }
  }

  async function doRenewCodes() {
    setConfirmRenew(false);
    if (busy()) return;
    setBusy(true);
    setRecErr("");
    setRecNote("");
    try {
      const res = await withStepUp(() => renewRecoveryCodes(), "Make new recovery codes");
      if (!alive) return;
      const codes = res.recoveryCodes ?? [];
      setNewCodes(codes);
      // The codes dialog says the old codes no longer work too; the toast stays a little longer as a warning.
      say("rec", "Generated 10 new recovery codes. Previous recovery codes no longer work.", "warn");
      await afterChange(false);
    } catch (e) {
      if (!alive) return;
      if (e instanceof ApiError && e.code === "stepup_required") return;
      if (e instanceof ApiError && e.status === 401 && e.code === "unauthenticated") return;
      say("rec", errorText(e), "err");
    } finally {
      if (alive) setBusy(false);
    }
  }

  function closeCodes() {
    setNewCodes(undefined);
    queueMicrotask(() => alive && recoveryBtn?.focus?.({ preventScroll: true }));
  }

  const recoveryMeta = () => {
    const d = data();
    if (!d) return loadErr() ? "" : "Loading…";
    const n = d.recoveryCodes;
    const base = `${n} of ${TOTAL_RECOVERY_CODES} left`;
    if (n === 0) return `${base} — make new codes so you have a backup`;
    if (n < 3) return `${base} — consider making new codes`;
    return base;
  };

  return (
    <>
      <ProfileGroup id="profile-sec-authenticator" title="Authenticator app" onFocusIn={() => props.onFocusBlock?.("authenticator")}>
        <ProfileRow
          id="profile-authenticator-row"
          name="Authenticator app (TOTP)"
          help={
            data()?.totp
              ? "Generates 6-digit codes for sign-in, step-up and Telegram private chat. Moving to a new device or removing it ends your other sessions."
              : "Set up a 6-digit authenticator app as a backup second factor and to verify in Telegram private chat. Adding one keeps your current sessions open."
          }
          meta={
            <Show when={data()} fallback={<span class="acct-hint">{loadErr() ? "" : "Loading…"}</span>}>
              {(d) => (
                <>
                  <span class="prof-val">{d().totp ? "Set up" : "Not set up"}</span>
                  <Show when={d().totp && usablePasskeys() === 0}>
                    <span class="acct-hint"> · Add a passkey that works at this address before removing it.</span>
                  </Show>
                </>
              )}
            </Show>
          }
          control={
            <Show
              when={data()?.totp}
              fallback={
                <button
                  ref={(el) => (authPrimaryBtn = el)}
                  type="button"
                  class="btn"
                  disabled={busy() || !data()}
                  onClick={() => {
                    setAuthErr("");
                    setAuthNote("");
                    setSetupMode("add");
                  }}
                >
                  &lt;Set up&gt;
                </button>
              }
            >
              <div class="prof-btn-row">
                <button
                  ref={(el) => (authPrimaryBtn = el)}
                  type="button"
                  class="btn"
                  disabled={busy()}
                  onClick={() => {
                    setAuthErr("");
                    setAuthNote("");
                    setSetupMode("replace");
                  }}
                >
                  &lt;Move to a new device&gt;
                </button>
                <button
                  type="button"
                  class="btn btn-danger"
                  disabled={busy()}
                  onClick={() => {
                    setAuthErr("");
                    setAuthNote("");
                    setConfirmRemove(true);
                  }}
                >
                  &lt;Remove&gt;
                </button>
              </div>
            </Show>
          }
        />
        <Show when={authNote()}>
          <div class="auth-notice" role="status">
            {authNote()}
          </div>
        </Show>
        <Show when={authErr() || (!props.data && loadErr())}>
          <div class="auth-err" role="alert">
            {authErr() || loadErr()}
          </div>
        </Show>
      </ProfileGroup>

      <ProfileGroup id="profile-sec-recovery" title="Recovery codes" onFocusIn={() => props.onFocusBlock?.("recovery")}>
        <ProfileRow
          id="profile-recovery-row"
          name="Backup recovery codes"
          help="Each code signs you in once if you lose your authenticator app or passkey. Recovery codes cannot confirm actions or factor changes. If you lose every second factor, ask an administrator to reset your two-factor sign-in."
          meta={
            <span class="prof-val" classList={{ "acct-bad": !!data() && data()!.recoveryCodes < 3 }}>
              {recoveryMeta()}
            </span>
          }
          control={
            <button
              ref={(el) => (recoveryBtn = el)}
              type="button"
              class="btn"
              disabled={busy() || !data()}
              onClick={() => {
                setRecErr("");
                setRecNote("");
                setConfirmRenew(true);
              }}
            >
              &lt;Make new codes&gt;
            </button>
          }
        />
        <Show when={recNote()}>
          <div class="auth-notice" role="status">
            {recNote()}
          </div>
        </Show>
        <Show when={recErr()}>
          <div class="auth-err" role="alert">
            {recErr()}
          </div>
        </Show>
      </ProfileGroup>

      <Show when={setupMode()}>
        {(mode) => (
          <TotpSetupDialog
            replacing={mode() === "replace"}
            onCancel={() => {
              setSetupMode(null);
              queueMicrotask(() => alive && authPrimaryBtn?.focus?.({ preventScroll: true }));
            }}
            onDone={(replaced) => {
              setSetupMode(null);
              say("auth", replaced ? "Authenticator app moved to a new device; your other sessions have ended" : "Authenticator app set up");
              void afterChange(replaced);
              queueMicrotask(() => alive && authPrimaryBtn?.focus?.({ preventScroll: true }));
            }}
          />
        )}
      </Show>

      <Show when={confirmRemove()}>
        <ConfirmDialog
          title="Remove authenticator app"
          message={
            <p>
              Remove your authenticator app? You will need a passkey to sign in. Your other sessions end and any open Telegram verification window is cleared.
              Your recovery codes stay unchanged.
            </p>
          }
          confirmLabel="Remove"
          danger
          onCancel={() => setConfirmRemove(false)}
          onConfirm={() => void doRemove()}
        />
      </Show>

      <Show when={confirmRenew()}>
        <ConfirmDialog
          title="Make new recovery codes"
          message={
            <p>
              Generate 10 fresh recovery codes? Any unused recovery codes you saved earlier will stop working immediately. Your sessions stay open.
            </p>
          }
          confirmLabel="Make new codes"
          danger
          onCancel={() => setConfirmRenew(false)}
          onConfirm={() => void doRenewCodes()}
        />
      </Show>

      <Show when={newCodes()}>
        {(codes) => (
          <RecoveryCodesDialog
            codes={codes()}
            hint="Each code signs you in once if you lose your second factor. Your old recovery codes no longer work. They are shown only now."
            onClose={closeCodes}
          />
        )}
      </Show>
    </>
  );
}
