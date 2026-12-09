// A Helm release's history (k9s: r on :helm). Enter shows the values of a revision,
// r rolls back to it. The table is fetched over HTTP and re-read every few seconds,
// so changes made with the helm CLI show up too.

import { createEffect, createSignal, on, onCleanup, Show, type JSX } from "solid-js";
import { errorText, getHelmHistory, rollbackHelm, type HelmRevision } from "../api";
import { withStepUp } from "../auth/stepup";
import { ConfirmDialog } from "../components/Dialogs";
import { disabledReason, writeErrorText } from "../writes";
import { helmHidden, HISTORY_COLS, historyRows } from "../helm";
import type { Binding } from "../keys";
import { formatRoute, type Route } from "../router";
import { createTableModel } from "../table/model";
import { currentTimezone, isUtcOverride, timezoneBadgeLabel, toggleUtcOverride } from "../timezone";
import { useEnv } from "./env";
import { focusGrid, tableKeys, TableFrame } from "./TableView";

const REFRESH_MS = 5000;

export function HelmHistory(props: { route: Route }): JSX.Element {
  const env = useEnv();
  const m = createTableModel();
  onCleanup(() => m.dispose());
  const [err, setErr] = createSignal<string | null>(null);
  const [revs, setRevs] = createSignal<HelmRevision[] | null>(null);
  const [dlg, setDlg] = createSignal<{ rev: number } | null>(null);
  const ns = () => props.route.ns;
  const name = () => props.route.name!;
  const path = () => formatRoute(props.route);
  let reload: (() => void) | undefined;

  createEffect(
    on(path, () => {
      let alive = true;
      let first = true;
      let inflight = false;
      const cursor = env.recallCursor(path());
      m.clear(false);
      // Newest revision first.
      m.toggleSort("REVISION");
      m.toggleSort("REVISION");
      setErr(null);
      const load = () => {
        if (inflight) return;
        inflight = true;
        getHelmHistory(ns(), name())
          .then((r) => {
            if (!alive) return;
            const sel = m.selectedRow();
            setRevs(r.revisions);
            m.apply({ id: "", t: "cols", cols: HISTORY_COLS });
            m.apply({ id: "", t: "rows", rows: historyRows(ns(), r.revisions) });
            const want = sel ?? (first && cursor ? { name: cursor.name } : undefined);
            if (want) m.selectKeyWhere((row) => row.name === want.name);
            first = false;
            setErr(null);
          })
          .catch((e) => {
            if (!alive) return;
            setErr(`cannot read the history of ${name()}: ${errorText(e)}`);
            if (first) m.apply({ id: "", t: "rows", rows: [] });
            first = false;
          })
          .finally(() => (inflight = false));
      };
      reload = load;
      load();
      const timer = setInterval(load, REFRESH_MS);
      onCleanup(() => {
        alive = false;
        clearInterval(timer);
      });
      focusGrid();
    }),
  );

  createEffect(
    on(
      () => [currentTimezone(), isUtcOverride()],
      () => {
        const list = revs();
        if (!list) return;
        const sel = m.selectedRow();
        m.apply({ id: "", t: "rows", rows: historyRows(ns(), list) });
        if (sel) m.selectKeyWhere((row) => row.name === sel.name);
      },
      { defer: true },
    ),
  );

  function values() {
    const row = m.selectedRow();
    if (!row) return;
    // Enter does not arm the reveal: the values view asks first.
    env.rememberCursor(path(), row.ns, row.name);
    env.router.navigate({ ns: ns(), resource: props.route.resource, name: name(), view: "values", revision: Number(row.name) }, { child: true });
  }

  function rollbackKey() {
    const off = disabledReason("rollback", { group: "helm.k9w.io", resource: "helm" }, env.me.features);
    if (off) return env.flash(off, "err");
    const row = m.selectedRow();
    if (row) setDlg({ rev: Number(row.name) });
  }

  function closeDlg() {
    setDlg(null);
    focusGrid();
  }

  async function rollback(rev: number) {
    closeDlg();
    try {
      const r = await withStepUp(() => rollbackHelm(ns(), name(), rev));
      env.flash(`rolled ${name()} back to revision ${rev} (new revision ${r.revision})`);
    } catch (e) {
      env.flash(writeErrorText("rollback", e), "err");
    }
    reload?.();
  }

  function act(b: Binding) {
    if (b.action === "sortName") {
      m.toggleSort("REVISION");
      env.flash(`sorted by REVISION ${m.sort().desc ? "descending" : "ascending"}`);
      return;
    }
    if (tableKeys(env, m, b)) return;
    switch (b.action) {
      case "select":
        return values();
      case "rollback":
        return rollbackKey();
    }
  }

  createEffect(() => {
    env.setView({
      ctxs: ["global", "nav", "table", "helmhist"],
      labels: { select: "Values", sortName: "Sort Revision" },
      helpTitle: "History",
      act,
      filter: { value: m.filter, set: m.setFilter, label: "Filter" },
      hidden: helmHidden(env.me.features),
    });
  });

  return (
    <>
      <TableFrame
        m={m}
        title="History"
        scope={`${ns()}/${name()}`}
        label={`History of ${name()}`}
        error={err()}
        bar={
          <div class="adm-toolbar">
            <span />
            <button
              type="button"
              class="tool"
              classList={{ active: isUtcOverride() }}
              aria-pressed={isUtcOverride()}
              title="Toggle timestamps between configured timezone and UTC"
              onMouseDown={(e) => e.preventDefault()}
              onClick={() => toggleUtcOverride()}
            >
              tz: {timezoneBadgeLabel()}
            </button>
          </div>
        }
        onActivate={values}
      />
      <Show when={dlg()} keyed>
        {(d) => (
          <ConfirmDialog
            title="Rollback"
            confirmLabel="Rollback"
            message={
              <>
                <p>
                  Roll {name()} back to revision {d.rev}?
                </p>
                <p class="confirm-warn">
                  A new revision is created from revision {d.rev} and its resources are applied. Hooks are not run and nothing waits for readiness.
                </p>
              </>
            }
            onCancel={closeDlg}
            onConfirm={() => void rollback(d.rev)}
          />
        )}
      </Show>
    </>
  );
}
