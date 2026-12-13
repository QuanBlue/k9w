// Self-contained per-cluster alerts settings panel (rows plus Save/Discard semantics,
// mounted as an "Alerts" tab inside ClusterEditModal OR wrapped in ClusterAlertsDialog
// for Admin > Alerts).
//
// Follows the Admin > AI + SettingsView pattern:
//   - at the top: Alerts on/off switch (when off, only the switch and a one-line explanation);
//   - when on: Alert channel type (Telegram, Mattermost-compatible, or Both);
//   - channel cards (.al-card) showing only the chosen type(s) in natural order;
//   - shared sections below: rules, limits, assistant, delivery log;
//   - j/k cursor (▶) over visible rows, no "? keys" hint on the card, single SaveBar.

import { Match, Show, Switch, type JSX } from "solid-js";
import { ConfirmDialog } from "../../components/Dialogs";
import { Banner } from "../../components/Frame";
import { SaveBar } from "../../components/SaveBar";
import { ShortcutsModal } from "../../components/ShortcutsModal";
import { isTypingTarget } from "../../keys";
import type { Kind } from "./api";
import { AssistantSection } from "./AssistantSection";
import { DeliveriesSection } from "./DeliveriesSection";
import { TelegramSection } from "./GroupSection";
import { MattermostSection } from "./MattermostSection";
import { LimitsSection, RulesSection } from "./RulesSection";
import {
  DIALOG_KEYS,
  type ClusterAlertsPanelHandle,
  type ClusterAlertsPanelProps,
  type RowId,
} from "./shared";
import { createAlertsPanelStore } from "./store";
import { AlertsSwitchSection } from "./TokenSection";
import "./alerts.css";

export type { ClusterAlertsPanelHandle, ClusterAlertsPanelProps };

export function ClusterAlertsPanel(props: ClusterAlertsPanelProps): JSX.Element {
  const store = createAlertsPanelStore(props);
  const onDiscard = store.discardAll;

  function move(to: number) {
    const list = store.visibleRows();
    const i = Math.min(Math.max(to, 0), list.length - 1);
    const id = list[i]!;
    store.setSelRow(id);
    document.getElementById(`al-row-${id}`)?.scrollIntoView({ block: "nearest" });
  }

  function activateRow(id: RowId) {
    if (id === "enabled") {
      store.setDraftEnabled(!store.enabledVal());
      return;
    }
    if (id === "token") {
      if (store.canEditToken() && !store.clearToken()) {
        if (store.view()?.tokenSet && !store.editingToken()) store.startEditToken();
        else (document.getElementById("al-in-token") as HTMLInputElement | null)?.focus();
      }
      return;
    }
    if (id === "group") {
      if (store.canManageBot() && store.view()?.enabled && !store.tgLinkFromFile()) void store.doLinkCode("telegram");
      else if (store.canSendTest()) void store.doTest();
      return;
    }
    if (id === "mmToken") {
      if (store.canEditMmToken() && !store.mmRemoving()) {
        if (store.mm().configured && !store.mmEditingToken()) store.startReplaceMmToken();
        else (document.getElementById("al-in-mm-token") as HTMLInputElement | null)?.focus();
      }
      return;
    }
    if (id.startsWith("rule:")) {
      const k = id.slice(5) as Kind;
      const cur = store.settings()?.rules[k];
      if (cur) store.editRule(k, { enabled: !cur.enabled });
      return;
    }
    if (id === "chat") {
      if (store.canManageBot() && store.settings()) store.editSettings((s) => void (s.chat = !s.chat));
      return;
    }
    if (id === "privateSecrets") {
      if (store.canManageBot() && store.settings()) store.editSettings((s) => void (s.privateSecrets = !s.privateSecrets));
      return;
    }
    if (id === "secretsInChat") {
      if (store.canManageBot() && store.settings()) store.editSettings((s) => void (s.secretsInChat = !s.secretsInChat));
      return;
    }
    const inputMap: Partial<Record<RowId, string>> = {
      mmApiUrl: "al-in-mm-api",
      mmWsUrl: "al-in-mm-ws",
      mmChannelId: "al-in-mm-channel",
      delivery: "al-in-delivery",
      repeatHours: "al-in-repeat",
      maxPerHour: "al-in-max",
      role: "al-in-role",
      namespaces: "al-in-ns",
      model: "al-in-model",
    };
    const targetId = inputMap[id];
    if (targetId) {
      const el = document.getElementById(targetId) as HTMLElement | null;
      el?.focus();
    }
  }

  function onDialogKeyDown(e: KeyboardEvent) {
    if (store.unlinking()) return;
    if (!props.embedded && store.showKeys()) {
      if (e.key === "Escape" || e.key === "?") {
        e.preventDefault();
        e.stopPropagation();
        store.setShowKeys(false);
        store.focusList();
      }
      return;
    }
    if (isTypingTarget(e.target)) {
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        store.focusList();
      }
      return;
    }
    if (e.ctrlKey || e.metaKey || e.altKey) return;
    const list = store.visibleRows();
    const id = store.activeRowId();
    const curIdx = Math.max(0, list.indexOf(id));
    const activeChannel = (): "telegram" | "mattermost" =>
      store.channelTypeVal() === "mattermost" || (store.channelTypeVal() === "both" && (id === "mmChannelId" || id === "mmApiUrl" || id === "mmToken" || id === "mmWsUrl"))
        ? "mattermost"
        : "telegram";

    switch (e.key) {
      case "j":
      case "ArrowDown":
        e.preventDefault();
        e.stopPropagation();
        return move(curIdx + 1);
      case "k":
      case "ArrowUp":
        e.preventDefault();
        e.stopPropagation();
        return move(curIdx - 1);
      case "g":
      case "Home":
        e.preventDefault();
        e.stopPropagation();
        return move(0);
      case "G":
      case "End":
        e.preventDefault();
        e.stopPropagation();
        return move(list.length - 1);
      case "PageDown":
        e.preventDefault();
        e.stopPropagation();
        return move(curIdx + 5);
      case "PageUp":
        e.preventDefault();
        e.stopPropagation();
        return move(curIdx - 5);
      case "Enter":
      case " ":
        if ((e.target as HTMLElement)?.closest("button")) return;
        e.preventDefault();
        e.stopPropagation();
        return activateRow(id);
      case "s":
        if (props.embedded) return;
        e.preventDefault();
        e.stopPropagation();
        return void store.save();
      case "d":
        if (props.embedded) return;
        e.preventDefault();
        e.stopPropagation();
        return store.discardAll();
      case "l":
        e.preventDefault();
        e.stopPropagation();
        return void store.doLinkCode(activeChannel());
      case "u":
        e.preventDefault();
        e.stopPropagation();
        return store.askUnlink(activeChannel());
      case "t":
        e.preventDefault();
        e.stopPropagation();
        return void store.doTest();
      case "r":
        e.preventDefault();
        e.stopPropagation();
        return void store.load(false).then(() => store.flash("alerts refreshed"));
      case "x":
        e.preventDefault();
        e.stopPropagation();
        if (!store.enabledVal()) return;
        if (store.channelTypeVal() === "mattermost" || (store.channelTypeVal() === "both" && id === "mmToken")) {
          return store.toggleRemoveMm();
        }
        return store.toggleClearToken();
      case "U":
        e.preventDefault();
        e.stopPropagation();
        return store.undoRow(id);
      case "R":
        e.preventDefault();
        e.stopPropagation();
        return store.resetRowToDefault(id);
      case "?":
        if (props.embedded) return;
        e.preventDefault();
        e.stopPropagation();
        return store.setShowKeys(true);
    }
  }

  return (
    <>
      <div class="set-wrap al-dlg-wrap" classList={{ "al-embedded": !!props.embedded }} onKeyDown={onDialogKeyDown}>
        <Show when={store.err()}>
          <Banner level="err">{store.err()}</Banner>
        </Show>
        <div
          ref={(el) => store.setListEl(el)}
          class="set-list al-dlg-list"
          tabindex="0"
          role="group"
          aria-label={`Alert settings for ${props.cluster.id}`}
          aria-activedescendant={`al-row-${store.activeRowId()}`}
        >
          <Switch>
            <Match when={!store.view() && !store.err()}>
              <Banner level="info">Loading alert settings…</Banner>
            </Match>
            <Match when={store.view()}>
              <AlertsSwitchSection store={store} />
              <Show when={store.enabledVal()}>
                <Show when={store.channelTypeVal() === "telegram" || store.channelTypeVal() === "both"}>
                  <TelegramSection store={store} />
                </Show>
                <Show when={store.channelTypeVal() === "mattermost" || store.channelTypeVal() === "both"}>
                  <MattermostSection store={store} />
                </Show>
                <RulesSection store={store} />
                <LimitsSection store={store} />
                <AssistantSection store={store} />
                <DeliveriesSection store={store} />
              </Show>
            </Match>
          </Switch>
        </div>
        <Show when={!props.embedded}>
          <SaveBar
            status={store.saving() ? "saving…" : store.changeCount() === 0 ? "no changes" : `${store.changeCount()} ${store.changeCount() === 1 ? "change" : "changes"}`}
            canSave={store.changeCount() > 0 && !store.saving() && !store.tokenSaving()}
            canDiscard={store.changeCount() > 0 && !store.saving() && !store.tokenSaving()}
            onSave={() => void store.save()}
            onDiscard={onDiscard}
          />
        </Show>
      </div>
      <Show when={!props.embedded && store.showKeys()}>
        <ShortcutsModal
          title="Alerts keyboard shortcuts"
          items={DIALOG_KEYS}
          onClose={() => {
            store.setShowKeys(false);
            store.focusList();
          }}
        />
      </Show>
      <Show when={store.unlinking()}>
        {(ch) => (
          <ConfirmDialog
            title={ch() === "mattermost" ? "Unlink the Mattermost-compatible channel" : "Unlink the Telegram group"}
            confirmLabel="Unlink"
            danger
            message={
              ch() === "mattermost" ? (
                <p>
                  k9w stops sending cluster alerts for <b>{props.cluster.id}</b> to{" "}
                  <b>{store.mm().channelName || store.mm().channelId || "the channel"}</b> and switches it to direct-message-only mode.
                </p>
              ) : (
                <p>
                  k9w stops sending alerts for <b>{props.cluster.id}</b> to <b>{store.view()?.chatTitle || "the group"}</b> and deletes its group conversations.
                </p>
              )
            }
            onCancel={() => store.setUnlinking(null)}
            onConfirm={() => void store.doUnlink()}
          />
        )}
      </Show>
    </>
  );
}

export default ClusterAlertsPanel;
