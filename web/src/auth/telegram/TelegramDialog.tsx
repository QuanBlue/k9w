// "Telegram" (:telegram): pair or unpair the signed-in account with a personal
// Telegram account for private Secret viewing and private-chat assistant (ADR 0021).
// Generating a pairing code and confirming a claim need a recent two-factor step-up.

import { createEffect, createSignal, onCleanup, onMount, Show, type JSX } from "solid-js";
import {
  ApiError,
  cancelTelegramPairCode,
  confirmTelegramPairing,
  createTelegramPairCode,
  errorText,
  getTelegramPairing,
  unpairTelegram,
  type TelegramPairingStatus,
} from "../../api";
import { ConfirmDialog, Modal } from "../../components/Dialogs";
import { Hints } from "../../components/MenuBox";
import { formatLocaleDateTime } from "../../timezone";
import { withStepUp } from "../stepup";
import "./telegram.css";

export interface TelegramDialogProps {
  onClose: () => void;
  onFlash?: (msg: string) => void;
}

const POLL_MS = 2000;

export default function TelegramDialog(props: TelegramDialogProps): JSX.Element {
  const [status, setStatus] = createSignal<TelegramPairingStatus | null>(null);
  const [code, setCode] = createSignal("");
  const [copied, setCopied] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [confirmUnpair, setConfirmUnpair] = createSignal(false);
  const [note, setNote] = createSignal("");
  const [err, setErr] = createSignal("");
  let body!: HTMLDivElement;
  let alive = true;
  onCleanup(() => (alive = false));

  async function load(background = false) {
    try {
      const s = await getTelegramPairing({ background });
      if (!alive) return;
      setStatus(s);
      if (s.paired || !s.pending || s.pending.claimed) setCode("");
      if (!background) setErr("");
    } catch (e) {
      if (!alive) return;
      if (!background) setErr(errorText(e));
    }
  }

  onMount(() => {
    body.focus({ preventScroll: true });
    void load(false);
  });

  // Poll quietly while waiting for the user to send /pair <code> in Telegram.
  createEffect(() => {
    const s = status();
    if (!s || s.paired || !s.pending || s.pending.claimed) return;
    const t = setInterval(() => void load(true), POLL_MS);
    onCleanup(() => clearInterval(t));
  });

  async function run(fn: () => Promise<void>, quietStepUp = false) {
    if (busy()) return;
    setBusy(true);
    setErr("");
    setNote("");
    try {
      await fn();
    } catch (e) {
      if (alive && !(quietStepUp && e instanceof ApiError && e.code === "stepup_required")) setErr(errorText(e));
    } finally {
      if (alive) setBusy(false);
    }
  }

  function generateCode() {
    setCopied(false);
    return run(async () => {
      const res = await withStepUp(() => createTelegramPairCode());
      if (!alive) return;
      setCode(res.code);
      await load(true);
    }, true);
  }

  async function copyCode() {
    try {
      await navigator.clipboard.writeText(`/pair ${code()}`);
      setCopied(true);
    } catch {
      setCopied(false);
    }
  }

  function cancelPending() {
    return run(async () => {
      await cancelTelegramPairCode();
      if (!alive) return;
      setCode("");
      setNote("Pairing cancelled.");
      await load(false);
    });
  }

  function confirmClaim(tgUserId: number) {
    return run(async () => {
      await withStepUp(() => confirmTelegramPairing(tgUserId));
      if (!alive) return;
      setCode("");
      setNote("Telegram account paired.");
      props.onFlash?.("Telegram account paired");
      await load(false);
    }, true);
  }

  function doUnpair() {
    setConfirmUnpair(false);
    return run(async () => {
      await unpairTelegram();
      if (!alive) return;
      setCode("");
      setNote("Telegram account unpaired.");
      props.onFlash?.("Telegram account unpaired");
      await load(false);
    });
  }

  const botHint = () => {
    const bots = status()?.bots ?? [];
    if (bots.length === 0) return "the k9w Telegram bot";
    return bots.map((b) => `@${b}`).join(" or ");
  };

  const pending = () => status()?.pending;
  const pairing = () => status()?.pairing;

  return (
    <>
      <Modal title="Telegram pairing" class="dialog-telegram" onCancel={props.onClose} noFoot>
        <div ref={body} class="tgpair auth-form acct-form" tabindex="-1">
          <p class="acct-hint">
            Pair your personal Telegram account to open one-time Secret links and ask private questions as your own k9w identity.
          </p>

          <Show when={!status() && !err()}>
            <p class="acct-hint" role="status">
              Loading…
            </p>
          </Show>

          <Show when={status() && !status()!.available}>
            <p class="acct-hint acct-bad">Telegram pairing is not available on this server.</p>
          </Show>

          <Show when={status()?.available && !status()!.totpEnabled}>
            <p class="acct-hint acct-bad">
              Your account does not have an authenticator app (TOTP) set up. Enroll TOTP before verifying in Telegram private chat.
            </p>
          </Show>

          {/* Paired state */}
          <Show when={status()?.available && status()!.paired && pairing()}>
            {(p) => (
              <div class="tgpair-box" data-state="paired">
                <dl class="tgpair-dl">
                  <dt>Telegram name:</dt>
                  <dd>{p().tgName || "—"}</dd>
                  <Show when={p().tgUsername}>
                    <dt>Handle:</dt>
                    <dd>@{p().tgUsername}</dd>
                  </Show>
                  <dt>Telegram ID:</dt>
                  <dd>{p().tgUserId}</dd>
                  <dt>Paired:</dt>
                  <dd>{formatLocaleDateTime(p().pairedAt)}</dd>
                </dl>
                <div class="tgpair-actions">
                  <button type="button" class="btn btn-danger" disabled={busy()} onClick={() => setConfirmUnpair(true)}>
                    &lt;Unpair&gt;
                  </button>
                </div>
              </div>
            )}
          </Show>

          {/* Unpaired, claimed in Telegram -> confirm showing name and numeric ID */}
          <Show when={status()?.available && !status()!.paired && pending()?.claimed}>
            <div class="tgpair-box" data-state="claimed">
              <p class="acct-hint">
                A Telegram account entered your pairing code. Confirm only if this is your own Telegram account:
              </p>
              <dl class="tgpair-dl">
                <dt>Telegram name:</dt>
                <dd>{pending()!.tgName || "—"}</dd>
                <Show when={pending()!.tgUsername}>
                  <dt>Handle:</dt>
                  <dd>@{pending()!.tgUsername}</dd>
                </Show>
                <dt>Telegram ID:</dt>
                <dd>{pending()!.tgUserId}</dd>
              </dl>
              <div class="tgpair-actions">
                <button
                  type="button"
                  class="btn btn-primary"
                  disabled={busy()}
                  onClick={() => void confirmClaim(pending()!.tgUserId!)}
                >
                  &lt;Confirm pairing&gt;
                </button>
                <button type="button" class="btn btn-dim" disabled={busy()} onClick={() => void cancelPending()}>
                  &lt;Cancel&gt;
                </button>
              </div>
            </div>
          </Show>

          {/* Unpaired, waiting for Telegram /pair */}
          <Show when={status()?.available && !status()!.paired && pending() && !pending()!.claimed}>
            <div class="tgpair-box" data-state="waiting">
              <Show
                when={code()}
                fallback={
                  <p class="acct-hint">
                    A pairing code is active until {formatLocaleDateTime(pending()!.expiresAt)}. Send <code>/pair &lt;code&gt;</code> in a private chat with{" "}
                    {botHint()}, or generate a new code.
                  </p>
                }
              >
                <p class="acct-hint">
                  Open a private chat with <b>{botHint()}</b> and send:
                </p>
                <div class="tgpair-code-row">
                  <code class="tgpair-code">/pair {code()}</code>
                  <button type="button" class="btn" onClick={() => void copyCode()}>
                    {copied() ? "<Copied>" : "<Copy>"}
                  </button>
                </div>
              </Show>
              <p class="acct-hint" role="status">
                Waiting for Telegram confirmation… (expires {formatLocaleDateTime(pending()!.expiresAt)})
              </p>
              <div class="tgpair-actions">
                <button type="button" class="btn" disabled={busy()} onClick={() => void generateCode()}>
                  &lt;New code&gt;
                </button>
                <button type="button" class="btn btn-dim" disabled={busy()} onClick={() => void cancelPending()}>
                  &lt;Cancel&gt;
                </button>
              </div>
            </div>
          </Show>

          {/* Unpaired, idle */}
          <Show when={status()?.available && !status()!.paired && !pending()}>
            <div class="tgpair-box" data-state="unpaired">
              <p class="acct-hint">
                Not paired yet. Generate a one-time code (valid for 10 minutes), send it to {botHint()} in a private chat, then confirm it here.
              </p>
              <div class="tgpair-actions">
                <button type="button" class="btn btn-primary" disabled={busy()} onClick={() => void generateCode()}>
                  &lt;Generate pairing code&gt;
                </button>
              </div>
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

          <div class="row tgpair-actions">
            <span class="tgpair-keys">
              <Hints items={[["esc", "close"]]} />
            </span>
            <button type="button" class="btn btn-dim" onClick={() => props.onClose()}>
              &lt;Close&gt;
            </button>
          </div>
        </div>
      </Modal>
      <Show when={confirmUnpair()}>
        <ConfirmDialog
          title="Unpair Telegram"
          confirmLabel="Unpair"
          danger
          message={
            <p>
              Unpair <b>{pairing()?.tgName || pairing()?.tgUsername || pairing()?.tgUserId}</b>? Any active private-chat session and pending Secret links end
              at once.
            </p>
          }
          onCancel={() => setConfirmUnpair(false)}
          onConfirm={() => void doUnpair()}
        />
      </Show>
    </>
  );
}
