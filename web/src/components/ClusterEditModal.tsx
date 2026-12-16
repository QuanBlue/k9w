// Unified tabbed "Edit cluster <id>" modal (Admin > Clusters): folds General (name & connection,
// or primary kubeconfig/context, Label & colour, Right-sizing, AI Assistant), Access, RBAC YAML,
// and Metrics source (plus any pluggable extra tabs, such as per-cluster Alerts) into one
// viewport-fitted modal with a single Save/Discard footer.
//
// Keys inside the modal (when not typing in a field):
// - 1..n: switch directly to tab 1..n
// - [ / ]: previous / next tab (ArrowLeft / ArrowRight also switch when focused on a tab)
// - s: Save all changed tabs in a safe order
// - d: Discard all unsaved changes across tabs
// - o: Override in console: unlock the Helm-default section of the tab (Metrics source, Debug,
//   Right-sizing on General) for editing
// - Esc (or click backdrop): close, asking first when any tab has unsaved changes
// - On the RBAC YAML tab: j/k, arrows, PgUp/PgDn, g/G, Home/End, Ctrl-f/b, Space scroll the manifest.

import { createMemo, For, onMount, Show, type JSX } from "solid-js";
import { isTypingTarget } from "../keys";
import { dirtyStatusText, stepTab, tabIndexFromKey } from "./clusterEdit";
import { AccessTab } from "./clusterEdit/AccessTab";
import { DebugTab } from "./clusterEdit/DebugTab";
import { GeneralTab } from "./clusterEdit/GeneralTab";
import { MetricsTab } from "./clusterEdit/MetricsTab";
import { createClusterEditStore } from "./clusterEdit/store";
import type { ClusterEditModalProps, ClusterEditSavedEvent } from "./clusterEdit/types";
import { Modal, useDiscardGuard } from "./Dialogs";
import { Hints } from "./MenuBox";
import { scrollRbacKey } from "./RbacDialog";
import { ShortcutsModal } from "./ShortcutsModal";
import { SourceBadge } from "./SourceBadge";

export type { ClusterEditModalProps, ClusterEditSavedEvent };

export function ClusterEditModal(props: ClusterEditModalProps): JSX.Element {
  const store = createClusterEditStore(props);
  const guard = useDiscardGuard(() => store.anyDirty(), () => props.onClose());

  onMount(() => store.initMount());

  // ---- Keyboard navigation inside the modal ----
  function onKeyDown(e: KeyboardEvent) {
    if (e.metaKey || e.altKey) return;
    const typing = isTypingTarget(e.target);

    const targetEl = e.target as HTMLElement | null;
    const onTab = targetEl?.getAttribute?.("role") === "tab";
    if (onTab) {
      if (e.key === "ArrowLeft" || e.key === "ArrowRight") {
        e.preventDefault();
        e.stopPropagation();
        store.selectTab(stepTab(store.tabs(), store.active(), e.key === "ArrowRight" ? 1 : -1), true);
        return;
      }
      if (e.key === "Home" || e.key === "End") {
        e.preventDefault();
        e.stopPropagation();
        const list = store.tabs();
        store.selectTab(e.key === "Home" ? list[0]!.id : list[list.length - 1]!.id, true);
        return;
      }
    }

    const rbacBox = store.getRbacBox();
    if (store.active() === "access" && !store.restricted() && store.rbacOpen() && rbacBox && !typing) {
      const inRbac = targetEl === rbacBox || (typeof rbacBox.contains === "function" && rbacBox.contains(targetEl));
      if (inRbac && scrollRbacKey(rbacBox, e)) {
        e.preventDefault();
        e.stopPropagation();
        return;
      }
    }

    if (e.ctrlKey) return;

    if (typing) return;

    const idx = tabIndexFromKey(e.key, store.tabs().length);
    if (idx >= 0) {
      e.preventDefault();
      e.stopPropagation();
      store.selectTab(store.tabs()[idx]!.id, true);
      return;
    }
    if (e.key === "[" || e.key === "]") {
      e.preventDefault();
      e.stopPropagation();
      store.selectTab(stepTab(store.tabs(), store.active(), e.key === "]" ? 1 : -1), true);
      return;
    }
    if (e.key === "?") {
      e.preventDefault();
      e.stopPropagation();
      store.setShowKeys((x) => !x);
      return;
    }
    if (e.key === "s" && store.anyDirty() && !store.busy()) {
      e.preventDefault();
      e.stopPropagation();
      void store.save();
      return;
    }
    if (e.key === "d" && store.anyDirty() && !store.busy()) {
      e.preventDefault();
      e.stopPropagation();
      store.discardAll();
      return;
    }
    if (e.key === "d" && !store.busy()) {
      // Nothing typed yet, but a section was unlocked: Discard locks it again.
      const open = [store.metricsLock, store.debugLock, store.sizingLock].filter((l) => l.unlocked());
      if (open.length > 0) {
        e.preventDefault();
        e.stopPropagation();
        for (const l of open) l.relock();
        return;
      }
    }
    if (e.key === "o" && !store.busy()) {
      const lock = activeLock();
      if (lock) {
        e.preventDefault();
        e.stopPropagation();
        lock.unlock();
        return;
      }
    }
    if (e.key === "r" && store.active() === "access" && !store.shared() && store.hasAccessCheck() && !store.acChecking() && !store.busy()) {
      e.preventDefault();
      e.stopPropagation();
      store.recheckAccess();
    }
  }

  /** The locked Helm-default section of the active tab, which o (Override in console) unlocks. */
  const activeLock = () => {
    const id = store.active();
    const lock = id === "metrics" ? store.metricsLock : id === "debug" ? store.debugLock : id === "general" ? store.sizingLock : undefined;
    return lock?.locked() ? lock : undefined;
  };

  const footHints = createMemo((): readonly (readonly [string, string])[] => {
    const n = store.tabs().length;
    const hints: [string, string][] = [
      [`1-${n}`, "tab"],
      ["[/]", "switch"],
      ["s", "save"],
      ["d", "discard"],
    ];
    if (activeLock()) hints.push(["o", "override"]);
    if (store.active() === "access" && !store.shared() && store.hasAccessCheck()) hints.push(["r", "recheck"]);
    if (store.active() === "access" && !store.restricted()) hints.push(["j/k", "yaml"]);
    hints.push(["?", "keys"], ["esc", "close"]);
    return hints;
  });

  const modalShortcutItems = createMemo((): readonly (readonly [string, string])[] => {
    const n = store.tabs().length;
    const list: [string, string][] = [
      [`1-${n}`, "Switch directly to tab 1.." + n],
      ["[ / ]", "Previous / next tab"],
      ["← / →", "Move between tabs (when a tab is focused)"],
      ["Home / End", "First / last tab (when a tab is focused)"],
      ["s", "Save all changed tabs"],
      ["d", "Discard all unsaved changes"],
    ];
    if (store.active() === "access" && !store.shared() && store.hasAccessCheck()) {
      list.push(["r", "Recheck namespace impersonation and RoleBindings"]);
    }
    if (store.active() === "access" && !store.restricted()) {
      list.push(["j / k", "Scroll RBAC YAML manifest"], ["PgUp / PgDn", "Page RBAC YAML manifest"], ["g / G", "Top / bottom of RBAC YAML"]);
    }
    if (store.active() === "debug") {
      list.push(["j / k / ↑ / ↓", "Move between debug rows"], ["Enter / Space", "Toggle or edit focused row"]);
    }
    if (activeLock()) {
      list.push(["o", "Override in console: unlock the values that come from Helm (Save then creates a console override)"]);
    }
    const extraShortcuts = store.extraTab(store.active())?.shortcuts;
    if (extraShortcuts?.length) {
      list.push(...extraShortcuts.map(([k, d]): [string, string] => [k, d]));
    }
    list.push(["?", "Toggle keyboard shortcuts"], ["Esc", "Close (asks first when changed)"]);
    return list;
  });

  const titleText = () =>
    store.primary()
      ? `Edit cluster ${props.cluster.id} (primary)`
      : store.configManaged()
        ? `Edit cluster ${props.cluster.id} (config)`
        : `Edit cluster ${props.cluster.id}`;

  return (
    <>
      <Modal
        title={titleText()}
        class="dialog-cluster-edit"
        danger={!store.primary() && store.genForm().insecure}
        onCancel={guard.request}
        foot={<Hints items={footHints()} />}
      >
        <div class="ce-wrap" onKeyDown={onKeyDown}>
          <Show when={!store.writable()}>
            <div class="cl-readonly ce-readonly" role="alert">
              Read-only: {props.storeProblem || "the clusters cannot be saved here"}. Cluster store changes are disabled.
            </div>
          </Show>
          <Show when={store.configManaged()}>
            <div class="cl-readonly ce-readonly" role="note" aria-label="Managed by configuration file">
              <SourceBadge
                state="locked"
                inCluster={store.inCluster()}
                localKind="file"
                helmKey="clusters.remote"
              />{" "}
              Managed by {store.inCluster() ? <>Helm <code>clusters.remote</code></> : <><code>--clusters-config</code> (Helm <code>clusters.remote</code>)</>}. Name, credentials, label &amp; colour, and access are read-only here; update them in your {store.inCluster() ? "Helm values" : "configuration file"}. Connection test, RBAC YAML, Metrics source, Debug, Right-sizing, and Alerts remain available.
            </div>
          </Show>

          <div class="role-tabs ce-tabs" role="tablist" aria-label="Cluster edit tabs">
            <For each={store.tabs()}>
              {(t, i) => (
                <button
                  ref={(el) => store.setTabBtn(i(), el)}
                  type="button"
                  role="tab"
                  id={`ce-tab-${t.id}`}
                  aria-selected={store.active() === t.id}
                  aria-controls={`ce-panel-${t.id}`}
                  tabindex={store.active() === t.id ? 0 : -1}
                  class="btn ce-tab"
                  classList={{
                    "btn-dim": store.active() !== t.id,
                    "ce-tab-dirty": store.isDirtyTab(t.id),
                    "ce-tab-err": store.hasTabError(t.id),
                  }}
                  onClick={() => store.selectTab(t.id)}
                >
                  <span class="ce-tab-num">{i() + 1}</span> {t.label}
                  <Show when={store.isDirtyTab(t.id)}>
                    <span class="ce-dirty" aria-label="unsaved changes">
                      *
                    </span>
                  </Show>
                </button>
              )}
            </For>
          </div>

          <form
            class="ce-form"
            onSubmit={(e) => {
              e.preventDefault();
            }}
          >
            <div
              id={`ce-panel-${store.active()}`}
              role="tabpanel"
              aria-labelledby={`ce-tab-${store.active()}`}
              class="ce-body"
            >
              {/* ---- General ---- */}
              <Show when={store.active() === "general"}>
                <GeneralTab store={store} />
              </Show>

              {/* ---- Access ---- */}
              <Show when={store.active() === "access"}>
                <AccessTab store={store} />
              </Show>

              {/* ---- Metrics source ---- */}
              <Show when={store.active() === "metrics"}>
                <MetricsTab store={store} />
              </Show>

              {/* ---- Debug ---- */}
              <Show when={store.active() === "debug"}>
                <DebugTab store={store} />
              </Show>

              {/* ---- Extra pluggable tabs (e.g. per-cluster Alerts) ---- */}
              <For each={props.extraTabs ?? []}>
                {(t) => (
                  <Show when={store.visitedExtra()[t.id]}>
                    <div class="auth-form cl-form" style={{ display: store.active() === t.id ? undefined : "none" }}>
                      {t.render()}
                      <Show when={store.extraErrs()[t.id]}>
                        <div class="cl-err" role="alert">
                          {store.extraErrs()[t.id]}
                        </div>
                      </Show>
                    </div>
                  </Show>
                )}
              </For>
            </div>

            <Show when={store.saveSummary()}>
              <div class="cl-warn ce-summary" role="alert">
                {store.saveSummary()}
              </div>
            </Show>

            <div class="set-bar savebar ce-savebar" role="toolbar" aria-label="Save actions">
              <span class="set-count" role="status" data-state={store.busy() ? "saving" : store.anyDirty() ? "dirty" : "clean"}>
                {dirtyStatusText(store.dirtyTabs().length, store.busy())}
              </span>
              <Show when={store.dirtyTabs().length > 0}>
                <span class="ce-dirty-list" aria-label="Changed tabs">
                  <For each={store.dirtyTabs()}>
                    {(id) => {
                      const label = () => store.tabs().find((t) => t.id === id)?.label ?? id;
                      return (
                        <a
                          href="#"
                          class="ce-dirty-pill"
                          classList={{ "ce-dirty-pill-active": store.active() === id }}
                          title={`Jump to ${label()} tab`}
                          onClick={(e) => {
                            e.preventDefault();
                            store.selectTab(id);
                          }}
                        >
                          {label()}
                        </a>
                      );
                    }}
                  </For>
                </span>
              </Show>
              <span class="savebar-btns">
                <button type="button" class="btn btn-save ce-save" disabled={!store.anyDirty() || store.busy()} title="Save all changed tabs (s)" onClick={() => store.save()}>
                  &lt;s&gt; Save
                </button>
                <button type="button" class="btn btn-dim btn-discard ce-discard" disabled={!store.anyDirty() || store.busy()} title="Discard all unsaved changes (d)" onClick={() => store.discardAll()}>
                  &lt;d&gt; Discard
                </button>
              </span>
            </div>
          </form>
        </div>
      </Modal>
      {guard.dialog()}
      <Show when={store.showKeys()}>
        <ShortcutsModal title="Cluster edit shortcuts" items={modalShortcutItems()} onClose={() => store.setShowKeys(false)} />
      </Show>
    </>
  );
}
