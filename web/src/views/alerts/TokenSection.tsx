// ALERTS switch, Alert channel type selector, and Telegram Bot token row of ClusterAlertsPanel.

import { Match, Show, Switch, type JSX } from "solid-js";
import { InfoTip } from "../../components/InfoTip";
import { Select } from "../../components/Select";
import {
  CHANNEL_TYPE_OPTIONS,
  deliveryLabel,
  effectiveDelivery,
  inferredChannelType,
  type ChannelType,
} from "./mattermost";
import { formatTokenProblem, noMouseFocus, RowEditIcons, SUPER_ADMIN_ONLY, tokenTestText } from "./shared";
import type { AlertsPanelStore } from "./store";

export function TokenRow(props: { store: AlertsPanelStore }): JSX.Element {
  const v = () => props.store.view()!;
  const problem = () => formatTokenProblem(v().tokenProblem);

  return (
    <div
      id="al-row-token"
      data-setting="token"
      class="set-row"
      classList={{ "set-sel": props.store.isSel("token"), "set-dirty": props.store.tokenDirty() }}
      onClick={props.store.rowClick("token")}
    >
      <span class="set-mark" aria-hidden="true">
        {props.store.isSel("token") ? "▶" : ""}
      </span>
      <div class="set-id">
        <div class="set-head">
          <label class="set-key" for={props.store.canEditToken() && !props.store.clearToken() && (!v().tokenSet || props.store.editingToken()) ? "al-in-token" : undefined}>
            Bot token
          </label>
          <InfoTip
            id="al-help-token"
            for="al-in-token"
            label="Info for Bot token"
            text="Telegram bot token from @BotFather. Sent once, stored sealed, and never shown again."
          />
          <span class={`set-src ${v().tokenSet ? (v().tokenSource === "file" ? "set-src-flag" : "set-src-web") : ""}`} data-token-badge>
            {v().tokenSet ? (v().tokenSource === "file" ? "set · file" : "set") : "not set"}
          </span>
          <Show when={props.store.tokenDirty()}>
            <span class="set-edited">● {props.store.clearToken() ? "clearing" : "edited"}</span>
          </Show>
        </div>
        <div class="set-sub">
          <span class="set-meta">
            <Show when={!v().canManageBot}>{SUPER_ADMIN_ONLY}</Show>
            <Show when={v().canManageBot && !v().tokenStorable}>
              {v().tokenSource === "file"
                ? "Managed by the deployment (alerts.telegram.*)."
                : "No sealing key on this server; set the token in your Helm values (alerts.telegram.*)."}
            </Show>
            <Show when={v().canManageBot && v().tokenStorable}>
              {props.store.clearToken()
                ? "Will be cleared when you Save."
                : v().tokenSet && props.store.editingToken()
                  ? props.store.tokenTest()?.state === "ok"
                    ? "Verified — click Save token (or Save) to replace the stored token (needs 2FA step-up)."
                    : "Test the new token before saving; cancelling keeps the current token."
                  : v().tokenSet
                    ? "Click Edit to replace (tested before saving) · × clears the stored token on Save."
                    : props.store.draftToken().trim()
                      ? "New token will be verified and sealed when you Save (needs 2FA step-up)."
                      : "Paste the token and Test or Save (needs 2FA step-up)."}
            </Show>
          </span>
          <Show when={!v().tokenSet && problem()}>
            <span class="set-problem" role="alert" data-token-problem>
              {problem()}
            </span>
          </Show>
        </div>
      </div>
      <span class="set-edit">
        <Show
          when={props.store.canEditToken()}
          fallback={
            <span class="al-token-editor">
              <span class="al-token-masked-wrap">
                <Show when={v().tokenSet}>
                  <span class="al-token-masked" aria-hidden="true">••••••••••••</span>
                </Show>
                <span class="set-value" data-token-readonly>
                  {v().tokenSet ? `set (${v().tokenSource === "file" ? "deployment Secret" : "stored"})` : "not set"}
                </span>
                <Show when={v().canManageBot && v().tokenSet}>
                  <button
                    type="button"
                    class="btn al-token-test"
                    disabled={props.store.tokenSaving() || props.store.saving() || props.store.tokenTest()?.state === "running"}
                    onMouseDown={noMouseFocus}
                    onClick={() => {
                      props.store.setSelRow("token");
                      void props.store.runTokenTest();
                    }}
                  >
                    {props.store.tokenTest()?.state === "running" ? "<Testing…>" : "<Test>"}
                  </button>
                </Show>
              </span>
              <Show when={props.store.tokenTest()}>
                {(tt) => (
                  <span
                    class="al-token-test-state"
                    classList={{
                      "al-token-ok": tt().state === "ok",
                      "al-token-err": tt().state === "err",
                    }}
                    role={tt().state === "err" ? "alert" : "status"}
                  >
                    {tokenTestText(tt(), false)}
                  </span>
                )}
              </Show>
            </span>
          }
        >
          <Switch>
            <Match when={props.store.clearToken()}>
              <span class="set-value al-token-clearing">will clear on save</span>
            </Match>
            <Match when={v().tokenSet && !props.store.editingToken()}>
              <span class="al-token-editor">
                <span class="al-token-row">
                  <span class="al-token-masked" aria-label="bot token is set">••••••••••••</span>
                  <button
                    type="button"
                    class="btn al-token-edit"
                    disabled={props.store.saving() || props.store.tokenSaving()}
                    onMouseDown={noMouseFocus}
                    onClick={() => {
                      props.store.setSelRow("token");
                      props.store.startEditToken();
                    }}
                  >
                    &lt;Edit&gt;
                  </button>
                  <button
                    type="button"
                    class="btn al-token-test"
                    disabled={props.store.tokenSaving() || props.store.saving() || props.store.tokenTest()?.state === "running"}
                    onMouseDown={noMouseFocus}
                    onClick={() => {
                      props.store.setSelRow("token");
                      void props.store.runTokenTest();
                    }}
                  >
                    {props.store.tokenTest()?.state === "running" ? "<Testing…>" : "<Test>"}
                  </button>
                </span>
                <Show when={props.store.tokenTest()}>
                  {(tt) => (
                    <span
                      class="al-token-test-state"
                      classList={{
                        "al-token-ok": tt().state === "ok",
                        "al-token-err": tt().state === "err",
                      }}
                      role={tt().state === "err" ? "alert" : "status"}
                    >
                      {tokenTestText(tt(), false)}
                    </span>
                  )}
                </Show>
              </span>
            </Match>
            <Match when={true}>
              <span class="al-token-editor">
                <span class="al-token-line">
                  <input
                    id="al-in-token"
                    type="password"
                    class="set-input al-token-in"
                    autocomplete="new-password"
                    spellcheck={false}
                    aria-describedby="al-help-token"
                    disabled={props.store.tokenSaving() || props.store.saving()}
                    placeholder={v().tokenSet ? "paste new bot token" : "paste bot token · 123456:ABC…"}
                    value={props.store.draftToken()}
                    onFocus={() => props.store.setSelRow("token")}
                    onInput={(e) => props.store.onTokenInput(e.currentTarget.value)}
                    onKeyDown={(e) => props.store.onTokenKeyDown(e)}
                  />
                  <Show when={!v().tokenSet}>
                    <button
                      type="button"
                      class="btn al-token-test"
                      disabled={props.store.tokenSaving() || props.store.saving() || props.store.tokenTest()?.state === "running" || props.store.draftToken().trim() === ""}
                      onMouseDown={noMouseFocus}
                      onClick={() => {
                        props.store.setSelRow("token");
                        void props.store.runTokenTest();
                      }}
                    >
                      {props.store.tokenTest()?.state === "running" ? "<Testing…>" : "<Test>"}
                    </button>
                  </Show>
                </span>
                <Show when={v().tokenSet && props.store.editingToken()}>
                  <span class="al-token-btns">
                    <button
                      type="button"
                      class="btn al-token-test"
                      disabled={props.store.tokenSaving() || props.store.saving() || props.store.tokenTest()?.state === "running" || props.store.draftToken().trim() === ""}
                      onMouseDown={noMouseFocus}
                      onClick={() => {
                        props.store.setSelRow("token");
                        void props.store.runTokenTest();
                      }}
                    >
                      {props.store.tokenTest()?.state === "running" ? "<Testing…>" : "<Test>"}
                    </button>
                    <button
                      type="button"
                      class="btn al-token-save"
                      disabled={props.store.tokenSaving() || props.store.saving() || props.store.tokenTest()?.state !== "ok"}
                      title={props.store.tokenTest()?.state === "ok" ? "Save the verified bot token (needs 2FA step-up)" : "Test the new bot token first"}
                      onMouseDown={noMouseFocus}
                      onClick={() => {
                        props.store.setSelRow("token");
                        void props.store.saveEditedToken();
                      }}
                    >
                      {props.store.tokenSaving() ? "<Saving…>" : "<Save token>"}
                    </button>
                    <button
                      type="button"
                      class="btn al-token-cancel"
                      disabled={props.store.tokenSaving() || props.store.saving()}
                      onMouseDown={noMouseFocus}
                      onClick={() => {
                        props.store.setSelRow("token");
                        props.store.cancelEditToken();
                      }}
                    >
                      &lt;Cancel&gt;
                    </button>
                  </span>
                </Show>
                <Show when={props.store.tokenTest()}>
                  {(tt) => (
                    <span
                      class="al-token-test-state"
                      classList={{
                        "al-token-ok": tt().state === "ok",
                        "al-token-err": tt().state === "err",
                      }}
                      role={tt().state === "err" ? "alert" : "status"}
                    >
                      {tokenTestText(tt(), Boolean(v().tokenSet && props.store.editingToken()))}
                    </span>
                  )}
                </Show>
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
          disabled={!props.store.tokenDirty()}
          title="Undo token change (U)"
          aria-label="Undo bot token change"
          onMouseDown={noMouseFocus}
          onClick={() => {
            props.store.setSelRow("token");
            props.store.undoRow("token");
          }}
        >
          ↶
        </button>
        <button
          type="button"
          class="tool set-ico"
          tabindex="-1"
          data-act="token-clear"
          disabled={!props.store.canEditToken() || !v().tokenSet}
          title={props.store.clearToken() ? "Keep the stored token (x)" : "Clear the stored token on Save (x)"}
          aria-label="Clear bot token"
          onMouseDown={noMouseFocus}
          onClick={() => {
            props.store.setSelRow("token");
            props.store.toggleClearToken();
          }}
        >
          ×
        </button>
      </span>
    </div>
  );
}

export function AlertsSwitchSection(props: { store: AlertsPanelStore }): JSX.Element {
  const v = () => props.store.view()!;
  const enabledSourceLabel = () => (v().enabledSource === "web" ? "web" : v().enabledSource === "deployment" ? "deployment" : "default");
  const enabledSourceCls = () => (v().enabledSource === "web" ? "set-src-web" : v().enabledSource === "deployment" ? "set-src-flag" : "");
  const channelVal = () => props.store.channelTypeVal();
  const initialChannelLabel = () => {
    const savedDel = effectiveDelivery(v().settings);
    return savedDel ? deliveryLabel(savedDel) : deliveryLabel(inferredChannelType(v()));
  };

  return (
    <section class="set-group" aria-label="Alerts">
      <h3 class="set-group-title">ALERTS</h3>

      {/* Alerts on/off switch */}
      <div
        id="al-row-enabled"
        data-setting="enabled"
        class="set-row"
        classList={{ "set-sel": props.store.isSel("enabled"), "set-dirty": props.store.enabledDirty() }}
        onClick={props.store.rowClick("enabled")}
      >
        <span class="set-mark" aria-hidden="true">
          {props.store.isSel("enabled") ? "▶" : ""}
        </span>
        <div class="set-id">
          <div class="set-head">
            <span class="set-key">Alerts</span>
            <InfoTip
              id="al-help-enabled"
              for="al-in-enabled"
              label="Info for Alerts"
              text={
                props.store.enabledVal()
                  ? "Watch this cluster and deliver alerts to its configured chat channels across every replica without a restart."
                  : "Alerts are off for this cluster. Turn on to configure chat channels, rules, and the group assistant."
              }
              data={{ "data-alerts-summary": "" }}
            />
            <span class={`set-src ${enabledSourceCls()}`} data-switch-source>
              {enabledSourceLabel()}
            </span>
            <Show when={props.store.enabledDirty()}>
              <span class="set-edited">● edited</span>
            </Show>
          </div>
          <div class="set-sub">
            <span class="set-meta">
              {v().primary ? `deployment default ${v().deploymentEnabled ? "on" : "off"}` : "default off"}
              <Show when={props.store.enabledDirty()}>
                <span class="set-was"> · was {v().enabled ? "on" : "off"}</span>
              </Show>
            </span>
          </div>
        </div>
        <span class="set-edit">
          <button
            id="al-in-enabled"
            type="button"
            role="checkbox"
            aria-checked={props.store.enabledVal()}
            aria-label="Alerts enabled"
            aria-describedby="al-help-enabled"
            class={`set-bool ${props.store.enabledVal() ? "set-bool-on" : "set-bool-off"}`}
            tabindex="-1"
            onMouseDown={noMouseFocus}
            onClick={() => {
              props.store.setSelRow("enabled");
              props.store.setDraftEnabled(!props.store.enabledVal());
              props.store.focusList();
            }}
          >
            {props.store.enabledVal() ? "[x] on" : "[ ] off"}
          </button>
        </span>
        <RowEditIcons
          resetDisabled={props.store.enabledVal() === v().deploymentEnabled}
          resetTitle={`Reset to default (${v().deploymentEnabled ? "on" : "off"}) (R)`}
          resetLabel="Reset alerts switch to default"
          onReset={() => {
            props.store.setSelRow("enabled");
            props.store.resetRowToDefault("enabled");
          }}
          undoDisabled={!props.store.enabledDirty()}
          undoLabel="Undo alerts switch change"
          onUndo={() => {
            props.store.setSelRow("enabled");
            props.store.undoRow("enabled");
          }}
        />
      </div>

      {/* Alert channel type (only shown when Alerts is on) */}
      <Show when={props.store.enabledVal()}>
        <div
          id="al-row-delivery"
          data-setting="delivery"
          class="set-row"
          classList={{ "set-sel": props.store.isSel("delivery"), "set-dirty": props.store.deliveryDirty() }}
          onClick={props.store.rowClick("delivery")}
        >
          <span class="set-mark" aria-hidden="true">
            {props.store.isSel("delivery") ? "▶" : ""}
          </span>
          <div class="set-id">
            <div class="set-head">
              <label class="set-key" for={v().canManageBot ? "al-in-delivery" : undefined}>
                Alert channel type
              </label>
              <InfoTip
                id="al-help-delivery"
                for="al-in-delivery"
                label="Info for Alert channel type"
                text="Choose whether alerts and bot replies use Telegram, a Mattermost-compatible server, or both."
              />
              <Show when={props.store.deliveryDirty()}>
                <span class="set-edited">● edited</span>
              </Show>
            </div>
            <div class="set-sub">
              <span class="set-meta">
                <Show when={!v().canManageBot}>{SUPER_ADMIN_ONLY}</Show>
                <Show when={props.store.deliveryDirty()}>
                  <span class="set-was">{v().canManageBot ? "" : " · "}was {initialChannelLabel()}</span>
                </Show>
              </span>
            </div>
          </div>
          <span class="set-edit">
            <Show when={v().canManageBot} fallback={<span class="set-value" data-delivery-readonly>{deliveryLabel(channelVal())}</span>}>
              <Select
                id="al-in-delivery"
                aria-describedby="al-help-delivery"
                value={channelVal()}
                options={CHANNEL_TYPE_OPTIONS}
                onChange={(next) => {
                  props.store.setSelRow("delivery");
                  props.store.setChannelType(next as ChannelType);
                  props.store.focusList();
                }}
              />
            </Show>
          </span>
          <span class="set-act al-group-act">
            <button
              type="button"
              class="tool set-ico"
              tabindex="-1"
              data-act="test"
              disabled={!props.store.canSendTest()}
              title={!v().enabled ? "Save with Alerts on first" : !props.store.canSendTest() ? "Link a group or channel first" : "Send test message (t)"}
              aria-label="Send test message"
              onMouseDown={noMouseFocus}
              onClick={() => {
                props.store.setSelRow("delivery");
                void props.store.doTest();
              }}
            >
              ▶
            </button>
            <button
              type="button"
              class="tool set-ico"
              tabindex="-1"
              data-act="refresh"
              title="Refresh status and delivery log (r)"
              aria-label="Refresh status"
              onMouseDown={noMouseFocus}
              onClick={() => {
                props.store.setSelRow("delivery");
                void props.store.load(false).then(() => props.store.flash("alerts refreshed"));
              }}
            >
              ↻
            </button>
            <button
              type="button"
              class="tool set-ico"
              tabindex="-1"
              disabled={!v().canManageBot || props.store.deliveryVal() === ""}
              title="Reset to default (auto) (R)"
              aria-label="Reset deliver alerts to default"
              onMouseDown={noMouseFocus}
              onClick={() => {
                props.store.setSelRow("delivery");
                props.store.resetRowToDefault("delivery");
              }}
            >
              ↺
            </button>
            <button
              type="button"
              class="tool set-ico"
              tabindex="-1"
              disabled={!props.store.deliveryDirty()}
              title="Undo change (U)"
              aria-label="Undo deliver alerts change"
              onMouseDown={noMouseFocus}
              onClick={() => {
                props.store.setSelRow("delivery");
                props.store.undoRow("delivery");
              }}
            >
              ↶
            </button>
          </span>
        </div>
      </Show>
    </section>
  );
}
