// Metrics source tab of ClusterEditModal: Prometheus / VictoriaMetrics override form and test.

import { Show, type JSX } from "solid-js";
import { METRICS_AUTHS, metricsSourceText, type MetricsForm } from "../../metrics";
import { Check } from "../Check";
import { InfoTip } from "../InfoTip";
import { OverrideButton, OverrideNotice } from "../OverrideLock";
import { Select } from "../Select";
import { SourceBadge } from "../SourceBadge";
import type { ClusterEditStore } from "./store";

export function MetricsTab(props: { store: ClusterEditStore }): JSX.Element {
  const canMask = () =>
    props.store.metricsStored()?.secret === "set" &&
    props.store.metricsF().authType === props.store.metricsStored()?.authType &&
    props.store.metricsF().url.trim() === (props.store.metricsStored()?.url ?? "").trim() &&
    props.store.metricsF().direct === !!props.store.metricsStored()?.direct;

  const fromDeployment = () => props.store.metricsView()?.source === "default";
  /** Helm / file source in use and not unlocked: text stays selectable (readonly), choices are disabled. */
  const locked = () => props.store.metricsLock.locked();
  const inCluster = () => props.store.inCluster();
  const metricsBadgeState = () => {
    const mv = props.store.metricsView();
    if (!mv) return "default" as const;
    if (mv.source === "override") return mv.default?.url ? ("override" as const) : ("console" as const);
    if (mv.source === "default") return "helm" as const;
    return "default" as const;
  };
  const resetBtnLabel = () => {
    if (!props.store.metricsView()?.default?.url) return "<Remove>";
    return inCluster() ? "<Reset to Helm>" : "<Reset to file>";
  };

  return (
    <div class="auth-form cl-form">
      <Show when={props.store.metricsLoadErr()}>
        <div class="cl-err" role="alert">
          {props.store.metricsLoadErr()}
        </div>
      </Show>
      <Show when={!props.store.metricsLoaded() && !props.store.metricsLoadErr()}>
        <div class="cl-hint">Loading metrics source…</div>
      </Show>
      <Show when={props.store.metricsLoaded()}>
        <Show
          when={!props.store.restricted()}
          fallback={
            <div class="ce-readonly-tab" role="note" aria-label="Metrics source read-only">
              <p>
                Now: <b>{metricsSourceText(props.store.metricsView())}</b>.
              </p>
              <p class="cl-hint">Only members of k9w:super-admin set or test the metrics source (its address is hidden from cluster admins).</p>
            </div>
          }
        >
          <div class="cl-hint">
            <SourceBadge
              state={metricsBadgeState()}
              inCluster={inCluster()}
              localKind="file"
              helmKey={`metrics.clusters.${props.store.cluster().id}`}
              secretName={inCluster() ? "k9w-clusters" : undefined}
              baselineValue={props.store.metricsView()?.source === "override" ? props.store.metricsView()?.default?.url : undefined}
            />{" "}
            <Show when={props.store.metricsLock.locked()}>
              <OverrideButton
                id="ms-override"
                inCluster={inCluster()}
                helmKey={`metrics.clusters.${props.store.cluster().id}`}
                localSource="--metrics-config"
                keyHint="o"
                disabled={props.store.busy()}
                onUnlock={() => props.store.metricsLock.unlock()}
              />{" "}
            </Show>
            Now: {metricsSourceText(props.store.metricsView())}.
            <Show when={props.store.metricsRemoving()}>
              {" "}
              <span class="set-pending-chip">
                {props.store.metricsView()?.default?.url
                  ? inCluster()
                    ? "will revert to Helm on Save"
                    : "will revert to file on Save"
                  : "will remove on Save"}
              </span>
            </Show>
          </div>
          <Show when={props.store.metricsView()?.override?.problem}>
            <div class="cl-err" role="alert" data-metrics-override-problem>
              Stored console metrics override cannot be used: {props.store.metricsView()!.override!.problem}. Metrics queries are paused until fixed or reset.
            </div>
          </Show>
          <Show when={props.store.metricsLock.unlocked() && !props.store.metricsRemoving()}>
            <OverrideNotice
              inCluster={inCluster()}
              helmKey={`metrics.clusters.${props.store.cluster().id}`}
              secretName={inCluster() ? "k9w-clusters" : undefined}
              localSource="--metrics-config"
              scope="this cluster"
              data={{ "data-metrics-shadow-warn": "" }}
              onCancel={() => props.store.discardMetrics()}
            />
          </Show>
          <Show when={props.store.metricsView()?.source === "override" && props.store.metricsView()?.default?.url && !props.store.metricsRemoving()}>
            <div class="cl-warn" role="note" data-metrics-overrides>
              {inCluster() ? "Helm values are" : "The config file is"} not in use: the source set here replaces <code>{props.store.metricsView()!.default!.url}</code>. Press {resetBtnLabel()} and Save to use it again.
            </div>
          </Show>
          <Show when={props.store.metricsView()?.default?.allowRawPromQL}>
            <div class="cl-hint" role="note">Raw PromQL is enabled by {inCluster() ? "Helm" : "the config file"} (<code>allowRawPromQL</code>) and stays enabled when a console override is active.</div>
          </Show>
          <Show when={props.store.metricsRemoving()}>
            <div class="cl-warn" role="status">
              The metrics source override will be removed when you Save (this cluster will fall back to {inCluster() ? "Helm values" : "the config file"}, or none).
            </div>
          </Show>
          <div class="cl-grid">
            <fieldset class="cl-conn" disabled={!props.store.writable() || props.store.metricsRemoving()} data-override-locked={locked() ? "" : undefined}>
              <span class="cl-label info-tip-label">
                <label for="ms-url">Address</label>
                <InfoTip
                  id="ms-url-help"
                  for="ms-url"
                  label="Info for Address"
                  text="Prometheus, VictoriaMetrics, Mimir, or Thanos URL (Grafana style; e.g. http://vmselect:8481/select/0/prometheus)"
                />
              </span>
              <div class="cl-ctl">
                <input
                  id="ms-url"
                  readOnly={locked()}
                  autocomplete="off"
                  spellcheck={false}
                  placeholder="http://prometheus.monitoring:9090"
                  aria-describedby="ms-url-help"
                  value={props.store.metricsF().url}
                  onInput={(e) => props.store.setMetric("url", e.currentTarget.value)}
                />
              </div>
              <Show when={!props.store.primary()}>
                <span class="cl-label">Routing</span>
                <div class="cl-ctl">
                  <Check id="ms-direct" class="check" disabled={locked()} checked={props.store.metricsF().direct} onChange={(v) => props.store.setMetric("direct", v)}>
                    <span class="acct-group">direct connection (do not proxy via Kubernetes API server)</span>
                  </Check>
                  <Show when={props.store.isRemoteSvc()}>
                    <div class="cl-hint">In-cluster .svc URLs on remote clusters proxy through the Kubernetes API server (authentication locked to none).</div>
                  </Show>
                </div>
              </Show>
              <span class="cl-label info-tip-label">
                <label for="ms-filter">PromQL filter</label>
                <InfoTip
                  id="ms-filter-help"
                  for="ms-filter"
                  label="Info for PromQL filter"
                  text="optional label selector injected into every query (for a centralized server)"
                />
              </span>
              <div class="cl-ctl">
                <input
                  id="ms-filter"
                  readOnly={locked()}
                  autocomplete="off"
                  spellcheck={false}
                  placeholder='cluster="prod"'
                  aria-describedby="ms-filter-help"
                  value={props.store.metricsF().filter}
                  onInput={(e) => props.store.setMetric("filter", e.currentTarget.value)}
                />
              </div>
              <label for="ms-auth">Authentication</label>
              <div class="cl-ctl">
                <Select id="ms-auth" disabled={props.store.isRemoteSvc() || locked()} value={props.store.metricsF().authType} options={METRICS_AUTHS} onChange={(v) => props.store.setMetric("authType", v as MetricsForm["authType"])} />
              </div>
              <Show when={props.store.metricsF().authType === "basic"}>
                <label for="ms-user">User</label>
                <div class="cl-ctl">
                  <input id="ms-user" readOnly={locked()} autocomplete="off" spellcheck={false} value={props.store.metricsF().username} onInput={(e) => props.store.setMetric("username", e.currentTarget.value)} />
                </div>
              </Show>
              <Show when={props.store.metricsF().authType !== "none"}>
                <span class="cl-label info-tip-label">
                  <label for="ms-secret">{props.store.metricsF().authType === "basic" ? "Password" : "Token"}</label>
                  <InfoTip
                    id="ms-secret-help"
                    for="ms-secret"
                    label={`Info for ${props.store.metricsF().authType === "basic" ? "Password" : "Token"}`}
                    text="stored sealed and never shown again; changing the address needs it again"
                  />
                </span>
                <div class="cl-ctl">
                  <Show
                    when={!canMask() || props.store.editingMetricsSecret() || props.store.metricsF().secret !== ""}
                    fallback={
                      <div class="sec-masked-row">
                        <span class="sec-masked" aria-label="metrics secret is set">
                          ••••••••••••
                        </span>
                        <button
                          type="button"
                          class="btn sec-masked-edit"
                          aria-label="edit metrics secret"
                          disabled={locked()}
                          onClick={() => props.store.setEditingMetricsSecret(true)}
                        >
                          &lt;Edit&gt;
                        </button>
                      </div>
                    }
                  >
                    <div class={canMask() ? "sec-masked-editor" : undefined}>
                      <input
                        id="ms-secret"
                        readOnly={locked()}
                        type="password"
                        autocomplete="new-password"
                        spellcheck={false}
                        aria-describedby="ms-secret-help"
                        placeholder={props.store.metricsStored()?.secret === "set" ? "set: leave empty to keep it" : fromDeployment() ? "set by the deployment; type it again to save here" : ""}
                        value={props.store.metricsF().secret}
                        onInput={(e) => props.store.setMetric("secret", e.currentTarget.value)}
                      />
                      <Show when={canMask()}>
                        <button
                          type="button"
                          class="btn btn-dim sec-masked-cancel"
                          aria-label="cancel editing metrics secret"
                          onClick={() => {
                            props.store.setMetric("secret", "");
                            props.store.setEditingMetricsSecret(false);
                          }}
                        >
                          &lt;Cancel&gt;
                        </button>
                      </Show>
                    </div>
                  </Show>
                </div>
              </Show>
              <span class="cl-label info-tip-label">
                <label for="ms-ca">CA</label>
                <InfoTip
                  id="ms-ca-help"
                  for="ms-ca"
                  label="Info for CA"
                  text="root certificates for an https address, when the server's are not public"
                />
              </span>
              <div class="cl-ctl">
                <textarea
                  id="ms-ca"
                  readOnly={locked()}
                  class="cl-area"
                  rows="3"
                  spellcheck={false}
                  autocomplete="off"
                  aria-describedby="ms-ca-help"
                  placeholder={fromDeployment() && props.store.metricsView()?.default?.customCA ? "set by the deployment; paste it again to save here" : "-----BEGIN CERTIFICATE-----"}
                  value={props.store.metricsF().caPEM}
                  onInput={(e) => props.store.setMetric("caPEM", e.currentTarget.value)}
                />
              </div>
              <label for="ms-timeout">Timeout</label>
              <div class="cl-ctl">
                <input id="ms-timeout" readOnly={locked()} autocomplete="off" spellcheck={false} placeholder="10s" value={props.store.metricsF().timeout} onInput={(e) => props.store.setMetric("timeout", e.currentTarget.value)} />
              </div>
              <span class="cl-label">TLS</span>
              <div class="cl-ctl">
                <Check id="ms-insecure" class="check" disabled={locked()} checked={props.store.metricsF().insecure} onChange={(v) => props.store.setMetric("insecure", v)}>
                  <span class="acct-group">skip certificate check</span>
                </Check>
                <Show when={props.store.metricsF().insecure}>
                  <div class="cl-warn" role="alert">
                    Warning: the answers and the credential can be read or changed on the way. Use it for a throwaway test only.
                  </div>
                </Show>
              </div>
            </fieldset>
          </div>
          <Show when={props.store.metricsErr()}>
            <div class="cl-err" role="alert">
              {props.store.metricsErr()}
            </div>
          </Show>
          <Show when={props.store.writable()}>
            <div class="ce-tab-acts">
              <button type="button" class="btn btn-dim" disabled={props.store.busy() || props.store.metricsTesting() || props.store.metricsRemoving()} onClick={() => props.store.runMetricsTest()}>
                &lt;{props.store.metricsTesting() ? "Testing…" : "Test"}&gt;
              </button>
              <Show when={props.store.metricsView()?.source === "override" && !props.store.metricsRemoving()}>
                <button
                  type="button"
                  class={props.store.metricsView()?.default?.url ? "btn" : "btn btn-danger"}
                  disabled={props.store.busy() || props.store.metricsTesting()}
                  title={
                    props.store.metricsView()?.default?.url
                      ? `Revert to ${inCluster() ? "Helm values" : "config file"} (applied on Save)`
                      : "Remove the console metrics source (applied on Save)"
                  }
                  onClick={() => props.store.stageMetricsRemove()}
                >
                  {resetBtnLabel()}
                </button>
              </Show>
              <Show when={props.store.metricsRemoving()}>
                <button
                  type="button"
                  class="btn btn-dim"
                  disabled={props.store.busy()}
                  onClick={() => props.store.undoMetricsRemove()}
                >
                  &lt;Undo remove&gt;
                </button>
              </Show>
            </div>
          </Show>
        </Show>
      </Show>
    </div>
  );
}
