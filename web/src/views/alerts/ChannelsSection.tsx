// Multi-channel delivery list (Telegram / Mattermost-compatible) inside ClusterAlertsPanel,
// mirroring Admin > AI providers card layout with Save/Discard integration.

import { createMemo, createSignal, For, Match, onCleanup, Show, Switch, useContext, type JSX } from "solid-js";
import { InfoTip } from "../../components/InfoTip";
import { Select } from "../../components/Select";
import { SourceBadge } from "../../components/SourceBadge";
import { EnvCtx } from "../env";
import {
  CHANNEL_TYPE_OPTIONS,
  channelViewAsMattermost,
  deriveMattermostWsUrl,
  formatMattermostState,
  isChannelFileManaged,
  type ChannelDraft,
  type ChannelType,
  type MattermostTestState,
} from "./mattermost";

function mmTestText(s: MattermostTestState): string {
  if (s.state === "running") return "testing Mattermost-compatible connection…";
  return s.state === "ok" ? s.text : s.error;
}
import {
  formatTokenProblem,
  noMouseFocus,
  SUPER_ADMIN_ONLY,
  tokenTestText,
  when,
} from "./shared";
import { getTelegramChats, type TelegramChatsView } from "./api";
import type { AlertsPanelStore } from "./store";
import { CHECK_MARK, helmChatIdCommand, helmChatIdKey, memberText, startGroupUrl, telegramChecklist } from "./telegram";

/** only: show just this channel; overview: show a summary table linking to each channel section. */
export function ChannelsSection(props: { store: AlertsPanelStore; only?: string; overview?: boolean }): JSX.Element {
  const v = () => props.store.view()!;
  const env = useContext(EnvCtx);
  const inCluster = () => !!env?.me?.inCluster;
  const clusterId = () => v().cluster;
  const canManage = () => props.store.canManageBot();
  const channelKeys = createMemo(
    () => props.store.channels().map((c) => c.key),
    [],
    { equals: (a, b) => a.length === b.length && a.every((x, i) => x === b[i]) },
  );

  return (
    <section class="set-group" aria-label="Channels">
      <div class="al-chans-head">
        <h3 class="set-group-title">CHANNELS ({props.store.channels().length})</h3>
        <div class="al-chans-actions">
          <button
            type="button"
            class="btn"
            data-act="test"
            disabled={!props.store.canSendTest()}
            title={!v().enabled ? "Save with Alerts on first" : !props.store.canSendTest() ? "Enable and link at least one channel first" : "Send test alert to all enabled channels"}
            onMouseDown={noMouseFocus}
            onClick={() => void props.store.doTest()}
          >
            &lt;Test all&gt;
          </button>
          <button
            type="button"
            class="btn"
            data-act="refresh"
            title="Refresh channel status and delivery log"
            onMouseDown={noMouseFocus}
            onClick={() => void props.store.load(false).then(() => props.store.flash("alerts refreshed"))}
          >
            &lt;Refresh&gt;
          </button>
        </div>
      </div>

      <Show when={!canManage()}>
        <p class="set-note">{SUPER_ADMIN_ONLY}</p>
      </Show>

      <Show
        when={channelKeys().length > 0}
        fallback={<p class="set-note">No alert channels configured. Add a Telegram or Mattermost-compatible channel below.</p>}
      >
        <Show
          when={!props.overview}
          fallback={
            <table class="al-table al-ch-overview" aria-label="Channels overview">
              <thead>
                <tr>
                  <th scope="col">Channel</th>
                  <th scope="col">Type</th>
                  <th scope="col">Status</th>
                  <th scope="col">Target</th>
                  <th scope="col">Action</th>
                </tr>
              </thead>
              <tbody>
                <For each={props.store.channels()}>
                  {(ch) => {
                    const saved = () => props.store.savedChannelFor(ch);
                    const target = () => {
                      if (ch.type === "telegram") {
                        const title = saved()?.chatTitle;
                        if (title) return title;
                        if (ch.chatId.trim()) return ch.chatId.trim();
                        return "not linked";
                      }
                      const url = ch.apiUrl.trim() || saved()?.apiUrl || "";
                      const cid = ch.channelId.trim() || saved()?.channelId || "";
                      return url && cid ? `${url} · ${cid}` : url || cid || "not configured";
                    };
                    const open = () => props.store.setSection(`channel:${ch.key}`);
                    return (
                      <tr data-channel-overview={ch.key} onClick={open}>
                        <td>{ch.name.trim() || ch.id || "(unnamed)"}</td>
                        <td>{ch.type === "mattermost" ? "Mattermost-compatible" : "Telegram"}</td>
                        <td>
                          <span class={ch.enabled ? "al-ch-status-on" : "al-ch-status-off"}>{ch.enabled ? "on" : "off"}</span>
                        </td>
                        <td>{target()}</td>
                        <td>
                          <button
                            type="button"
                            class="btn"
                            onMouseDown={noMouseFocus}
                            onClick={(e) => {
                              e.stopPropagation();
                              open();
                            }}
                          >
                            &lt;Open&gt;
                          </button>
                        </td>
                      </tr>
                    );
                  }}
                </For>
              </tbody>
            </table>
          }
        >
        <For each={props.only ? channelKeys().filter((k) => k === props.only) : channelKeys()}>
          {(key) => {
            const ch = () => props.store.channels().find((c) => c.key === key);
            const saved = () => {
              const cur = ch();
              return cur ? props.store.savedChannelFor(cur) : undefined;
            };
            const rowId = `channel:${key}` as const;
            const isFileManaged = () => isChannelFileManaged(saved());
            const tgTokEditable = () => {
              const s = saved();
              return canManage() && (s ? s.storable && s.tokenSource !== "file" : v().tokenStorable);
            };
            const mmTokEditable = () => {
              const s = saved();
              return canManage() && (s ? s.storable && s.tokenSource !== "file" : v().tokenStorable);
            };
            const nameFromFile = () => Boolean(saved()?.nameSource === "file");
            const mmCfgFromFile = () => Boolean(saved()?.configSource === "file");
            const mmChanFromFile = () => Boolean(saved()?.channelSource === "file");
            const tgLinkFromFile = () => Boolean(saved()?.linkSource === "file");
            const st = () => formatMattermostState(channelViewAsMattermost(saved(), v().tokenStorable), when);
            const errs = () => {
              const cur = ch();
              return cur ? props.store.channelErrors(cur) : {};
            };
            const tokTest = () => props.store.chTokenTest()[key];
            const mmTest = () => props.store.chMmTest()[key];
            const editingTok = () => Boolean(props.store.chEditingToken()[key]);
            const channelReady = () => {
              const cur = ch();
              return Boolean(cur?.id && props.store.canSendTest(cur.id));
            };
            const dirty = () => {
              const cur = ch();
              return cur ? props.store.isChannelDirty(cur) : false;
            };

            return (
              <Show when={ch()}>
                {(curCh) => (
                  <div
                    id={`al-row-${rowId}`}
                    class="al-chan"
                    classList={{
                      "set-sel": props.store.isSel(rowId),
                      "set-dirty": dirty(),
                      "al-chan-off": !curCh().enabled,
                    }}
                    data-channel={key}
                    data-channel-type={curCh().type}
                    data-channel-id={curCh().id || undefined}
                    onClick={props.store.rowClick(rowId)}
                  >
                    <Show when={(saved()?.shadowedFields?.length ?? 0) > 0}>
                      <div class="cl-warn" role="alert" data-shadowed-channel={curCh().id}>
                        Helm locks {saved()!.shadowedFields!.join(", ")}, but older console values remain stored in <code>k9w-alerts</code> and would reactivate if the Helm values are removed.{" "}
                        <Show when={canManage() && curCh().id}>
                          <button
                            type="button"
                            class="btn"
                            disabled={props.store.saving()}
                            onMouseDown={noMouseFocus}
                            onClick={() => void props.store.clearShadowedChannel(curCh().id)}
                          >
                            &lt;Clear&gt;
                          </button>
                        </Show>
                      </div>
                    </Show>
                    <div class="al-chan-head">
                      <span class="set-mark" aria-hidden="true">
                        {props.store.isSel(rowId) ? "▶" : ""}
                      </span>

                      <div class="al-ch-fld">
                        <div class="al-ch-fld-label">
                          <label for={`al-ch-name-${key}`}>Name</label>
                          <InfoTip
                            id={`al-help-name-${key}`}
                            for={`al-ch-name-${key}`}
                            label="Info for channel name"
                            text="Optional short label to identify this channel in the admin console and delivery log."
                          />
                          <Show when={nameFromFile()}>
                            <SourceBadge
                              state="locked"
                              inCluster={inCluster()}
                              localKind="file"
                              helmKey={`alerts.${curCh().type === "mattermost" ? "mattermostCompatible" : "telegram"}.clusters.${clusterId()}.name`}
                            />
                          </Show>
                        </div>
                        <input
                          id={`al-ch-name-${key}`}
                          type="text"
                          class="set-input al-ch-name"
                          aria-label="Channel name"
                          placeholder={curCh().type === "mattermost" ? "Ops channel" : "Ops group"}
                          maxLength={64}
                          autocomplete="off"
                          disabled={!canManage() || nameFromFile()}
                          value={curCh().name}
                          onFocus={() => props.store.setSelRow(rowId)}
                          onInput={(e) => props.store.updateChannel(key, { name: e.currentTarget.value })}
                          onKeyDown={props.store.inputBlurKeys}
                        />
                      </div>

                      <div class="al-ch-fld">
                        <div class="al-ch-fld-label">
                          <label for={`al-ch-type-${key}`}>Type</label>
                          <InfoTip
                            id={`al-help-type-${key}`}
                            for={`al-ch-type-${key}`}
                            label="Info for channel type"
                            text="Choose Telegram or Mattermost-compatible for this channel."
                          />
                        </div>
                        <Select
                          id={`al-ch-type-${key}`}
                          class="set-input al-ch-type"
                          aria-label="Channel type"
                          disabled={!canManage() || isFileManaged()}
                          value={curCh().type}
                          options={CHANNEL_TYPE_OPTIONS}
                          onChange={(next) => {
                            props.store.setSelRow(rowId);
                            props.store.setChannelTypeForRow(key, next as ChannelType);
                            props.store.focusList();
                          }}
                        />
                      </div>

                      <div class="al-chan-end">
                        <Show when={!curCh().id}>
                          <span class="set-edited">● new</span>
                        </Show>
                        <Show when={curCh().id && dirty()}>
                          <span class="set-edited">● edited</span>
                        </Show>
                        <Show when={saved()?.source === "file"}>
                          <SourceBadge
                            state="locked"
                            inCluster={inCluster()}
                            localKind="file"
                            helmKey={`alerts.${curCh().type === "mattermost" ? "mattermostCompatible" : "telegram"}.clusters.${clusterId()}`}
                          />
                        </Show>
                        <button
                          type="button"
                          role="checkbox"
                          aria-checked={curCh().enabled}
                          aria-label={`Enable ${curCh().name || curCh().type} channel`}
                          data-act="toggle-channel"
                          disabled={!canManage()}
                          class={`set-bool ${curCh().enabled ? "set-bool-on" : "set-bool-off"}`}
                          tabindex="-1"
                          onMouseDown={noMouseFocus}
                          onClick={() => {
                            props.store.setSelRow(rowId);
                            props.store.toggleChannelEnabled(key);
                            props.store.focusList();
                          }}
                        >
                          {curCh().enabled ? "[x] on" : "[ ] off"}
                        </button>
                        <button
                          type="button"
                          class="tool set-ico"
                          tabindex="-1"
                          data-act="test-channel"
                          disabled={!channelReady()}
                          title={
                            !v().enabled
                              ? "Save with Alerts on first"
                              : !curCh().id
                                ? "Save channel first"
                                : !channelReady()
                                  ? "Enable and link this channel first"
                                  : "Send test alert to this channel"
                          }
                          aria-label={`Send test alert to ${curCh().name || curCh().type}`}
                          onMouseDown={noMouseFocus}
                          onClick={() => {
                            props.store.setSelRow(rowId);
                            const id = curCh().id;
                            if (id) void props.store.doTest(id);
                          }}
                        >
                          ▶
                        </button>
                        <button
                          type="button"
                          class="tool set-ico set-ico-danger"
                          tabindex="-1"
                          data-act="remove-channel"
                          disabled={!canManage() || isFileManaged()}
                          title={isFileManaged() ? "Deployment file channels cannot be removed here" : "Remove channel (applied on Save)"}
                          aria-label={`Remove ${curCh().name || curCh().type} channel`}
                          onMouseDown={noMouseFocus}
                          onClick={() => {
                            props.store.setSelRow(rowId);
                            props.store.removeChannel(key);
                            props.store.focusList();
                          }}
                        >
                          ×
                        </button>
                      </div>
                    </div>

                    {/* Type-specific channel fields */}
                    <div class="al-chan-detail">
                      <Show when={curCh().type === "telegram"}>
                        <TelegramChannelFields
                          ch={curCh()}
                          saved={saved()}
                          store={props.store}
                          rowId={rowId}
                          tokenStorable={v().tokenStorable}
                          alertsEnabled={v().enabled}
                          canManage={canManage()}
                          tgTokEditable={tgTokEditable()}
                          tgLinkFromFile={tgLinkFromFile()}
                          editingTok={editingTok()}
                          tokTest={tokTest()}
                          errs={errs()}
                        />
                      </Show>

                      <Show when={curCh().type === "mattermost"}>
                        <MattermostChannelFields
                          ch={curCh()}
                          saved={saved()}
                          store={props.store}
                          rowId={rowId}
                          alertsEnabled={v().enabled}
                          canManage={canManage()}
                          mmTokEditable={mmTokEditable()}
                          mmCfgFromFile={mmCfgFromFile()}
                          mmChanFromFile={mmChanFromFile()}
                          editingTok={editingTok()}
                          mmTest={mmTest()}
                          errs={errs()}
                          stateDisplay={st()}
                        />
                      </Show>

                      {/* Only when the deployment decides it for this channel; else Limits has the cluster's switch. */}
                      <Show when={saved()?.sendResolved !== undefined}>
                        <div class="al-ch-row" data-row="sendResolved">
                          <div class="al-ch-meta">
                            <div class="set-head">
                              <span class="set-key">Resolved messages</span>
                              <SourceBadge
                                state="locked"
                                inCluster={inCluster()}
                                localKind="file"
                                helmKey={`alerts.${curCh().type === "mattermost" ? "mattermostCompatible" : "telegram"}.clusters.${clusterId()}.sendResolved`}
                              />
                            </div>
                            <div class="set-sub">
                              <span class="set-meta">wins over Resolved messages in Limits for this channel</span>
                            </div>
                          </div>
                          <div class="al-ch-ctrl">
                            <span class="set-meta">{saved()!.sendResolved ? "on" : "off"}</span>
                          </div>
                        </div>
                      </Show>
                    </div>
                  </div>
                )}
              </Show>
            );
          }}
        </For>
        </Show>
      </Show>

      <div class="al-addchan">
        <button
          type="button"
          class="btn"
          data-act="add-channel"
          disabled={!canManage()}
          title={!canManage() ? SUPER_ADMIN_ONLY : "Add another alert channel"}
          onMouseDown={noMouseFocus}
          onClick={() => props.store.addChannel("telegram")}
        >
          &lt;Add channel&gt;
        </button>
      </div>
    </section>
  );
}

function TelegramChannelFields(props: {
  ch: ChannelDraft;
  saved: ReturnType<AlertsPanelStore["savedChannelFor"]>;
  store: AlertsPanelStore;
  rowId: `channel:${string}`;
  tokenStorable: boolean;
  alertsEnabled: boolean;
  canManage: boolean;
  tgTokEditable: boolean;
  tgLinkFromFile: boolean;
  editingTok: boolean;
  tokTest: ReturnType<AlertsPanelStore["chTokenTest"]>[string];
  errs: ReturnType<AlertsPanelStore["channelErrors"]>;
}): JSX.Element {
  const key = () => props.ch.key;
  const s = () => props.saved;
  const env = useContext(EnvCtx);
  const inCluster = () => !!env?.me?.inCluster;
  const clusterId = () => props.store.view()?.cluster ?? "default";
  const prob = () => formatTokenProblem(s()?.tokenProblem);

  const receiveFromFile = () => s()?.receiveSource === "file";
  const privacyModeOn = () => props.ch.receive && s()?.canReadAllGroupMessages === false;
  const activeCode = () => {
    const c = props.store.code();
    return c && c.channel === "telegram" && c.channelId === props.ch.id && props.ch.receive ? c : null;
  };
  // Groups this bot sees and the status checklist: super-admin only (the store never asks otherwise).
  const chats = () => (props.canManage && props.ch.id ? props.store.tgChats()[props.ch.id] : undefined);
  // A typed chat ID that differs from the saved one is tested before Save (Save refuses a chat the bot is not in).
  const typedChat = () => props.ch.chatId.trim();
  const chatDirty = () => typedChat() !== "" && typedChat() !== (s()?.chatId ?? "");
  const [chatTest, setChatTest] = createSignal<{ chatId: string; view?: TelegramChatsView; error?: string; running?: boolean } | null>(null);
  const testedChat = () => {
    const t = chatTest();
    return t && t.chatId === typedChat() ? t : null;
  };
  async function testChat() {
    const id = typedChat();
    setChatTest({ chatId: id, running: true });
    try {
      const view = await getTelegramChats(clusterId(), props.ch.id, { chatId: id });
      if (typedChat() === id) setChatTest({ chatId: id, view });
    } catch (e) {
      if (typedChat() === id) setChatTest({ chatId: id, error: e instanceof Error ? e.message : String(e) });
    }
  }
  const checklist = () => {
    const t = testedChat();
    return t?.view ? telegramChecklist(s(), t.view, when) : telegramChecklist(s(), chats(), when);
  };
  const [copiedHelm, setCopiedHelm] = createSignal(false);
  let copyTimer: ReturnType<typeof setTimeout> | undefined;
  onCleanup(() => clearTimeout(copyTimer));
  function copyHelm(cmd: string) {
    const p = typeof navigator !== "undefined" ? navigator.clipboard?.writeText(cmd) : undefined;
    if (!p) return;
    void p.then(
      () => {
        setCopiedHelm(true);
        clearTimeout(copyTimer);
        copyTimer = setTimeout(() => setCopiedHelm(false), 2000);
        props.store.flash("Copied helm upgrade command.", "ok");
      },
      () => props.store.flash("Could not copy to clipboard; select the command and press Ctrl-C.", "warn"),
    );
  }
  function useChat(id: string) {
    props.store.setSelRow(props.rowId);
    props.store.updateChannel(key(), { chatId: id });
    props.store.flash(`chat ID ${id} filled in; Save to apply`);
  }

  return (
    <div class="al-ch-grid">
      <Show when={s()?.migratedTo}>
        {(to) => (
          <div class="cl-warn al-tg-moved" role="alert" data-tg-moved={props.ch.id || props.ch.key}>
            The group moved to a supergroup; new chat ID <code>{to()}</code>. Update Helm <code>{helmChatIdKey(clusterId())}</code>; until then alerts go to the old chat ID.
            <div class="al-tg-helm-line">
              <code>{helmChatIdCommand(clusterId(), to())}</code>{" "}
              <button type="button" class="btn" tabindex="-1" data-act="copy-helm-chat-id" onMouseDown={noMouseFocus} onClick={() => copyHelm(helmChatIdCommand(clusterId(), to()))}>
                {copiedHelm() ? "Copied" : "Copy"}
              </button>
            </div>
          </div>
        )}
      </Show>

      {/* Telegram Bot Token */}
      <div class="al-ch-row">
        <div class="al-ch-meta">
          <div class="set-head">
            <label class="set-key" for={`al-ch-tok-${key()}`}>
              Bot token
            </label>
            <InfoTip
              id={`al-help-tgtok-${key()}`}
              for={`al-ch-tok-${key()}`}
              label="Info for Telegram bot token"
              text="Bot API token from @BotFather. Sealed with AES-256-GCM per channel and never sent back after saving."
            />
            <SourceBadge
              state={s()?.tokenSource === "file" ? "locked" : s()?.tokenSet ? "console" : "default"}
              inCluster={inCluster()}
              localKind="file"
              label={!s()?.tokenSet && s()?.tokenSource !== "file" ? "not set" : undefined}
              helmKey={`alerts.telegram.clusters.${clusterId()}.token`}
              secretName={inCluster() ? "k9w-alerts" : undefined}
              tip={!s()?.tokenSet && s()?.tokenSource !== "file" ? "No bot token configured yet." : undefined}
            />
          </div>
          <div class="set-sub">
            <span class="set-meta">
              {s()?.botName ? `bot @${s()!.botName}` : s()?.tokenSource === "file" ? "set in deployment Secret" : s()?.tokenSet ? "saved in k9w" : "paste a token from @BotFather"}
              {s()?.lastPoll ? ` · poll ${when(s()!.lastPoll)}` : ""}
              <Show when={s()?.lastError}>
                <span class="al-bad"> · error: {s()!.lastError}</span>
              </Show>
            </span>
          </div>
          <Show when={prob()}>
            <div class="set-sub">
              <span class="set-meta al-bad">{prob()}</span>
            </div>
          </Show>
        </div>

        <div class="al-ch-ctrl">
          <Switch>
            <Match when={s()?.tokenSource === "file"}>
              <div class="al-token-row">
                <span class="al-token-masked" title="Configured in the deployment">
                  ••••••
                </span>
                <Show when={props.canManage}>
                  <button
                    type="button"
                    class="btn"
                    tabindex="-1"
                    data-act="test-token"
                    disabled={props.tokTest?.state === "running"}
                    onMouseDown={noMouseFocus}
                    onClick={() => void props.store.runChannelTokenTest(key())}
                  >
                    {props.tokTest?.state === "running" ? "Testing…" : "Test"}
                  </button>
                </Show>
              </div>
            </Match>
            <Match when={!props.tgTokEditable && s()?.tokenSet}>
              <span class="set-meta">saved (cannot edit)</span>
            </Match>
            <Match when={!props.tokenStorable && !s()?.tokenSet}>
              <span class="set-meta">Unavailable without encryption key</span>
            </Match>
            <Match when={props.ch.clearToken}>
              <div class="al-token-masked-wrap">
                <span class="set-meta al-bad">cleared on Save</span>
                <button
                  type="button"
                  class="btn"
                  tabindex="-1"
                  data-act="token-keep"
                  onMouseDown={noMouseFocus}
                  onClick={() => props.store.toggleClearChannelToken(key())}
                >
                  Keep
                </button>
              </div>
            </Match>
            <Match when={s()?.tokenSet && !props.editingTok && props.ch.token === ""}>
              <div class="al-token-masked-wrap">
                <span class="al-token-masked">••••••</span>
                <button
                  type="button"
                  class="btn"
                  tabindex="-1"
                  data-act="token-replace"
                  disabled={!props.tgTokEditable}
                  onMouseDown={noMouseFocus}
                  onClick={() => props.store.startEditChannelToken(key())}
                >
                  Replace
                </button>
                <button
                  type="button"
                  class="btn"
                  tabindex="-1"
                  data-act="token-clear"
                  disabled={!props.tgTokEditable}
                  onMouseDown={noMouseFocus}
                  onClick={() => props.store.toggleClearChannelToken(key())}
                >
                  Clear
                </button>
                <Show when={props.canManage}>
                  <button
                    type="button"
                    class="btn"
                    tabindex="-1"
                    data-act="test-token"
                    disabled={props.tokTest?.state === "running"}
                    onMouseDown={noMouseFocus}
                    onClick={() => void props.store.runChannelTokenTest(key())}
                  >
                    {props.tokTest?.state === "running" ? "Testing…" : "Test"}
                  </button>
                </Show>
              </div>
            </Match>
            <Match when={true}>
              <div class="al-token-editor">
                <div class="al-token-line">
                  <input
                    id={`al-ch-mm-tok-${key()}`}
                    type="password"
                    class="set-input al-token-in"
                    aria-label="Telegram bot token"
                    placeholder="123456:ABC-..."
                    autocomplete="off"
                    autocapitalize="off"
                    spellcheck={false}
                    disabled={!props.tgTokEditable}
                    value={props.ch.token}
                    onFocus={() => props.store.setSelRow(props.rowId)}
                    onInput={(e) => props.store.onChannelTokenInput(key(), e.currentTarget.value)}
                    onKeyDown={props.store.inputBlurKeys}
                  />
                  <button
                    type="button"
                    class="btn"
                    tabindex="-1"
                    data-act="test-token"
                    disabled={!props.tgTokEditable || props.ch.token.trim() === "" || props.tokTest?.state === "running"}
                    onMouseDown={noMouseFocus}
                    onClick={() => void props.store.runChannelTokenTest(key())}
                  >
                    {props.tokTest?.state === "running" ? "Testing…" : "Test"}
                  </button>
                  <Show when={props.editingTok}>
                    <button
                      type="button"
                      class="btn"
                      tabindex="-1"
                      data-act="token-cancel"
                      onMouseDown={noMouseFocus}
                      onClick={() => props.store.cancelEditChannelToken(key())}
                    >
                      Cancel
                    </button>
                  </Show>
                </div>
              </div>
            </Match>
          </Switch>
          <Show when={props.tokTest}>
            {(ts) => (
              <div
                class="al-token-test-state"
                classList={{ "al-token-ok": ts().state === "ok", "al-token-err": ts().state === "err" }}
                data-token-test-state={ts().state}
              >
                {tokenTestText(ts(), props.editingTok)}
              </div>
            )}
          </Show>
        </div>
      </div>

      {/* Telegram "Receive messages" (off = send-only) */}
      <div class="al-ch-row" data-row="receive">
        <div class="al-ch-meta">
          <div class="set-head">
            <label class="set-key" for={`al-ch-tg-recv-${key()}`}>
              Receive messages
            </label>
            <InfoTip
              id={`al-help-tgrecv-${key()}`}
              for={`al-ch-tg-recv-${key()}`}
              label="Info for Receive messages"
              text="On: k9w reads this bot's messages for link codes, commands, the assistant and private pairing. Telegram lets only one program read a bot, so when another k9w or project already reads it, turn this off: k9w then only sends alerts to the Chat ID and never reads the bot."
            />
            <Show when={receiveFromFile()}>
              <SourceBadge
                state="locked"
                inCluster={inCluster()}
                localKind="file"
                helmKey={`alerts.telegram.clusters.${clusterId()}.receive`}
              />
            </Show>
          </div>
          <Show when={!props.ch.receive}>
            <div class="set-sub">
              <span class="set-meta" data-send-only-note>
                send-only: needs a Chat ID; no link code, commands, assistant or pairing through this bot
              </span>
            </div>
          </Show>
        </div>
        <div class="al-ch-ctrl">
          <button
            id={`al-ch-tg-recv-${key()}`}
            type="button"
            role="checkbox"
            aria-checked={props.ch.receive}
            aria-label="Receive messages"
            aria-describedby={`al-help-tgrecv-${key()}`}
            data-act="toggle-receive"
            disabled={!props.canManage || receiveFromFile()}
            class={`set-bool ${props.ch.receive ? "set-bool-on" : "set-bool-off"}`}
            tabindex="-1"
            onMouseDown={noMouseFocus}
            onClick={() => {
              props.store.setSelRow(props.rowId);
              props.store.toggleChannelReceive(key());
            }}
          >
            {props.ch.receive ? "[x] on" : "[ ] off"}
          </button>
        </div>
      </div>

      {/* Telegram Group Link / Chat ID */}
      <div class="al-ch-row">
        <div class="al-ch-meta">
          <div class="set-head">
            <label class="set-key" for={`al-ch-tg-chat-${key()}`}>
              Group / chat
            </label>
            <InfoTip
              id={`al-help-tggroup-${key()}`}
              for={`al-ch-tg-chat-${key()}`}
              label="Info for Telegram chat ID"
              text="Optional numeric chat ID (a group or supergroup is negative, e.g. -1001234567890; Telegram Web addresses leave out the -100 of a supergroup, so pick it under Groups this bot sees). Empty: link the group with a one-time code or Add to Telegram group instead. The bot must be a member of that chat."
            />
            <SourceBadge
              state={s()?.linkSource === "file" ? "locked" : s()?.linked ? "console" : "default"}
              inCluster={inCluster()}
              localKind="file"
              label={!s()?.linked && s()?.linkSource !== "file" ? "not linked" : undefined}
              helmKey={`alerts.telegram.clusters.${clusterId()}.chatId`}
              secretName={inCluster() ? "k9w-alerts" : undefined}
              tip={!s()?.linked && s()?.linkSource !== "file" ? "Not linked to a Telegram group yet." : undefined}
            />
          </div>
          <div class="set-sub">
            <span class="set-meta">
              {s()?.linked
                ? `linked to ${s()!.chatTitle || s()!.chatId || "group"}${s()!.linkedAt ? ` · ${when(s()!.linkedAt)}` : ""}`
                : !props.ch.receive
                  ? "send-only: needs a Chat ID"
                  : !props.ch.id
                  ? "paste a chat ID, or save first to generate a link code"
                  : !props.alertsEnabled
                    ? "paste a chat ID, or enable and save cluster Alerts for a link code"
                    : "not linked to a group"}
            </span>
          </div>
        </div>

        <div class="al-ch-ctrl">
          <div class="al-token-line">
            <input
              id={`al-ch-tg-chat-${key()}`}
              type="text"
              class="set-input al-tg-chat-in"
              aria-label="Telegram chat ID"
              placeholder={props.ch.receive ? "-1001234567890 (optional)" : "-1001234567890 (required)"}
              autocomplete="off"
              autocapitalize="off"
              spellcheck={false}
              disabled={!props.canManage || props.tgLinkFromFile}
              value={props.ch.chatId}
              aria-invalid={Boolean(props.errs.chatId)}
              onFocus={() => props.store.setSelRow(props.rowId)}
              onInput={(e) => props.store.updateChannel(key(), { chatId: e.currentTarget.value })}
              onKeyDown={props.store.inputBlurKeys}
            />
            <Show when={props.canManage && !props.tgLinkFromFile}>
              <Show when={chatDirty() && props.ch.id && s()?.tokenSet}>
                <button
                  type="button"
                  class="btn"
                  tabindex="-1"
                  data-act="test-chat"
                  disabled={testedChat()?.running}
                  title="Check with Telegram that the bot is in this chat (Save refuses a chat it is not in)"
                  onMouseDown={noMouseFocus}
                  onClick={() => void testChat()}
                >
                  Test
                </button>
              </Show>
              <Show when={props.ch.receive}>
                <button
                  type="button"
                  class="btn"
                  tabindex="-1"
                  data-act="link-code"
                  disabled={!props.ch.id || !props.alertsEnabled || !s()?.tokenSet}
                  title={
                    !props.ch.id
                      ? "Save channel first"
                      : !props.alertsEnabled
                        ? "Turn Alerts on and save first"
                        : !s()?.tokenSet
                          ? "Save bot token first"
                          : "Generate one-time /link code"
                  }
                  onMouseDown={noMouseFocus}
                  onClick={() => void props.store.doLinkCode("telegram", props.ch.id)}
                >
                  {s()?.linked ? "Relink group" : "Link code"}
                </button>
              </Show>
              <Show when={s()?.linked}>
                <button
                  type="button"
                  class="btn"
                  tabindex="-1"
                  data-act="unlink"
                  onMouseDown={noMouseFocus}
                  onClick={() => props.store.askUnlink("telegram", props.ch.id, s()?.name || s()?.chatTitle)}
                >
                  Unlink
                </button>
              </Show>
            </Show>
          </div>
          <Show when={props.errs.chatId}>
            <div class="set-sub">
              <span class="set-meta al-bad">{props.errs.chatId}</span>
            </div>
          </Show>
          <Show when={activeCode()}>
            {(c) => {
              const addUrl = () => startGroupUrl(s()?.botName, c().code);
              return (
                <div class="al-code-box" data-link-code-box={props.ch.id}>
                  <Show when={addUrl()}>
                    <div>
                      <a class="btn al-tg-add" href={addUrl()} target="_blank" rel="noopener noreferrer" data-act="tg-add-group" onMouseDown={noMouseFocus}>
                        Add to Telegram group ↗
                      </a>{" "}
                      <span class="set-meta">pick the group; @{s()?.botName} joins as admin and links it</span>
                    </div>
                  </Show>
                  <div>
                    {addUrl() ? "Or send" : "Send"} <code>/link {c().code}</code> in the Telegram group (expires {when(c().expires)})
                  </div>
                </div>
              );
            }}
          </Show>
          <Show when={testedChat()?.running || testedChat()?.error}>
            <div class="set-sub" data-tg-chat-test={props.ch.id}>
              <span class={`set-meta${testedChat()?.error ? " al-bad" : ""}`}>{testedChat()?.error || `testing chat ${typedChat()}…`}</span>
            </div>
          </Show>
          <Show when={props.canManage && s()?.tokenSet && (testedChat()?.view || (s()?.linked && !chatDirty()))}>
            <div class="al-tg-check" data-tg-checklist={props.ch.id}>
              <For each={checklist()}>
                {(it, i) => (
                  <>
                    {i() > 0 ? " · " : ""}
                    <span class={`al-chk al-chk-${it.state}`} data-check={it.key} data-check-state={it.state}>
                      {CHECK_MARK[it.state]} {it.text}
                    </span>
                  </>
                )}
              </For>
            </div>
          </Show>
          <Show when={chats()}>
            {(cv) => (
              <div class="al-tg-seen" data-tg-seen={props.ch.id}>
                <div class="set-head">
                  <span class="set-meta">Groups this bot sees</span>
                  <InfoTip
                    id={`al-help-tgseen-${key()}`}
                    label="Info for groups this bot sees"
                    text="Groups and supergroups this bot got any message from lately (newest 20), with its status there. Use fills the chat ID above; Save to apply. Only super-admins see this list."
                  />
                </div>
                <Show
                  when={cv().chats.length > 0}
                  fallback={
                    <span class="set-meta" data-tg-seen-empty>
                      {cv().receive ? "none yet: add the bot to the group and send any message there" : "none: a send-only channel never reads its bot"}
                    </span>
                  }
                >
                  <For each={cv().chats}>
                    {(gc) => (
                      <div class="al-tg-seen-row" data-seen-chat={gc.id}>
                        <span class="al-tg-seen-title">{gc.title || "(no title)"}</span> <code>{gc.id}</code>
                        <span class="set-meta">
                          {" "}
                          · {gc.migratedTo ? `moved to ${gc.migratedTo}` : memberText(gc.member)}
                          {gc.lastSeen ? ` · ${when(gc.lastSeen)}` : ""}
                        </span>
                        <Show when={!props.tgLinkFromFile && !gc.migratedTo}>
                          {" "}
                          <button
                            type="button"
                            class="btn"
                            tabindex="-1"
                            data-act="use-chat"
                            disabled={props.ch.chatId.trim() === gc.id}
                            title={props.ch.chatId.trim() === gc.id ? "Already the chat ID" : "Fill the chat ID with this group (Save to apply)"}
                            onMouseDown={noMouseFocus}
                            onClick={() => useChat(gc.id)}
                          >
                            Use
                          </button>
                        </Show>
                      </div>
                    )}
                  </For>
                </Show>
              </div>
            )}
          </Show>
        </div>
      </div>

      {/* Multi-bot group help behind ⓘ + visible non-error info hint when privacy mode is on */}
      <div class="al-tg-multi-help">
        <span class="set-meta">Several bots in one group</span>
        <InfoTip
          id={`al-help-tgmulti-${key()}`}
          label="Info for several bots in one group"
          text="Several k9w bots in one Telegram group: make every k9w bot a group admin (no rights needed) or disable privacy mode in @BotFather. Then every form (/ask@bot, /ask @bot, /ask … @bot, @bot …) reaches the named bot, and an unnamed /ask … is answered only by the bot users talked to last (fresh group: one bot only). Without group admin (privacy mode on), use /ask@bot … with no space."
        />
      </div>
      <Show when={privacyModeOn()}>
        <p class="set-note al-tg-privacy-hint" role="note" data-privacy-hint={props.ch.id || props.ch.key}>
          ℹ Privacy mode is on for {s()?.botName ? `@${s()!.botName}` : "this bot"}. Make it a group admin (no rights needed) so every form (<code>/ask @{s()?.botName || "bot"} …</code>, <code>@{s()?.botName || "bot"} …</code>) works in a multi-bot group, or use <code>/ask@{s()?.botName || "bot"} …</code> with no space.
        </p>
      </Show>
    </div>
  );
}

function MattermostChannelFields(props: {
  ch: ChannelDraft;
  saved: ReturnType<AlertsPanelStore["savedChannelFor"]>;
  store: AlertsPanelStore;
  rowId: `channel:${string}`;
  alertsEnabled: boolean;
  canManage: boolean;
  mmTokEditable: boolean;
  mmCfgFromFile: boolean;
  mmChanFromFile: boolean;
  editingTok: boolean;
  mmTest: ReturnType<AlertsPanelStore["chMmTest"]>[string];
  errs: ReturnType<AlertsPanelStore["channelErrors"]>;
  stateDisplay: ReturnType<typeof formatMattermostState>;
}): JSX.Element {
  const key = () => props.ch.key;
  const s = () => props.saved;
  const env = useContext(EnvCtx);
  const inCluster = () => !!env?.me?.inCluster;
  const clusterId = () => props.store.view()?.cluster ?? "default";
  const [copiedCode, setCopiedCode] = createSignal(false);
  let copyTimer: ReturnType<typeof setTimeout> | undefined;
  onCleanup(() => clearTimeout(copyTimer));
  function copyCode(cmd: string) {
    const p = typeof navigator !== "undefined" ? navigator.clipboard?.writeText(cmd) : undefined;
    if (!p) return;
    void p.then(
      () => {
        setCopiedCode(true);
        clearTimeout(copyTimer);
        copyTimer = setTimeout(() => setCopiedCode(false), 2000);
        props.store.flash("Copied Mattermost link command.", "ok");
      },
      () => props.store.flash("Could not copy to clipboard; select the command and press Ctrl-C.", "warn"),
    );
  }
  const activeCode = () => {
    const c = props.store.code();
    return c && c.channel === "mattermost" && c.channelId === props.ch.id ? c : null;
  };
  const wsPlaceholder = () => deriveMattermostWsUrl(props.ch.apiUrl) || "wss://chat.example.com/api/v4/websocket";

  return (
    <div class="al-ch-grid">
      <Show when={s()?.configured || s()?.state}>
        <div class="al-mm-status">
          <span
            class="set-src"
            classList={{
              "set-src-web": props.stateDisplay.level === "ok",
              "al-bad": props.stateDisplay.level === "err",
            }}
            data-mm-state={s()?.state ?? "off"}
          >
            {props.stateDisplay.badge}
          </span>
          <span class="al-mm-status-text">{props.stateDisplay.detail}</span>
          <Show when={s()?.channelName || s()?.channelId}>
            <span class="al-mm-status-text">· channel #{s()?.channelName || s()?.channelId}</span>
          </Show>
        </div>
      </Show>

      {/* API URL */}
      <div class="al-ch-row">
        <div class="al-ch-meta">
          <div class="set-head">
            <label class="set-key" for={`al-ch-mm-api-${key()}`}>
              API URL
            </label>
            <InfoTip
              id={`al-help-mmapi-${key()}`}
              for={`al-ch-mm-api-${key()}`}
              label="Info for Mattermost-compatible API URL"
              text="Base HTTPS URL of the Mattermost-compatible server (HTTP allowed only for loopback addresses)."
            />
            <Show when={props.mmCfgFromFile}>
              <SourceBadge
                state="locked"
                inCluster={inCluster()}
                localKind="file"
                helmKey={`alerts.mattermostCompatible.clusters.${clusterId()}.apiUrl`}
              />
            </Show>
          </div>
          <Show when={props.errs.apiUrl}>
            <div class="set-sub">
              <span class="set-meta al-bad">{props.errs.apiUrl}</span>
            </div>
          </Show>
        </div>
        <div class="al-ch-ctrl">
          <input
            id={`al-ch-mm-api-${key()}`}
            type="url"
            class="set-input al-mm-in"
            aria-label="Mattermost-compatible API URL"
            placeholder="https://chat.example.com"
            autocomplete="off"
            autocapitalize="off"
            spellcheck={false}
            disabled={!props.canManage || props.mmCfgFromFile}
            value={props.ch.apiUrl}
            aria-invalid={Boolean(props.errs.apiUrl)}
            onFocus={() => props.store.setSelRow(props.rowId)}
            onInput={(e) => props.store.updateChannel(key(), { apiUrl: e.currentTarget.value })}
            onKeyDown={props.store.inputBlurKeys}
          />
        </div>
      </div>

      {/* Optional WebSocket URL */}
      <div class="al-ch-row">
        <div class="al-ch-meta">
          <div class="set-head">
            <label class="set-key" for={`al-ch-mm-ws-${key()}`}>
              WebSocket URL
            </label>
            <InfoTip
              id={`al-help-mmws-${key()}`}
              for={`al-ch-mm-ws-${key()}`}
              label="Info for Mattermost-compatible WebSocket URL"
              text="Optional WebSocket URL override. Leave blank to derive automatically from the API URL."
            />
            <Show when={props.mmCfgFromFile}>
              <SourceBadge
                state="locked"
                inCluster={inCluster()}
                localKind="file"
                helmKey={`alerts.mattermostCompatible.clusters.${clusterId()}.wsUrl`}
              />
            </Show>
          </div>
          <Show when={props.errs.wsUrl}>
            <div class="set-sub">
              <span class="set-meta al-bad">{props.errs.wsUrl}</span>
            </div>
          </Show>
        </div>
        <div class="al-ch-ctrl">
          <input
            id={`al-ch-mm-ws-${key()}`}
            type="url"
            class="set-input al-mm-in"
            aria-label="Mattermost-compatible WebSocket URL"
            placeholder={wsPlaceholder()}
            autocomplete="off"
            autocapitalize="off"
            spellcheck={false}
            disabled={!props.canManage || props.mmCfgFromFile}
            value={props.ch.wsUrl}
            aria-invalid={Boolean(props.errs.wsUrl)}
            onFocus={() => props.store.setSelRow(props.rowId)}
            onInput={(e) => props.store.updateChannel(key(), { wsUrl: e.currentTarget.value })}
            onKeyDown={props.store.inputBlurKeys}
          />
        </div>
      </div>

      {/* Bot token */}
      <div class="al-ch-row">
        <div class="al-ch-meta">
          <div class="set-head">
            <label class="set-key" for={`al-ch-mm-tok-${key()}`}>
              Bot token
            </label>
            <InfoTip
              id={`al-help-mmtok-${key()}`}
              for={`al-ch-mm-tok-${key()}`}
              label="Info for Mattermost-compatible bot token"
              text="Bot personal access token. Sealed at rest per channel and never sent back after saving."
            />
            <SourceBadge
              state={s()?.tokenSource === "file" ? "locked" : s()?.tokenSet ? "console" : "default"}
              inCluster={inCluster()}
              localKind="file"
              label={!s()?.tokenSet && s()?.tokenSource !== "file" ? "not set" : undefined}
              helmKey={`alerts.mattermostCompatible.clusters.${clusterId()}.token`}
              secretName={inCluster() ? "k9w-alerts" : undefined}
              tip={!s()?.tokenSet && s()?.tokenSource !== "file" ? "No bot token configured yet." : undefined}
            />
          </div>
          <Show when={props.errs.token}>
            <div class="set-sub">
              <span class="set-meta al-bad">{props.errs.token}</span>
            </div>
          </Show>
        </div>
        <div class="al-ch-ctrl">
          <Switch>
            <Match when={s()?.tokenSource === "file"}>
              <div class="al-token-row">
                <span class="al-token-masked">••••••</span>
                <Show when={props.canManage}>
                  <button
                    type="button"
                    class="btn"
                    tabindex="-1"
                    data-act="mm-test"
                    disabled={props.mmTest?.state === "running"}
                    onMouseDown={noMouseFocus}
                    onClick={() => void props.store.runChannelMmTest(key())}
                  >
                    {props.mmTest?.state === "running" ? "Testing…" : "Test"}
                  </button>
                </Show>
              </div>
            </Match>
            <Match when={s()?.tokenSet && !props.editingTok && props.ch.token === ""}>
              <div class="al-token-masked-wrap">
                <span class="al-token-masked">••••••</span>
                <button
                  type="button"
                  class="btn"
                  tabindex="-1"
                  data-act="mm-token-replace"
                  disabled={!props.mmTokEditable}
                  onMouseDown={noMouseFocus}
                  onClick={() => props.store.startEditChannelToken(key())}
                >
                  Replace
                </button>
                <Show when={props.canManage}>
                  <button
                    type="button"
                    class="btn"
                    tabindex="-1"
                    data-act="mm-test"
                    disabled={props.mmTest?.state === "running"}
                    onMouseDown={noMouseFocus}
                    onClick={() => void props.store.runChannelMmTest(key())}
                  >
                    {props.mmTest?.state === "running" ? "Testing…" : "Test"}
                  </button>
                </Show>
              </div>
            </Match>
            <Match when={true}>
              <div class="al-token-editor">
                <div class="al-token-line">
                  <input
                    id={`al-ch-mm-tok-${key()}`}
                    type="password"
                    class="set-input al-token-in"
                    aria-label="Mattermost-compatible bot token"
                    placeholder="Mattermost-compatible bot token"
                    autocomplete="off"
                    autocapitalize="off"
                    spellcheck={false}
                    disabled={!props.mmTokEditable}
                    value={props.ch.token}
                    aria-invalid={Boolean(props.errs.token)}
                    onFocus={() => props.store.setSelRow(props.rowId)}
                    onInput={(e) => props.store.onChannelTokenInput(key(), e.currentTarget.value)}
                    onKeyDown={props.store.inputBlurKeys}
                  />
                  <Show when={props.canManage}>
                    <button
                      type="button"
                      class="btn"
                      tabindex="-1"
                      data-act="mm-test"
                      disabled={props.mmTest?.state === "running"}
                      onMouseDown={noMouseFocus}
                      onClick={() => void props.store.runChannelMmTest(key())}
                    >
                      {props.mmTest?.state === "running" ? "Testing…" : "Test"}
                    </button>
                  </Show>
                  <Show when={props.editingTok}>
                    <button
                      type="button"
                      class="btn"
                      tabindex="-1"
                      data-act="mm-token-cancel"
                      onMouseDown={noMouseFocus}
                      onClick={() => props.store.cancelEditChannelToken(key())}
                    >
                      Cancel
                    </button>
                  </Show>
                </div>
              </div>
            </Match>
          </Switch>
          <Show when={props.mmTest}>
            {(mt) => (
              <div
                class="al-token-test-state"
                classList={{ "al-token-ok": mt().state === "ok", "al-token-err": mt().state === "err" }}
                data-mm-test-state={mt().state}
              >
                {mmTestText(mt())}
              </div>
            )}
          </Show>
        </div>
      </div>

      {/* Channel ID */}
      <div class="al-ch-row">
        <div class="al-ch-meta">
          <div class="set-head">
            <label class="set-key" for={`al-ch-mm-chan-${key()}`}>
              Channel ID
            </label>
            <InfoTip
              id={`al-help-mmchan-${key()}`}
              for={`al-ch-mm-chan-${key()}`}
              label="Info for Mattermost-compatible channel ID"
              text="26-character Mattermost-compatible channel ID to post cluster alerts into, or leave empty for direct messages only."
            />
            <Show when={props.mmChanFromFile}>
              <SourceBadge
                state="locked"
                inCluster={inCluster()}
                localKind="file"
                helmKey={`alerts.mattermostCompatible.clusters.${clusterId()}.channelId`}
              />
            </Show>
          </div>
          <Show when={props.errs.channelId}>
            <div class="set-sub">
              <span class="set-meta al-bad">{props.errs.channelId}</span>
            </div>
          </Show>
        </div>
        <div class="al-ch-ctrl">
          <div class="al-token-line">
            <input
              id={`al-ch-mm-chan-${key()}`}
              type="text"
              class="set-input al-token-in"
              aria-label="Mattermost-compatible channel ID"
              placeholder="26-character channel ID (optional)"
              autocomplete="off"
              autocapitalize="off"
              spellcheck={false}
              disabled={!props.canManage || props.mmChanFromFile}
              value={props.ch.channelId}
              aria-invalid={Boolean(props.errs.channelId)}
              onFocus={() => props.store.setSelRow(props.rowId)}
              onInput={(e) => props.store.updateChannel(key(), { channelId: e.currentTarget.value })}
              onKeyDown={props.store.inputBlurKeys}
            />
            <Show when={props.canManage && !props.mmChanFromFile}>
              <button
                type="button"
                class="btn"
                tabindex="-1"
                data-act="mm-link-code"
                disabled={!props.ch.id || !props.alertsEnabled || !s()?.configured}
                onMouseDown={noMouseFocus}
                onClick={() => void props.store.doLinkCode("mattermost", props.ch.id)}
              >
                Link code
              </button>
              <Show when={s()?.channelId}>
                <button
                  type="button"
                  class="btn"
                  tabindex="-1"
                  data-act="mm-unlink"
                  onMouseDown={noMouseFocus}
                  onClick={() => props.store.askUnlink("mattermost", props.ch.id, s()?.name || s()?.channelName)}
                >
                  Unlink
                </button>
              </Show>
            </Show>
          </div>
          <Show when={activeCode()}>
            {(c) => {
              const cmd = () => `@${s()?.botName || "<your-bot>"} link ${c().code}`;
              return (
                <div class="al-code-box" data-link-code-box={props.ch.id}>
                  <div>
                    Send <code>{cmd()}</code> in your Mattermost-compatible channel (expires {when(c().expires)}){" "}
                    <button
                      type="button"
                      class="btn"
                      tabindex="-1"
                      data-act="mm-copy-code"
                      onMouseDown={noMouseFocus}
                      onClick={() => copyCode(cmd())}
                    >
                      {copiedCode() ? "Copied" : "Copy"}
                    </button>
                  </div>
                  <div class="set-meta">Make sure the bot is a member of the channel. Unrecognized or expired codes receive no reply.</div>
                </div>
              );
            }}
          </Show>
        </div>
      </div>

    </div>
  );
}
