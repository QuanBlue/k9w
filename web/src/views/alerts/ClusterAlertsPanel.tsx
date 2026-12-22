// Self-contained per-cluster alerts settings panel (rows plus Save/Discard semantics,
// mounted as an "Alerts" tab inside ClusterEditModal OR wrapped in ClusterAlertsDialog
// for Admin > Alerts).
//
// Layout:
//   - at the top: Alerts on/off switch;
//   - when on: Channels list (<Add channel>), each card showing only Telegram or Mattermost-compatible fields;
//   - shared sections below: rules, limits, assistant, delivery log;
//   - j/k cursor (▶) over visible rows, no "? keys" hint on the card, single SaveBar.

import { Match, Show, Switch, type JSX } from "solid-js";
import { ConfirmDialog } from "../../components/Dialogs";
import { Banner } from "../../components/Frame";
import { SaveBar } from "../../components/SaveBar";
import { SectionNav } from "../../components/SectionNav";
import { ShortcutsModal } from "../../components/ShortcutsModal";
import { isTypingTarget } from "../../keys";
import type { Kind } from "./api";
import { AssistantSection } from "./AssistantSection";
import { ChannelsSection } from "./ChannelsSection";
import { DeliveriesSection } from "./DeliveriesSection";
import { HistorySection } from "./HistorySection";
import { MutedSection } from "./MutedSection";
import { RoutingSection } from "./RoutingSection";
import { LimitsSection, RulesSection } from "./RulesSection";
import { SilencesSection } from "./SilencesSection";
import { SourcesSection } from "./SourcesSection";
import {
  DIALOG_KEYS,
  type ClusterAlertsPanelHandle,
  type ClusterAlertsPanelProps,
  type RowId,
} from "./shared";
import { createAlertsPanelStore, type AlertSectionId } from "./store";
import { AlertsSwitchSection } from "./TokenSection";
import "./alerts.css";

export type { ClusterAlertsPanelHandle, ClusterAlertsPanelProps };

export function ClusterAlertsPanel(props: ClusterAlertsPanelProps): JSX.Element {
  const store = createAlertsPanelStore(props);
  const onDiscard = store.discardAll;

  function move(to: number) {
    const list = store.visibleRows();
    if (!list.length) return;
    const i = Math.min(Math.max(to, 0), list.length - 1);
    const id = list[i]!;
    store.setSelRow(id);
    document.getElementById(`al-row-${id}`)?.scrollIntoView({ block: "nearest" });
  }

  function focusedChannel() {
    const id = store.activeRowId();
    if (!id.startsWith("channel:")) return undefined;
    const key = id.slice(8);
    return store.channels().find((c) => c.key === key);
  }

  function activateRow(id: RowId) {
    if (id === "enabled") {
      if (store.enabledHelmSet()) return store.flash("the Alerts switch is set by the deployment (Helm alerts.enabled, or --alerts): change it there", "warn");
      store.setDraftEnabled(!store.enabledVal());
      return;
    }
    if (id.startsWith("channel:")) {
      const key = id.slice(8);
      (document.getElementById(`al-ch-name-${key}`) as HTMLInputElement | null)?.focus();
      return;
    }
    if (id.startsWith("rule:")) {
      const k = id.slice(5) as Kind;
      const cur = store.settings()?.rules[k];
      if (cur) store.editRule(k, { enabled: !cur.enabled });
      return;
    }
    if (id === "sendResolved") {
      if (store.resolvedHelmSet()) return store.flash("Resolved messages are set by the deployment (Helm alerts.sendResolved, or --alerts-send-resolved): change it there", "warn");
      if (store.settings()) store.editSettings((s) => void (s.sendResolved = !s.sendResolved));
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
      if (store.canManageBot() && store.settings()?.privateSecrets) store.editSettings((s) => void (s.secretsInChat = !s.secretsInChat));
      return;
    }
    if (id === "mmSecretsInChat") {
      if (store.canManageBot() && store.settings()?.privateSecrets) store.editSettings((s) => void (s.mmSecretsInChat = !s.mmSecretsInChat));
      return;
    }
    const inputMap: Partial<Record<RowId, string>> = {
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
    // A dialog opened from a section (new silence, token secret) has its own keys.
    if ((e.target as HTMLElement | null)?.closest?.("[data-modal]")) return;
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
    const ch = focusedChannel() ?? store.channels()[0];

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
        if (!ch?.id) return;
        e.preventDefault();
        e.stopPropagation();
        return void store.doLinkCode(ch.type, ch.id);
      case "u":
        e.preventDefault();
        e.stopPropagation();
        return store.undoRow(id);
      case "t":
        e.preventDefault();
        e.stopPropagation();
        return void store.doTest(ch?.id || undefined);
      case "r":
        e.preventDefault();
        e.stopPropagation();
        return void store.load(false).then(() => store.flash("alerts refreshed"));
      case "x":
        if (!store.enabledVal() || !store.canClearChannelToken(ch)) return;
        e.preventDefault();
        e.stopPropagation();
        return store.toggleClearChannelToken(ch!.key);
      case "U":
        if (!ch?.id) return;
        e.preventDefault();
        e.stopPropagation();
        return store.askUnlink(ch.type, ch.id, ch.name || undefined);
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
      <div class="set-wrap al-dlg-wrap" classList={{ "al-embedded": !!props.embedded, "ce-split": !!props.embedded }} onKeyDown={onDialogKeyDown}>
        <Show when={props.embedded && store.view()}>
          <SectionNav
            label="Alerts sections"
            items={store.sections()}
            active={store.section()}
            onSelect={(id) => store.setSection(id as AlertSectionId)}
            onEnter={() => store.focusList()}
          />
        </Show>
        <div class="ce-split-body al-split-body">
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
              <Show when={store.view()?.helmWarning}>
                <Banner level="warn">{store.view()!.helmWarning}</Banner>
              </Show>
              <Show
                when={props.embedded}
                fallback={
                  <>
                    <AlertsSwitchSection store={store} />
                    <Show when={store.enabledVal()}>
                      <ChannelsSection store={store} />
                      <RulesSection store={store} />
                      <LimitsSection store={store} />
                      <AssistantSection store={store} />
                    </Show>
                    <Show when={store.enabledVal() || (store.view()?.muted?.length ?? 0) > 0}>
                      <SilencesSection cluster={props.cluster.id} store={store} />
                      <MutedSection cluster={props.cluster.id} store={store} />
                    </Show>
                    <Show when={store.enabledVal()}>
                      <DeliveriesSection store={store} />
                    </Show>
                  </>
                }
              >
                {/* One section at a time, picked in the sub-sidebar. */}
                <Switch>
                  <Match when={store.section() === "alerts"}>
                    <AlertsSwitchSection store={store} />
                  </Match>
                  <Match when={store.section() === "channels"}>
                    <ChannelsSection store={store} overview />
                  </Match>
                  <Match when={store.section().startsWith("channel:")}>
                    <ChannelsSection store={store} only={store.section().slice(8)} />
                  </Match>
                  <Match when={store.section() === "rules"}>
                    <RulesSection store={store} />
                  </Match>
                  <Match when={store.section() === "limits"}>
                    <LimitsSection store={store} />
                  </Match>
                  <Match when={store.section() === "assistant"}>
                    <AssistantSection store={store} />
                  </Match>
                  <Match when={store.section() === "sources"}>
                    <SourcesSection cluster={props.cluster.id} store={store} />
                  </Match>
                  <Match when={store.section() === "routing"}>
                    <RoutingSection cluster={props.cluster.id} store={store} routing={store.routing} />
                  </Match>
                  <Match when={store.section() === "silences"}>
                    <SilencesSection cluster={props.cluster.id} store={store} />
                    <MutedSection cluster={props.cluster.id} store={store} />
                  </Match>
                  <Match when={store.section() === "history"}>
                    <HistorySection cluster={props.cluster.id} store={store} />
                  </Match>
                  <Match when={store.section() === "log"}>
                    <DeliveriesSection store={store} />
                  </Match>
                </Switch>
              </Show>
            </Match>
          </Switch>
        </div>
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
        {(u) => (
          <ConfirmDialog
            title={u().channel === "mattermost" ? "Unlink the Mattermost-compatible channel" : "Unlink the Telegram group"}
            confirmLabel="Unlink"
            danger
            message={
              u().channel === "mattermost" ? (
                <p>
                  k9w stops sending cluster alerts for <b>{props.cluster.id}</b> to{" "}
                  <b>{u().label}</b> and switches it to direct-message-only mode.
                </p>
              ) : (
                <p>
                  k9w stops sending alerts for <b>{props.cluster.id}</b> to <b>{u().label}</b> and deletes its group conversations.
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
