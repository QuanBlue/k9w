// Self-service authenticator setup / move-to-new-device dialog (ADR 0024).
// Used by Profile > Security (Authenticator) and Profile > Telegram ("Set up authenticator").
// Reuses auth/qr.ts (loaded dynamically), CodeInput and withStepUp.
// Secret and pending token live only in component memory and are dropped on close/cleanup.

import { createSignal, onCleanup, onMount, Show, type JSX } from "solid-js";
import { ApiError, beginTotpChange, errorText, finishTotpChange } from "../../api";
import { Modal } from "../../components/Dialogs";
import { Hints } from "../../components/MenuBox";
import { CODE_LENGTH, CodeInput } from "../CodeInput";
import { withStepUp } from "../stepup";

function groupSecret(s: string): string {
  return s.replace(/\s+/g, "").replace(/(.{4})/g, "$1 ").trim();
}

export interface TotpSetupDialogProps {
  /** True when replacing an existing authenticator (Move to a new device); false when adding one. */
  replacing: boolean;
  onDone: (replaced: boolean) => void;
  onCancel: () => void;
}

export default function TotpSetupDialog(props: TotpSetupDialogProps): JSX.Element {
  let codeInput: HTMLInputElement | undefined;
  let retryBtn: HTMLButtonElement | undefined;
  const [secret, setSecret] = createSignal<string | null>(null);
  const [pending, setPending] = createSignal<string | null>(null);
  const [qr, setQr] = createSignal<{ path: string; size: number } | null>(null);
  const [code, setCode] = createSignal("");
  const [err, setErr] = createSignal("");
  const [expired, setExpired] = createSignal(false);
  const [loading, setLoading] = createSignal(true);
  const [busy, setBusy] = createSignal(false);
  const [copied, setCopied] = createSignal("");
  let alive = true;
  let copyTimer: ReturnType<typeof setTimeout> | undefined;

  function dropSecrets() {
    setSecret(null);
    setPending(null);
    setQr(null);
    setCode("");
  }

  onCleanup(() => {
    alive = false;
    clearTimeout(copyTimer);
    dropSecrets();
  });

  const actionLabel = () => (props.replacing ? "Move authenticator to a new device" : "Set up authenticator app");
  const title = () => (props.replacing ? "Move authenticator to a new device" : "Set up authenticator app");

  async function start() {
    dropSecrets();
    setExpired(false);
    setErr("");
    setLoading(true);
    try {
      const [res, qrMod] = await Promise.all([withStepUp(() => beginTotpChange(), actionLabel()), import("../qr")]);
      if (!alive) return;
      const encoded = qrMod.encodeQr(res.otpauthUrl);
      setSecret(res.secret);
      setPending(res.pending);
      setQr({ path: qrMod.qrPath(encoded), size: encoded.size + 8 });
      queueMicrotask(() => alive && codeInput?.focus?.({ preventScroll: true }));
    } catch (ex) {
      if (!alive) return;
      if (ex instanceof ApiError && ex.code === "stepup_required") {
        // User cancelled step-up before setup began: close cleanly.
        close();
        return;
      }
      if (ex instanceof ApiError && ex.status === 401 && ex.code === "unauthenticated") {
        close();
        return;
      }
      setErr(errorText(ex));
      queueMicrotask(() => alive && retryBtn?.focus?.({ preventScroll: true }));
    } finally {
      if (alive) setLoading(false);
    }
  }

  onMount(() => {
    void start();
  });

  function close() {
    dropSecrets();
    props.onCancel();
  }

  async function copySecret() {
    const s = secret();
    if (!s) return;
    try {
      await navigator.clipboard.writeText(s.replace(/\s+/g, ""));
      if (!alive) return;
      setCopied("Copied.");
    } catch {
      if (!alive) return;
      setCopied("Select the secret and press Ctrl-c.");
    }
    clearTimeout(copyTimer);
    copyTimer = setTimeout(() => alive && setCopied(""), 4000);
  }

  async function submit(e?: Event) {
    e?.preventDefault();
    if (busy() || loading()) return;
    const p = pending();
    if (!p) return;
    let v = code();
    if (v.length !== CODE_LENGTH) {
      setErr("Enter the 6-digit code shown by your authenticator app.");
      codeInput?.focus?.();
      return;
    }
    setBusy(true);
    setErr("");
    try {
      await withStepUp(() => finishTotpChange(p, v, props.replacing), actionLabel());
      v = "";
      if (!alive) return;
      dropSecrets();
      props.onDone(props.replacing);
    } catch (ex) {
      v = "";
      if (!alive) return;
      setCode("");
      if (ex instanceof ApiError && ex.status === 401 && ex.code === "unauthenticated") {
        // Fifth failed attempt ended the session; finishTotpChange already reported session loss.
        close();
        return;
      }
      if (ex instanceof ApiError && ex.code === "pending_expired") {
        dropSecrets();
        setExpired(true);
        setErr("This setup expired or was already used. Start again to scan a new QR code.");
        queueMicrotask(() => alive && retryBtn?.focus?.({ preventScroll: true }));
        return;
      }
      if (ex instanceof ApiError && ex.code === "invalid_credentials") {
        // Wrong code: keep the QR code and pending token so the user can retry.
        setErr("That code is not valid. Check the code and your device's clock, then try again.");
        queueMicrotask(() => alive && codeInput?.focus?.());
        return;
      }
      if (ex instanceof ApiError && ex.code === "stepup_required") {
        // Cancelled step-up: keep the scanned QR code and pending token.
        setErr("Confirming requires a recent two-factor verification. Try again.");
        queueMicrotask(() => alive && codeInput?.focus?.());
        return;
      }
      setErr(errorText(ex));
      queueMicrotask(() => alive && codeInput?.focus?.());
    } finally {
      if (alive) setBusy(false);
    }
  }

  return (
    <Modal title={title()} onCancel={close} class="dialog-totp" foot={<Hints items={[["tab", "next"], ["enter", "confirm"], ["esc", "cancel"]]} />}>
      <div class="auth-form acct-form totp-setup">
        <p class="acct-hint">
          {props.replacing
            ? "Scan this QR code with your new authenticator app (or enter the secret), then type the 6-digit code it shows. Once confirmed, your old authenticator stops working, your other sessions end and any open Telegram verification window is cleared. Your recovery codes stay unchanged."
            : "Scan this QR code with your authenticator app (or enter the secret), then type the 6-digit code it shows. Your passkeys, sessions and recovery codes stay unchanged."}
        </p>

        <Show when={!expired() && (loading() || secret())}>
          <div class="enroll">
            <div class="qr-box">
              <Show when={qr()} fallback={<div class="qr-wait">{loading() ? "Generating…" : ""}</div>}>
                {(q) => (
                  <svg
                    class="qr"
                    viewBox={`0 0 ${q().size} ${q().size}`}
                    role="img"
                    aria-label="QR code with the TOTP secret for your authenticator app"
                    shape-rendering="crispEdges"
                  >
                    <rect class="qr-light" width={q().size} height={q().size} />
                    <path class="qr-dark" d={q().path} />
                  </svg>
                )}
              </Show>
            </div>
            <form class="auth-form" onSubmit={(e) => void submit(e)}>
              <span class="lbl">Secret</span>
              <code class="secret" aria-label="TOTP secret, to type into your app if you cannot scan">
                {secret() ? groupSecret(secret()!) : "…"}
              </code>
              <div class="secret-row">
                <button type="button" class="link" disabled={!secret()} onClick={() => void copySecret()}>
                  Copy secret
                </button>
                <span class="auth-notice" role="status">
                  {copied()}
                </span>
              </div>
              <label for="totp-change-code">Code from your app</label>
              <CodeInput
                ref={(el) => (codeInput = el)}
                id="totp-change-code"
                value={code()}
                onValue={(v) => {
                  setCode(v);
                  setErr("");
                  if (v.length === CODE_LENGTH) void submit();
                }}
                onShort={() => setErr("Enter the 6-digit code.")}
                invalid={!!err()}
                busy={busy()}
                disabled={!secret()}
              />
              <Show when={err()}>
                <div class="auth-err" role="alert">
                  {err()}
                </div>
              </Show>
              <div class="row">
                <button type="submit" class="btn btn-save" disabled={busy() || !secret() || code().length !== CODE_LENGTH}>
                  {busy() ? "<Confirming…>" : "<Confirm>"}
                </button>
                <button type="button" class="btn btn-dim" disabled={busy()} onClick={close}>
                  &lt;Cancel&gt;
                </button>
              </div>
            </form>
          </div>
        </Show>

        <Show when={!loading() && !secret()}>
          <Show when={err()}>
            <div class="auth-err" role="alert">
              {err()}
            </div>
          </Show>
          <div class="row">
            <button ref={retryBtn} type="button" class="btn btn-save" onClick={() => void start()}>
              {expired() ? "<Start again>" : "<Try again>"}
            </button>
            <button type="button" class="btn btn-dim" onClick={close}>
              &lt;Cancel&gt;
            </button>
          </div>
        </Show>
      </div>
    </Modal>
  );
}
