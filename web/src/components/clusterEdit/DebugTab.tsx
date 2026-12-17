// Debug tab of ClusterEditModal: per-cluster debug containers toggle, node debug toggle,
// node debug namespace, and read-only readiness Test (ADR 0027).

import { createMemo, createSignal, For, Show, type JSX } from "solid-js";
import { isTypingTarget } from "../../keys";
import { InfoTip } from "../InfoTip";
import { Combobox } from "../Select";
import { SourceBadge } from "../SourceBadge";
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

type DebugRowId = "enabled" | "node" | "ns";

export function DebugTab(props: { store: ClusterEditStore }): JSX.Element {
  const view = () => props.store.debugView();
  const init = () => props.store.debugInit();
  const inCluster = () => props.store.inCluster();
  type Field = "enabled" | "nodeEnabled" | "nodeNamespace";
  /** A field the deployment sets (debug.clusters.<id> / --debug-clusters) is shown, not changed here. */
  const helmSet = (f: Field) => props.store.debugHelmField(f);
  const HELM_SUB: Record<Field, string> = { enabled: "enabled", nodeEnabled: "node.enabled", nodeNamespace: "node.namespace" };
  const helmKey = (f: Field) => `debug.clusters.${props.store.cluster().id}.${HELM_SUB[f]}`;
  const ROW_FIELD: Record<DebugRowId, Field> = { enabled: "enabled", node: "nodeEnabled", ns: "nodeNamespace" };
  const rowBadge = (f: Field) => {
    const consoleSet = view()?.source === "web" && (view()?.consoleFields ?? ["enabled", "nodeEnabled", "nodeNamespace"]).includes(f);
    if (consoleSet) return helmSet(f) ? ("override" as const) : ("console" as const);
    return helmSet(f) ? ("helm" as const) : ("default" as const);
  };
  const [selRow, setSelRow] = createSignal<DebugRowId>("enabled");
  let listEl: HTMLDivElement | undefined;

  const visibleRows = createMemo<DebugRowId[]>(() => {
    const out: DebugRowId[] = ["enabled"];
    if (props.store.debugEnabled()) {
      out.push("node");
      if (props.store.debugNodeEnabled()) out.push("ns");
    }
    return out;
  });
  const activeRow = () => {
    const rows = visibleRows();
    return rows.includes(selRow()) ? selRow() : rows[0]!;
  };

  function onListKeyDown(e: KeyboardEvent) {
    if (e.ctrlKey || e.metaKey || e.altKey) return;
    if (isTypingTarget(e.target)) {
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        listEl?.focus({ preventScroll: true });
      }
      return;
    }
    const rows = visibleRows();
    const idx = Math.max(0, rows.indexOf(activeRow()));
    if (e.key === "j" || e.key === "ArrowDown") {
      e.preventDefault();
      e.stopPropagation();
      const next = rows[Math.min(idx + 1, rows.length - 1)]!;
      setSelRow(next);
      document.getElementById?.(`cdbg-row-${next}`)?.scrollIntoView?.({ block: "nearest" });
    } else if (e.key === "k" || e.key === "ArrowUp") {
      e.preventDefault();
      e.stopPropagation();
      const next = rows[Math.max(idx - 1, 0)]!;
      setSelRow(next);
      document.getElementById?.(`cdbg-row-${next}`)?.scrollIntoView?.({ block: "nearest" });
    } else if (e.key === "Enter" || e.key === " ") {
      if ((e.target as HTMLElement | null)?.closest?.("button")) return;
      if (!props.store.debugCanEdit() || props.store.debugRemoving()) return;
      e.preventDefault();
      e.stopPropagation();
      const cur = activeRow();
      if (helmSet(ROW_FIELD[cur])) {
        const f = ROW_FIELD[cur];
        props.store.getOnFlash()?.(inCluster() ? `set by Helm: change it with helm upgrade --set ${helmKey(f)}` : "set by --debug-clusters: change the flag and restart k9w", "warn");
        return;
      }
      if (cur === "enabled") props.store.onDebugEnabledChange(!props.store.debugEnabled());
      else if (cur === "node") props.store.onDebugNodeEnabledChange(!props.store.debugNodeEnabled());
      else if (cur === "ns") (document.getElementById?.("cdbg-node-ns") as HTMLInputElement | null)?.focus?.();
    }
  }

  const sourceNote = () => {
    const src = view()?.source;
    if (src === "web") return inCluster() ? "saved in console (Secret k9w-clusters)" : "saved here (web override)";
    if (src === "deployment") return inCluster() ? `from Helm values (debug.clusters.${props.store.cluster().id})` : "from deployment flags (--debug-clusters)";
    return "built-in defaults (debug off, node debug off, namespace default)";
  };

  const enabledDirty = () => props.store.debugLoaded() && !props.store.debugRemoving() && props.store.debugEnabled() !== init().enabled;
  const nodeDirty = () => props.store.debugLoaded() && !props.store.debugRemoving() && props.store.debugNodeEnabled() !== init().nodeEnabled;
  const nsDirty = () => props.store.debugLoaded() && !props.store.debugRemoving() && props.store.debugNodeNS().trim() !== init().nodeNamespace;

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
          Source: {sourceNote()}.
          <Show when={props.store.debugRemoving()}>
            {" "}
            <span class="set-pending-chip">
              {inCluster() ? "will revert to Helm on Save" : "will revert to default on Save"}
            </span>
          </Show>
        </div>

        <div class="set-wrap cdbg-wrap">
          <div
            ref={listEl}
            class="set-list cdbg-list"
            tabindex="0"
            role="group"
            aria-label="Debug settings"
            aria-activedescendant={`cdbg-row-${activeRow()}`}
            onKeyDown={onListKeyDown}
          >
            <section class="set-group" aria-label="Debug">
              <h3 class="set-group-title">DEBUG</h3>
              <fieldset class="cdbg-fieldset" disabled={!props.store.debugCanEdit() || props.store.debugRemoving()}>
                <div
                  id="cdbg-row-enabled"
                  class="set-row"
                  classList={{ "set-sel": activeRow() === "enabled", "set-dirty": enabledDirty() }}
                  onClick={() => setSelRow("enabled")}
                >
                  <span class="set-mark" aria-hidden="true">
                    {activeRow() === "enabled" ? "▶" : ""}
                  </span>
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
                      <SourceBadge
                        state={rowBadge("enabled")}
                        inCluster={inCluster()}
                        localKind="flag"
                        helmKey={helmKey("enabled")}
                        secretName={inCluster() ? "k9w-clusters" : undefined}
                        data={{ "data-debug-source": "" }}
                      />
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
                      disabled={!props.store.debugCanEdit() || helmSet("enabled")}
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
                    classList={{ "set-sel": activeRow() === "node", "set-dirty": nodeDirty() }}
                    onClick={() => setSelRow("node")}
                  >
                    <span class="set-mark" aria-hidden="true">
                      {activeRow() === "node" ? "▶" : ""}
                    </span>
                    <div class="set-id">
                      <div class="set-head">
                        <span class="set-key">Node debug</span>
                        <InfoTip
                          id="cdbg-node-help"
                          for="cdbg-node-enabled"
                          label="Info for Node debug"
                          text="Enable node debug pods (hostPID + /host) for administrator or cluster-admin users on this cluster."
                        />
                        <SourceBadge
                          state={rowBadge("nodeEnabled")}
                          inCluster={inCluster()}
                          localKind="flag"
                          helmKey={helmKey("nodeEnabled")}
                          secretName={inCluster() ? "k9w-clusters" : undefined}
                          data={{ "data-debug-node-source": "" }}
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
                        disabled={!props.store.debugCanEdit() || helmSet("nodeEnabled")}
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
                      classList={{ "set-sel": activeRow() === "ns", "set-dirty": nsDirty() }}
                      onClick={() => setSelRow("ns")}
                    >
                      <span class="set-mark" aria-hidden="true">
                        {activeRow() === "ns" ? "▶" : ""}
                      </span>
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
                          <SourceBadge
                            state={rowBadge("nodeNamespace")}
                            inCluster={inCluster()}
                            localKind="flag"
                            helmKey={helmKey("nodeNamespace")}
                            secretName={inCluster() ? "k9w-clusters" : undefined}
                            data={{ "data-debug-ns-source": "" }}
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
                          disabled={!props.store.debugCanEdit() || helmSet("nodeNamespace")}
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

        <Show when={props.store.debugCanEdit() && view()?.source === "web"}>
          <div class="ce-tab-acts">
            <Show
              when={!props.store.debugRemoving()}
              fallback={
                <button
                  type="button"
                  class="btn btn-dim"
                  disabled={props.store.busy()}
                  onClick={() => props.store.undoDebugRemove()}
                >
                  &lt;Undo reset&gt;
                </button>
              }
            >
              <button
                type="button"
                class="btn"
                data-debug-reset=""
                disabled={props.store.busy() || props.store.debugTesting()}
                title={inCluster() ? "Revert to Helm values (applied on Save)" : "Revert to deployment defaults (applied on Save)"}
                onClick={() => props.store.stageDebugRemove()}
              >
                {inCluster() ? "<Reset to Helm>" : "<Reset to file>"}
              </button>
            </Show>
          </div>
        </Show>

        <Show when={props.store.debugEnabled()}>
          <div class="ce-tab-acts">
            <button
              id="cdbg-test"
              type="button"
              class="btn btn-dim"
              disabled={props.store.busy() || props.store.debugTesting() || props.store.debugRemoving()}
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
                  ? props.store.debugNodeEnabled()
                    ? `All checks passed for namespace "${res().nodeNamespace}".`
                    : `Pod debug checks passed for namespace "${res().nodeNamespace}" (node debug is off — not checked).`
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
