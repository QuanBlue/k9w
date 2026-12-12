// Self-contained per-cluster Telegram alerts settings panel (rows plus Save/Discard
// semantics, ready to mount as an "Alerts" tab inside the Cluster edit modal OR
// wrapped in ClusterAlertsDialog for Admin > Alerts (`Enter`) and Admin > Clusters (`n`)).
//
// Follows the mandatory Settings-page pattern (SettingsView):
//   - uppercase section headings (.set-group-title);
//   - setting rows (.set-row) with name, badge, description, dim meta/default line,
//     control on the right, and ↺/↶/× row icons when changed;
//   - j/k cursor (▶);
//   - "? keys" at the top right;
//   - a single footer (<SaveBar>) with status plus ONLY <s> Save and <d> Discard;
//   - no top button bar and no long key-hint string; non-setting actions
//     (link code, unlink, send test message, refresh) are small row-level icons
//     on the TELEGRAM GROUP row, with their keys listed in "? keys".

import { Match, Show, Switch, type JSX } from "solid-js";
import { ConfirmDialog } from "../../components/Dialogs";
import { Banner } from "../../components/Frame";
import { SaveBar } from "../../components/SaveBar";
import { ShortcutsModal } from "../../components/ShortcutsModal";
import { isTypingTarget } from "../../keys";
import type { Kind } from "./api";
import { AssistantSection } from "./AssistantSection";
import { DeliveriesSection } from "./DeliveriesSection";
import { GroupSection } from "./GroupSection";
import { DeliverySection, MattermostSection } from "./MattermostSection";
import { LimitsSection, RulesSection } from "./RulesSection";
import {
  DIALOG_KEYS,
  noMouseFocus,
  ROWS,
  type ClusterAlertsPanelHandle,
  type ClusterAlertsPanelProps,
  type RowId,
} from "./shared";
import { createAlertsPanelStore } from "./store";
import { SwitchBotSection } from "./TokenSection";
import "./alerts.css";

export type { ClusterAlertsPanelHandle, ClusterAlertsPanelProps };

export function ClusterAlertsPanel(props: ClusterAlertsPanelProps): JSX.Element {
  const store = createAlertsPanelStore(props);
  const onDiscard = store.discardAll;

  function move(to: number) {
    const i = Math.min(Math.max(to, 0), ROWS.length - 1);
    store.setSel(i);
    document.getElementById(`al-row-${ROWS[i]}`)?.scrollIntoView({ block: "nearest" });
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
    if (store.showKeys()) {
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
    const id = ROWS[store.sel()]!;
    switch (e.key) {
      case "j":
      case "ArrowDown":
        e.preventDefault();
        e.stopPropagation();
        return move(store.sel() + 1);
      case "k":
      case "ArrowUp":
        e.preventDefault();
        e.stopPropagation();
        return move(store.sel() - 1);
      case "g":
      case "Home":
        e.preventDefault();
        e.stopPropagation();
        return move(0);
      case "G":
      case "End":
        e.preventDefault();
        e.stopPropagation();
        return move(ROWS.length - 1);
      case "PageDown":
        e.preventDefault();
        e.stopPropagation();
        return move(store.sel() + 5);
      case "PageUp":
        e.preventDefault();
        e.stopPropagation();
        return move(store.sel() - 5);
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
        return void store.doLinkCode();
      case "u":
        e.preventDefault();
        e.stopPropagation();
        return store.askUnlink();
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
        e.preventDefault();
        e.stopPropagation();
        return store.setShowKeys(true);
    }
  }

  return (
    <>
      <div class="set-wrap al-dlg-wrap" classList={{ "al-embedded": !!props.embedded }} onKeyDown={onDialogKeyDown}>
        <p class="set-keyhint">
          <button
            type="button"
            class="linklike"
            tabindex="-1"
            data-act="keys"
            onMouseDown={noMouseFocus}
            onClick={() => {
              const opening = !store.showKeys();
              store.setShowKeys(opening);
              if (!opening) store.focusList();
            }}
          >
            ? keys
          </button>
        </p>
        <Show when={store.err()}>
          <Banner level="err">{store.err()}</Banner>
        </Show>
        <div
          ref={(el) => store.setListEl(el)}
          class="set-list al-dlg-list"
          tabindex="0"
          role="group"
          aria-label={`Alert settings for ${props.cluster.id}`}
          aria-activedescendant={`al-row-${ROWS[store.sel()]}`}
        >
          <Switch>
            <Match when={!store.view() && !store.err()}>
              <Banner level="info">Loading alert settings…</Banner>
            </Match>
            <Match when={store.view()}>
              <SwitchBotSection store={store} />
              <GroupSection store={store} />
              <MattermostSection store={store} />
              <DeliverySection store={store} />
              <RulesSection store={store} />
              <LimitsSection store={store} />
              <AssistantSection store={store} />
              <DeliveriesSection store={store} />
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
      <Show when={store.showKeys()}>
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
