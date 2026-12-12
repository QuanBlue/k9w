// TELEGRAM GROUP section of ClusterAlertsPanel: linked group status, link code, test, refresh, unlink.

import { Show, type JSX } from "solid-js";
import { formatLocaleTime } from "../../timezone";
import { idxOf, noMouseFocus, SUPER_ADMIN_ONLY, when } from "./shared";
import type { AlertsPanelStore } from "./store";

export function GroupSection(props: { store: AlertsPanelStore }): JSX.Element {
  const v = () => props.store.view()!;
  const fromFile = () => props.store.tgLinkFromFile();

  return (
    <section class="set-group" aria-label="Telegram group">
      <h3 class="set-group-title">TELEGRAM GROUP</h3>
      <div
        id="al-row-group"
        data-setting="group"
        class="set-row"
        classList={{ "set-sel": props.store.sel() === idxOf("group") }}
        onClick={props.store.rowClick("group")}
      >
        <span class="set-mark" aria-hidden="true">
          {props.store.sel() === idxOf("group") ? "▶" : ""}
        </span>
        <div class="set-id">
          <div class="set-head">
            <span class="set-key">Linked group</span>
            <span class={`set-src ${fromFile() ? "set-src-flag" : v().linked ? "set-src-web" : ""}`} data-group-badge>
              {fromFile() ? "Set in the deployment (Helm)" : v().linked ? "linked" : "not linked"}
            </span>
            <Show when={v().status.botName}>
              <span class="set-src">@{v().status.botName}</span>
            </Show>
          </div>
          <div class="set-sub">
            <span class="set-help" data-group>
              {v().linked
                ? fromFile()
                  ? `${v().chatTitle || "(no title)"} · Set in the deployment (Helm)`
                  : `${v().chatTitle || "(no title)"} · linked ${when(v().linkedAt)}`
                : fromFile()
                  ? "Invalid Telegram chatId in the deployment (Helm)."
                  : "Generate a one-time link code and send /link <code> inside the Telegram group."}
            </span>
            <span class="set-meta">
              Last poll: {when(v().status.lastPoll)}
              {v().status.replica ? ` by ${v().status.replica}` : ""}
              {v().publicURL ? ` · Links: ${v().publicURL}` : ""}
              <Show when={!props.store.code() && v().codeExpires}> · Link code waiting until {when(v().codeExpires)}</Show>
            </span>
            <Show when={v().status.lastError}>
              <span class="set-problem" role="alert" data-last-error>
                Last error: {v().status.lastError} ({when(v().status.lastErrorAt)})
              </span>
            </Show>
          </div>
        </div>
        <span class="set-edit">
          <span class="set-value">{v().linked ? v().chatTitle || "linked" : "not linked"}</span>
        </span>
        <span class="set-act al-group-act">
          <button
            type="button"
            class="tool set-ico"
            tabindex="-1"
            data-act="link"
            disabled={!v().canManageBot || !v().enabled || fromFile()}
            title={
              fromFile()
                ? "Set in the deployment (Helm)"
                : !v().canManageBot
                  ? SUPER_ADMIN_ONLY
                  : !v().enabled
                    ? "Turn alerts on and save first"
                    : "Generate one-time link code (l)"
            }
            aria-label="Generate link code"
            onMouseDown={noMouseFocus}
            onClick={() => {
              props.store.setSel(idxOf("group"));
              void props.store.doLinkCode("telegram");
            }}
          >
            #
          </button>
          <button
            type="button"
            class="tool set-ico"
            tabindex="-1"
            data-act="test"
            disabled={!props.store.canSendTest()}
            title={!v().enabled ? "Alerts are off" : !props.store.canSendTest() ? "Link a group or channel first" : "Send test message (t)"}
            aria-label="Send test message"
            onMouseDown={noMouseFocus}
            onClick={() => {
              props.store.setSel(idxOf("group"));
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
              props.store.setSel(idxOf("group"));
              void props.store.load(false).then(() => props.store.flash("alerts refreshed"));
            }}
          >
            ↻
          </button>
          <button
            type="button"
            class="tool set-ico"
            tabindex="-1"
            data-act="unlink"
            disabled={!v().canManageBot || !v().linked || fromFile()}
            title={fromFile() ? "Set in the deployment (Helm)" : !v().canManageBot ? SUPER_ADMIN_ONLY : "Unlink the Telegram group (u)"}
            aria-label="Unlink Telegram group"
            onMouseDown={noMouseFocus}
            onClick={() => {
              props.store.setSel(idxOf("group"));
              props.store.askUnlink("telegram");
            }}
          >
            ×
          </button>
        </span>
      </div>
      <Show when={props.store.code()?.channel === "telegram" ? props.store.code() : null}>
        {(c) => (
          <div class="al-code" role="status" data-link-code>
            <p>
              In the group, send <code>/link {c().code}</code>
            </p>
            <p class="set-meta">The code works once, until {formatLocaleTime(c().expires)}. It is not shown again.</p>
          </div>
        )}
      </Show>
    </section>
  );
}
