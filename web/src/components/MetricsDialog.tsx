// Admin > Clusters, `p`: the metrics source of a cluster, the Prometheus or VictoriaMetrics that
// right-sizing and the assistant ask. The secret is typed here and never shown again: a stored one
// is "set", and an empty field keeps it.

import { createSignal, onMount, Show, type JSX } from "solid-js";
import type { AdminCluster, MetricsBody, MetricsStored, MetricsTest, MetricsView } from "../api";
import { emptyMetricsForm, isInClusterSvcUrl, METRICS_AUTHS, metricsBody, metricsForm, metricsProblem, metricsSourceText, metricsTestLevel, metricsTestSummary, type MetricsForm } from "../metrics";
import { isDirty } from "../dirty";
import type { FlashLevel } from "../views/env";
import { Check } from "./Check";
import { Modal, useDiscardGuard } from "./Dialogs";
import { InfoTip } from "./InfoTip";
import { Select } from "./Select";

export function MetricsDialog(props: {
  cluster: AdminCluster;
  /** Reads the stored source (and the deployment's default). */
  load: () => Promise<MetricsView>;
  /** Saves; resolves with an error text, or null when it is stored (the caller closes the dialog). */
  onSave: (body: MetricsBody) => Promise<string | null>;
  /** Tests the form as typed (saved or not). */
  onTest: (body: MetricsBody) => Promise<MetricsTest>;
  /** Removes the source set here; resolves with an error text, or null. */
  onClear: () => Promise<string | null>;
  onCancel: () => void;
  /** The toast: a test's result is a one-shot message, not a line in the form. */
  onFlash: (text: string, level?: FlashLevel) => void;
}): JSX.Element {
  const [view, setView] = createSignal<MetricsView | undefined>();
  const [initial, setInitial] = createSignal<MetricsForm>(emptyMetricsForm());
  const [f, setF] = createSignal<MetricsForm>(emptyMetricsForm());
  const [err, setErr] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  const [testing, setTesting] = createSignal(false);
  const [testedKey, setTestedKey] = createSignal("");
  const [editingSecret, setEditingSecret] = createSignal(false);
  const guard = useDiscardGuard(() => isDirty(initial(), f()), () => props.onCancel());
  const stored = (): MetricsStored | undefined => view()?.override;

  const isRemoteSvc = () => props.cluster.id !== "default" && !f().direct && isInClusterSvcUrl(f().url);

  function set<K extends keyof MetricsForm>(k: K, v: MetricsForm[K]) {
    const prevAuth = f().authType;
    let next: MetricsForm = { ...f(), [k]: v };
    if (props.cluster.id !== "default" && !next.direct && isInClusterSvcUrl(next.url)) {
      next = { ...next, authType: "none", username: "", secret: "" };
    }
    setF(next);
    if (k === "authType" || next.authType !== prevAuth) setEditingSecret(false);
    setTestedKey("");
    setErr("");
  }

  onMount(async () => {
    try {
      const v = await props.load();
      setView(v);
      const form = metricsForm(v.override);
      setInitial(form);
      setF(form);
      setTestedKey("");
      setEditingSecret(false);
    } catch (e) {
      setErr(e instanceof Error ? e.message.replace(/^\d+ /, "") : "cannot read the source");
    }
  });

  async function runTest(): Promise<boolean> {
    const body = metricsBody(f());
    const key = JSON.stringify(body);
    setTesting(true);
    try {
      const res = await props.onTest(body);
      props.onFlash(`metrics source ${metricsTestSummary(res)}`, metricsTestLevel(res));
      if (!res.ok) {
        setTestedKey("");
        return false;
      }
      setTestedKey(key);
      return true;
    } catch (e) {
      setTestedKey("");
      props.onFlash(`metrics source test failed: ${e instanceof Error ? e.message.replace(/^\d+ /, "") : "no answer"}`, "err");
      return false;
    } finally {
      setTesting(false);
    }
  }

  async function save() {
    if (busy()) return;
    const problem = metricsProblem(f(), stored(), props.cluster.id);
    if (problem) return setErr(problem);
    setErr("");
    setBusy(true);
    const body = metricsBody(f());
    if (testedKey() !== JSON.stringify(body)) {
      const ok = await runTest();
      if (!ok) {
        setBusy(false);
        return;
      }
    }
    const msg = await props.onSave(body);
    setBusy(false);
    if (msg) setErr(msg);
  }

  async function test() {
    if (busy()) return;
    const problem = metricsProblem(f(), stored(), props.cluster.id);
    if (problem) return setErr(problem);
    setErr("");
    setBusy(true);
    await runTest();
    setBusy(false);
  }

  async function clear() {
    if (busy()) return;
    setBusy(true);
    const msg = await props.onClear();
    setBusy(false);
    if (msg) setErr(msg);
  }

  return (
    <>
      <Modal title={`Metrics source of ${props.cluster.id}`} onCancel={guard.request}>
        <form
          class="auth-form cl-form"
          onSubmit={(e) => {
            e.preventDefault();
            return save();
          }}
        >
          <div class="cl-hint">
            Now: {metricsSourceText(view())}.
            <Show when={view()?.default && view()?.source !== "override"}> Saving here replaces the deployment's metrics source for this cluster.</Show>
          </div>
          <div class="cl-grid">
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
                autocomplete="off"
                spellcheck={false}
                placeholder="http://prometheus.monitoring:9090"
                aria-describedby="ms-url-help"
                value={f().url}
                onInput={(e) => set("url", e.currentTarget.value)}
              />
            </div>
            <Show when={props.cluster.id !== "default"}>
              <span class="cl-label">Routing</span>
              <div class="cl-ctl">
                <Check id="ms-direct" class="check" checked={f().direct} onChange={(v) => set("direct", v)}>
                  <span class="acct-group">direct connection (do not proxy via Kubernetes API server)</span>
                </Check>
                <Show when={isRemoteSvc()}>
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
                autocomplete="off"
                spellcheck={false}
                placeholder='cluster="prod"'
                aria-describedby="ms-filter-help"
                value={f().filter}
                onInput={(e) => set("filter", e.currentTarget.value)}
              />
            </div>
            <label for="ms-auth">Authentication</label>
            <div class="cl-ctl">
              <Select id="ms-auth" disabled={isRemoteSvc()} value={f().authType} options={METRICS_AUTHS} onChange={(v) => set("authType", v as MetricsForm["authType"])} />
            </div>
            <Show when={f().authType === "basic"}>
              <label for="ms-user">User</label>
              <div class="cl-ctl">
                <input id="ms-user" autocomplete="off" spellcheck={false} value={f().username} onInput={(e) => set("username", e.currentTarget.value)} />
              </div>
            </Show>
            <Show when={f().authType !== "none"}>
              <span class="cl-label info-tip-label">
                <label for="ms-secret">{f().authType === "basic" ? "Password" : "Token"}</label>
                <InfoTip
                  id="ms-secret-help"
                  for="ms-secret"
                  label={`Info for ${f().authType === "basic" ? "Password" : "Token"}`}
                  text="stored sealed and never shown again; changing the address needs it again"
                />
              </span>
              <div class="cl-ctl">
                {(() => {
                  const canMask = () =>
                    stored()?.secret === "set" &&
                    f().authType === stored()?.authType &&
                    f().url.trim() === (stored()?.url ?? "").trim() &&
                    f().direct === !!stored()?.direct;
                  return (
                    <Show
                      when={!canMask() || editingSecret() || f().secret !== ""}
                      fallback={
                        <div class="sec-masked-row">
                          <span class="sec-masked" aria-label="metrics secret is set">
                            ••••••••••••
                          </span>
                          <button
                            type="button"
                            class="btn sec-masked-edit"
                            aria-label="edit metrics secret"
                            onClick={() => setEditingSecret(true)}
                          >
                            &lt;Edit&gt;
                          </button>
                        </div>
                      }
                    >
                      <div class={canMask() ? "sec-masked-editor" : undefined}>
                        <input
                          id="ms-secret"
                          type="password"
                          autocomplete="new-password"
                          spellcheck={false}
                          aria-describedby="ms-secret-help"
                          placeholder={stored()?.secret === "set" ? "set: leave empty to keep it" : ""}
                          value={f().secret}
                          onInput={(e) => set("secret", e.currentTarget.value)}
                        />
                        <Show when={canMask()}>
                          <button
                            type="button"
                            class="btn btn-dim sec-masked-cancel"
                            aria-label="cancel editing metrics secret"
                            onClick={() => {
                              set("secret", "");
                              setEditingSecret(false);
                            }}
                          >
                            &lt;Cancel&gt;
                          </button>
                        </Show>
                      </div>
                    </Show>
                  );
                })()}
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
                class="cl-area"
                rows="3"
                spellcheck={false}
                autocomplete="off"
                aria-describedby="ms-ca-help"
                placeholder="-----BEGIN CERTIFICATE-----"
                value={f().caPEM}
                onInput={(e) => set("caPEM", e.currentTarget.value)}
              />
            </div>
            <label for="ms-timeout">Timeout</label>
            <div class="cl-ctl">
              <input id="ms-timeout" autocomplete="off" spellcheck={false} placeholder="10s" value={f().timeout} onInput={(e) => set("timeout", e.currentTarget.value)} />
            </div>
            <span class="cl-label">TLS</span>
            <div class="cl-ctl">
              <Check id="ms-insecure" class="check" checked={f().insecure} onChange={(v) => set("insecure", v)}>
                <span class="acct-group">skip certificate check</span>
              </Check>
              <Show when={f().insecure}>
                <div class="cl-warn" role="alert">
                  Warning: the answers and the credential can be read or changed on the way. Use it for a throwaway test only.
                </div>
              </Show>
            </div>
          </div>
          <Show when={err()}>
            <div class="cl-err" role="alert">
              {err()}
            </div>
          </Show>
          <div class="row">
            <button type="submit" class="btn btn-save" disabled={busy()}>
              &lt;OK&gt;
            </button>
            <button type="button" class="btn btn-dim" disabled={busy()} onClick={() => test()}>
              &lt;{testing() ? "Testing…" : "Test"}&gt;
            </button>
            <Show when={view()?.source === "override"}>
              <button type="button" class="btn btn-danger" disabled={busy()} title="Go back to the deployment's Prometheus, or to none" onClick={() => clear()}>
                &lt;Remove&gt;
              </button>
            </Show>
            <button type="button" class="btn btn-dim" onClick={() => guard.request()}>
              &lt;Cancel&gt;
            </button>
          </div>
        </form>
      </Modal>
      {guard.dialog()}
    </>
  );
}
