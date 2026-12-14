// Alerts enable/disable switch section of ClusterAlertsPanel.

import { Show, type JSX } from "solid-js";
import { InfoTip } from "../../components/InfoTip";
import { DEFAULT_DISPLAY_NAME_WARN, noMouseFocus, RowEditIcons } from "./shared";
import type { AlertsPanelStore } from "./store";

export function AlertsSwitchSection(props: { store: AlertsPanelStore }): JSX.Element {
  const v = () => props.store.view()!;
  const enabledSourceLabel = () => (v().enabledSource === "web" ? "web" : v().enabledSource === "deployment" ? "deployment" : "default");
  const enabledSourceCls = () => (v().enabledSource === "web" ? "set-src-web" : v().enabledSource === "deployment" ? "set-src-flag" : "");

  return (
    <section class="set-group" aria-label="Alerts">
      <h3 class="set-group-title">ALERTS</h3>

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
                  ? "Watch this cluster and deliver alerts to its enabled chat channels across every replica without a restart."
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
      <Show when={props.store.defaultNameWarn()}>
        <p class="set-note set-note-warn">⚠ {DEFAULT_DISPLAY_NAME_WARN}</p>
      </Show>
    </section>
  );
}
