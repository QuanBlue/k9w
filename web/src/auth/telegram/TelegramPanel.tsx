// Chat apps panel (Profile > Chat apps, opened directly via :telegram): pair or unpair the
// signed-in account with personal Telegram and Mattermost-compatible accounts for private Secret
// viewing, security messages, and the private-chat assistant (ADR 0021, ADR 0026).

import { createEffect, createSignal, For, lazy, Match, onCleanup, onMount, Show, Suspense, Switch, type JSX } from "solid-js";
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
import { ProfileGroup, ProfileRow } from "../../views/ProfileParts";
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

function botHandle(name: string): string {
  return name.startsWith("@") ? name : `@${name}`;
}

function BotNames(props: { bots: readonly string[]; fallback: string; joiner?: string }): JSX.Element {
  const joiner = () => props.joiner ?? " or ";
  return (
    <Show when={props.bots.length > 0} fallback={<>{props.fallback}</>}>
      <For each={props.bots}>
        {(bot, i) => (
          <>
            <Show when={i() > 0}>{joiner()}</Show>
            <span class="bot-name">{botHandle(bot)}</span>
          </>
        )}
      </For>
    </Show>
  );
}

export default function TelegramPanel(props: TelegramPanelProps): JSX.Element {
  const [status, setStatus] = createSignal<TelegramPairingStatus | null>(null);
  const [code, setCode] = createSignal("");
  const [copied, setCopied] = createSignal(false);
  const [copiedTg, setCopiedTg] = createSignal(false);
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

  const needsPairing = (s: TelegramPairingStatus) => !s.paired || !s.mattermost?.paired;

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
    setCopiedTg(false);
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
      await navigator.clipboard.writeText(code());
      setCopied(true);
    } catch {
      setCopied(false);
    }
  }

  async function copyTgCommand() {
    try {
      await navigator.clipboard.writeText(`/pair ${code()}`);
      setCopiedTg(true);
    } catch {
      setCopiedTg(false);
    }
  }

  async function copyMmCommand() {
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

  const tgBots = () => status()?.bots ?? [];
  const mmBots = () => status()?.mmBots ?? [];
  const hasTgBots = () => tgBots().length > 0;
  const hasMmBots = () => mmBots().length > 0;
  const mmOnly = () => !hasTgBots() && hasMmBots();

  const pending = () => status()?.pending;
  const pairing = () => status()?.pairing;
  const mm = () => status()?.mattermost;
  const mmPaired = () => Boolean(mm()?.paired);
  const isMmClaim = () => Boolean(pending()?.claimed && (pending()?.channel === "mattermost" || Boolean(pending()?.mmUserId)));
  const isTgClaim = () => Boolean(pending()?.claimed && !isMmClaim());
  const codeActive = () => Boolean(status()?.available && needsPairing(status()!) && pending() && !pending()!.claimed);

  const tgState = () => {
    if (status()?.paired && pairing()) return "paired";
    if (isTgClaim()) return "claimed";
    return "unpaired";
  };

  const mmState = () => {
    if (mmPaired()) return "mm-paired";
    if (status()?.available && isMmClaim()) return "mm-claimed";
    return "mm-unpaired";
  };

  function noticeBots(): JSX.Element {
    const tgOn = Boolean(status()?.paired);
    const mmOn = mmPaired();
    return (
      <>
        <Show when={tgOn}>
          <Show when={hasTgBots()} fallback="the Telegram bot">
            <BotNames bots={tgBots()} fallback="" joiner=", " />
            {" (Telegram)"}
          </Show>
        </Show>
        <Show when={tgOn && mmOn}>{" and "}</Show>
        <Show when={mmOn}>
          <Show when={hasMmBots()} fallback="the Mattermost-compatible bot">
            <BotNames bots={mmBots()} fallback="" joiner=", " />
            {" (Mattermost-compatible)"}
          </Show>
        </Show>
      </>
    );
  }

  return (
    <>
      <div ref={body} id="profile-telegram" class="tgpair auth-form acct-form" tabindex="-1">
        <p class="acct-hint tgpair-intro">
          Pair your personal Telegram or Mattermost-compatible account for private Secret links, assistant chats, and security messages.
        </p>

        <Show when={!status() && !err()}>
          <p class="acct-hint" role="status">
            Loading…
          </p>
        </Show>

        <Show when={status() && !status()!.available && !status()!.paired && !mmPaired()}>
          <p class="acct-hint acct-bad">Chat app pairing is not available on this server.</p>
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

        {/* Active pairing code shown once above the app cards */}
        <Show when={codeActive()}>
          <ProfileGroup id="profile-chat-code" title="Pairing code">
            <div class="tgpair-box tgpair-pending" data-state="waiting">
              <Show
                when={code()}
                fallback={
                  <p class="acct-hint" role="status">
                    A pairing code is active until {formatLocaleDateTime(pending()!.expiresAt)}. Waiting for pairing confirmation… Generate a new code
                    to view it again.
                  </p>
                }
              >
                <div class="tgpair-code-row">
                  <code class="tgpair-code" data-pair-code>
                    {code()}
                  </code>
                  <button type="button" class="btn" data-act="copy-code" onClick={() => void copyCode()}>
                    {copied() ? "<Copied>" : "<Copy>"}
                  </button>
                </div>
                <p class="acct-hint" role="status">
                  Expires {formatLocaleDateTime(pending()!.expiresAt)} · Waiting for pairing confirmation…
                </p>
              </Show>
              <div class="tgpair-actions">
                <button type="button" class="btn" disabled={busy()} onClick={() => void generateCode()}>
                  &lt;New code&gt;
                </button>
                <button type="button" class="btn btn-dim" disabled={busy()} onClick={() => void cancelPending()}>
                  &lt;Cancel&gt;
                </button>
              </div>
            </div>
          </ProfileGroup>
        </Show>

        {/* App cards: Telegram, then Mattermost-compatible */}
        <Show when={status() && (status()!.available || status()!.paired || mmPaired())}>
          <ProfileGroup id="profile-chat-apps" title="Apps">
            <div class="tgpair-cards">
              {/* Telegram card */}
              <Show when={status()!.available || status()!.paired}>
                <div class="tgpair-box tgpair-card" data-channel="telegram" data-state={tgState()}>
                  <h3 class="tgpair-card-title">Telegram</h3>
                  <Switch>
                    <Match when={status()!.paired && pairing()}>
                      {(p) => (
                        <>
                          <dl class="tgpair-dl">
                            <dt>Status:</dt>
                            <dd>
                              <span class="set-val-on">Paired</span>
                            </dd>
                            <dt>Name:</dt>
                            <dd>{p().tgName || "—"}</dd>
                            <Show when={p().tgUsername}>
                              <dt>Handle:</dt>
                              <dd>@{p().tgUsername}</dd>
                            </Show>
                            <dt>User ID:</dt>
                            <dd>{p().tgUserId}</dd>
                            <dt>Linked:</dt>
                            <dd>{p().pairedAt ? formatLocaleDateTime(p().pairedAt!) : "—"}</dd>
                            <Show when={hasTgBots()}>
                              <dt>Bot:</dt>
                              <dd>
                                <BotNames bots={tgBots()} fallback="" joiner=", " />
                              </dd>
                            </Show>
                          </dl>
                          <div class="tgpair-actions">
                            <button
                              type="button"
                              class="btn btn-danger"
                              data-act="unpair-tg"
                              aria-label="Unpair Telegram"
                              disabled={busy()}
                              onClick={() => setConfirmUnpair(true)}
                            >
                              &lt;Unpair&gt;
                            </button>
                          </div>
                        </>
                      )}
                    </Match>
                    <Match when={status()!.available && !status()!.paired && isTgClaim()}>
                      <>
                        <p class="acct-hint">
                          A Telegram account entered your pairing code. Confirm only if this is your own Telegram account:
                        </p>
                        <dl class="tgpair-dl">
                          <dt>Status:</dt>
                          <dd>
                            <span class="tgpair-val-pending">Pending confirmation</span>
                          </dd>
                          <dt>Name:</dt>
                          <dd>{pending()!.tgName || "—"}</dd>
                          <Show when={pending()!.tgUsername}>
                            <dt>Handle:</dt>
                            <dd>@{pending()!.tgUsername}</dd>
                          </Show>
                          <dt>User ID:</dt>
                          <dd>{pending()!.tgUserId}</dd>
                        </dl>
                        <div class="tgpair-actions">
                          <button
                            type="button"
                            class="btn btn-primary"
                            data-act="confirm-tg"
                            disabled={busy()}
                            onClick={() => void confirmClaim(pending()!.tgUserId!)}
                          >
                            &lt;Confirm pairing&gt;
                          </button>
                          <button type="button" class="btn btn-dim" data-act="cancel-tg" disabled={busy()} onClick={() => void cancelPending()}>
                            &lt;Cancel&gt;
                          </button>
                        </div>
                      </>
                    </Match>
                    <Match when={true}>
                      <>
                        <dl class="tgpair-dl">
                          <dt>Status:</dt>
                          <dd>
                            <span class="dim">Not paired</span>
                          </dd>
                          <Show when={hasTgBots()}>
                            <dt>Bot:</dt>
                            <dd>
                              <BotNames bots={tgBots()} fallback="" joiner=", " />
                            </dd>
                          </Show>
                        </dl>
                        <Show when={!mmOnly()} fallback={<p class="acct-hint">No Telegram bot is configured on this server.</p>}>
                          <Show
                            when={codeActive()}
                            fallback={
                              <Show when={!pending()}>
                                <p class="acct-hint">
                                  Generate a one-time code, then send <code>/pair &lt;code&gt;</code> to{" "}
                                  <BotNames bots={tgBots()} fallback="the k9w Telegram bot" /> in Telegram.
                                </p>
                                <div class="tgpair-actions">
                                  <button
                                    type="button"
                                    class="btn btn-primary"
                                    data-act="gen-tg-code"
                                    disabled={busy()}
                                    onClick={() => void generateCode()}
                                  >
                                    &lt;Generate pairing code&gt;
                                  </button>
                                </div>
                              </Show>
                            }
                          >
                            <p class="acct-hint">
                              Send <code>/pair &lt;code&gt;</code> to <BotNames bots={tgBots()} fallback="the k9w Telegram bot" /> in Telegram, then
                              confirm here.
                            </p>
                            <Show when={code()}>
                              <div class="tgpair-actions">
                                <button type="button" class="btn" data-act="copy-tg" onClick={() => void copyTgCommand()}>
                                  {copiedTg() ? "<Copied command>" : "<Copy /pair command>"}
                                </button>
                              </div>
                            </Show>
                          </Show>
                        </Show>
                      </>
                    </Match>
                  </Switch>
                </div>
              </Show>

              {/* Mattermost-compatible card */}
              <Show when={status()!.available || mmPaired()}>
                <div class="tgpair-box tgpair-card" data-channel="mattermost" data-state={mmState()}>
                  <h3 class="tgpair-card-title">Mattermost-compatible</h3>
                  <Switch>
                    <Match when={mmPaired()}>
                      <>
                        <dl class="tgpair-dl">
                          <dt>Status:</dt>
                          <dd>
                            <span class="set-val-on">Paired</span>
                          </dd>
                          <dt>Username:</dt>
                          <dd>{mm()?.username ? `@${mm()!.username}` : "—"}</dd>
                          <Show when={mm()?.userId}>
                            <dt>User ID:</dt>
                            <dd>{mm()!.userId}</dd>
                          </Show>
                          <Show when={mm()?.pairedAt}>
                            <dt>Linked:</dt>
                            <dd>{formatLocaleDateTime(mm()!.pairedAt!)}</dd>
                          </Show>
                          <Show when={hasMmBots()}>
                            <dt>Bot:</dt>
                            <dd>
                              <BotNames bots={mmBots()} fallback="" joiner=", " />
                            </dd>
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
                      </>
                    </Match>
                    <Match when={status()!.available && isMmClaim()}>
                      <>
                        <p class="acct-hint">
                          A Mattermost-compatible account entered your pairing code. Confirm only if this is your own account:
                        </p>
                        <dl class="tgpair-dl">
                          <dt>Status:</dt>
                          <dd>
                            <span class="tgpair-val-pending">Pending confirmation</span>
                          </dd>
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
                      </>
                    </Match>
                    <Match when={true}>
                      <>
                        <dl class="tgpair-dl">
                          <dt>Status:</dt>
                          <dd>
                            <span class="dim">Not paired</span>
                          </dd>
                          <Show when={hasMmBots()}>
                            <dt>Bot:</dt>
                            <dd>
                              <BotNames bots={mmBots()} fallback="" joiner=", " />
                            </dd>
                          </Show>
                        </dl>
                        <Show
                          when={codeActive()}
                          fallback={
                            <Show when={!pending()}>
                              <p class="acct-hint">
                                Generate a one-time code, then send <code>pair &lt;code&gt;</code> in a direct message to{" "}
                                <BotNames bots={mmBots()} fallback="the Mattermost-compatible bot" />.
                              </p>
                              <div class="tgpair-actions">
                                <button
                                  type="button"
                                  class="btn btn-primary"
                                  data-act="gen-mm-code"
                                  disabled={busy()}
                                  onClick={() => void generateCode()}
                                >
                                  &lt;Generate pairing code&gt;
                                </button>
                              </div>
                            </Show>
                          }
                        >
                          <p class="acct-hint">
                            Send <code>pair &lt;code&gt;</code> in a direct message to{" "}
                            <BotNames bots={mmBots()} fallback="the Mattermost-compatible bot" />, then confirm here.
                          </p>
                          <Show when={code()}>
                            <div class="tgpair-actions">
                              <button type="button" class="btn" data-act="copy-mm" onClick={() => void copyMmCommand()}>
                                {copiedMm() ? "<Copied command>" : "<Copy pair command>"}
                              </button>
                            </div>
                          </Show>
                        </Show>
                      </>
                    </Match>
                  </Switch>
                </div>
              </Show>
            </div>
          </ProfileGroup>
        </Show>

        {/* Security messages: its own section after both app cards */}
        <Show when={status()?.available && (status()!.paired || mmPaired()) && status()!.notices}>
          {(n) => (
            <ProfileGroup id="profile-chat-security" title="Security messages">
              <div class="tgpair-notices" data-state={n().security ? "notices-on" : "notices-off"}>
                <ProfileRow
                  id="profile-chat-security-row"
                  name="Private chat alerts"
                  help="The bot writes to your private chat when someone signs in to your account from a new browser, when your password, passkeys, authenticator or recovery codes change, when sign-in is locked, and when an administrator changes your account."
                  meta={
                    <>
                      <span class="prof-val">
                        Status: <span class={n().security ? "set-val-on" : "set-val-off"}>{n().security ? "on" : "off"}</span>
                      </span>
                      <span class="acct-hint">
                        {" · Sent via "}
                        {noticeBots()}
                      </span>
                    </>
                  }
                  control={
                    <div class="prof-btn-row">
                      <button type="button" class="btn" disabled={busy()} onClick={() => void switchNotices(!n().security)}>
                        {n().security ? "<Turn off>" : "<Turn on>"}
                      </button>
                      <button type="button" class="btn" disabled={busy() || !n().available} onClick={() => void sendTest()}>
                        &lt;Send a test message&gt;
                      </button>
                    </div>
                  }
                />
                <Show when={!n().available}>
                  <p class="acct-hint acct-bad">Nothing can be sent now: {n().reason || "no chat bot is available"}.</p>
                </Show>
              </div>
            </ProfileGroup>
          )}
        </Show>

        <Show when={note()}>
          <div class="auth-notice" role="status">
            {note()}
          </div>
        </Show>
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
