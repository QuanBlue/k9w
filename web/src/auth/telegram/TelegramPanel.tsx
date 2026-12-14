// Chat apps panel (Profile > Chat apps, opened directly via :telegram): pair or unpair the
// signed-in account with personal Telegram and Mattermost-compatible accounts for private Secret
// viewing, security messages, and the private-chat assistant (ADR 0021, ADR 0026).

import { createEffect, createSignal, lazy, Match, onCleanup, onMount, Show, Suspense, Switch, type JSX } from "solid-js";
import {
  ApiError,
  cancelTelegramPairCode,
  confirmMattermostPairing,
  confirmTelegramPairing,
  createTelegramPairCode,
  errorText,
  getTelegramPairing,
  setTelegramNotices,
  testTelegramNotice,
  unpairMattermost,
  unpairTelegram,
  type TelegramPairingStatus,
} from "../../api";
import { chunkText, orElse } from "../../components/ChunkFailed";
import { ConfirmDialog } from "../../components/Dialogs";
import { formatLocaleDateTime } from "../../timezone";
import type { FlashLevel } from "../../views/env";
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
  /** The toast: results of actions go there. Without it they show in the panel. */
  onFlash?: (msg: string, level?: FlashLevel) => void;
  autoFocus?: boolean;
}

const POLL_MS = 2000;

export default function TelegramPanel(props: TelegramPanelProps): JSX.Element {
  const [status, setStatus] = createSignal<TelegramPairingStatus | null>(null);
  const [code, setCode] = createSignal("");
  const [copied, setCopied] = createSignal(false);
  const [copiedMm, setCopiedMm] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [confirmUnpair, setConfirmUnpair] = createSignal(false);
  const [confirmUnpairMm, setConfirmUnpairMm] = createSignal(false);
  const [settingUpTotp, setSettingUpTotp] = createSignal(false);
  const [note, setNote] = createSignal("");
  const [err, setErr] = createSignal("");
  let body!: HTMLDivElement;
  let alive = true;
  onCleanup(() => (alive = false));

  /** The one-shot result of an action: the toast, or the panel's line without one. */
  function say(text: string, level: FlashLevel = "ok") {
    if (props.onFlash) return props.onFlash(text, level);
    if (level === "err") setErr(text);
    else setNote(text);
  }

  const needsPairing = (s: TelegramPairingStatus) =>
    !s.paired || (s.mattermost !== undefined && !s.mattermost.paired) || ((s.mmBots?.length ?? 0) > 0 && !s.mattermost?.paired);

  async function load(background = false) {
    try {
      const s = await getTelegramPairing({ background });
      if (!alive) return;
      setStatus(s);
      if (!needsPairing(s) || !s.pending || s.pending.claimed) setCode("");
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

  // Poll quietly while this panel is mounted and waiting for /pair <code> or pair <code>.
  createEffect(() => {
    const s = status();
    if (!s || !needsPairing(s) || !s.pending || s.pending.claimed) return;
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
      if (alive && !(quietStepUp && e instanceof ApiError && e.code === "stepup_required")) say(errorText(e), "err");
    } finally {
      if (alive) setBusy(false);
    }
  }

  function generateCode() {
    setCopied(false);
    setCopiedMm(false);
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

  async function copyMmCode() {
    try {
      await navigator.clipboard.writeText(`pair ${code()}`);
      setCopiedMm(true);
    } catch {
      setCopiedMm(false);
    }
  }

  function cancelPending() {
    return run(async () => {
      await cancelTelegramPairCode();
      if (!alive) return;
      setCode("");
      say("Pairing cancelled", "info");
      await load(false);
    });
  }

  function confirmClaim(tgUserId: number) {
    return run(async () => {
      await withStepUp(() => confirmTelegramPairing(tgUserId));
      if (!alive) return;
      setCode("");
      say("Telegram account paired");
      await load(false);
    }, true);
  }

  function confirmMmClaim(mmUserId: string) {
    return run(async () => {
      await withStepUp(() => confirmMattermostPairing(mmUserId));
      if (!alive) return;
      setCode("");
      say("Mattermost-compatible account paired");
      await load(false);
    }, true);
  }

  function doUnpair() {
    setConfirmUnpair(false);
    return run(async () => {
      await unpairTelegram();
      if (!alive) return;
      setCode("");
      say("Telegram account unpaired");
      await load(false);
    });
  }

  function doUnpairMm() {
    setConfirmUnpairMm(false);
    return run(async () => {
      await withStepUp(() => unpairMattermost());
      if (!alive) return;
      setCode("");
      say("Mattermost-compatible account unpaired");
      await load(false);
    }, true);
  }

  function switchNotices(on: boolean) {
    return run(async () => {
      const n = await withStepUp(() => setTelegramNotices(on));
      if (!alive) return;
      setStatus((s) => (s ? { ...s, notices: n } : s));
      say(on ? "Security messages are on" : "Security messages are off");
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
      if (alive) say("Test message sent: look at your private chat with the bot");
    });
  }

  const hasTgBots = () => (status()?.bots?.length ?? 0) > 0;
  const hasMmBots = () => (status()?.mmBots?.length ?? 0) > 0;
  const mmOnly = () => !hasTgBots() && hasMmBots();

  const botHint = () => {
    const bots = status()?.bots ?? [];
    if (bots.length === 0) return "the k9w Telegram bot";
    return bots.map((b) => `@${b}`).join(" or ");
  };

  const mmBotHint = () => {
    const bots = status()?.mmBots ?? [];
    if (bots.length === 0) return "the Mattermost-compatible bot";
    return bots.map((b) => `@${b}`).join(" or ");
  };

  const pending = () => status()?.pending;
  const pairing = () => status()?.pairing;
  const mm = () => status()?.mattermost;
  const mmPaired = () => Boolean(mm()?.paired);
  const isMmClaim = () => Boolean(pending()?.claimed && (pending()?.channel === "mattermost" || Boolean(pending()?.mmUserId)));
  const isTgClaim = () => Boolean(pending()?.claimed && !isMmClaim());

  return (
    <>
      <div ref={body} id="profile-telegram" class="tgpair auth-form acct-form" tabindex="-1">
        <p class="acct-hint">
          Pair your personal Telegram or Mattermost-compatible account to open one-time Secret links and ask private questions as your own k9w identity.
        </p>

        <Show when={!status() && !err()}>
          <p class="acct-hint" role="status">
            Loading…
          </p>
        </Show>

        <Show when={status() && !status()!.available && !mmPaired()}>
          <p class="acct-hint acct-bad">Telegram pairing is not available on this server.</p>
        </Show>

        <Show when={status()?.available && !status()!.totpEnabled}>
          <div class="tgpair-box" data-state="no-totp">
            <p class="acct-hint acct-bad">
              Your account does not have an authenticator app set up yet. Set one up before verifying in private chat.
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

        <Show when={status()?.available}>
          <h3 class="tgpair-heading">Telegram</h3>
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

        <Show when={status()?.available && (status()!.paired || mmPaired()) && status()!.notices}>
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
        <Show when={status()?.available && !status()!.paired && isTgClaim()}>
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

        {/* Unpaired, waiting for /pair CODE in Telegram or pair CODE in Mattermost-compatible DM */}
        <Show when={status()?.available && needsPairing(status()!) && pending() && !pending()!.claimed}>
          <div class="tgpair-box" data-state="waiting">
            <Show
              when={code()}
              fallback={
                <p class="acct-hint">
                  A pairing code is active until {formatLocaleDateTime(pending()!.expiresAt)}. Send <code>/pair &lt;code&gt;</code> in a private chat with{" "}
                  {botHint()}, or <code>pair &lt;code&gt;</code> in a direct message to {mmBotHint()}, or generate a new code.
                </p>
              }
            >
              <Show when={!status()!.paired && !mmOnly()}>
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
              <p class="acct-hint">
                {status()!.paired || mmOnly() ? (
                  <>
                    In a direct message to <b>{mmBotHint()}</b>, send:
                  </>
                ) : (
                  <>
                    Or in a direct message to <b>{mmBotHint()}</b>, send:
                  </>
                )}
              </p>
              <div class="tgpair-code-row">
                <code class="tgpair-code" data-mm-code>pair {code()}</code>
                <button type="button" class="btn" data-act="copy-mm" onClick={() => void copyMmCode()}>
                  {copiedMm() ? "<Copied DM>" : "<Copy DM>"}
                </button>
              </div>
            </Show>
            <p class="acct-hint" role="status">
              {status()!.paired || mmOnly() ? "Waiting for Mattermost-compatible pairing…" : "Waiting for Telegram confirmation…"} (expires{" "}
              {formatLocaleDateTime(pending()!.expiresAt)})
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
        <Show when={status()?.available && !status()!.paired && !pending() && !mmOnly()}>
          <div class="tgpair-box" data-state="unpaired">
            <p class="acct-hint">
              Not paired yet. Generate a one-time code (valid for 10 minutes), send <code>/pair &lt;code&gt;</code> to {botHint()} in Telegram or{" "}
              <code>pair &lt;code&gt;</code> in a direct message to {mmBotHint()}, then confirm it here.
            </p>
            <div class="tgpair-actions">
              <button type="button" class="btn btn-primary" disabled={busy()} onClick={() => void generateCode()}>
                &lt;Generate pairing code&gt;
              </button>
            </div>
          </div>
        </Show>

        {/* Mattermost-compatible pairing state */}
        <Show when={status() && (status()!.available || mmPaired())}>
          <div data-channel="mattermost">
            <h3 class="tgpair-heading">Mattermost-compatible</h3>
            <Switch>
              <Match when={mmPaired()}>
                <div class="tgpair-box" data-state="mm-paired">
                  <dl class="tgpair-dl">
                    <dt>Username:</dt>
                    <dd>{mm()?.username ? `@${mm()!.username}` : "—"}</dd>
                    <Show when={mm()?.userId}>
                      <dt>User ID:</dt>
                      <dd>{mm()!.userId}</dd>
                    </Show>
                    <Show when={mm()?.pairedAt}>
                      <dt>Paired:</dt>
                      <dd>{formatLocaleDateTime(mm()!.pairedAt!)}</dd>
                    </Show>
                  </dl>
                  <div class="tgpair-actions">
                    <button
                      type="button"
                      class="btn btn-danger"
                      data-act="unpair-mm"
                      aria-label="Unpair Mattermost-compatible"
                      disabled={busy()}
                      onClick={() => setConfirmUnpairMm(true)}
                    >
                      &lt;Unpair&gt;
                    </button>
                  </div>
                </div>
              </Match>
              <Match when={status()!.available && isMmClaim()}>
                <div class="tgpair-box" data-state="mm-claimed">
                  <p class="acct-hint">
                    A Mattermost-compatible account entered your pairing code. Confirm only if this is your own account:
                  </p>
                  <dl class="tgpair-dl">
                    <dt>Username:</dt>
                    <dd>{pending()!.mmUsername ? `@${pending()!.mmUsername}` : "—"}</dd>
                    <dt>User ID:</dt>
                    <dd>{pending()!.mmUserId}</dd>
                  </dl>
                  <div class="tgpair-actions">
                    <button
                      type="button"
                      class="btn btn-primary"
                      data-act="confirm-mm"
                      disabled={busy()}
                      onClick={() => void confirmMmClaim(pending()!.mmUserId!)}
                    >
                      &lt;Confirm pairing&gt;
                    </button>
                    <button type="button" class="btn btn-dim" data-act="cancel-mm" disabled={busy()} onClick={() => void cancelPending()}>
                      &lt;Cancel&gt;
                    </button>
                  </div>
                </div>
              </Match>
              <Match when={true}>
                <div class="tgpair-box" data-state="mm-unpaired">
                  <p class="acct-hint">
                    Not paired yet. Send <code>pair &lt;code&gt;</code> in a direct message to {mmBotHint()}
                    {status()!.paired || mmOnly() ? "." : " using the pairing code above."}
                  </p>
                  <Show when={(status()!.paired || mmOnly()) && !pending()}>
                    <div class="tgpair-actions">
                      <button type="button" class="btn btn-primary" data-act="gen-mm-code" disabled={busy()} onClick={() => void generateCode()}>
                        &lt;Generate pairing code&gt;
                      </button>
                    </div>
                  </Show>
                </div>
              </Match>
            </Switch>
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
              say("Authenticator app set up");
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
      <Show when={confirmUnpairMm()}>
        <ConfirmDialog
          title="Unpair Mattermost-compatible"
          confirmLabel="Unpair"
          danger
          message={
            <p>
              Unpair <b>{mm()?.username ? `@${mm()!.username}` : "this Mattermost-compatible account"}</b>? Any active direct-message session and pending
              Secret links end at once.
            </p>
          }
          onCancel={() => setConfirmUnpairMm(false)}
          onConfirm={() => void doUnpairMm()}
        />
      </Show>
    </>
  );
}
