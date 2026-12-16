// A Helm release's history (k9s: r on :helm). Enter shows the values of a revision,
// r rolls back to it. The table is fetched over HTTP and re-read every few seconds,
// so changes made with the helm CLI show up too.

import { createEffect, createSignal, on, onCleanup, Show, type JSX } from "solid-js";
import { getHelmHistory, rollbackHelm, type HelmRevision } from "../api";
import { classifyApiError, isAbortError, type ViewProblemInfo } from "../apiProblem";
import { withStepUp } from "../auth/stepup";
import { ConfirmDialog } from "../components/Dialogs";
import { disabledReason, writeErrorText } from "../writes";
import { helmHidden, HISTORY_COLS, historyRows, latestRevision } from "../helm";
import type { Binding, KeyCtx } from "../keys";
import { formatRoute, type Route } from "../router";
import { createTableModel } from "../table/model";
import { currentTimezone, isUtcOverride, timezoneBadgeLabel, toggleUtcOverride } from "../timezone";
import { useEnv } from "./env";
import { focusGrid, tableKeys, TableFrame } from "./TableView";
import { isPageHidden, onVisibilityChange } from "../viewLoad";

const REFRESH_MS = 5000;

export function HelmHistory(props: { route: Route }): JSX.Element {
  const env = useEnv();
  const m = createTableModel();
  onCleanup(() => m.dispose());
  const [problem, setProblem] = createSignal<ViewProblemInfo | null>(null);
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
      let ctrl: AbortController | undefined;
      const cursor = env.recallCursor(path());
      m.clear(false);
      // Newest revision first.
      m.toggleSort("REVISION");
      m.toggleSort("REVISION");
      setProblem(null);
      const load = (manual = false) => {
        if (inflight) {
          if (!manual) return;
          ctrl?.abort();
        }
        inflight = true;
        const c = new AbortController();
        ctrl = c;
        getHelmHistory(ns(), name(), { background: !first && !manual, signal: c.signal })
          .then((r) => {
            if (!alive || c.signal.aborted) return;
            const sel = m.selectedRow();
            setRevs(r.revisions);
            m.apply({ id: "", t: "cols", cols: HISTORY_COLS });
            m.apply({ id: "", t: "rows", rows: historyRows(ns(), r.revisions) });
            const want = sel ?? (first && cursor ? { name: cursor.name } : undefined);
            if (want) m.selectKeyWhere((row) => row.name === want.name);
            first = false;
            setProblem(null);
          })
          .catch((e) => {
            if (!alive || c.signal.aborted || isAbortError(e)) return;
            setProblem(classifyApiError(e, { prefix: `cannot read the history of ${name()}: `, retrying: true }));
            if (first) m.apply({ id: "", t: "rows", rows: [] });
            first = false;
          })
          .finally(() => {
            if (ctrl === c) {
              ctrl = undefined;
              inflight = false;
            }
          });
      };
      reload = () => {
        setProblem(null);
        if (m.total() === 0) m.clear(false);
        load(true);
      };
      load(false);
      const timer = setInterval(() => {
        if (!isPageHidden()) load(false);
      }, REFRESH_MS);
      const offVis = onVisibilityChange(() => {
        if (isPageHidden()) ctrl?.abort();
        else load(false);
      });
      onCleanup(() => {
        alive = false;
        ctrl?.abort();
        clearInterval(timer);
        offVis();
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
    if (!row) return;
    const rev = Number(row.name);
    const list = revs() ?? [];
    const entry = list.find((r) => r.revision === rev);
    if (entry && entry.status.toLowerCase() === "deployed" && rev === latestRevision(list)) {
      return env.flash(`revision ${rev} is already the deployed revision: choose another to roll back to`, "warn");
    }
    setDlg({ rev });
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
    if (b.action === "retry") return reload?.();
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

  const canRetryKey = () => !!problem() && m.total() === 0;
  createEffect(() => {
    const ctxs: KeyCtx[] = canRetryKey() ? ["global", "nav", "table", "retry"] : ["global", "nav", "table", "helmhist"];
    env.setView({
      ctxs,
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
        title="Helm history"
        scope={`${ns()}/${name()}`}
        label={`History of ${name()}`}
        error={problem()?.title ?? null}
        problem={problem()}
        onRetry={() => reload?.()}
        retryKey={canRetryKey()}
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
            danger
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
