// Debug tab of ClusterEditModal: per-cluster debug containers toggle, node debug toggle,
// node debug namespace, and read-only readiness Test (ADR 0027).

import { For, Show, type JSX } from "solid-js";
import { Check } from "../Check";
import { Combobox } from "../Select";
import type { ClusterEditStore } from "./store";

function checkIcon(status: "ok" | "fail" | "warn"): string {
  if (status === "ok") return "✓";
  if (status === "warn") return "!";
  return "✗";
}

export function DebugTab(props: { store: ClusterEditStore }): JSX.Element {
  const view = () => props.store.debugView();

  const sourceNote = () => {
    const src = view()?.source;
    if (src === "web") return "saved here (web override)";
    if (src === "deployment") return "from deployment values (--debug-clusters / Helm)";
    return "built-in defaults (debug off, node debug off, namespace default)";
  };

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
        <Show when={props.store.restricted()}>
          <div class="cl-hint" role="note">
            Only members of <code>k9w:super-admin</code> can change per-cluster debug switches. You can run Test to check this cluster's readiness.
          </div>
        </Show>
        <div class="cl-hint">Source: {sourceNote()}.</div>

        <div class="cl-grid">
          <fieldset class="cl-conn" disabled={!props.store.debugCanEdit()}>
            <span class="cl-label">Debug containers</span>
            <div class="cl-ctl">
              <Check
                id="cdbg-enabled"
                class="check"
                checked={props.store.debugEnabled()}
                disabled={!props.store.debugCanEdit()}
                onChange={(v) => props.store.onDebugEnabledChange(v)}
              >
                <span class="acct-group">Enable debug containers (ephemeral + copy pod) on this cluster</span>
              </Check>
              <div class="cl-hint">Effective when feature-exec, global feature-debug, and this switch are all on.</div>
            </div>

            <span class="cl-label">Node debug</span>
            <div class="cl-ctl">
              <Check
                id="cdbg-node-enabled"
                class="check"
                checked={props.store.debugNodeEnabled()}
                disabled={!props.store.debugCanEdit() || !props.store.debugEnabled()}
                onChange={(v) => props.store.onDebugNodeEnabledChange(v)}
              >
                <span class="acct-group">Enable node debug pods (hostPID + /host) on this cluster</span>
              </Check>
              <div class="cl-hint">Requires Debug containers on for this cluster and administrator or cluster-admin access on this cluster.</div>
            </div>

            <label for="cdbg-node-ns">Node debug namespace</label>
            <div class="cl-ctl">
              <Combobox
                id="cdbg-node-ns"
                caret
                autocomplete="off"
                autocapitalize="off"
                spellcheck={false}
                placeholder="default"
                disabled={!props.store.debugCanEdit()}
                options={props.store.debugSpaces()}
                value={props.store.debugNodeNS()}
                onInput={(v) => props.store.onDebugNodeNSInput(v)}
                onPick={(v) => props.store.onDebugNodeNSInput(v)}
              />
              <div class="cl-hint">Namespace where node debug pods are created (default: default). Must exist, not be protected in k9w, and allow privileged pods.</div>
            </div>
          </fieldset>
        </div>

        <Show when={props.store.debugErr()}>
          <div class="cl-err" role="alert">
            {props.store.debugErr()}
          </div>
        </Show>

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
          <span class="cl-hint">Read-only check (namespace, k9w protection, Pod Security labels, editor RBAC).</span>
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
                          {c.fix}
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
    </div>
  );
}
