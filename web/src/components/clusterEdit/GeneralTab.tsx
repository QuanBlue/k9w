// General tab of ClusterEditModal: remote cluster credentials or primary kubeconfig/context,
// connection test result, and folded Label & colour, Right-sizing, and AI Assistant sections.

import { createSignal, For, Show, type JSX } from "solid-js";
import { CONNECTION_ADMIN_ONLY } from "../../access";
import { MANAGED_SETTINGS_TEXT } from "../../adminSettings";
import { clearClusterShadowed, type ClusterAIModel, type SettingInfo } from "../../api";
import { withStepUp } from "../../auth/stepup";
import { ceilingText, LOOK_COLORS, SHARED_IDENTITY, type FormField } from "../../clusters";
import type { TrafficAdminSource } from "../../traffic";
import { Check } from "../Check";
import { ClusterMark } from "../ClusterMark";
import { InfoTip } from "../InfoTip";
import { Select } from "../Select";
import { SourceBadge } from "../SourceBadge";
import { focusFirstIn, SectionNav } from "../SectionNav";
import type { ClusterEditStore, GenSection } from "./store";
import { AUTH_MODES, KEEP } from "./types";

const fromSource = (s?: SettingInfo) =>
  s
    ? `from ${
        s.source === "default"
          ? "the default"
          : s.source === "helm"
            ? "Helm values"
            : s.source === "env"
              ? "the environment"
              : s.source === "flag"
                ? "a flag"
                : "this page"
      }`
    : "";

function PrimaryConnection(props: { store: ClusterEditStore }): JSX.Element {
  return (
    <Show
      when={!props.store.restricted()}
      fallback={
        <div id="primary-info">
          <p>
            The primary cluster (<b>{props.store.cluster().id}</b>) connects to <b>{props.store.cluster().server || "in-cluster"}</b>.
          </p>
          <div class="cl-hint" role="note" aria-label="Connection for k9w:super-admin only">
            {CONNECTION_ADMIN_ONLY}
          </div>
        </div>
      }
    >
      <Show
        when={!props.store.managed()}
        fallback={
          <div id="primary-info">
            <p>
              {props.store.kubeconfigInfo()?.value ? (
                <>
                  Connection: kubeconfig <b>{props.store.kubeconfigInfo()!.value}</b>
                  {props.store.contextInfo()?.value ? (
                    <>
                      , context <b>{props.store.contextInfo()!.value}</b>
                    </>
                  ) : null}
                  .
                </>
              ) : (
                <>
                  The primary cluster is the one k9w runs in: it uses its <b>in-cluster service account</b>. There is no kubeconfig to edit.
                </>
              )}
            </p>
            <div class="cl-hint">{MANAGED_SETTINGS_TEXT}</div>
          </div>
        }
      >
        <Show when={!props.store.settingsLoading()} fallback={<div class="cl-hint">Loading the settings…</div>}>
          <div class="cl-grid">
            <span class="cl-label info-tip-label">
              <label for="pc-kubeconfig">Kubeconfig</label>
              <InfoTip
                id="pc-kubeconfig-help"
                for="pc-kubeconfig"
                label="Info for Kubeconfig"
                text={`path on the machine k9w runs on (${fromSource(props.store.kubeconfigInfo())}); the identity in it impersonates your users`}
              />
            </span>
            <div class="cl-ctl">
              <input
                id="pc-kubeconfig"
                autocomplete="off"
                autocapitalize="off"
                spellcheck={false}
                placeholder="~/.kube/config"
                aria-describedby="pc-kubeconfig-help"
                aria-invalid={!!props.store.primErr()}
                value={props.store.primKc()}
                onInput={(e) => props.store.onPrimKcInput(e.currentTarget.value)}
              />
              <Show when={props.store.primErr()}>
                <div class="cl-err" role="alert">
                  {props.store.primErr()}
                </div>
              </Show>
            </div>

            <span class="cl-label info-tip-label">
              <label for="pc-context">Context</label>
              <InfoTip
                id="pc-context-help"
                for="pc-context"
                label="Info for Context"
                text={`empty: the kubeconfig's current context (${fromSource(props.store.contextInfo())})`}
              />
            </span>
            <div class="cl-ctl">
              <input
                id="pc-context"
                autocomplete="off"
                autocapitalize="off"
                spellcheck={false}
                placeholder="(current context)"
                aria-describedby="pc-context-help"
                value={props.store.primCtx()}
                onInput={(e) => props.store.onPrimCtxInput(e.currentTarget.value)}
              />
            </div>
          </div>
          <div class="cl-hint">
            Saving restarts k9w. You then have 60 s to confirm the new connection; if you do not, or k9w cannot reach the cluster, it goes back to the previous one.
          </div>
        </Show>
      </Show>
    </Show>
  );
}

function RemoteConnection(props: { store: ClusterEditStore }): JSX.Element {
  const [clearingShadow, setClearingShadow] = createSignal(false);
  const [shadowCleared, setShadowCleared] = createSignal(false);
  const [shadowErr, setShadowErr] = createSignal("");
  const genBad = (field: FormField) => !!props.store.genErrs()[field];
  const GenErr = (p: { field: FormField }): JSX.Element => (
    <Show when={props.store.genErrs()[p.field]}>
      <div class="cl-err" id={`cl-err-${p.field}`} role="alert">
        {props.store.genErrs()[p.field]}
      </div>
    </Show>
  );

  async function clearShadowed() {
    if (clearingShadow()) return;
    setClearingShadow(true);
    setShadowErr("");
    try {
      await withStepUp(() => clearClusterShadowed(props.store.cluster().id));
      setShadowCleared(true);
    } catch (e) {
      setShadowErr(e instanceof Error ? e.message : String(e));
    } finally {
      setClearingShadow(false);
    }
  }

  return (
    <>
      <Show when={props.store.cluster().managed && props.store.cluster().shadowedConsoleState && !shadowCleared()}>
        <div class="cl-warn" role="alert" data-shadowed-cluster>
          A stale console-saved cluster record with ID <b>{props.store.cluster().id}</b> is stored in <code>k9w-clusters</code> and shadowed by Helm <code>clusters.remote</code>. Removing it from Helm would bring the old record back.{" "}
          <Show when={!props.store.restricted()}>
            <button type="button" class="btn" disabled={clearingShadow()} onClick={() => void clearShadowed()}>
              &lt;{clearingShadow() ? "Clearing…" : "Clear"}&gt;
            </button>
          </Show>
          <Show when={shadowErr()}>
            <div class="cl-err">{shadowErr()}</div>
          </Show>
        </div>
      </Show>
      <div class="cl-grid">
        <span class="cl-label info-tip-label">
          <label for="cl-id">ID</label>
          <InfoTip id="cl-id-help" for="cl-id" label="Info for ID" text="the id cannot be changed" />
        </span>
        <div class="cl-ctl">
          <input id="cl-id" disabled aria-describedby="cl-id-help" value={props.store.genForm().id} />
        </div>

        <label for="cl-name">Name</label>
        <div class="cl-ctl">
          <input
            id="cl-name"
            autocomplete="off"
            spellcheck={false}
            maxlength="64"
            disabled={!props.store.clusterEditable()}
            aria-invalid={genBad("displayName")}
            placeholder={props.store.genForm().id || "Production"}
            value={props.store.genForm().displayName}
            onInput={(e) => props.store.setGen("displayName", e.currentTarget.value)}
          />
          <GenErr field="displayName" />
        </div>

        <fieldset class="cl-conn" disabled={props.store.restricted() || !props.store.clusterEditable()} title={props.store.restricted() ? CONNECTION_ADMIN_ONLY : undefined}>
          <span class="cl-label info-tip-label" id="cl-auth-label">
            Credentials
            <InfoTip
              label="Info for Credentials"
              text={`${AUTH_MODES.find((m) => m.id === props.store.genForm().mode)!.note} Credentials are never shown: leave a field empty to keep the stored one, unless you change the server, the CA or the TLS check: then enter the credential again.`}
            />
          </span>
          <div class="cl-ctl">
            <div class="cl-modes" role="radiogroup" aria-labelledby="cl-auth-label">
              <For each={AUTH_MODES}>
                {(m) => (
                  <label class="check" title={m.note}>
                    <input
                      type="radio"
                      name="cl-mode"
                      checked={props.store.genForm().mode === m.id}
                      onChange={() => props.store.setGenMode(m.id)}
                    />
                    <span class="acct-group">{m.label}</span>
                  </label>
                )}
              </For>
            </div>
            <GenErr field="auth" />
          </div>

          <Show when={props.store.genForm().mode === "kubeconfig"}>
            <label for="cl-kc">Kubeconfig</label>
            <div class="cl-ctl">
              <Show
                when={!props.store.genCredStored("kubeconfig") || props.store.genEditCreds().kubeconfig || props.store.genForm().kubeconfig !== "" || genBad("kubeconfig")}
                fallback={
                  <div class="sec-masked-row">
                    <span class="sec-masked" aria-label="kubeconfig is stored">
                      ••••••••••••
                    </span>
                    <button
                      type="button"
                      class="btn sec-masked-edit"
                      aria-label="edit kubeconfig"
                      onClick={() => props.store.setGenEditCreds((p) => ({ ...p, kubeconfig: true }))}
                    >
                      &lt;Edit&gt;
                    </button>
                  </div>
                }
              >
                <div class={props.store.genCredStored("kubeconfig") ? "sec-masked-editor" : undefined}>
                  <textarea
                    id="cl-kc"
                    class="cl-area cl-area-kc"
                    rows="6"
                    spellcheck={false}
                    autocomplete="off"
                    aria-invalid={genBad("kubeconfig")}
                    placeholder={KEEP}
                    value={props.store.genForm().kubeconfig}
                    onInput={(e) => props.store.setGen("kubeconfig", e.currentTarget.value)}
                  />
                  <Show when={props.store.genCredStored("kubeconfig")}>
                    <button
                      type="button"
                      class="btn btn-dim sec-masked-cancel"
                      aria-label="cancel editing kubeconfig"
                      onClick={() => {
                        props.store.setGen("kubeconfig", "");
                        props.store.setGenEditCreds((p) => ({ ...p, kubeconfig: false }));
                      }}
                    >
                      &lt;Cancel&gt;
                    </button>
                  </Show>
                </div>
              </Show>
              <GenErr field="kubeconfig" />
            </div>
            <label for="cl-ctx">Context</label>
            <div class="cl-ctl">
              <Show
                when={props.store.kcContexts().length > 0}
                fallback={
                  <input
                    id="cl-ctx"
                    autocomplete="off"
                    autocapitalize="off"
                    spellcheck={false}
                    aria-invalid={genBad("context")}
                    placeholder="empty: the file's current-context"
                    value={props.store.genForm().context}
                    onInput={(e) => props.store.setGen("context", e.currentTarget.value.trim())}
                  />
                }
              >
                <Select
                  id="cl-ctx"
                  aria-invalid={genBad("context")}
                  value={props.store.genForm().context}
                  options={props.store.kcContexts().map((c) => ({ value: c, label: c === props.store.kcInfo()?.current ? `${c} (current)` : c }))}
                  onChange={(v) => props.store.setGen("context", v)}
                />
              </Show>
              <Show when={!genBad("context")}>
                <div class="cl-hint">
                  {props.store.kcContexts().length > 0
                    ? `${props.store.kcContexts().length} context${props.store.kcContexts().length === 1 ? "" : "s"} in the paste; its cluster and user are used`
                    : props.store.genForm().kubeconfig.trim() !== "" && props.store.kcInfo() === null
                      ? "the paste could not be read here; type the context name (the server checks it)"
                      : "filled from the paste; or type a name"}
                </div>
              </Show>
              <GenErr field="context" />
            </div>
          </Show>

          <Show when={props.store.genForm().mode !== "kubeconfig"}>
            <label for="cl-server">Server</label>
            <div class="cl-ctl">
              <input
                id="cl-server"
                autocomplete="off"
                autocapitalize="off"
                spellcheck={false}
                aria-invalid={genBad("server")}
                placeholder="https://k8s.example.com:6443"
                value={props.store.genForm().server}
                onInput={(e) => props.store.setGen("server", e.currentTarget.value.trim())}
              />
              <GenErr field="server" />
            </div>
            <label for="cl-ca">CA</label>
            <div class="cl-ctl">
              <textarea
                id="cl-ca"
                class="cl-area"
                rows="3"
                spellcheck={false}
                autocomplete="off"
                aria-invalid={genBad("caData")}
                placeholder={KEEP}
                value={props.store.genForm().caData}
                onInput={(e) => props.store.setGen("caData", e.currentTarget.value)}
              />
              <GenErr field="caData" />
            </div>
          </Show>

          <Show when={props.store.genForm().mode === "token"}>
            <label for="cl-token">Token</label>
            <div class="cl-ctl">
              <Show
                when={!props.store.genCredStored("token") || props.store.genEditCreds().token || props.store.genForm().token !== "" || genBad("token")}
                fallback={
                  <div class="sec-masked-row">
                    <span class="sec-masked" aria-label="token is stored">
                      ••••••••••••
                    </span>
                    <button
                      type="button"
                      class="btn sec-masked-edit"
                      aria-label="edit token"
                      onClick={() => props.store.setGenEditCreds((p) => ({ ...p, token: true }))}
                    >
                      &lt;Edit&gt;
                    </button>
                  </div>
                }
              >
                <div class={props.store.genCredStored("token") ? "sec-masked-editor" : undefined}>
                  <input
                    id="cl-token"
                    type="password"
                    autocomplete="new-password"
                    autocapitalize="off"
                    spellcheck={false}
                    aria-invalid={genBad("token")}
                    placeholder={KEEP}
                    value={props.store.genForm().token}
                    onInput={(e) => props.store.setGen("token", e.currentTarget.value)}
                  />
                  <Show when={props.store.genCredStored("token")}>
                    <button
                      type="button"
                      class="btn btn-dim sec-masked-cancel"
                      aria-label="cancel editing token"
                      onClick={() => {
                        props.store.setGen("token", "");
                        props.store.setGenEditCreds((p) => ({ ...p, token: false }));
                      }}
                    >
                      &lt;Cancel&gt;
                    </button>
                  </Show>
                </div>
              </Show>
              <GenErr field="token" />
            </div>
          </Show>

          <Show when={props.store.genForm().mode === "clientCert"}>
            <label for="cl-cert">Certificate</label>
            <div class="cl-ctl">
              <Show
                when={!props.store.genCredStored("clientCert") || props.store.genEditCreds().clientCert || props.store.genForm().clientCert !== "" || genBad("clientCert")}
                fallback={
                  <div class="sec-masked-row">
                    <span class="sec-masked" aria-label="certificate is stored">
                      ••••••••••••
                    </span>
                    <button
                      type="button"
                      class="btn sec-masked-edit"
                      aria-label="edit certificate"
                      onClick={() => props.store.setGenEditCreds((p) => ({ ...p, clientCert: true }))}
                    >
                      &lt;Edit&gt;
                    </button>
                  </div>
                }
              >
                <div class={props.store.genCredStored("clientCert") ? "sec-masked-editor" : undefined}>
                  <textarea
                    id="cl-cert"
                    class="cl-area"
                    rows="3"
                    spellcheck={false}
                    autocomplete="off"
                    aria-invalid={genBad("clientCert")}
                    placeholder={KEEP}
                    value={props.store.genForm().clientCert}
                    onInput={(e) => props.store.setGen("clientCert", e.currentTarget.value)}
                  />
                  <Show when={props.store.genCredStored("clientCert")}>
                    <button
                      type="button"
                      class="btn btn-dim sec-masked-cancel"
                      aria-label="cancel editing certificate"
                      onClick={() => {
                        props.store.setGen("clientCert", "");
                        props.store.setGenEditCreds((p) => ({ ...p, clientCert: false }));
                      }}
                    >
                      &lt;Cancel&gt;
                    </button>
                  </Show>
                </div>
              </Show>
              <GenErr field="clientCert" />
            </div>
            <label for="cl-key">Key</label>
            <div class="cl-ctl">
              <Show
                when={!props.store.genCredStored("clientKey") || props.store.genEditCreds().clientKey || props.store.genForm().clientKey !== "" || genBad("clientKey")}
                fallback={
                  <div class="sec-masked-row">
                    <span class="sec-masked" aria-label="key is stored">
                      ••••••••••••
                    </span>
                    <button
                      type="button"
                      class="btn sec-masked-edit"
                      aria-label="edit key"
                      onClick={() => props.store.setGenEditCreds((p) => ({ ...p, clientKey: true }))}
                    >
                      &lt;Edit&gt;
                    </button>
                  </div>
                }
              >
                <div class={props.store.genCredStored("clientKey") ? "sec-masked-editor" : undefined}>
                  <textarea
                    id="cl-key"
                    class="cl-area"
                    rows="3"
                    spellcheck={false}
                    autocomplete="off"
                    aria-invalid={genBad("clientKey")}
                    placeholder={KEEP}
                    value={props.store.genForm().clientKey}
                    onInput={(e) => props.store.setGen("clientKey", e.currentTarget.value)}
                  />
                  <Show when={props.store.genCredStored("clientKey")}>
                    <button
                      type="button"
                      class="btn btn-dim sec-masked-cancel"
                      aria-label="cancel editing key"
                      onClick={() => {
                        props.store.setGen("clientKey", "");
                        props.store.setGenEditCreds((p) => ({ ...p, clientKey: false }));
                      }}
                    >
                      &lt;Cancel&gt;
                    </button>
                  </Show>
                </div>
              </Show>
              <GenErr field="clientKey" />
            </div>
          </Show>

          <span class="cl-label">TLS</span>
          <div class="cl-ctl">
            <span class="info-tip-check">
              <label class="check">
                <input
                  id="cl-insecure"
                  type="checkbox"
                  aria-describedby="cl-insecure-help"
                  checked={props.store.genForm().insecure}
                  onChange={(e) => props.store.setGen("insecure", e.currentTarget.checked)}
                />
                <span class="acct-group">insecure</span>
              </label>
              <InfoTip
                id="cl-insecure-help"
                for="cl-insecure"
                label="Info for insecure TLS"
                text="accept an http:// server, or skip TLS verification"
              />
            </span>
            <Show when={props.store.genForm().insecure}>
              <div class="cl-warn" role="alert">
                Warning: traffic and the credentials above can be read or changed on the way. Use it for a throwaway test only.
              </div>
            </Show>
            <GenErr field="insecure" />
          </div>
        </fieldset>
      </div>

      <Show when={props.store.restricted()}>
        <div class="cl-hint" role="note" aria-label="Connection for k9w:super-admin only">
          {CONNECTION_ADMIN_ONLY}
        </div>
      </Show>
    </>
  );
}

function TestResultBox(props: { store: ClusterEditStore }): JSX.Element {
  return (
    <Show when={props.store.genTest()}>
      {(t) => (
        <div class="cl-test" classList={{ "cl-test-bad": !t().ok }} role="status" aria-label="Connection test">
          <div>
            <span class={t().ok ? "cl-ok" : "cl-bad"}>{t().ok ? "ok" : "failed"}</span>
            <Show when={t().ok}>
              <span class="cl-test-k"> version </span>
              <span>{t().version ?? "-"}</span>
              <span class="cl-test-k"> · canImpersonate </span>
              <span class={t().canImpersonate ? "cl-ok" : t().mode === "shared" ? "cl-warnc" : "cl-bad"}>{t().canImpersonate ? "yes" : "NO"}</span>
              <Show when={t().mode}>
                <span class="cl-test-k"> · mode </span>
                <span class={t().mode === "shared" ? "cl-warnc" : "cl-ok"}>{t().mode === "shared" ? SHARED_IDENTITY : "impersonation"}</span>
              </Show>
            </Show>
            <Show when={t().ok && t().mode === "shared"}>
              <div class="cl-test-ceil" aria-label="What the kubeconfig can back">
                <span class="cl-test-k">roles k9w can give: </span>
                {ceilingText(t().ceiling)}
                <Show when={t().ceiling?.identity}>
                  <span class="cl-test-k"> · kubeconfig identity </span>
                  {t().ceiling?.identity}
                </Show>
              </div>
            </Show>
            <Show when={!t().ok}>
              <span> {t().error ?? "no answer"}</span>
            </Show>
          </div>
          <For each={t().warnings ?? []}>{(w) => <div class="cl-test-warn">! {w}</div>}</For>
        </div>
      )}
    </Show>
  );
}

function LookSection(props: { store: ClusterEditStore }): JSX.Element {
  return (
    <div class="ce-section ce-look-section" ref={(el) => props.store.setLookSectionEl(el)}>
      <h4 class="ce-section-title">Label &amp; colour</h4>
      <div class="cl-grid">
        <span class="cl-label info-tip-label">
          <label for="lk-label">Label</label>
          <InfoTip
            id="lk-label-help"
            for="lk-label"
            label="Info for Label"
            text="shown next to the cluster name; letters, digits, space, '.', '_' and '-', at most 16"
          />
        </span>
        <div class="cl-ctl">
          <input
            id="lk-label"
            autocomplete="off"
            spellcheck={false}
            maxlength="16"
            disabled={!props.store.clusterEditable()}
            placeholder="PROD"
            aria-describedby="lk-label-help"
            value={props.store.lookLabel()}
            onInput={(e) => props.store.onLookLabelInput(e.currentTarget.value)}
          />
        </div>
        <span class="cl-label info-tip-label">
          <label for="lk-color">Colour</label>
          <InfoTip
            id="lk-color-help"
            for="lk-color"
            label="Info for Colour"
            text="the colour of the label in the header, :ctx and :about"
          />
        </span>
        <div class="cl-ctl">
          <Select
            id="lk-color"
            disabled={!props.store.clusterEditable()}
            aria-describedby="lk-color-help"
            value={props.store.lookColor()}
            options={LOOK_COLORS.map((c) => ({ value: c, label: c || "(none)" }))}
            onChange={(v) => props.store.onLookColorChange(v)}
          />
        </div>
        <span class="cl-label">Preview</span>
        <div class="cl-ctl ce-preview">
          <Show when={props.store.lookLabel().trim() || props.store.lookColor()} fallback={<span class="cl-hint">(none)</span>}>
            <ClusterMark cluster={{ label: props.store.lookLabel().trim(), color: props.store.lookColor() }} />
          </Show>
        </div>
      </div>
      <Show when={props.store.lookErr()}>
        <div class="cl-err" role="alert">
          {props.store.lookErr()}
        </div>
      </Show>
    </div>
  );
}

function RightSizingSection(props: { store: ClusterEditStore }): JSX.Element {
  return (
    <div class="ce-section ce-sizing-section ce-sizing" ref={(el) => props.store.setSizingSectionEl(el)}>
      <h4 class="ce-section-title">Right-sizing</h4>
      <Show when={props.store.sizingLoadErr()}>
        <div class="cl-err" role="alert">
          {props.store.sizingLoadErr()}
        </div>
      </Show>
      <Show when={!props.store.sizingLoaded() && !props.store.sizingLoadErr()}>
        <div class="cl-hint">Loading right-sizing settings…</div>
      </Show>
      <Show when={props.store.sizingLoaded() && props.store.sizingSw()}>
        {(sw) => {
          const inCluster = () => props.store.inCluster();
          const badgeState = () => (sw().enabledSource === "web" ? "override" : sw().deploymentEnabled ? "helm" : "default");
          const reverting = () => sw().enabledSource === "web" && props.store.sizingDirty() && props.store.sizingEnabled() === sw().deploymentEnabled;
          return (
            <>
              <p class="ce-sizing-status">
                Right-sizing for <b>{props.store.cluster().id}</b> is currently{" "}
                <b classList={{ "set-val-on": sw().enabled, "set-val-off": !sw().enabled }}>{sw().enabled ? "on" : "off"}</b>{" "}
                <SourceBadge
                  state={badgeState()}
                  inCluster={inCluster()}
                  localKind="flag"
                  helmKey="rightsizing.enabled"
                  secretName={inCluster() ? "k9w-clusters" : undefined}
                  baselineValue={sw().enabledSource === "web" ? (sw().deploymentEnabled ? "on" : "off") : undefined}
                  showBaseline
                />
                <Show when={reverting()}>
                  {" "}
                  <span class="set-pending-chip">{inCluster() ? "will revert to Helm on Save" : "will revert to default on Save"}</span>
                </Show>
              </p>
              <div class="info-tip-check">
                <Check
                  id="rs-enabled"
                  class="check"
                  disabled={sw().writable === false || props.store.sizingHelmSet()}
                  aria-describedby="rs-enabled-help"
                  checked={props.store.sizingEnabled()}
                  onChange={(checked) => props.store.onSizingChange(checked)}
                >
                  <span class="acct-group">Enable right-sizing for this cluster</span>
                </Check>
                <InfoTip
                  id="rs-enabled-help"
                  for="rs-enabled"
                  label="Info for right-sizing"
                  text={
                    props.store.sizingEnabled()
                      ? "On: k9w serves :rightsizing for this cluster using its configured Metrics source (or metrics-server on the primary cluster). Applies without a restart."
                      : "Off: k9w stops sampling and hides :rightsizing and its assistant tool on this cluster. Applies without a restart."
                  }
                />
                <Show when={sw().enabledSource === "web" && sw().writable !== false && props.store.sizingEnabled() !== sw().deploymentEnabled}>
                  <button
                    type="button"
                    class="btn"
                    onClick={() => props.store.onSizingChange(sw().deploymentEnabled)}
                  >
                    {inCluster() ? "<Reset to Helm>" : "<Reset to default>"}
                  </button>
                </Show>
              </div>
              <Show
                when={inCluster() && !sw().deploymentEnabled && props.store.sizingEnabled()}
                fallback={
                  <Show when={sw().helmWarning}>
                    <div class="cl-warn" role="note" data-rightsizing-helm-warn>
                      {sw().helmWarning}
                    </div>
                  </Show>
                }
              >
                <div class="cl-warn" role="note" data-helm-rbac-warn="rightsizing">
                  ⚠ Helm was installed with <code>rightsizing.enabled=false</code>, so the chart omitted the metrics-server ClusterRole. Configure a Prometheus Metrics source or run{" "}
                  <code>helm upgrade --set rightsizing.enabled=true</code>.
                </div>
              </Show>
              <Show when={sw().writable === false}>
                <div class="cl-hint" role="note">
                  The clusters store is read-only; right-sizing cannot be switched here.
                </div>
              </Show>
            </>
          );
        }}
      </Show>
      <Show when={props.store.sizingErr()}>
        <div class="cl-err" role="alert">
          {props.store.sizingErr()}
        </div>
      </Show>
    </div>
  );
}

const TRAFFIC_SOURCES: { value: TrafficAdminSource; label: string }[] = [
  { value: "auto", label: "Auto (OTel first, OBI fills gaps)" },
  { value: "otel", label: "OpenTelemetry Collector (otel)" },
  { value: "obi", label: "OpenTelemetry eBPF (obi)" },
];

function TrafficSection(props: { store: ClusterEditStore }): JSX.Element {
  return (
    <Show when={props.store.hasTrafficLoader()}>
      <div class="ce-section ce-traffic-section ce-sizing" ref={(el) => props.store.setTrafficSectionEl(el)}>
        <h4 class="ce-section-title">Traffic map</h4>
        <Show when={props.store.trafficLoadErr()}>
          <div class="cl-err" role="alert">
            {props.store.trafficLoadErr()}
          </div>
        </Show>
        <Show when={!props.store.trafficLoaded() && !props.store.trafficLoadErr()}>
          <div class="cl-hint">Loading traffic map settings…</div>
        </Show>
        <Show when={props.store.trafficLoaded() && props.store.trafficView()}>
          {(v) => {
            const inCluster = () => props.store.inCluster();
            const badgeState = () => (v().enabledSource === "web" ? "override" : v().deploymentEnabled ? "helm" : "default");
            const reverting = () =>
              v().enabledSource === "web" &&
              props.store.trafficDirty() &&
              props.store.trafficEnabled() === v().deploymentEnabled;
            const srcBadgeState = () => (v().helmSource ? "helm" : v().sourceSource === "web" ? "override" : "default");
            return (
              <>
                <p class="ce-sizing-status">
                  Traffic map for <b>{props.store.cluster().id}</b> is currently{" "}
                  <b classList={{ "set-val-on": v().enabled, "set-val-off": !v().enabled }}>{v().enabled ? "on" : "off"}</b>{" "}
                  <SourceBadge
                    state={badgeState()}
                    inCluster={inCluster()}
                    localKind="flag"
                    helmKey="trafficMap.enabled"
                    secretName={inCluster() ? "k9w-clusters" : undefined}
                    baselineValue={v().enabledSource === "web" ? (v().deploymentEnabled ? "on" : "off") : undefined}
                    showBaseline
                  />
                  <Show when={reverting()}>
                    {" "}
                    <span class="set-pending-chip">{inCluster() ? "will revert to Helm on Save" : "will revert to default on Save"}</span>
                  </Show>
                </p>

                <div class="info-tip-check">
                  <Check
                    id="tm-enabled"
                    class="check"
                    disabled={v().writable === false || props.store.trafficEnabledHelmSet()}
                    aria-describedby="tm-enabled-help"
                    checked={props.store.trafficEnabled()}
                    onChange={(checked) => props.store.onTrafficEnabledChange(checked)}
                  >
                    <span class="acct-group">Enable traffic map for this cluster</span>
                  </Check>
                  <InfoTip
                    id="tm-enabled-help"
                    for="tm-enabled"
                    label="Info for traffic map"
                    text="Serves :traffic (:tm), Shift-V focus maps, and caller notices on Delete and Scale-to-0 using this cluster's Metrics source. Applies live without a restart."
                  />
                  <Show when={v().enabledSource === "web" && v().writable !== false && props.store.trafficEnabled() !== v().deploymentEnabled}>
                    <button
                      type="button"
                      class="btn"
                      onClick={() => props.store.onTrafficEnabledChange(v().deploymentEnabled)}
                    >
                      {inCluster() ? "<Reset to Helm>" : "<Reset to default>"}
                    </button>
                  </Show>
                </div>

                <div class="cl-grid">
                  <span class="cl-label info-tip-label">
                    <label for="tm-source">Source</label>
                    <InfoTip
                      id="tm-source-help"
                      for="tm-source"
                      label="Info for traffic map source"
                      text="Auto uses OpenTelemetry Collector service_graph metrics first and lets OBI fill missing edges (never summed). Choose otel or obi to read only one source."
                    />
                  </span>
                  <div class="cl-ctl">
                    <Select
                      id="tm-source"
                      disabled={v().writable === false || props.store.trafficSourceHelmSet()}
                      aria-describedby="tm-source-help"
                      value={props.store.trafficSource()}
                      options={TRAFFIC_SOURCES}
                      onChange={(val) => props.store.onTrafficSourceChange(val as TrafficAdminSource)}
                    />
                    <Show when={v().helmSource || v().sourceSource === "web"}>
                      {" "}
                      <SourceBadge
                        state={srcBadgeState()}
                        inCluster={inCluster()}
                        localKind="flag"
                        helmKey="trafficMap.source"
                        secretName={inCluster() ? "k9w-clusters" : undefined}
                        baselineValue={v().sourceSource === "web" ? v().deploymentSource : undefined}
                        showBaseline
                      />
                    </Show>
                  </div>
                </div>

                <Show when={v().detected}>
                  {(det) => (
                    <div class="cl-test" classList={{ "cl-test-bad": !!det().error }} role="status" aria-label="Traffic metrics detection">
                      <div>
                        <span class="cl-test-k">Detected: </span>
                        <span>OTel service_graph </span>
                        <span class={det().otel ? "cl-ok" : "cl-dim"}>{det().otel ? "yes" : "no"}</span>
                        <span class="cl-test-k"> · OBI network flows </span>
                        <span class={det().obi ? "cl-ok" : "cl-dim"}>{det().obi ? "yes" : "no"}</span>
                        <span class="cl-test-k"> · k8s labels </span>
                        <span class={det().labels ? "cl-ok" : "cl-warnc"}>{det().labels ? "yes" : "missing"}</span>
                      </div>
                      <Show when={det().error}>
                        <div class="cl-test-warn">! {det().error}</div>
                      </Show>
                    </div>
                  )}
                </Show>

                <Show when={v().writable === false}>
                  <div class="cl-hint" role="note">
                    The clusters store is read-only; traffic map settings cannot be changed here.
                  </div>
                </Show>
              </>
            );
          }}
        </Show>
        <Show when={props.store.trafficErr()}>
          <div class="cl-err" role="alert">
            {props.store.trafficErr()}
          </div>
        </Show>
      </div>
    </Show>
  );
}

/** The id of a model without its provider, which the card shows on its own. */
const modelId = (m: ClusterAIModel) => (m.ref.startsWith(`${m.provider}/`) ? m.ref.slice(m.provider.length + 1) : m.ref);
const reducedMotion = () => typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;

function SecuritySection(props: { store: ClusterEditStore }): JSX.Element {
  return (
    <Show when={props.store.hasSecurityLoader()}>
      <div class="ce-section ce-security-section ce-sizing" ref={(el) => props.store.setSecuritySectionEl(el)}>
        <h4 class="ce-section-title">Security check</h4>
        <Show when={props.store.securityLoadErr()}>
          <div class="cl-err" role="alert">
            {props.store.securityLoadErr()}
          </div>
        </Show>
        <Show when={!props.store.securityLoaded() && !props.store.securityLoadErr()}>
          <div class="cl-hint">Loading security check settings…</div>
        </Show>
        <Show when={props.store.securityLoaded() && props.store.securityView()}>
          {(v) => {
            const inCluster = () => props.store.inCluster();
            const depOn = () => !!v().deploymentEnabled;
            const badgeState = () => (v().enabledSource === "web" ? "override" : depOn() ? "helm" : "default");
            const reverting = () =>
              v().enabledSource === "web" &&
              props.store.securityDirty() &&
              props.store.securityEnabled() === depOn();
            return (
              <>
                <p class="ce-sizing-status">
                  Security check for <b>{props.store.cluster().id}</b> is currently{" "}
                  <b classList={{ "set-val-on": v().enabled, "set-val-off": !v().enabled }}>{v().enabled ? "on" : "off"}</b>{" "}
                  <SourceBadge
                    state={badgeState()}
                    inCluster={inCluster()}
                    localKind="flag"
                    helmKey="security.enabled"
                    secretName={inCluster() ? "k9w-clusters" : undefined}
                    baselineValue={v().enabledSource === "web" ? (depOn() ? "on" : "off") : undefined}
                    showBaseline
                  />
                  <Show when={reverting()}>
                    {" "}
                    <span class="set-pending-chip">{inCluster() ? "will revert to Helm on Save" : "will revert to default on Save"}</span>
                  </Show>
                </p>

                <div class="info-tip-check">
                  <Check
                    id="sc-enabled"
                    class="check"
                    disabled={v().writable === false || props.store.securityEnabledHelmSet()}
                    aria-describedby="sc-enabled-help"
                    checked={props.store.securityEnabled()}
                    onChange={(checked) => props.store.onSecurityEnabledChange(checked)}
                  >
                    <span class="acct-group">Enable security check for this cluster</span>
                  </Check>
                  <InfoTip
                    id="sc-enabled-help"
                    for="sc-enabled"
                    label="Info for security check"
                    text="Enables :security for super-admins and cluster admins of this cluster. Runs nightly and on-demand checks from inside the cluster (endpoints, images, settings and rights). Never tests from outside; applies without a restart."
                  />
                  <Show when={v().enabledSource === "web" && v().writable !== false && props.store.securityEnabled() !== depOn()}>
                    <button
                      type="button"
                      class="btn"
                      onClick={() => props.store.onSecurityEnabledChange(depOn())}
                    >
                      {inCluster() ? "<Reset to Helm>" : "<Reset to default>"}
                    </button>
                  </Show>
                </div>

                <Show when={v().helmWarning}>
                  <div class="cl-warn" role="note" data-security-helm-warn>
                    {v().helmWarning}
                  </div>
                </Show>

                <Show when={v().writable === false}>
                  <div class="cl-hint" role="note">
                    The clusters store is read-only; security check settings cannot be changed here.
                  </div>
                </Show>
              </>
            );
          }}
        </Show>
        <Show when={props.store.securityErr()}>
          <div class="cl-err" role="alert">
            {props.store.securityErr()}
          </div>
        </Show>
      </div>
    </Show>
  );
}

function AISection(props: { store: ClusterEditStore }): JSX.Element {
  let modelsEl: HTMLDivElement | undefined;
  return (
    <Show when={props.store.hasAILoader()}>
      <div class="ce-section ce-ai-section" ref={(el) => props.store.setAiSectionEl(el)}>
        <h4 class="ce-section-title">AI Assistant models</h4>
        <Show when={props.store.aiLoadErr()}>
          <div class="cl-err" role="alert">
            {props.store.aiLoadErr()}
          </div>
        </Show>
        <Show when={!props.store.aiLoaded() && !props.store.aiLoadErr()}>
          <div class="cl-hint">Loading AI model policy…</div>
        </Show>
        <Show when={props.store.aiLoaded() && props.store.aiView()}>
          {(v) => (
            <>
              <Show when={!v().aiEnabled}>
                <div class="cl-hint" role="note">
                  AI Assistant is disabled globally in Admin &gt; AI. Selection here takes effect once enabled.
                </div>
              </Show>
              <div class="cl-grid">
                <span class="cl-label">Model access</span>
                <div class="cl-ctl ce-ai-modes">
                  <span class="info-tip-check">
                    <label class="check">
                      <input
                        id="ce-ai-all"
                        type="radio"
                        name="ce-ai-mode"
                        value="all"
                        aria-describedby="ce-ai-all-help"
                        disabled={v().writable === false}
                        checked={props.store.aiMode() === "all"}
                        onChange={() => props.store.onAIModeChange("all")}
                      />
                      <span class="acct-group">All configured models</span>
                    </label>
                    <InfoTip id="ce-ai-all-help" for="ce-ai-all" label="Info for All configured models" text="allow every globally enabled model" />
                  </span>
                  <span class="info-tip-check">
                    <label class="check">
                      <input
                        id="ce-ai-selected"
                        type="radio"
                        name="ce-ai-mode"
                        value="selected"
                        aria-describedby="ce-ai-selected-help"
                        disabled={v().writable === false}
                        checked={props.store.aiMode() === "selected"}
                        onChange={() => {
                          props.store.onAIModeChange("selected");
                          // The models open below the fold of the dialog: bring them into view.
                          queueMicrotask(() => modelsEl?.scrollIntoView?.({ block: "nearest", behavior: reducedMotion() ? "auto" : "smooth" }));
                        }}
                      />
                      <span class="acct-group">Selected models only</span>
                    </label>
                    <InfoTip id="ce-ai-selected-help" for="ce-ai-selected" label="Info for Selected models only" text="restrict which models may run on this cluster" />
                  </span>
                  <span class="info-tip-check">
                    <label class="check">
                      <input
                        id="ce-ai-off"
                        type="radio"
                        name="ce-ai-mode"
                        value="off"
                        aria-describedby="ce-ai-off-help"
                        disabled={v().writable === false}
                        checked={props.store.aiMode() === "off"}
                        onChange={() => props.store.onAIModeChange("off")}
                      />
                      <span class="acct-group">Disabled on this cluster</span>
                    </label>
                    <InfoTip id="ce-ai-off-help" for="ce-ai-off" label="Info for Disabled on this cluster" text="block assistant prompts on this cluster" />
                  </span>
                </div>
              </div>
              <Show when={props.store.aiMode() === "selected"}>
                <Show
                  when={v().availableModels.length > 0}
                  fallback={<div class="cl-hint">No AI models configured globally in Admin &gt; AI.</div>}
                >
                  <div class="ce-ai-pick" ref={(el) => (modelsEl = el)}>
                    <div class="ce-ai-tools">
                      <span class="cl-hint" role="status">
                        Allowed models: {v().availableModels.filter((m) => props.store.aiModels().includes(m.ref)).length} of {v().availableModels.length}
                      </span>
                      <button type="button" class="btn btn-dim" disabled={v().writable === false} onClick={() => props.store.onAIAll()}>
                        &lt;All&gt;
                      </button>
                      <button type="button" class="btn btn-dim" disabled={v().writable === false} onClick={() => props.store.onAINone()}>
                        &lt;None&gt;
                      </button>
                    </div>
                    <div class="ce-ai-models" role="group" aria-label="Allowed AI models">
                      <For each={v().availableModels}>
                        {(m: ClusterAIModel) => (
                          <Check
                            class="ce-ai-card"
                            title={m.ref}
                            inputClass="ce-ai-model-cb"
                            disabled={v().writable === false}
                            checked={props.store.aiModels().includes(m.ref)}
                            onChange={(checked) => props.store.onAIModelToggle(m.ref, checked)}
                          >
                            <span class="ce-ai-name">{m.label || modelId(m)}</span> <span class="ce-ai-prov">{m.provider}</span>
                            <Show when={m.label && m.label !== modelId(m)}>
                              {" "}
                              <span class="ce-ai-id">{modelId(m)}</span>
                            </Show>
                          </Check>
                        )}
                      </For>
                    </div>
                  </div>
                </Show>
              </Show>
              <Show when={v().writable === false}>
                <div class="cl-hint" role="note">
                  The clusters store is read-only; AI model policy cannot be changed here.
                </div>
              </Show>
            </>
          )}
        </Show>
        <Show when={props.store.aiErr()}>
          <div class="cl-err" role="alert">
            {props.store.aiErr()}
          </div>
        </Show>
      </div>
    </Show>
  );
}

export function GeneralTab(props: { store: ClusterEditStore }): JSX.Element {
  let body: HTMLDivElement | undefined;
  const sec = () => props.store.genSection();
  return (
    <div class="ce-split">
      <SectionNav
        label="General sections"
        items={props.store.genSections()}
        active={sec()}
        onSelect={(id) => props.store.setGenSection(id as GenSection)}
        onEnter={() => focusFirstIn(body)}
      />
      <div class="auth-form cl-form ce-split-body" ref={body} data-section={sec()}>
        <Show when={sec() === "connection"}>
          <Show when={!props.store.primary()} fallback={<PrimaryConnection store={props.store} />}>
            <RemoteConnection store={props.store} />
          </Show>

          <TestResultBox store={props.store} />

          <Show when={props.store.genGeneralErr()}>
            <div class="cl-err" role="alert">
              {props.store.genGeneralErr()}
            </div>
          </Show>
          <Show when={props.store.genUnreachable()}>
            <div class="cl-hint">The cluster did not answer with these credentials. Fix them and test or save again.</div>
          </Show>
          <Show when={props.store.primary() && props.store.genConnDirty()}>
            <div class="cl-hint">Saving restarts k9w and tests the new kubeconfig path (auto-reverts after 60 s if unreachable).</div>
          </Show>

          <div class="ce-tab-acts">
            <button
              type="button"
              class="btn"
              disabled={props.store.busy() || props.store.genTesting() || (props.store.primary() && props.store.genConnDirty())}
              title={props.store.primary() && props.store.genConnDirty() ? "Save & restart to test the new kubeconfig path (60 s auto-rollback if unreachable)" : undefined}
              onClick={() => props.store.runClusterTest()}
            >
              &lt;{props.store.genTesting() ? "Testing…" : "Test connection"}&gt;
            </button>
          </div>
        </Show>

        <Show when={sec() === "look"}>
          <LookSection store={props.store} />
        </Show>

        {/* ---- Right-sizing, Traffic map & AI Assistant (super-admin only) ---- */}
        <Show when={!props.store.restricted() && sec() === "rightsizing"}>
          <RightSizingSection store={props.store} />
        </Show>
        <Show when={!props.store.restricted() && sec() === "traffic"}>
          <TrafficSection store={props.store} />
        </Show>
        <Show when={!props.store.restricted() && sec() === "security"}>
          <SecuritySection store={props.store} />
        </Show>
        <Show when={!props.store.restricted() && sec() === "ai"}>
          <AISection store={props.store} />
        </Show>
      </div>
    </div>
  );
}
