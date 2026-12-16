// The change history of an object (shift-h on its list): when it changed, who changed it, and
// what. The diff under the table is that of the version under the cursor against the one before.
// r restores it, after showing what that would change. Fetched over HTTP and re-read now and then.

import { createEffect, createMemo, createSignal, For, on, onCleanup, Show, type JSX } from "solid-js";
import { adminRoute } from "../admin";
import { presetSettingFocus } from "../adminSettings";
import { unifiedDiff, type DiffLine } from "../ai/diff";
import { isSuperAdmin, objectPath } from "../api";
import { classifyApiError, isAbortError, type ViewProblemInfo } from "../apiProblem";
import { withStepUp } from "../auth/stepup";
import { CHANGE_COLS, changeRows, getHistory, historyNote, restoreVersion, timeText, type ObjectHistory, type ObjectVersion } from "../changes";
import { ConfirmDialog } from "../components/Dialogs";
import type { Binding, KeyCtx } from "../keys";
import type { ResourceInfo } from "../resources";
import { formatRoute, type Route } from "../router";
import { createTableModel } from "../table/model";
import { currentTimezone, isUtcOverride, timezoneBadgeLabel, toggleUtcOverride } from "../timezone";
import { disabledReason, writeErrorText } from "../writes";
import { useEnv, wireNs } from "./env";
import { focusGrid, tableKeys, TableFrame } from "./TableView";
import { isPageHidden, onVisibilityChange } from "../viewLoad";
import "./changes.css";

const REFRESH_MS = 15_000;

function onDiffKeyDown(e: KeyboardEvent, onExit: () => void) {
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
      onExit();
  }
}

function Diff(props: { lines: DiffLine[]; label: string; ref?: (el: HTMLPreElement) => void; onExit?: () => void }): JSX.Element {
  return (
    <pre
      ref={(el) => props.ref?.(el)}
      class="chg-diff"
      tabindex="0"
      aria-label={props.label}
      onKeyDown={(e) => props.onExit && onDiffKeyDown(e, props.onExit)}
    >
      <For each={props.lines}>
        {(l) => (
          <div classList={{ "dl-add": l.kind === "+", "dl-del": l.kind === "-", "dl-hunk": l.kind === "@" }}>
            {l.kind === "@" ? l.text : l.kind + l.text}
          </div>
        )}
      </For>
    </pre>
  );
}

export default function ChangeHistory(props: { route: Route; res: ResourceInfo }): JSX.Element {
  const env = useEnv();
  const m = createTableModel();
  onCleanup(() => m.dispose());
  const [problem, setProblem] = createSignal<ViewProblemInfo | null>(null);
  const [data, setData] = createSignal<ObjectHistory | null>(null);
  const [dlg, setDlg] = createSignal<{ to: ObjectVersion; current: string; lines: DiffLine[] } | null>(null);
  const ns = () => (props.res.namespaced ? wireNs(props.route.ns) : "");
  const name = () => props.route.name!;
  const path = () => objectPath(props.res, ns(), name());
  const scope = () => (ns() ? `${ns()}/${name()}` : name());
  const what = () => `${props.res.kind} ${scope()}`;
  let reload: (() => void) | undefined;
  let diffEl: HTMLPreElement | undefined;

  createEffect(
    on(
      () => formatRoute(props.route),
      () => {
        let alive = true;
        let first = true;
        let inflight = false;
        let ctrl: AbortController | undefined;
        m.clear(false);
        // Newest first.
        m.toggleSort("TIME");
        m.toggleSort("TIME");
        setProblem(null);
        m.apply({ id: "", t: "cols", cols: CHANGE_COLS });
        const load = (manual = false) => {
          if (inflight) {
            if (!manual) return;
            ctrl?.abort();
          }
          inflight = true;
          const c = new AbortController();
          ctrl = c;
          getHistory(path(), { background: !first && !manual, signal: c.signal })
            .then((h) => {
              if (!alive || c.signal.aborted) return;
              const sel = m.selectedRow();
              setData(h);
              m.apply({ id: "", t: "rows", rows: changeRows(ns(), h.versions) });
              const want = sel?.name ?? (first ? h.versions[0]?.id : undefined);
              if (want) m.selectKeyWhere((row) => row.name === want);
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
      },
    ),
  );

  /** The version under the cursor and the one it replaced. */
  createEffect(
    on(
      () => [currentTimezone(), isUtcOverride()],
      () => {
        const h = data();
        if (!h) return;
        const sel = m.selectedRow();
        m.apply({ id: "", t: "rows", rows: changeRows(ns(), h.versions) });
        if (sel) m.selectKeyWhere((row) => row.name === sel.name);
      },
      { defer: true },
    ),
  );
  const picked = createMemo(() => {
    const versions = data()?.versions ?? [];
    const i = versions.findIndex((v) => v.id === m.selectedRow()?.name);
    return i < 0 ? undefined : { v: versions[i]!, prev: versions[i + 1] };
  });

  const detail = createMemo(() => {
    currentTimezone();
    isUtcOverride();
    const p = picked();
    if (!p) return undefined;
    const { v, prev } = p;
    if (!v.yaml) return { title: "this version was too large to keep", lines: [] as DiffLine[] };
    if (!prev?.yaml) {
      const lines = v.yaml.replace(/\n$/, "").split("\n").map((text): DiffLine => ({ kind: " ", text }));
      return { title: `the object at ${timeText(v.time)}`, lines };
    }
    return { title: `changes of ${timeText(v.time)}`, lines: unifiedDiff(prev.yaml, v.yaml) };
  });

  function restoreKey() {
    const off = disabledReason("restore", props.res, env.me.features);
    if (off) return env.flash(off, "err");
    const h = data();
    const p = picked();
    if (!h || !p) return;
    if (!h.restorable || !h.current) return env.flash(`${what()} cannot be restored from its history`, "warn");
    if (!p.v.yaml) return env.flash("this version was too large to keep and cannot be restored", "warn");
    if (p.v.hash === h.current.hash) return env.flash("the object already is as in this version", "warn");
    setDlg({ to: p.v, current: h.current.hash, lines: unifiedDiff(h.current.yaml, p.v.yaml) });
  }

  function closeDlg() {
    setDlg(null);
    focusGrid();
  }

  async function restore(to: ObjectVersion, current: string) {
    closeDlg();
    try {
      await withStepUp(() => restoreVersion(path(), to.id, current));
      env.flash(`restored ${what()} to the version of ${timeText(to.time)}`, "ok");
    } catch (e) {
      env.flash(writeErrorText("restore", e), "err");
    }
    reload?.();
  }

  function act(b: Binding) {
    if (b.action === "retry") return reload?.();
    if (b.action === "sortName") {
      m.toggleSort("TIME");
      env.flash(`sorted by TIME ${m.sort().desc ? "descending" : "ascending"}`);
      return;
    }
    if (tableKeys(env, m, b)) return;
    switch (b.action) {
      case "select":
        // The diff takes the focus, so the arrows scroll it.
        diffEl?.focus?.();
        return;
      case "restore":
        return restoreKey();
    }
  }

  const canRetryKey = () => !!problem() && m.total() === 0;
  createEffect(() => {
    const ctxs: KeyCtx[] = canRetryKey() ? ["global", "nav", "table", "retry"] : ["global", "nav", "table", "changeshist"];
    env.setView({
      ctxs,
      labels: { select: "Scroll diff", sortName: "Sort Time" },
      helpTitle: "Change history",
      act,
      filter: { value: m.filter, set: m.setFilter, label: "Filter" },
      hidden: data()?.restorable === false || disabledReason("restore", props.res, env.me.features) ? ["restore"] : [],
    });
  });

  const note = () => {
    const h = data();
    return h ? historyNote(h, props.res.resource) : null;
  };

  return (
    <>
      <TableFrame
        m={m}
        title="Change history"
        scope={scope()}
        label={`Change history of ${name()}`}
        error={problem()?.title ?? null}
        problem={problem()}
        onRetry={() => reload?.()}
        retryKey={canRetryKey()}
        bar={
          <div class="chg-bar">
            <Show when={note()}>
              <div class="chg-note" role="note">
                <span>{note()}</span>
                <Show when={isSuperAdmin(env.me) && (data()?.reason === "secrets_off" || data()?.reason === "disabled") && env.router?.navigate}>
                  <button
                    type="button"
                    class="btn banner-jump"
                    onClick={() => {
                      presetSettingFocus("secret-history");
                      env.router.navigate(adminRoute("security"));
                    }}
                  >
                    Open Security →
                  </button>
                </Show>
              </div>
            </Show>
            <Show when={data()}>
              <button
                type="button"
                class="tool chg-tz"
                classList={{ active: isUtcOverride() }}
                aria-pressed={isUtcOverride()}
                title="Toggle timestamps between configured timezone and UTC"
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => toggleUtcOverride()}
              >
                tz: {timezoneBadgeLabel()}
              </button>
            </Show>
          </div>
        }
        foot={
          <Show when={detail()}>
            {(d) => (
              <div class="chg-detail">
                <div class="chg-title">{d().title}</div>
                <Diff ref={(el) => (diffEl = el)} lines={d().lines} label="Diff against the previous version" onExit={focusGrid} />
              </div>
            )}
          </Show>
        }
      />
      <Show when={dlg()} keyed>
        {(d) => (
          <ConfirmDialog
            title="Restore"
            danger
            confirmLabel="Restore"
            message={
              <>
                <p>
                  Restore {what()} to the version of {timeText(d.to.time)}?
                </p>
                <Diff lines={d.lines} label="Diff from the object as it is to that version" />
                <p class="confirm-warn">The object is updated: its labels, annotations and spec or data become those of that version.</p>
              </>
            }
            onCancel={closeDlg}
            onConfirm={() => void restore(d.to, d.current)}
          />
        )}
      </Show>
    </>
  );
}
