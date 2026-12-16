// Alerts enable/disable switch section of ClusterAlertsPanel.

import { Show, useContext, type JSX } from "solid-js";
import { InfoTip } from "../../components/InfoTip";
import { OverrideButton, OverrideNotice } from "../../components/OverrideLock";
import { SourceBadge } from "../../components/SourceBadge";
import { EnvCtx } from "../env";
import { DEFAULT_DISPLAY_NAME_WARN, noMouseFocus, RowEditIcons } from "./shared";
import type { AlertsPanelStore } from "./store";

export function AlertsSwitchSection(props: { store: AlertsPanelStore }): JSX.Element {
  const v = () => props.store.view()!;
  const env = useContext(EnvCtx);
  const inCluster = () => !!env?.me?.inCluster;
  // Like Right-sizing: a deployment value of off is the chart default, not a Helm choice to protect.
  const badgeState = () => (v().enabledSource === "web" ? "override" : v().enabledSource === "deployment" && v().deploymentEnabled ? "helm" : "default");
  const locked = () => props.store.enabledLock.locked();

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
            <SourceBadge
              state={badgeState()}
              inCluster={inCluster()}
              localKind="flag"
              helmKey="alerts.enabled"
              secretName={inCluster() ? "k9w-alerts" : undefined}
              baselineValue={v().enabledSource === "web" ? (v().deploymentEnabled ? "on" : "off") : undefined}
              data={{ "data-switch-source": "" }}
            />
            <Show when={locked()}>
              <OverrideButton
                id="al-override"
                inCluster={inCluster()}
                helmKey="alerts.enabled"
                localSource="the --alerts flag"
                keyHint="o"
                tabIndex={-1}
                keepFocus
                onUnlock={() => {
                  props.store.setSelRow("enabled");
                  props.store.enabledLock.unlock();
                  props.store.focusList();
                }}
              />
            </Show>
            <Show when={props.store.enabledDirty()}>
              <span class="set-edited">● edited</span>
            </Show>
          </div>
          <div class="set-sub">
            <span class="set-meta">
              {v().primary ? `${inCluster() ? "Helm" : "deployment"} default ${v().deploymentEnabled ? "on" : "off"}` : "default off"}
              <Show when={props.store.enabledDirty()}>
                <span class="set-was"> · was {v().enabled ? "on" : "off"}</span>
              </Show>
            </span>
            <Show when={props.store.enabledLock.unlocked()}>
              <OverrideNotice
                inCluster={inCluster()}
                helmKey="alerts.enabled"
                secretName={inCluster() ? "k9w-alerts" : undefined}
                localSource="the --alerts flag"
                localReset="Reset to default"
                scope="this cluster"
                class="set-help set-note-warn"
                tabIndex={-1}
                keepFocus
                data={{ "data-alerts-override-warn": "" }}
                onCancel={() => {
                  props.store.setSelRow("enabled");
                  props.store.undoRow("enabled");
                  props.store.focusList();
                }}
              />
            </Show>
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
            disabled={locked()}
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
          resetDisabled={locked() || props.store.enabledVal() === v().deploymentEnabled}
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
      <Show when={inCluster() && v().primary && !v().deploymentEnabled && props.store.enabledVal()}>
        <p class="set-note set-note-warn" role="note" data-helm-rbac-warn="alerts">
          ⚠ Helm was installed with <code>alerts.enabled=false</code>, so the chart may have omitted alert RBAC and NetworkPolicy egress rules. Run <code>helm upgrade --set alerts.enabled=true</code> if alert watches or delivery fail.
        </p>
      </Show>
      <Show when={props.store.defaultNameWarn()}>
        <p class="set-note set-note-warn">⚠ {DEFAULT_DISPLAY_NAME_WARN}</p>
      </Show>
    </section>
  );
}
