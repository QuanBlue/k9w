// MATTERMOST-COMPATIBLE and DELIVERY sections of ClusterAlertsPanel:
// Mattermost API v4 URLs, Channel ID, write-only Bot token (Replace / Remove / Test),
// runtime state line, and per-cluster alert delivery channel choice.

import { Match, Show, Switch, type JSX } from "solid-js";
import { Select } from "../../components/Select";
import type { DeliveryChannel } from "./api";
import {
  DELIVERY_OPTIONS,
  deliveryLabel,
  deriveMattermostWsUrl,
  effectiveDelivery,
  formatMattermostState,
  type MattermostTestState,
} from "./mattermost";
import { idxOf, noMouseFocus, RowEditIcons, SUPER_ADMIN_ONLY, when } from "./shared";
import type { AlertsPanelStore } from "./store";

function MmTestStatus(props: { test: MattermostTestState | null }): JSX.Element {
  return (
    <Show when={props.test}>
      {(mt) => (
        <span
          class="al-token-test-state"
          classList={{
            "al-token-ok": mt().state === "ok",
            "al-token-err": mt().state === "err",
          }}
          role={mt().state === "err" ? "alert" : "status"}
          data-mm-test-state
        >
          {mt().state === "running"
            ? "testing connection…"
            : mt().state === "ok"
              ? (mt() as { state: "ok"; text: string }).text
              : (mt() as { state: "err"; error: string }).error}
        </span>
      )}
    </Show>
  );
}

export function MattermostSection(props: { store: AlertsPanelStore }): JSX.Element {
  const v = () => props.store.view()!;
  const mm = () => props.store.mm();
  const status = () => formatMattermostState(mm(), when);
  const derivedWs = () => deriveMattermostWsUrl(props.store.mmApiUrlVal());
  const canEditConfig = () => props.store.canEditMmConfig();
  const canEditToken = () => props.store.canEditMmToken();
  const tokenReadonlyReason = () => {
    if (!v().canManageBot) return SUPER_ADMIN_ONLY;
    if (mm().source === "file") return "Managed by the deployment (alerts.mattermost.*).";
    return "This installation has no key to store a token; set it in alerts.mattermost.*.";
  };
  const configReadonlyReason = () => (!v().canManageBot ? SUPER_ADMIN_ONLY : "This installation has no key to store a token; set it in alerts.mattermost.*.");

  return (
    <section class="set-group" aria-label="Mattermost-compatible">
      <h3 class="set-group-title">MATTERMOST-COMPATIBLE</h3>

      <div class="al-mm-status" data-mm-status>
        <span
          class={`set-src ${status().level === "ok" ? "al-badge-on" : status().level === "err" ? "al-badge-off" : ""}`}
          data-mm-state-badge
        >
          {status().badge}
        </span>
        <Show when={mm().configured}>
          <span class={`set-src ${mm().source === "file" ? "set-src-flag" : "set-src-web"}`} data-mm-configured-badge>
            {mm().source === "file" ? "Configured · file" : "Configured"}
          </span>
        </Show>
        <span class="al-mm-status-text" classList={{ "al-bad": status().level === "err" }} data-mm-status-text>
          {status().detail}
        </span>
        <Show when={mm().lastConnect && mm().state !== "ok"}>
          <span class="set-meta" data-mm-last-connect>
            Last connect: {when(mm().lastConnect)}
          </span>
        </Show>
        <Show when={mm().lastError && mm().state !== "ok"}>
          <span class="set-problem" role="alert" data-mm-last-error>
            {mm().state === "error" ? (mm().lastErrorAt ? `(${when(mm().lastErrorAt)})` : "") : `Last error: ${mm().lastError}${mm().lastErrorAt ? ` (${when(mm().lastErrorAt)})` : ""}`}
          </span>
        </Show>
      </div>

      {/* API URL */}
      <div
        id="al-row-mmApiUrl"
        data-setting="mmApiUrl"
        class="set-row"
        classList={{ "set-sel": props.store.sel() === idxOf("mmApiUrl"), "set-dirty": props.store.mmApiUrlDirty() }}
        onClick={props.store.rowClick("mmApiUrl")}
      >
        <span class="set-mark" aria-hidden="true">
          {props.store.sel() === idxOf("mmApiUrl") ? "▶" : ""}
        </span>
        <div class="set-id">
          <div class="set-head">
            <label class="set-key" for={canEditConfig() && !props.store.mmRemoving() ? "al-in-mm-api" : undefined}>
              API URL
            </label>
            <Show when={props.store.mmApiUrlDirty()}>
              <span class="set-edited">● edited</span>
            </Show>
          </div>
          <div class="set-sub">
            <span class="set-help">
              REST base URL. Some platforms built on the Mattermost API route bots through a separate gateway URL; use it here.
            </span>
            <span class="set-meta">
              <Show when={!canEditConfig()} fallback={<>e.g. https://chat.example.com or https://bot-gateway.example.com</>}>
                {configReadonlyReason()}
              </Show>
              <Show when={props.store.mmApiUrlDirty() && mm().apiUrl}>
                <span class="set-was"> · was {mm().apiUrl}</span>
              </Show>
            </span>
            <Show when={props.store.mmErrors().apiUrl}>
              {(msg) => (
                <span class="set-problem" role="alert" data-mm-err="apiUrl">
                  {msg()}
                </span>
              )}
            </Show>
          </div>
        </div>
        <span class="set-edit">
          <Show
            when={canEditConfig() && !props.store.mmRemoving()}
            fallback={<span class="set-value">{mm().apiUrl || "not set"}</span>}
          >
            <input
              id="al-in-mm-api"
              type="url"
              class="set-input al-mm-in"
              autocomplete="off"
              spellcheck={false}
              disabled={props.store.saving()}
              placeholder="https://chat.example.com"
              value={props.store.mmApiUrlVal()}
              onFocus={() => props.store.setSel(idxOf("mmApiUrl"))}
              onInput={(e) => props.store.onMmApiUrlInput(e.currentTarget.value)}
              onKeyDown={props.store.inputBlurKeys}
            />
          </Show>
        </span>
        <span class="set-act">
          <button
            type="button"
            class="tool set-ico"
            tabindex="-1"
            disabled={!props.store.mmApiUrlDirty()}
            title="Undo change (U)"
            aria-label="Undo API URL change"
            onMouseDown={noMouseFocus}
            onClick={() => {
              props.store.setSel(idxOf("mmApiUrl"));
              props.store.undoRow("mmApiUrl");
            }}
          >
            ↶
          </button>
        </span>
      </div>

      {/* WebSocket URL */}
      <div
        id="al-row-mmWsUrl"
        data-setting="mmWsUrl"
        class="set-row"
        classList={{ "set-sel": props.store.sel() === idxOf("mmWsUrl"), "set-dirty": props.store.mmWsUrlDirty() }}
        onClick={props.store.rowClick("mmWsUrl")}
      >
        <span class="set-mark" aria-hidden="true">
          {props.store.sel() === idxOf("mmWsUrl") ? "▶" : ""}
        </span>
        <div class="set-id">
          <div class="set-head">
            <label class="set-key" for={canEditConfig() && !props.store.mmRemoving() ? "al-in-mm-ws" : undefined}>
              WebSocket URL
            </label>
            <span class="set-src">optional</span>
            <Show when={props.store.mmWsUrlDirty()}>
              <span class="set-edited">● edited</span>
            </Show>
          </div>
          <div class="set-sub">
            <span class="set-help">
              Chat server WebSocket, e.g. wss://chat.example.com/api/v4/websocket. Empty: derived from the API URL.
            </span>
            <span class="set-meta">
              <Show
                when={!props.store.mmWsUrlVal().trim() && derivedWs()}
                fallback={canEditConfig() ? "optional · derived from API URL when empty" : configReadonlyReason()}
              >
                Derived: {derivedWs()}
              </Show>
              <Show when={props.store.mmWsUrlDirty() && mm().wsUrl}>
                <span class="set-was"> · was {mm().wsUrl}</span>
              </Show>
            </span>
            <Show when={props.store.mmErrors().wsUrl}>
              {(msg) => (
                <span class="set-problem" role="alert" data-mm-err="wsUrl">
                  {msg()}
                </span>
              )}
            </Show>
          </div>
        </div>
        <span class="set-edit">
          <Show
            when={canEditConfig() && !props.store.mmRemoving()}
            fallback={<span class="set-value">{mm().wsUrl || (derivedWs() ? `derived (${derivedWs()})` : "auto")}</span>}
          >
            <input
              id="al-in-mm-ws"
              type="url"
              class="set-input al-mm-in"
              autocomplete="off"
              spellcheck={false}
              disabled={props.store.saving()}
              placeholder="wss://chat.example.com/api/v4/websocket"
              value={props.store.mmWsUrlVal()}
              onFocus={() => props.store.setSel(idxOf("mmWsUrl"))}
              onInput={(e) => props.store.onMmWsUrlInput(e.currentTarget.value)}
              onKeyDown={props.store.inputBlurKeys}
            />
          </Show>
        </span>
        <span class="set-act">
          <button
            type="button"
            class="tool set-ico"
            tabindex="-1"
            disabled={!props.store.mmWsUrlDirty()}
            title="Undo change (U)"
            aria-label="Undo WebSocket URL change"
            onMouseDown={noMouseFocus}
            onClick={() => {
              props.store.setSel(idxOf("mmWsUrl"));
              props.store.undoRow("mmWsUrl");
            }}
          >
            ↶
          </button>
        </span>
      </div>

      {/* Channel ID */}
      <div
        id="al-row-mmChannelId"
        data-setting="mmChannelId"
        class="set-row"
        classList={{ "set-sel": props.store.sel() === idxOf("mmChannelId"), "set-dirty": props.store.mmChannelIdDirty() }}
        onClick={props.store.rowClick("mmChannelId")}
      >
        <span class="set-mark" aria-hidden="true">
          {props.store.sel() === idxOf("mmChannelId") ? "▶" : ""}
        </span>
        <div class="set-id">
          <div class="set-head">
            <label class="set-key" for={canEditConfig() && !props.store.mmRemoving() ? "al-in-mm-channel" : undefined}>
              Channel ID
            </label>
            <Show when={props.store.mmChannelIdDirty()}>
              <span class="set-edited">● edited</span>
            </Show>
          </div>
          <div class="set-sub">
            <span class="set-help">
              26 lowercase letters/digits. Find it in the channel menu &gt; View Info.
            </span>
            <span class="set-meta">
              {canEditConfig() ? "26 lowercase letters or digits" : configReadonlyReason()}
              <Show when={props.store.mmChannelIdDirty() && mm().channelId}>
                <span class="set-was"> · was {mm().channelId}</span>
              </Show>
            </span>
            <Show when={props.store.mmErrors().channelId}>
              {(msg) => (
                <span class="set-problem" role="alert" data-mm-err="channelId">
                  {msg()}
                </span>
              )}
            </Show>
          </div>
        </div>
        <span class="set-edit">
          <Show
            when={canEditConfig() && !props.store.mmRemoving()}
            fallback={<span class="set-value">{mm().channelId || "not set"}</span>}
          >
            <input
              id="al-in-mm-channel"
              type="text"
              class="set-input al-mm-in"
              maxlength="26"
              autocomplete="off"
              spellcheck={false}
              disabled={props.store.saving()}
              placeholder="26 lowercase letters/digits"
              value={props.store.mmChannelIdVal()}
              onFocus={() => props.store.setSel(idxOf("mmChannelId"))}
              onInput={(e) => props.store.onMmChannelIdInput(e.currentTarget.value)}
              onKeyDown={props.store.inputBlurKeys}
            />
          </Show>
        </span>
        <span class="set-act">
          <button
            type="button"
            class="tool set-ico"
            tabindex="-1"
            disabled={!props.store.mmChannelIdDirty()}
            title="Undo change (U)"
            aria-label="Undo Channel ID change"
            onMouseDown={noMouseFocus}
            onClick={() => {
              props.store.setSel(idxOf("mmChannelId"));
              props.store.undoRow("mmChannelId");
            }}
          >
            ↶
          </button>
        </span>
      </div>

      {/* Bot token + Test + Replace / Remove */}
      <div
        id="al-row-mmToken"
        data-setting="mmToken"
        class="set-row"
        classList={{ "set-sel": props.store.sel() === idxOf("mmToken"), "set-dirty": props.store.mmTokenDirty() }}
        onClick={props.store.rowClick("mmToken")}
      >
        <span class="set-mark" aria-hidden="true">
          {props.store.sel() === idxOf("mmToken") ? "▶" : ""}
        </span>
        <div class="set-id">
          <div class="set-head">
            <label
              class="set-key"
              for={canEditToken() && !props.store.mmRemoving() && (!mm().configured || props.store.mmEditingToken()) ? "al-in-mm-token" : undefined}
            >
              Bot token
            </label>
            <span
              class={`set-src ${mm().source === "file" ? "set-src-flag" : mm().configured ? "set-src-web" : ""}`}
              data-mm-token-badge
            >
              {mm().source === "file" ? "set in deployment" : mm().configured ? "Configured" : "not set"}
            </span>
            <Show when={props.store.mmTokenDirty()}>
              <span class="set-edited">● {props.store.mmRemoving() ? "removing" : "edited"}</span>
            </Show>
          </div>
          <div class="set-sub">
            <span class="set-help">Mattermost-compatible bot access token. Write-only: stored sealed and never shown again.</span>
            <span class="set-meta">
              <Show
                when={canEditToken()}
                fallback={tokenReadonlyReason()}
              >
                {props.store.mmRemoving()
                  ? "Will be removed when you Save."
                  : mm().configured && props.store.mmEditingToken()
                    ? "Enter a new token and Save to replace; Cancel keeps the stored token."
                    : mm().configured
                      ? "Leave unchanged to keep the stored token · Replace changes it · Remove clears configuration on Save."
                      : "Applied by Save with 2FA step-up."}
              </Show>
            </span>
            <Show when={props.store.mmErrors().token}>
              {(msg) => (
                <span class="set-problem" role="alert" data-mm-err="token">
                  {msg()}
                </span>
              )}
            </Show>
          </div>
        </div>
        <span class="set-edit">
          <Show
            when={canEditToken()}
            fallback={
              <span class="al-token-editor">
                <span class="al-token-masked-wrap">
                  <Show when={mm().configured || mm().source === "file"}>
                    <span class="al-token-masked" aria-hidden="true">••••••••••••</span>
                  </Show>
                  <span class="set-value" data-mm-token-readonly>
                    {mm().source === "file" ? "set in deployment" : mm().configured ? "Configured" : "not set"}
                  </span>
                  <Show when={v().canManageBot && (mm().configured || mm().source === "file")}>
                    <button
                      type="button"
                      class="btn al-mm-test"
                      disabled={props.store.saving() || props.store.mmTest()?.state === "running"}
                      onMouseDown={noMouseFocus}
                      onClick={() => {
                        props.store.setSel(idxOf("mmToken"));
                        void props.store.runMmTest();
                      }}
                    >
                      {props.store.mmTest()?.state === "running" ? "<Testing…>" : "<Test>"}
                    </button>
                  </Show>
                </span>
                <MmTestStatus test={props.store.mmTest()} />
              </span>
            }
          >
            <Switch>
              <Match when={props.store.mmRemoving()}>
                <span class="al-token-row">
                  <span class="set-value al-token-clearing">will remove on save</span>
                  <button
                    type="button"
                    class="btn al-mm-keep"
                    disabled={props.store.saving()}
                    onMouseDown={noMouseFocus}
                    onClick={() => {
                      props.store.setSel(idxOf("mmToken"));
                      props.store.toggleRemoveMm();
                    }}
                  >
                    &lt;Keep&gt;
                  </button>
                </span>
              </Match>
              <Match when={mm().configured && !props.store.mmEditingToken()}>
                <span class="al-token-editor">
                  <span class="al-token-row">
                    <span class="al-token-masked" aria-label="Mattermost-compatible bot token is configured">
                      ••••••••••••
                    </span>
                    <button
                      type="button"
                      class="btn al-mm-replace"
                      disabled={props.store.saving()}
                      onMouseDown={noMouseFocus}
                      onClick={() => {
                        props.store.setSel(idxOf("mmToken"));
                        props.store.startReplaceMmToken();
                      }}
                    >
                      &lt;Replace&gt;
                    </button>
                    <button
                      type="button"
                      class="btn al-mm-test"
                      disabled={props.store.saving() || props.store.mmTest()?.state === "running"}
                      onMouseDown={noMouseFocus}
                      onClick={() => {
                        props.store.setSel(idxOf("mmToken"));
                        void props.store.runMmTest();
                      }}
                    >
                      {props.store.mmTest()?.state === "running" ? "<Testing…>" : "<Test>"}
                    </button>
                    <button
                      type="button"
                      class="btn al-mm-remove"
                      disabled={props.store.saving()}
                      onMouseDown={noMouseFocus}
                      onClick={() => {
                        props.store.setSel(idxOf("mmToken"));
                        props.store.toggleRemoveMm();
                      }}
                    >
                      &lt;Remove&gt;
                    </button>
                  </span>
                  <MmTestStatus test={props.store.mmTest()} />
                </span>
              </Match>
              <Match when={true}>
                <span class="al-token-editor">
                  <span class="al-token-line">
                    <input
                      id="al-in-mm-token"
                      type="password"
                      class="set-input al-token-in"
                      autocomplete="new-password"
                      spellcheck={false}
                      disabled={props.store.saving()}
                      placeholder={mm().configured ? "paste new bot token" : "bot access token"}
                      value={props.store.draftMmToken()}
                      onFocus={() => props.store.setSel(idxOf("mmToken"))}
                      onInput={(e) => props.store.onMmTokenInput(e.currentTarget.value)}
                      onKeyDown={props.store.inputBlurKeys}
                    />
                    <button
                      type="button"
                      class="btn al-mm-test"
                      disabled={props.store.saving() || props.store.mmTest()?.state === "running"}
                      onMouseDown={noMouseFocus}
                      onClick={() => {
                        props.store.setSel(idxOf("mmToken"));
                        void props.store.runMmTest();
                      }}
                    >
                      {props.store.mmTest()?.state === "running" ? "<Testing…>" : "<Test>"}
                    </button>
                  </span>
                  <Show when={mm().configured && props.store.mmEditingToken()}>
                    <span class="al-token-btns">
                      <button
                        type="button"
                        class="btn al-mm-cancel"
                        disabled={props.store.saving()}
                        onMouseDown={noMouseFocus}
                        onClick={() => {
                          props.store.setSel(idxOf("mmToken"));
                          props.store.cancelReplaceMmToken();
                        }}
                      >
                        &lt;Cancel&gt;
                      </button>
                      <button
                        type="button"
                        class="btn al-mm-remove"
                        disabled={props.store.saving()}
                        onMouseDown={noMouseFocus}
                        onClick={() => {
                          props.store.setSel(idxOf("mmToken"));
                          props.store.toggleRemoveMm();
                        }}
                      >
                        &lt;Remove&gt;
                      </button>
                    </span>
                  </Show>
                  <MmTestStatus test={props.store.mmTest()} />
                </span>
              </Match>
            </Switch>
          </Show>
        </span>
        <span class="set-act">
          <button
            type="button"
            class="tool set-ico"
            tabindex="-1"
            disabled={!props.store.mmTokenDirty()}
            title="Undo change (U)"
            aria-label="Undo Mattermost-compatible token change"
            onMouseDown={noMouseFocus}
            onClick={() => {
              props.store.setSel(idxOf("mmToken"));
              props.store.undoRow("mmToken");
            }}
          >
            ↶
          </button>
          <button
            type="button"
            class="tool set-ico"
            tabindex="-1"
            data-act="mm-remove"
            disabled={!canEditToken() || !mm().configured}
            title={props.store.mmRemoving() ? "Keep Mattermost-compatible configuration" : "Remove Mattermost-compatible configuration on Save"}
            aria-label="Remove Mattermost-compatible configuration"
            onMouseDown={noMouseFocus}
            onClick={() => {
              props.store.setSel(idxOf("mmToken"));
              props.store.toggleRemoveMm();
            }}
          >
            ×
          </button>
        </span>
      </div>
    </section>
  );
}

export function DeliverySection(props: { store: AlertsPanelStore }): JSX.Element {
  const v = () => props.store.view()!;
  const val = () => props.store.deliveryVal();

  return (
    <section class="set-group" aria-label="Delivery">
      <h3 class="set-group-title">DELIVERY</h3>
      <div
        id="al-row-delivery"
        data-setting="delivery"
        class="set-row"
        classList={{ "set-sel": props.store.sel() === idxOf("delivery"), "set-dirty": props.store.deliveryDirty() }}
        onClick={props.store.rowClick("delivery")}
      >
        <span class="set-mark" aria-hidden="true">
          {props.store.sel() === idxOf("delivery") ? "▶" : ""}
        </span>
        <div class="set-id">
          <div class="set-head">
            <label class="set-key" for={v().canManageBot ? "al-in-delivery" : undefined}>
              Deliver alerts to
            </label>
            <Show when={props.store.deliveryDirty()}>
              <span class="set-edited">● edited</span>
            </Show>
          </div>
          <div class="set-sub">
            <span class="set-help">Choose which chat channel receives alerts and test messages for this cluster.</span>
            <span class="set-meta">
              default Telegram{!v().canManageBot ? ` · ${SUPER_ADMIN_ONLY}` : ""}
              <Show when={props.store.deliveryDirty()}>
                <span class="set-was"> · was {deliveryLabel(effectiveDelivery(v().settings))}</span>
              </Show>
            </span>
          </div>
        </div>
        <span class="set-edit">
          <Show when={v().canManageBot} fallback={<span class="set-value" data-delivery-readonly>{deliveryLabel(val())}</span>}>
            <Select
              id="al-in-delivery"
              value={val()}
              options={DELIVERY_OPTIONS}
              onChange={(next) => {
                props.store.setSel(idxOf("delivery"));
                props.store.editSettings((st) => void (st.delivery = next as DeliveryChannel));
              }}
            />
          </Show>
        </span>
        <RowEditIcons
          resetDisabled={!v().canManageBot || val() === "telegram"}
          resetTitle="Reset to default (Telegram) (R)"
          resetLabel="Reset deliver alerts to default"
          onReset={() => {
            props.store.setSel(idxOf("delivery"));
            props.store.resetRowToDefault("delivery");
          }}
          undoDisabled={!props.store.deliveryDirty()}
          undoLabel="Undo deliver alerts change"
          onUndo={() => {
            props.store.setSel(idxOf("delivery"));
            props.store.undoRow("delivery");
          }}
        />
      </div>
    </section>
  );
}
