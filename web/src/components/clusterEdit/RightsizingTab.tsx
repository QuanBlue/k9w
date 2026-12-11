// Right-sizing tab of ClusterEditModal (global switch, super-admin only).

import { Show, type JSX } from "solid-js";
import type { ClusterEditStore } from "./store";

export function RightsizingTab(props: { store: ClusterEditStore }): JSX.Element {
  return (
    <div class="auth-form cl-form ce-sizing">
      <div class="cl-warn" role="note" aria-label="Global right-sizing switch">
        Global setting — applies to every cluster, every replica, without a restart. Super-admin only.
      </div>
      <Show when={props.store.sizingLoadErr()}>
        <div class="cl-err" role="alert">
          {props.store.sizingLoadErr()}
        </div>
      </Show>
      <Show when={!props.store.sizingLoaded() && !props.store.sizingLoadErr()}>
        <div class="cl-hint">Loading right-sizing settings…</div>
      </Show>
      <Show when={props.store.sizingLoaded() && props.store.sizingSw()}>
        {(sw) => (
          <>
            <p>
              Right-sizing is currently <b classList={{ "set-val-on": sw().enabled, "set-val-off": !sw().enabled }}>{sw().enabled ? "on" : "off"}</b> (
              {sw().enabledSource === "web" ? "set here" : "the default of the deployment"}; the chart value is {sw().deploymentEnabled ? "on" : "off"}).
            </p>
            <label class="check">
              <input
                id="rs-enabled"
                type="checkbox"
                disabled={sw().writable === false}
                checked={props.store.sizingEnabled()}
                onChange={(e) => props.store.onSizingChange(e.currentTarget.checked)}
              />
              <span class="acct-group">Enable right-sizing</span>
              <span class="acct-note">applies to every cluster, every replica</span>
            </label>
            <p class="cl-hint">
              {props.store.sizingEnabled()
                ? "On: k9w samples metrics-server every minute (unless a Prometheus is set) and shows :rightsizing. The sampling needs the ClusterRole of the chart value rightsizing.enabled=true; without it the API server refuses the sampler (a Prometheus source needs none)."
                : "Off: k9w stops sampling metrics-server and asking Prometheus for it, frees its memory, and hides :rightsizing and the assistant tool. The stored samples stay."}
            </p>
            <Show when={sw().writable === false}>
              <div class="cl-hint" role="note">
                The clusters store is read-only; right-sizing cannot be switched here.
              </div>
            </Show>
          </>
        )}
      </Show>
      <Show when={props.store.sizingErr()}>
        <div class="cl-err" role="alert">
          {props.store.sizingErr()}
        </div>
      </Show>
    </div>
  );
}
