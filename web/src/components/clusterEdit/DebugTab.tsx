// Debug tab of ClusterEditModal: per-cluster debug containers toggle, node debug toggle,
// node debug namespace, and read-only readiness Test (ADR 0027).

import { For, Show, type JSX } from "solid-js";
import { InfoTip } from "../InfoTip";
import { Combobox } from "../Select";
import type { ClusterEditStore } from "./store";

function checkIcon(status: "ok" | "fail" | "warn"): string {
  if (status === "ok") return "✓";
  if (status === "warn") return "!";
  return "✗";
}

/** Rewrites backend fix hints that refer to this dialog as if from outside. */
export function fitDebugFix(fix: string): string {
  return fix.replace(/\bAdmin\s*>\s*Clusters\s*>\s*Edit\s*>\s*Access\s*>\s*RBAC YAML\b/g, "Access > RBAC YAML");
}

function srcBadgeClass(src: string | undefined): string {
  if (src === "web") return "set-src set-src-web";
  if (src === "deployment") return "set-src set-src-flag";
  return "set-src";
}

function srcBadgeLabel(src: string | undefined): string {
  if (src === "web") return "web";
  if (src === "deployment") return "deployment";
  return "default";
}

export function DebugTab(props: { store: ClusterEditStore }): JSX.Element {
  const view = () => props.store.debugView();
  const init = () => props.store.debugInit();

  const sourceNote = () => {
    const src = view()?.source;
    if (src === "web") return "saved here (web override)";
    if (src === "deployment") return "from deployment values (--debug-clusters / Helm)";
    return "built-in defaults (debug off, node debug off, namespace default)";
  };

  const enabledDirty = () => props.store.debugLoaded() && props.store.debugEnabled() !== init().enabled;
  const nodeDirty = () => props.store.debugLoaded() && props.store.debugNodeEnabled() !== init().nodeEnabled;
  const nsDirty = () => props.store.debugLoaded() && props.store.debugNodeNS().trim() !== init().nodeNamespace;

  return (
    <div class="auth-form cl-form" data-cluster-debug-tab="">
      <Show when={props.store.debugLoadErr()}>
        <div class="cl-err" role="alert">
          {props.store.debugLoadErr()}
        </div>
      </Show>
      <Show when={!props.store.debugLoaded() && !props.store.debugLoadErr() && props.store.hasDebugLoader()}>
        <div class="cl-hint">Loading debug settings…</div>
      </Show>
      <Show when={props.store.debugLoaded() || !props.store.hasDebugLoader()}>
        <Show when={view() && !view()!.execEnabled}>
          <div class="cl-warn" role="note" data-debug-global-warn="exec">
            Shell access (<code>feature-exec</code>) is off on this server. Debug containers cannot start on any cluster until{" "}
            <code>feature-exec</code> and <code>feature-debug</code> are enabled in Admin &gt; Server.
            <Show when={props.store.openSetting}>
              {" "}
              <button
                type="button"
                class="linklike"
                onClick={() => props.store.openSetting?.("feature-exec")}
              >
                Open Admin &gt; Server
              </button>
            </Show>
          </div>
        </Show>
        <Show when={view() && view()!.execEnabled && !view()!.globalEnabled}>
          <div class="cl-warn" role="note" data-debug-global-warn="debug">
            Global master switch <code>feature-debug</code> is off. Debug is disabled on every cluster until enabled in Admin &gt; Server &gt; Debug.
            <Show when={props.store.openSetting}>
              {" "}
              <button
                type="button"
                class="linklike"
                onClick={() => props.store.openSetting?.("feature-debug")}
              >
                Open Admin &gt; Server &gt; Debug
              </button>
            </Show>
          </div>
        </Show>
        <Show when={view()?.helmWarning}>
          <div class="cl-warn" role="note" data-debug-helm-warn>
            {view()!.helmWarning}
          </div>
        </Show>
        <Show when={props.store.restricted()}>
          <div class="cl-hint" role="note">
            Only members of <code>k9w:super-admin</code> can change per-cluster debug switches. You can run Test to check this cluster's readiness.
          </div>
        </Show>
        <div class="cl-hint">
          Source: {sourceNote()}.{" "}
          <Show when={view()?.source === "web" && props.store.debugCanEdit()}>
            <button
              type="button"
              class="btn"
              data-debug-reset
              disabled={props.store.busy() || props.store.debugResetting()}
              onClick={() => void props.store.resetDebugToDeployment()}
            >
              &lt;{props.store.debugResetting() ? "Resetting…" : "Reset to deployment"}&gt;
            </button>
          </Show>
        </div>

        <div class="set-wrap cdbg-wrap">
          <div class="set-list cdbg-list" role="group" aria-label="Debug settings">
            <section class="set-group" aria-label="Debug">
              <h3 class="set-group-title">DEBUG</h3>
              <fieldset class="cdbg-fieldset" disabled={!props.store.debugCanEdit()}>
                <div
                  id="cdbg-row-enabled"
                  class="set-row"
                  classList={{ "set-dirty": enabledDirty() }}
                >
                  <span class="set-mark" aria-hidden="true" />
                  <div class="set-id">
                    <div class="set-head">
                      <span class="set-key">Debug containers</span>
                      <InfoTip
                        id="cdbg-enabled-help"
                        for="cdbg-enabled"
                        label="Info for Debug containers"
                        text={
                          props.store.debugEnabled()
                            ? "Allow ephemeral and copy-pod debug containers on this cluster (requires feature-exec and global feature-debug)."
                            : "Debug containers are off for this cluster. Turn on to enable pod debug, node debug, and readiness checks."
                        }
                      />
                      <span class={srcBadgeClass(view()?.source)} data-debug-source>
                        {srcBadgeLabel(view()?.source)}
                      </span>
                      <Show when={enabledDirty()}>
                        <span class="set-edited">● edited</span>
                      </Show>
                    </div>
                    <Show when={enabledDirty()}>
                      <div class="set-sub">
                        <span class="set-meta">
                          <span class="set-was">was {init().enabled ? "on" : "off"}</span>
                        </span>
                      </div>
                    </Show>
                  </div>
                  <span class="set-edit">
                    <button
                      id="cdbg-enabled"
                      type="button"
                      role="checkbox"
                      aria-checked={props.store.debugEnabled()}
                      aria-label="Debug containers"
                      aria-describedby="cdbg-enabled-help"
                      disabled={!props.store.debugCanEdit()}
                      class={`set-bool ${props.store.debugEnabled() ? "set-bool-on" : "set-bool-off"}`}
                      onClick={() => props.store.onDebugEnabledChange(!props.store.debugEnabled())}
                    >
                      {props.store.debugEnabled() ? "[x] on" : "[ ] off"}
                    </button>
                  </span>
                </div>

                <Show when={props.store.debugEnabled()}>
                  <div
                    id="cdbg-row-node"
                    class="set-row set-row-child"
                    classList={{ "set-dirty": nodeDirty() }}
                  >
                    <span class="set-mark" aria-hidden="true" />
                    <div class="set-id">
                      <div class="set-head">
                        <span class="set-key">Node debug</span>
                        <InfoTip
                          id="cdbg-node-help"
                          for="cdbg-node-enabled"
                          label="Info for Node debug"
                          text="Enable node debug pods (hostPID + /host) for administrator or cluster-admin users on this cluster."
                        />
                        <Show when={nodeDirty()}>
                          <span class="set-edited">● edited</span>
                        </Show>
                      </div>
                      <Show when={nodeDirty()}>
                        <div class="set-sub">
                          <span class="set-meta">
                            <span class="set-was">was {init().nodeEnabled ? "on" : "off"}</span>
                          </span>
                        </div>
                      </Show>
                    </div>
                    <span class="set-edit">
                      <button
                        id="cdbg-node-enabled"
                        type="button"
                        role="checkbox"
                        aria-checked={props.store.debugNodeEnabled()}
                        aria-label="Node debug"
                        aria-describedby="cdbg-node-help"
                        disabled={!props.store.debugCanEdit()}
                        class={`set-bool ${props.store.debugNodeEnabled() ? "set-bool-on" : "set-bool-off"}`}
                        onClick={() => props.store.onDebugNodeEnabledChange(!props.store.debugNodeEnabled())}
                      >
                        {props.store.debugNodeEnabled() ? "[x] on" : "[ ] off"}
                      </button>
                    </span>
                  </div>

                  <Show when={props.store.debugNodeEnabled()}>
                    <div
                      id="cdbg-row-ns"
                      class="set-row set-row-child set-row-child-2"
                      classList={{ "set-dirty": nsDirty() }}
                    >
                      <span class="set-mark" aria-hidden="true" />
                      <div class="set-id">
                        <div class="set-head">
                          <label class="set-key" for="cdbg-node-ns">
                            Node debug namespace
                          </label>
                          <InfoTip
                            id="cdbg-ns-help"
                            for="cdbg-node-ns"
                            label="Info for Node debug namespace"
                            text="Namespace where node debug pods are created (default: default). Must exist, not be protected in k9w, and allow privileged pods."
                          />
                          <Show when={nsDirty()}>
                            <span class="set-edited">● edited</span>
                          </Show>
                        </div>
                        <Show when={nsDirty()}>
                          <div class="set-sub">
                            <span class="set-meta">
                              <span class="set-was">was {init().nodeNamespace}</span>
                            </span>
                          </div>
                        </Show>
                      </div>
                      <span class="set-edit cdbg-ns-edit">
                        <Combobox
                          id="cdbg-node-ns"
                          class="set-input"
                          caret
                          autocomplete="off"
                          autocapitalize="off"
                          spellcheck={false}
                          placeholder="default"
                          aria-describedby="cdbg-ns-help"
                          disabled={!props.store.debugCanEdit()}
                          options={props.store.debugSpaces()}
                          value={props.store.debugNodeNS()}
                          onInput={(v) => props.store.onDebugNodeNSInput(v)}
                          onPick={(v) => props.store.onDebugNodeNSInput(v)}
                        />
                      </span>
                    </div>
                  </Show>
                </Show>
              </fieldset>
            </section>
          </div>
        </div>

        <Show when={props.store.debugErr()}>
          <div class="cl-err" role="alert">
            {props.store.debugErr()}
          </div>
        </Show>

        <Show when={props.store.debugEnabled()}>
          <div class="ce-tab-acts">
            <button
              id="cdbg-test"
              type="button"
              class="btn btn-dim"
              disabled={props.store.busy() || props.store.debugTesting()}
              onClick={() => void props.store.runDebugTest()}
            >
              &lt;{props.store.debugTesting() ? "Testing…" : "Test"}&gt;
            </button>
            <span class="cl-hint">
              {props.store.debugNodeEnabled()
                ? "Read-only check (namespace, k9w protection, Pod Security labels, editor RBAC)."
                : "Read-only check (editor RBAC for pods/ephemeralcontainers)."}
            </span>
          </div>

          <Show when={props.store.debugTest()}>
          {(res) => (
            <div class="cdbg-test" role="status" data-debug-test-results="">
              <div class="cdbg-test-head" classList={{ "cdbg-ok": res().ok, "cdbg-fail": !res().ok }}>
                {res().ok
                  ? `All checks passed for namespace "${res().nodeNamespace}".`
                  : `Readiness check found issues for namespace "${res().nodeNamespace}".`}
              </div>
              <ul class="cdbg-checks">
                <For each={res().checks}>
                  {(c) => (
                    <li class="cdbg-check" data-debug-check={c.id} data-status={c.status}>
                      <div class="cdbg-check-line">
                        <span
                          class="cdbg-ico"
                          classList={{
                            "cdbg-ok": c.status === "ok",
                            "cdbg-fail": c.status === "fail",
                            "cdbg-warn": c.status === "warn",
                          }}
                          aria-hidden="true"
                        >
                          {checkIcon(c.status)}
                        </span>
                        <span class="cdbg-check-label">{c.label}:</span>{" "}
                        <span class="cdbg-check-msg">{c.message}</span>
                      </div>
                      <Show when={c.fix}>
                        <div class="cdbg-check-fix">
                          {fitDebugFix(c.fix!)}
                          <Show when={c.id === "editor_rbac" && !props.store.restricted()}>
                            {" "}
                            <button
                              type="button"
                              class="linklike"
                              onClick={() => props.store.selectTab("rbac")}
                            >
                              Open Access &gt; RBAC YAML
                            </button>
                          </Show>
                        </div>
                      </Show>
                      <Show when={c.snippet}>
                        <pre class="cdbg-snippet">
                          <code>{c.snippet}</code>
                        </pre>
                      </Show>
                    </li>
                  )}
                </For>
              </ul>
            </div>
          )}
        </Show>
        </Show>
      </Show>
    </div>
  );
}
