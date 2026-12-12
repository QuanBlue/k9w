// SWITCH & BOT section of ClusterAlertsPanel: Alerts on/off switch and write-only Bot token editor.

import { Match, Show, Switch, type JSX } from "solid-js";
import { idxOf, noMouseFocus, RowEditIcons, SUPER_ADMIN_ONLY, tokenTestText } from "./shared";
import type { AlertsPanelStore } from "./store";

function TokenRow(props: { store: AlertsPanelStore }): JSX.Element {
  const v = () => props.store.view()!;

  return (
    <div
      id="al-row-token"
      data-setting="token"
      class="set-row"
      classList={{ "set-sel": props.store.sel() === idxOf("token"), "set-dirty": props.store.tokenDirty() }}
      onClick={props.store.rowClick("token")}
    >
      <span class="set-mark" aria-hidden="true">
        {props.store.sel() === idxOf("token") ? "▶" : ""}
      </span>
      <div class="set-id">
        <div class="set-head">
          <label class="set-key" for={props.store.canEditToken() && !props.store.clearToken() && (!v().tokenSet || props.store.editingToken()) ? "al-in-token" : undefined}>
            Bot token
          </label>
          <span class={`set-src ${v().tokenSet ? (v().tokenSource === "file" ? "set-src-flag" : "set-src-web") : ""}`} data-token-badge>
            {v().tokenSet ? (v().tokenSource === "file" ? "set · file" : "set") : "not set"}
          </span>
          <Show when={props.store.tokenDirty()}>
            <span class="set-edited">● {props.store.clearToken() ? "clearing" : "edited"}</span>
          </Show>
        </div>
        <div class="set-sub">
          <span class="set-help">Telegram bot token from @BotFather. Sent once, stored sealed, and never shown again.</span>
          <span class="set-meta">
            <Show when={!v().canManageBot}>{SUPER_ADMIN_ONLY}</Show>
            <Show when={v().canManageBot && !v().tokenStorable}>
              {v().tokenSource === "file"
                ? "Managed by the deployment (alerts.telegram.*)."
                : "This installation has no key to store a token; set it in alerts.telegram.*."}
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
                      ? "New token will be sealed when you Save (needs 2FA step-up)."
                      : "Applied by Save with 2FA step-up."}
            </Show>
          </span>
          <Show when={!v().tokenSet && v().tokenProblem}>
            <span class="set-problem" role="alert" data-token-problem>
              {v().tokenProblem}
            </span>
          </Show>
        </div>
      </div>
      <span class="set-edit">
        <Show
          when={props.store.canEditToken()}
          fallback={
            <span class="al-token-masked-wrap">
              <Show when={v().tokenSet}>
                <span class="al-token-masked" aria-hidden="true">••••••••••••</span>
              </Show>
              <span class="set-value" data-token-readonly>
                {v().tokenSet ? `set (${v().tokenSource === "file" ? "deployment Secret" : "stored"})` : "not set"}
              </span>
            </span>
          }
        >
          <Switch>
            <Match when={props.store.clearToken()}>
              <span class="set-value al-token-clearing">will clear on save</span>
            </Match>
            <Match when={v().tokenSet && !props.store.editingToken()}>
              <span class="al-token-row">
                <span class="al-token-masked" aria-label="bot token is set">••••••••••••</span>
                <button
                  type="button"
                  class="btn al-token-edit"
                  disabled={props.store.saving() || props.store.tokenSaving()}
                  onMouseDown={noMouseFocus}
                  onClick={() => {
                    props.store.setSel(idxOf("token"));
                    props.store.startEditToken();
                  }}
                >
                  &lt;Edit&gt;
                </button>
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
                    disabled={props.store.tokenSaving() || props.store.saving()}
                    placeholder={v().tokenSet ? "paste new bot token" : "not set · 123456:ABC…"}
                    value={props.store.draftToken()}
                    onFocus={() => props.store.setSel(idxOf("token"))}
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
                        props.store.setSel(idxOf("token"));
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
                        props.store.setSel(idxOf("token"));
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
                        props.store.setSel(idxOf("token"));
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
                        props.store.setSel(idxOf("token"));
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
            props.store.setSel(idxOf("token"));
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
            props.store.setSel(idxOf("token"));
            props.store.toggleClearToken();
          }}
        >
          ×
        </button>
      </span>
    </div>
  );
}

export function SwitchBotSection(props: { store: AlertsPanelStore }): JSX.Element {
  const v = () => props.store.view()!;
  const enabledSourceLabel = () => (v().enabledSource === "web" ? "web" : v().enabledSource === "deployment" ? "deployment" : "default");
  const enabledSourceCls = () => (v().enabledSource === "web" ? "set-src-web" : v().enabledSource === "deployment" ? "set-src-flag" : "");

  return (
    <section class="set-group" aria-label="Switch and bot">
      <h3 class="set-group-title">{"SWITCH & BOT"}</h3>

      {/* Alerts on/off switch */}
      <div
        id="al-row-enabled"
        data-setting="enabled"
        class="set-row"
        classList={{ "set-sel": props.store.sel() === idxOf("enabled"), "set-dirty": props.store.enabledDirty() }}
        onClick={props.store.rowClick("enabled")}
      >
        <span class="set-mark" aria-hidden="true">
          {props.store.sel() === idxOf("enabled") ? "▶" : ""}
        </span>
        <div class="set-id">
          <div class="set-head">
            <span class="set-key">Alerts</span>
            <span class={`set-src ${enabledSourceCls()}`} data-switch-source>
              {enabledSourceLabel()}
            </span>
            <Show when={props.store.enabledDirty()}>
              <span class="set-edited">● edited</span>
            </Show>
          </div>
          <div class="set-sub">
            <span class="set-help">Watch this cluster and deliver alerts to its configured chat channels across every replica without a restart.</span>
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
            class={`set-bool ${props.store.enabledVal() ? "set-bool-on" : "set-bool-off"}`}
            tabindex="-1"
            onMouseDown={noMouseFocus}
            onClick={() => {
              props.store.setSel(idxOf("enabled"));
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
            props.store.setSel(idxOf("enabled"));
            props.store.resetRowToDefault("enabled");
          }}
          undoDisabled={!props.store.enabledDirty()}
          undoLabel="Undo alerts switch change"
          onUndo={() => {
            props.store.setSel(idxOf("enabled"));
            props.store.undoRow("enabled");
          }}
        />
      </div>

      {/* Bot token (write-only secret row, applied on Save with step-up) */}
      <TokenRow store={props.store} />
    </section>
  );
}
