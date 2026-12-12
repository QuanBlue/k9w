// Telegram panel (Profile > Telegram, opened directly via :telegram): pair or unpair the
// signed-in account with a personal Telegram account for private Secret viewing and private-chat
// assistant (ADR 0021). Generating a pairing code and confirming a claim need a recent step-up.

import { createEffect, createSignal, lazy, onCleanup, onMount, Show, Suspense, type JSX } from "solid-js";
import {
  ApiError,
  cancelTelegramPairCode,
  confirmTelegramPairing,
  createTelegramPairCode,
  errorText,
  getTelegramPairing,
  setTelegramNotices,
  testTelegramNotice,
  unpairTelegram,
  type TelegramPairingStatus,
} from "../../api";
import { chunkText, orElse } from "../../components/ChunkFailed";
import { ConfirmDialog } from "../../components/Dialogs";
import { formatLocaleDateTime } from "../../timezone";
import { withStepUp } from "../stepup";
import "./telegram.css";

const TotpSetupDialog = lazy(
  orElse(
    () => import("../totp/TotpSetupDialog"),
    () => (
      <p class="auth-err" role="alert">
        {chunkText("the authenticator setup dialog")}
      </p>
    ),
  ),
);

export interface TelegramPanelProps {
  onFlash?: (msg: string) => void;
  autoFocus?: boolean;
}

const POLL_MS = 2000;

export default function TelegramPanel(props: TelegramPanelProps): JSX.Element {
  const [status, setStatus] = createSignal<TelegramPairingStatus | null>(null);
  const [code, setCode] = createSignal("");
  const [copied, setCopied] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [confirmUnpair, setConfirmUnpair] = createSignal(false);
  const [settingUpTotp, setSettingUpTotp] = createSignal(false);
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
    if (props.autoFocus && !document.querySelector("[data-modal]") && !document.activeElement?.closest?.(".admin-side")) {
      body.focus({ preventScroll: true });
    }
    void load(false);
  });

  // Poll quietly while this panel is mounted and waiting for /pair <code> in Telegram.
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

  function switchNotices(on: boolean) {
    return run(async () => {
      const n = await withStepUp(() => setTelegramNotices(on));
      if (!alive) return;
      setStatus((s) => (s ? { ...s, notices: n } : s));
      setNote(on ? "Security messages are on." : "Security messages are off.");
      void load(true);
    }, true);
  }

  function sendTest() {
    return run(async () => {
      try {
        await testTelegramNotice();
      } catch (e) {
        if (e instanceof ApiError && e.code === "rate_limited") throw new Error("too many test messages: wait a minute, then try again");
        throw e;
      }
      if (alive) setNote("Test message sent: look at your private chat with the bot.");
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
      <div ref={body} id="profile-telegram" class="tgpair auth-form acct-form" tabindex="-1">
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
          <div class="tgpair-box" data-state="no-totp">
            <p class="acct-hint acct-bad">
              Your account does not have an authenticator app set up yet. Set one up before verifying in Telegram private chat.
            </p>
            <div class="tgpair-actions">
              <button
                type="button"
                class="btn btn-primary"
                disabled={busy()}
                onClick={() => {
                  setErr("");
                  setNote("");
                  setSettingUpTotp(true);
                }}
              >
                &lt;Set up authenticator&gt;
              </button>
            </div>
          </div>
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

        <Show when={status()?.available && status()!.paired && status()!.notices}>
          {(n) => (
            <div class="tgpair-box" data-state={n().security ? "notices-on" : "notices-off"}>
              <p>
                <b>
                  Security messages: <span class={n().security ? "set-val-on" : "set-val-off"}>{n().security ? "on" : "off"}</span>
                </b>
              </p>
              <p class="acct-hint">
                The bot writes to your private chat when someone signs in to your account from a new browser, when your password, passkeys,
                authenticator or recovery codes change, when sign-in is locked, and when an administrator changes your account.
              </p>
              <Show when={!n().available}>
                <p class="acct-hint acct-bad">Nothing can be sent now: {n().reason || "Telegram is not available"}.</p>
              </Show>
              <div class="tgpair-actions">
                <button type="button" class="btn" disabled={busy()} onClick={() => void switchNotices(!n().security)}>
                  {n().security ? "<Turn off>" : "<Turn on>"}
                </button>
                <button type="button" class="btn" disabled={busy() || !n().available} onClick={() => void sendTest()}>
                  &lt;Send a test message&gt;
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
      </div>
      <Show when={settingUpTotp()}>
        <Suspense fallback={<p class="acct-hint" role="status">Loading…</p>}>
          <TotpSetupDialog
            replacing={false}
            onCancel={() => setSettingUpTotp(false)}
            onDone={() => {
              setSettingUpTotp(false);
              setNote("Authenticator app set up.");
              props.onFlash?.("Authenticator app set up");
              void load(false).then(() => {
                if (alive && !document.querySelector("[data-modal]")) body?.focus?.({ preventScroll: true });
              });
            }}
          />
        </Suspense>
      </Show>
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
