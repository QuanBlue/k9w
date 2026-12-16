// The rollout history of a Deployment, StatefulSet or DaemonSet (h on its list): revision, age,
// images and change cause. r rolls back to the selected revision (the cursor starts on the
// previous one). The table is fetched over HTTP and re-read every few seconds.

import { createEffect, createSignal, For, on, onCleanup, Show, type JSX } from "solid-js";
import { objectPath } from "../api";
import { classifyApiError, isAbortError, type ViewProblemInfo } from "../apiProblem";
import { withStepUp } from "../auth/stepup";
import { ConfirmDialog } from "../components/Dialogs";
import type { Binding, KeyCtx } from "../keys";
import type { ResourceInfo } from "../resources";
import { formatRoute, type Route } from "../router";
import { createTableModel } from "../table/model";
import { visible } from "../text/visible";
import { getRollout, imageChanges, ROLLOUT_COLS, rolloutRows, undoRollout, type Revision } from "../workload";
import { disabledReason, hiddenActions, writeErrorText } from "../writes";
import { useEnv, wireNs } from "./env";
import { focusGrid, tableKeys, TableFrame } from "./TableView";
import { isPageHidden, onVisibilityChange } from "../viewLoad";
import "./changes.css";

const REFRESH_MS = 5000;

export default function RolloutHistory(props: { route: Route; res: ResourceInfo }): JSX.Element {
  const env = useEnv();
  const m = createTableModel();
  onCleanup(() => m.dispose());
  const [problem, setProblem] = createSignal<ViewProblemInfo | null>(null);
  const [revs, setRevs] = createSignal<Revision[]>([]);
  const [dlg, setDlg] = createSignal<{ to: Revision; from?: Revision } | null>(null);
  const ns = () => wireNs(props.route.ns);
  const name = () => props.route.name!;
  const path = () => objectPath(props.res, ns(), name());
  const what = () => `${props.res.kind} ${ns()}/${name()}`;
  let reload: (() => void) | undefined;
  let detailEl: HTMLPreElement | undefined;

  createEffect(
    on(
      () => formatRoute(props.route),
      () => {
        let alive = true;
        let first = true;
        let inflight = false;
        let ctrl: AbortController | undefined;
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
          getRollout(path(), { background: !first && !manual, signal: c.signal })
            .then(({ revisions }) => {
              if (!alive || c.signal.aborted) return;
              const sel = m.selectedRow();
              setRevs(revisions);
              m.apply({ id: "", t: "cols", cols: ROLLOUT_COLS });
              m.apply({ id: "", t: "rows", rows: rolloutRows(ns(), revisions) });
              // The default of an undo: the newest revision that is not the current one.
              const want = sel?.name ?? (first ? String(revisions.find((r) => !r.current)?.revision ?? "") : "");
              if (want) m.selectKeyWhere((row) => row.name === want);
              first = false;
              setProblem(null);
            })
            .catch((e) => {
              if (!alive || c.signal.aborted || isAbortError(e)) return;
              setProblem(classifyApiError(e, { prefix: `cannot read the rollout history of ${name()}: `, retrying: true }));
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
      },
    ),
  );

  const selected = () => revs().find((r) => String(r.revision) === m.selectedRow()?.name);

  function undoKey() {
    const off = disabledReason("undo", props.res, env.me.features);
    if (off) return env.flash(off, "err");
    const to = selected();
    if (!to) return;
    if (to.current) return env.flash(`revision ${to.revision} is the current one: choose another to roll back to`, "warn");
    setDlg({ to, from: revs().find((r) => r.current) });
  }

  function closeDlg() {
    setDlg(null);
    focusGrid();
  }

  async function undo(revision: number) {
    closeDlg();
    try {
      await withStepUp(() => undoRollout(path(), revision));
      env.flash(`rolled ${what()} back to revision ${revision}`);
    } catch (e) {
      env.flash(writeErrorText("rollback", e), "err");
    }
    reload?.();
  }

  function focusDetail() {
    if (!selected()) return;
    detailEl?.focus?.({ preventScroll: true });
  }

  function onDetailKeyDown(e: KeyboardEvent) {
    const el = e.currentTarget as HTMLPreElement;
    const step = 36;
    const page = Math.max(step, el.clientHeight * 0.85);
    switch (e.key) {
      case "j":
      case "ArrowDown":
        e.preventDefault();
        e.stopPropagation();
        el.scrollTop += step;
        return;
      case "k":
      case "ArrowUp":
        e.preventDefault();
        e.stopPropagation();
        el.scrollTop -= step;
        return;
      case "PageDown":
      case " ":
        e.preventDefault();
        e.stopPropagation();
        el.scrollTop += page;
        return;
      case "PageUp":
        e.preventDefault();
        e.stopPropagation();
        el.scrollTop -= page;
        return;
      case "Home":
      case "g":
        e.preventDefault();
        e.stopPropagation();
        el.scrollTop = 0;
        return;
      case "End":
      case "G":
        e.preventDefault();
        e.stopPropagation();
        el.scrollTop = el.scrollHeight;
        return;
      case "Escape":
        e.preventDefault();
        e.stopPropagation();
        focusGrid();
    }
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
        return focusDetail();
      case "undo":
        return undoKey();
    }
  }

  const canRetryKey = () => !!problem() && m.total() === 0;
  createEffect(() => {
    const ctxs: KeyCtx[] = canRetryKey() ? ["global", "nav", "table", "retry"] : ["global", "nav", "table", "rollouthist"];
    env.setView({
      ctxs,
      labels: { select: "Details", sortName: "Sort Revision" },
      helpTitle: "Rollout history",
      act,
      filter: { value: m.filter, set: m.setFilter, label: "Filter" },
      hidden: hiddenActions(props.res, env.me.features),
    });
  });

  return (
    <>
      <TableFrame
        m={m}
        title="Rollout history"
        scope={`${ns()}/${name()}`}
        label={`Rollout history of ${name()}`}
        error={problem()?.title ?? null}
        problem={problem()}
        onRetry={() => reload?.()}
        retryKey={canRetryKey()}
        onActivate={focusDetail}
        foot={
          <Show when={selected()}>
            {(r) => (
              <div class="chg-detail">
                <div class="chg-title">
                  revision {r().revision} ({visible(r().name)}){r().current ? " · current" : ""}
                </div>
                <pre
                  ref={(el) => (detailEl = el)}
                  class="chg-diff"
                  tabindex="0"
                  aria-label={`Details of revision ${r().revision}`}
                  onKeyDown={onDetailKeyDown}
                >
                  <For each={r().images}>
                    {(img) => (
                      <div>
                        {visible(img.name)}: {visible(img.image)}
                      </div>
                    )}
                  </For>
                  <Show when={r().changeCause}>
                    <div>change-cause: {visible(r().changeCause!)}</div>
                  </Show>
                </pre>
              </div>
            )}
          </Show>
        }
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
                  Roll {what()} back {d.from ? `from revision ${d.from.revision} ` : ""}to revision {d.to.revision}?
                </p>
                <ul class="undo-changes">
                  <For each={imageChanges(d.from, d.to)}>{(line) => <li>{visible(line)}</li>}</For>
                </ul>
                <p class="confirm-warn">
                  The pod template is replaced by that of revision {d.to.revision}, as kubectl rollout undo does, and the pods are replaced.
                </p>
              </>
            }
            onCancel={closeDlg}
            onConfirm={() => void undo(d.to.revision)}
          />
        )}
      </Show>
    </>
  );
}
