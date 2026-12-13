// TELEGRAM section of ClusterAlertsPanel: bot token (sealed; Test) and linked group
// (one-time link code flow, status, unlink) grouped in a card like Admin > AI.

import { Show, type JSX } from "solid-js";
import { InfoTip } from "../../components/InfoTip";
import { formatLocaleTime } from "../../timezone";
import { formatTokenProblem, noMouseFocus, SUPER_ADMIN_ONLY, when } from "./shared";
import type { AlertsPanelStore } from "./store";
import { TokenRow } from "./TokenSection";

export function TelegramSection(props: { store: AlertsPanelStore }): JSX.Element {
  const v = () => props.store.view()!;
  const fromFile = () => props.store.tgLinkFromFile();
  const hasErr = () => Boolean((!v().tokenSet && formatTokenProblem(v().tokenProblem)) || v().status.lastError || props.store.tokenTest()?.state === "err");

  return (
    <section class="set-group" aria-label="Telegram">
      <h3 class="set-group-title">TELEGRAM</h3>
      <div class="al-card" classList={{ "al-card-dirty": props.store.tokenDirty(), "al-card-err": hasErr() }}>
        <TokenRow store={props.store} />

        <div
          id="al-row-group"
          data-setting="group"
          class="set-row"
          classList={{ "set-sel": props.store.isSel("group") }}
          onClick={props.store.rowClick("group")}
        >
          <span class="set-mark" aria-hidden="true">
            {props.store.isSel("group") ? "▶" : ""}
          </span>
          <div class="set-id">
            <div class="set-head">
              <span class="set-key">Linked group</span>
              <InfoTip
                label="Info for Linked group"
                text="Telegram group that receives alerts and bot replies. Generate a one-time link code and send /link <code> inside the Telegram group."
              />
              <span class={`set-src ${fromFile() ? "set-src-flag" : v().linked ? "set-src-web" : ""}`} data-group-badge>
                {fromFile() ? "Set in the deployment (Helm)" : v().linked ? "linked" : "not linked"}
              </span>
              <Show when={v().status.botName}>
                <span class="set-src">@{v().status.botName}</span>
              </Show>
            </div>
            <div class="set-sub">
              <Show when={v().linked || fromFile()}>
                <span class="set-help" data-group>
                  {v().linked
                    ? fromFile()
                      ? `${v().chatTitle || "(no title)"} · Set in the deployment (Helm)`
                      : `${v().chatTitle || "(no title)"} · linked ${when(v().linkedAt)}`
                    : "Invalid Telegram chatId in the deployment (Helm)."}
                </span>
              </Show>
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
                      ? "Save with Alerts on first"
                      : "Generate one-time link code (l)"
              }
              aria-label="Generate link code"
              onMouseDown={noMouseFocus}
              onClick={() => {
                props.store.setSelRow("group");
                void props.store.doLinkCode("telegram");
              }}
            >
              #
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
                props.store.setSelRow("group");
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
      </div>
    </section>
  );
}
